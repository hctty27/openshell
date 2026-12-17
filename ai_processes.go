package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hctty27/openshell/internal/domain"
	"github.com/hctty27/openshell/internal/store"
	"golang.org/x/crypto/ssh"
)

// Processes are scoped to one authorized AI task, not OS PIDs. No new
// connection, PTY, detached shell, or remote agent is created.
const (
	aiProcessLimit = 16
	aiProcessBufferLimit = 64 * 1024
	aiProcessReadLimit = 8 * 1024
	aiProcessMaxWait = 30 * time.Second
)

type aiProcessSession interface {
	Start(string) error
	Wait() error
	Signal(ssh.Signal) error
	Close() error
}

type aiProcessOpen func(domain.ConnectionRef, io.Writer) (aiProcessSession, error)

type aiProcessManager struct {
	mu sync.Mutex
	processes map[string]*aiRemoteProcess
}

type aiRemoteProcess struct {
	id string
	command string
	ref domain.ConnectionRef
	ctx context.Context
	cancel context.CancelFunc
	started time.Time
	ended time.Time

	mu sync.Mutex
	state string
	exitCode *int
	detail string
	data []byte
	base int64
	changed chan struct{}
	done chan struct{}
}

type aiProcessSnapshot struct {
	ID string `json:"process_id"`
	State string `json:"state"`
	ExitCode *int `json:"exit_code,omitempty"`
	Detail string `json:"detail,omitempty"`
	ElapsedMS int64 `json:"elapsed_ms"`
	OldestOffset int64 `json:"oldest_offset"`
	EndOffset int64 `json:"end_offset"`
}

type aiProcessOutput struct {
	aiProcessSnapshot
	Output string `json:"output"`
	NextOffset int64 `json:"next_offset"`
	DroppedBytes int64 `json:"dropped_bytes"`
}

func newAIProcessManager() *aiProcessManager {
	return &aiProcessManager{processes: make(map[string]*aiRemoteProcess)}
}

func (m *aiProcessManager) start(ctx context.Context, ref domain.ConnectionRef, command string, open aiProcessOpen) (*aiRemoteProcess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil { return nil, err }
	if len(m.processes) >= aiProcessLimit { return nil, errors.New("AI task process limit reached") }
	child, cancel := context.WithCancel(ctx)
	p := &aiRemoteProcess{
		id: "process_" + domain.NewID(), command: command, ref: ref, ctx: child, cancel: cancel,
		started: time.Now(), state: "starting", changed: make(chan struct{}), done: make(chan struct{}),
	}
	m.processes[p.id] = p
	go p.run(command, open)
	return p, nil
}

func (m *aiProcessManager) lookup(ref domain.ConnectionRef, id string) (*aiRemoteProcess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.processes[id]
	if p == nil || p.ref != ref { return nil, errors.New("Unknown or unauthorized process for this task and connection") }
	return p, nil
}

func (m *aiProcessManager) list(ref domain.ConnectionRef) []aiProcessSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]aiProcessSnapshot, 0)
	for _, p := range m.processes {
		if p.ref == ref { out = append(out, p.snapshot()) }
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *aiProcessManager) hasActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.processes {
		select {
		case <-p.done:
		default: return true
		}
	}
	return false
}

func (p *aiRemoteProcess) notifyLocked() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// Keep only the newest bytes. Absolute offsets let the consumer detect lost
// output instead of silently treating a truncated log as complete.
func (p *aiRemoteProcess) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(b)
	if n == 0 { return 0, nil }
	if n >= aiProcessBufferLimit {
		p.base += int64(len(p.data) + n - aiProcessBufferLimit)
		p.data = append(p.data[:0], b[n-aiProcessBufferLimit:]...)
	} else {
		drop := len(p.data) + n - aiProcessBufferLimit
		if drop > 0 {
			p.base += int64(drop)
			copy(p.data, p.data[drop:])
			p.data = p.data[:len(p.data)-drop]
		}
		p.data = append(p.data, b...)
	}
	p.notifyLocked()
	return n, nil
}

func (p *aiRemoteProcess) snapshotLocked() aiProcessSnapshot {
	state := p.state
	if (state == "starting" || state == "running") && p.ctx.Err() != nil {
		state = "stopping"
	}
	elapsed := time.Since(p.started)
	if !p.ended.IsZero() { elapsed = p.ended.Sub(p.started) }
	return aiProcessSnapshot{
		ID: p.id, State: state, ExitCode: p.exitCode, Detail: p.detail,
		ElapsedMS: elapsed.Milliseconds(), OldestOffset: p.base, EndOffset: p.base + int64(len(p.data)),
	}
}

func (p *aiRemoteProcess) snapshot() aiProcessSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snapshotLocked()
}

func (p *aiRemoteProcess) finish(state, detail string, code *int) {
	p.mu.Lock()
	p.state, p.detail, p.exitCode = state, detail, code
	p.ended = time.Now()
	close(p.done)
	p.notifyLocked()
	p.mu.Unlock()
	p.cancel()
}

func (p *aiRemoteProcess) run(command string, open aiProcessOpen) {
	if p.ctx.Err() != nil { p.finish("cancelled", "Cancelled before opening SSH channel.", nil); return }
	session, err := open(p.ref, p)
	if err != nil {
		p.finish("failed", "Cannot open SSH channel: " + err.Error(), nil)
		return
	}
	defer session.Close()
	if p.ctx.Err() != nil { p.finish("cancelled", "Cancelled before sending command.", nil); return }

	// Closing the SSH channel alone is not proof of remote termination.
	// Signal only this owned channel; never issue a remote kill by PID.
	go func() {
		select {
		case <-p.done: return
		case <-p.ctx.Done():
		}
		select { case <-p.done: return; default: }
		_ = session.Signal(ssh.SIGTERM)
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-p.done: return
		case <-timer.C:
			_ = session.Signal(ssh.SIGKILL)
			_ = session.Close()
		}
	}()
	if err := session.Start(command); err != nil {
		// The request may have reached the server before the transport failed.
		p.finish("unknown", "SSH start was not confirmed: " + err.Error(), nil)
		return
	}
	p.mu.Lock()
	p.state = "running"
	p.notifyLocked()
	p.mu.Unlock()
	err = session.Wait()
	if err == nil {
		code := 0
		p.finish("succeeded", "", &code)
		return
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) && exit.ExitStatus() >= 0 {
		code := exit.ExitStatus()
		p.finish("failed", "", &code)
		return
	}
	if p.ctx.Err() != nil {
		p.finish("cancelled", "Cancellation requested; remote termination/child cleanup could not be fully verified: " + err.Error(), nil)
		return
	}
	p.finish("unknown", "SSH ended without a confirmed exit code: " + err.Error(), nil)
}

func (p *aiRemoteProcess) status(ctx context.Context, wait time.Duration) aiProcessSnapshot {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-p.done:
	case <-ctx.Done():
	case <-timer.C:
	}
	return p.snapshot()
}

func (p *aiRemoteProcess) output(ctx context.Context, offset int64, wait time.Duration) (aiProcessOutput, error) {
	if offset < 0 { return aiProcessOutput{}, errors.New("offset must be non-negative") }
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		p.mu.Lock()
		snap := p.snapshotLocked()
		if offset > snap.EndOffset {
			p.mu.Unlock()
			return aiProcessOutput{}, errors.New("offset exceeds the current output end")
		}
		if offset < snap.EndOffset || (snap.State != "starting" && snap.State != "running" && snap.State != "stopping") || wait == 0 {
			start := max(offset, p.base)
			end := min(snap.EndOffset, start + aiProcessReadLimit)
			// Do not cut a UTF-8 rune in the middle of a page where possible.
			if end < snap.EndOffset {
				for end > start && p.data[end-p.base]&0xc0 == 0x80 { end-- }
			}
			data := strings.ToValidUTF8(string(p.data[start-p.base:end-p.base]), "\uFFFD")
			p.mu.Unlock()
			return aiProcessOutput{aiProcessSnapshot: snap, Output: data, NextOffset: end, DroppedBytes: start-offset}, nil
		}
		changed := p.changed
		p.mu.Unlock()
		select {
		case <-ctx.Done(): return aiProcessOutput{}, ctx.Err()
		case <-timer.C: wait = 0
		case <-changed:
		}
	}
}

func aiProcessWait(ms *int) (time.Duration, error) {
	if ms == nil { return 15 * time.Second, nil }
	if *ms < 0 || *ms > int(aiProcessMaxWait/time.Millisecond) {
		return 0, errors.New("wait_ms must be between 0 and 30000")
	}
	return time.Duration(*ms)*time.Millisecond, nil
}

func aiProcessResult(value any) aiToolResult {
	data, err := json.Marshal(value)
	if err != nil { return aiToolFailed(err.Error()) }
	return aiToolResult{Output: string(data), Status: "success"}
}

func aiProcessOutputResult(out aiProcessOutput) aiToolResult {
	result := aiProcessResult(out)
	switch out.State {
	case "unknown":
		result.Status = "unknown"
	case "failed":
		result.Status = "failed"
	case "cancelled":
		result.Status = "cancelled"
	}
	return result
}

func aiProcessSnapshotResult(snapshot aiProcessSnapshot) aiToolResult {
	result := aiProcessResult(snapshot)
	switch snapshot.State {
	case "unknown":
		result.Status = "unknown"
	case "failed":
		result.Status = "failed"
	case "cancelled":
		result.Status = "cancelled"
	}
	return result
}

func executeAIProcessStart(a *App, _ context.Context, in aiToolExecutionContext) aiToolResult {
	if len(strings.TrimSpace(in.args.Command)) == 0 || len(in.args.Command) > 8192 { return aiToolFailed("invalid command length") }
	p, err := in.processes.start(in.taskContext, in.ref, in.args.Command, func(ref domain.ConnectionRef, writer io.Writer) (aiProcessSession, error) {
		if a.ssh == nil { return nil, errors.New("SSH unavailable") }
		session, err := a.ssh.OpenSession(ref)
		if err != nil { return nil, err }
		session.Stdout, session.Stderr = writer, writer
		return session, nil
	})
	if err != nil { return aiToolFailed(err.Error()) }
	return aiProcessSnapshotResult(p.snapshot())
}

func executeAIProcessList(_ *App, _ context.Context, in aiToolExecutionContext) aiToolResult {
	return aiProcessResult(in.processes.list(in.ref))
}

func executeAIProcessStatus(_ *App, ctx context.Context, in aiToolExecutionContext) aiToolResult {
	p, err := in.processes.lookup(in.ref, in.args.ProcessID)
	if err != nil { return aiToolFailed(err.Error()) }
	wait, err := aiProcessWait(in.args.WaitMS)
	if err != nil { return aiToolFailed(err.Error()) }
	return aiProcessSnapshotResult(p.status(ctx, wait))
}

func executeAIProcessOutput(_ *App, ctx context.Context, in aiToolExecutionContext) aiToolResult {
	p, err := in.processes.lookup(in.ref, in.args.ProcessID)
	if err != nil { return aiToolFailed(err.Error()) }
	wait, err := aiProcessWait(in.args.WaitMS)
	if err != nil { return aiToolFailed(err.Error()) }
	out, err := p.output(ctx, in.args.Offset, wait)
	if err != nil { return aiToolFailed(err.Error()) }
	return aiProcessOutputResult(out)
}

func executeAIProcessTerminate(_ *App, _ context.Context, in aiToolExecutionContext) aiToolResult {
	p, err := in.processes.lookup(in.ref, in.args.ProcessID)
	if err != nil { return aiToolFailed(err.Error()) }
	p.cancel()
	return aiProcessSnapshotResult(p.snapshot())
}

func aiProcessApproval(input aiToolPolicyContext) aiApprovalPolicy {
	if input.args.NeedsConfirmation { return aiApprovalPolicy{Required: true, Policy: "model"} }
	return aiApprovalPolicy{}
}

func aiProcessDefinitions() []aiToolDefinition {
	// Generate schemas and execution dispatch from the same definitions.
	makeTool := func(name, en, zh, title, detail string, props map[string]any, required []string, execute func(*App, context.Context, aiToolExecutionContext) aiToolResult) aiToolDefinition {
		properties := map[string]any{"target": map[string]any{"type":"string"}}
		for k,v := range props { properties[k] = v }
		return aiToolDefinition{
			name: name, independentOnly: true,
			description: func(in aiToolSpecContext) string { return aiPromptText(in.language,en,zh) },
			parameters: func(string) map[string]any { return map[string]any{"type":"object", "properties":properties, "required":append([]string{"target"},required...)} },
			presentation: store.AIToolPresentation{Icon: "terminal", TitleKey: title, DetailArg: detail},
			approval: aiProcessApproval, execute: execute,
		}
	}
	id := func() map[string]any { return map[string]any{"type":"string", "description":"Opaque process_id from this task on this target; not an OS PID"} }
	wait := func() map[string]any { return map[string]any{"type":"integer","minimum":0,"maximum":30000,"description":"Wait at most this many milliseconds; default 15000"} }
	start := makeTool("process_start", "Start a non-interactive long-running command on an authorized independent SSH channel. Returns an opaque process_id; poll status/output until confirmed exit. Never detach or daemonize.", "在已授权的独立 SSH channel 启动非交互长命令，返回 process_id；持续检查状态和日志直到确认退出。不要后台脱离或 daemonize。", "processStart", "command", map[string]any{
		"command":map[string]any{"type":"string"}, "needs_confirmation":map[string]any{"type":"boolean"}, "reason":map[string]any{"type":"string"},
	}, []string{"command","needs_confirmation"}, executeAIProcessStart)
	start.resolveWorkingDirectory = true
	start.approval = aiSSHCommandApproval

	status := makeTool("process_status", "Wait for or inspect the actual remote exit state. A successful tool response is not evidence of command success; only state=succeeded with exit_code=0 confirms it.", "等待或检查真实退出状态。工具调用成功不代表命令执行成功；仅 state=succeeded 且 exit_code=0 表示已确认成功。", "processStatus", "process_id", map[string]any{"process_id":id(),"wait_ms":wait()}, []string{"process_id"}, executeAIProcessStatus)
	output := makeTool("process_output", "Read bounded output from an absolute byte offset; start with 0, then pass next_offset. dropped_bytes indicates lost output. May wait for new data.", "按字节游标读取有界日志，首次 offset=0，后续使用 next_offset；dropped_bytes 表示已丢弃的历史输出，可等待新增日志。", "processOutput", "process_id", map[string]any{"process_id":id(),"offset":map[string]any{"type":"integer","minimum":0},"wait_ms":wait()}, []string{"process_id","offset"}, executeAIProcessOutput)
	list := makeTool("process_list", "List only processes started by this AI task on this authorized connection.", "仅列出当前 AI 任务在该授权连接上启动的进程。", "processList", "", nil, nil, executeAIProcessList)
	terminate := makeTool("process_terminate", "Request termination of a process owned by this task. Requires approval; poll status for outcome. Does not guarantee child processes stopped.", "请求终止当前任务创建的进程，需要审批；继续检查状态，不保证所有子进程均已停止。", "processTerminate", "process_id", map[string]any{"process_id":id(),"reason":map[string]any{"type":"string"}}, []string{"process_id"}, executeAIProcessTerminate)
	terminate.approval = func(aiToolPolicyContext) aiApprovalPolicy { return aiApprovalPolicy{Required:true, Policy:"dangerous"} }
	return []aiToolDefinition{start,status,output,list,terminate}
}
