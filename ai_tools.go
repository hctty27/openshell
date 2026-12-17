package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hctty27/openshell/internal/domain"
	sshclient "github.com/hctty27/openshell/internal/ssh"
	"github.com/hctty27/openshell/internal/store"
)

type aiToolArguments struct {
	ContainerID string `json:"container_id"`
	ContainerAction string `json:"action"`
	LogLines int `json:"lines"`
	TransferID string `json:"transfer_id"`
	ByteLength int `json:"length"`
	Tail bool `json:"tail"`
	ExpectedSize *int64 `json:"expected_size"`
	ExpectedModified *int64 `json:"expected_modified"`
	Destination string `json:"destination"`
	Permissions string `json:"permissions"`
	Query string `json:"query"`
	StartLine int `json:"start_line"`
	LineCount int `json:"line_count"`
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
	ExpectedReplacements int `json:"expected_replacements"`
	ProcessID string `json:"process_id"`
	Offset int64 `json:"offset"`
	WaitMS *int `json:"wait_ms"`
	Target            string `json:"target"`
	Command           string `json:"command"`
	Path              string `json:"path"`
	Revision          string `json:"revision"`
	Content           string `json:"content"`
	NeedsConfirmation bool   `json:"needs_confirmation"`
	Reason            string `json:"reason"`
}

type aiToolSpecContext struct {
	language          string
	terminalMode      bool
	terminalProgram   string
	disableSFTP       bool
}

type aiToolPolicyContext struct {
	mode                         string
	program                      string
	args                         aiToolArguments
	canonicalPath                string
	sftpLinked                   bool
	workingDirectoryNeedsApproval bool
}

type aiToolExecutionContext struct {
	transfers *aiTransfers
	taskContext context.Context
	processes *aiProcessManager
	taskID        string
	ref           domain.ConnectionRef
	args          aiToolArguments
	canonicalPath string
	program       string
	terminalLease *sshclient.AITerminalLease
}

type aiToolDefinition struct {
	fixedCommand func(aiToolArguments)(string,error)
	transferDirection string
	mutationOperation string
	independentOnly bool
	sftpTool        bool
	name                         string
	description                  func(aiToolSpecContext) string
	parameters                   func(language string) map[string]any
	presentation                 store.AIToolPresentation
	resolveWorkingDirectory      bool
	resolveRemotePath            bool
	approval                     func(aiToolPolicyContext) aiApprovalPolicy
	execute                      func(*App, context.Context, aiToolExecutionContext) aiToolResult
}

// aiToolRegistry is the single backend catalog for model schemas, policy
// selection, execution dispatch and persisted presentation metadata.
type aiToolRegistry struct {
	transfers *aiTransfers
	processes *aiProcessManager
	ordered []aiToolDefinition
	byName  map[string]aiToolDefinition
}

func newAIToolRegistry() *aiToolRegistry {
	definitions := []aiToolDefinition{
		{
			name: "ssh_exec",
			description: aiSSHExecDescription,
			parameters: func(language string) map[string]any {
				return map[string]any{
					"type": "object",
					"properties": map[string]any{
						"target": map[string]any{
							"type": "string",
							"description": aiPromptText(language, "Current-task target alias", "本次任务的 target 别名"),
						},
						"command": map[string]any{
							"type": "string",
							"description": aiPromptText(language, "Command, SQL or code for the current terminal", "当前终端执行的命令、SQL 或代码"),
						},
						"needs_confirmation": map[string]any{
							"type": "boolean",
							"description": aiPromptText(language, "In review mode, set true only for meaningful contextual risk; keep false for routine build/test and project-local dependency tasks", "自动审查模式下，仅当存在实质性风险时设为 true；常规构建/测试和项目本地依赖操作保持 false"),
						},
						"reason": map[string]any{
							"type": "string",
							"description": aiPromptText(language, "Command purpose or approval rationale", "执行目的或确认理由"),
						},
					},
					"required": []string{"target", "command", "needs_confirmation"},
				}
			},
			presentation: store.AIToolPresentation{Icon: "terminal", TitleKey: "terminalCommand", DetailArg: "command"},
			resolveWorkingDirectory: true,
			approval: aiSSHCommandApproval,
			execute: executeAICommandTool,
		},
		{
			name: "sftp_list",
			sftpTool: true,
			description: func(input aiToolSpecContext) string {
				return aiPromptText(input.language, "List a directory on the authorized server", "列出授权服务器的远程目录")
			},
			parameters: func(string) map[string]any {
				return aiSFTPPathParameters()
			},
			presentation: store.AIToolPresentation{Icon: "folder-open", TitleKey: "listDirectory", DetailArg: "path"},
			resolveRemotePath: true,
			approval: func(input aiToolPolicyContext) aiApprovalPolicy {
				return aiSFTPApprovalPolicy(input.mode, "sftp_list", input.args.Path, input.canonicalPath, input.sftpLinked, input.args.NeedsConfirmation)
			},
			execute: executeSFTPListTool,
		},
		{
			name: "sftp_read",
			sftpTool: true,
			description: func(input aiToolSpecContext) string {
				return aiPromptText(input.language, "Read a remote UTF-8 file and its revision; always read before writing", "读取授权服务器上的 UTF-8 文本文件并返回修订版本；修改文件前先读取")
			},
			parameters: func(string) map[string]any {
				return aiSFTPPathParameters()
			},
			presentation: store.AIToolPresentation{Icon: "file-text", TitleKey: "readFile", DetailArg: "path"},
			resolveRemotePath: true,
			approval: func(input aiToolPolicyContext) aiApprovalPolicy {
				return aiSFTPApprovalPolicy(input.mode, "sftp_read", input.args.Path, input.canonicalPath, input.sftpLinked, input.args.NeedsConfirmation)
			},
			execute: executeSFTPReadTool,
		},
		{
			name: "sftp_write",
			sftpTool: true,
			description: func(input aiToolSpecContext) string {
				return aiPromptText(input.language, "Write remote UTF-8 text with optimistic revision checking; request approval when needed", "使用乐观锁版本号保存远程 UTF-8 文本；自动审查模式下由模型决定是否申请确认")
			},
			parameters: func(string) map[string]any {
				return map[string]any{
					"type": "object",
					"properties": map[string]any{
						"target":             map[string]any{"type": "string"},
						"path":               map[string]any{"type": "string"},
						"revision":           map[string]any{"type": "string"},
						"content":            map[string]any{"type": "string"},
						"needs_confirmation": map[string]any{"type": "boolean"},
						"reason":             map[string]any{"type": "string"},
					},
					"required": []string{"target", "path", "revision", "content", "needs_confirmation"},
				}
			},
			presentation: store.AIToolPresentation{Icon: "file-pen-line", TitleKey: "writeFile", DetailArg: "path"},
			resolveRemotePath: true,
			approval: func(input aiToolPolicyContext) aiApprovalPolicy {
				return aiSFTPApprovalPolicy(input.mode, "sftp_write", input.args.Path, input.canonicalPath, input.sftpLinked, input.args.NeedsConfirmation)
			},
			execute: executeSFTPWriteTool,
		},
	}

	definitions = append(definitions, aiProcessDefinitions()...)
	definitions = append(definitions, aiFileDefinitions()...)
	definitions = append(definitions, aiMutationDefinitions()...)
	definitions = append(definitions, aiTransferDefinitions()...)
	definitions = append(definitions, aiOpsDefinitions()...)
	registry := &aiToolRegistry{
		processes: newAIProcessManager(),
		transfers: &aiTransfers{},
		ordered: definitions,
		byName:  make(map[string]aiToolDefinition, len(definitions)),
	}
	for _, definition := range definitions {
		registry.byName[definition.name] = definition
	}
	return registry
}

func aiSSHCommandApproval(input aiToolPolicyContext) aiApprovalPolicy {
	policy := aiToolApproval(input.mode, "ssh_exec", input.program, input.args.Command, input.args.Path, input.args.NeedsConfirmation)
	if input.workingDirectoryNeedsApproval && !policy.Required {
		return aiApprovalPolicy{Required: true, Policy: "unverified"}
	}
	return policy
}

func aiSSHExecDescription(input aiToolSpecContext) string {
	if !input.terminalMode {
		return aiPromptText(input.language,
			"Run a simple non-interactive command or a recognized project build/test workflow through an independent SSH channel. Use SFTP tools for ordinary project file reads and writes. Unknown commands and complex shell syntax remain approval-gated.",
			"在已授权 SSH 会话中通过独立 SSH channel 执行简单命令或已识别的项目构建/测试流程，不影响用户当前终端。普通项目文件读写请使用 SFTP 工具；未知命令和复杂 Shell 语法仍需审批。")
	}

	switch input.terminalProgram {
	case "mysql":
		return aiPromptText(input.language,
			"Execute one read-only SQL query in the user's existing authenticated MySQL terminal. No new SSH or database login.",
			"在用户已经登录的当前 MySQL 终端执行一条只读 SQL，不新建 SSH 或数据库连接。")
	case "redis":
		return aiPromptText(input.language,
			"Execute one approved read-only Redis command in the existing redis-cli PTY; no new connection.",
			"在当前 redis-cli 交互终端执行一条允许的只读 Redis 命令，无需重新连接。")
	case "psql":
		return aiPromptText(input.language,
			"Execute one read-only SQL or metadata command, or an explicitly requested safe database switch, in the existing authenticated psql PTY.",
			"在当前已登录的 psql 终端执行一条只读 SQL/元命令，或执行用户明确要求的安全数据库切换。")
	case "python":
		return aiPromptText(input.language,
			"Execute one Python snippet inside the existing interactive Python interpreter.",
			"在当前已打开的 Python 解释器中执行一段 Python 代码。")
	case "shell":
		return aiPromptText(input.language,
			"Run a non-interactive command in the authorized visible SSH PTY, preserving the current working directory and shell environment. Never use vim, top or tail -f.",
			"在用户正在查看的已授权 SSH PTY 终端中执行一条非交互命令，保留当前目录和 Shell 环境。不要使用 vim、top、tail -f 等交互程序。")
	default:
		return aiPromptText(input.language,
			"Run a simple non-interactive command or a recognized project build/test workflow through an independent SSH channel. Use SFTP tools for ordinary project file reads and writes. Unknown commands and complex shell syntax remain approval-gated.",
			"在已授权 SSH 会话中通过独立 SSH channel 执行简单命令或已识别的项目构建/测试流程，不影响用户当前终端。普通项目文件读写请使用 SFTP 工具；未知命令和复杂 Shell 语法仍需审批。")
	}
}

func aiSFTPPathParameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"target": map[string]any{"type": "string"},
			"path":   map[string]any{"type": "string"},
		},
		"required": []string{"target", "path"},
	}
}

func (r *aiToolRegistry) specs(input aiToolSpecContext) []map[string]any {
	specs := make([]map[string]any, 0, len(r.ordered))
	for _, definition := range r.ordered {
		if definition.independentOnly && input.terminalMode { continue }
		if definition.sftpTool && input.disableSFTP { continue }
		specs = append(specs, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        definition.name,
				"description": definition.description(input),
				"parameters":  definition.parameters(input.language),
			},
		})
	}
	return specs
}

func (r *aiToolRegistry) lookup(name string) (aiToolDefinition, bool) {
	definition, ok := r.byName[name]
	return definition, ok
}

func (r *aiToolRegistry) presentation(name string) *store.AIToolPresentation {
	definition, ok := r.lookup(name)
	if !ok {
		return nil
	}
	presentation := definition.presentation
	return &presentation
}

// executeAITool remains the compatibility entry point used by existing tests
// and internal callers. Tasks use one registry instance for both specs and
// dispatch so the model cannot be offered a tool that the executor lacks.
func (a *App) executeAITool(ctx context.Context, taskID string, call store.AIToolCall, allowed map[string]domain.ConnectionRef, mode string, terminalLease *sshclient.AITerminalLease) aiToolResult {
	return a.executeAIToolWithRegistry(newAIToolRegistry(), ctx, taskID, call, allowed, mode, terminalLease)
}

func (a *App) executeAIToolWithRegistry(registry *aiToolRegistry, ctx context.Context, taskID string, call store.AIToolCall, allowed map[string]domain.ConnectionRef, mode string, terminalLease *sshclient.AITerminalLease) aiToolResult {
	definition, ok := registry.lookup(call.Function.Name)
	if !ok {
		return aiToolFailed("unknown tool")
	}

	if definition.independentOnly && terminalLease != nil { return aiToolFailed("This tool requires independent SSH execution") }
	if definition.sftpTool && terminalLease != nil && a.ssh != nil && a.ssh.IsJumpServer(terminalLease.Ref()) {
		return aiToolFailed("SFTP tools are unavailable on JumpServer asset sessions; use ssh_exec in the visible terminal.")
	}
	var args aiToolArguments
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		return aiToolFailed("invalid tool arguments: " + err.Error())
	}
	ref, ok := allowed[args.Target]
	if !ok {
		return aiToolFailed("The target is expired or not authorized. Use only the target aliases listed for this task; never reuse historical tab_id values.")
	}

	if err := ctx.Err(); err != nil { return aiToolResult{Output: "The task was cancelled.", Status: "cancelled"} }
	// Reject unauthorized handles before displaying a termination approval.
	if definition.independentOnly && args.ProcessID != "" && definition.name != "process_start" && definition.name != "process_list" {
		if _, err := registry.processes.lookup(ref, args.ProcessID); err != nil { return aiToolFailed(err.Error()) }
	}
	if definition.name == "process_terminate" && args.ProcessID == "" { return aiToolFailed("missing process_id") }
	if definition.fixedCommand != nil {
		command,err := definition.fixedCommand(args)
		if err != nil { return aiToolFailed(err.Error()) }
		args.Command = command
	}
	command := args.Command
	workingDirectoryNeedsApproval := false
	workingDirectoryNote := ""
	if definition.resolveWorkingDirectory {
		if workingDirectory, found := aiShellWorkingDirectory(command); found {
			if a.sftp == nil {
				workingDirectoryNeedsApproval = true
			} else {
				resolveCtx, resolveCancel := context.WithTimeout(ctx, 45*time.Second)
				canonical, linked, err := a.sftp.AIResolveRemotePathContext(resolveCtx, ref, workingDirectory)
				resolveCancel()
				if err != nil {
					workingDirectoryNeedsApproval = true
				} else {
					workingDirectoryNeedsApproval = linked
					if rewritten, found := aiShellReplaceWorkingDirectory(command, canonical); found {
						command = rewritten
						if canonical != workingDirectory {
							workingDirectoryNote = " (resolved directory: " + canonical + ")"
						}
					} else {
						workingDirectoryNeedsApproval = true
					}
				}
			}
		}
		args.Command = command
	}

	summary := args.Command
	if summary == "" {
		summary = call.Function.Name + ": " + args.Path
	}
	if definition.independentOnly && args.ProcessID != "" && definition.name != "process_start" { summary = definition.name + ": " + args.ProcessID }
	if definition.name == "process_terminate" {
		p, err := registry.processes.lookup(ref, args.ProcessID)
		if err != nil { return aiToolFailed(err.Error()) }
		summary += " (" + p.command + ")"
	}
	if definition.name == "sftp_search_content" || definition.name == "sftp_search_files" { summary = definition.name + ": " + args.Path + " (query: " + args.Query + ")" }
	if definition.name == "sftp_edit" { summary = definition.name + ": " + args.Path + fmt.Sprintf(" (%d replacements)", args.ExpectedReplacements) }
	summary += workingDirectoryNote

	program := ""
	if terminalLease != nil {
		program = terminalLease.Program()
	}

	canonicalPath := args.Path
	sftpLinked := false
	if definition.resolveRemotePath {
		if a.sftp == nil {
			return aiToolFailed("SFTP is unavailable for this connection")
		}
		resolveCtx, resolveCancel := context.WithTimeout(ctx, 45*time.Second)
		var err error
		canonicalPath, sftpLinked, err = a.sftp.AIResolveRemotePathContext(resolveCtx, ref, args.Path)
		resolveCancel()
		if err != nil {
			return aiToolFailed("Cannot verify AI SFTP path: " + err.Error())
		}
		if canonicalPath != args.Path {
			summary += " (resolved: " + canonicalPath + ")"
		}
	}

	if definition.mutationOperation != "" {
		if a.sftp == nil { return aiToolFailed("SFTP is unavailable for this connection") }
		checkCtx, checkCancel := context.WithTimeout(ctx,45*time.Second)
		err := a.sftp.AIValidateMutation(checkCtx,ref,aiMutationRequest(definition.mutationOperation,args))
		checkCancel()
		if err != nil { return aiToolFailed("Cannot verify AI file operation: "+err.Error()) }
		summary = definition.name + ": " + args.Path
		if definition.mutationOperation == "move" { summary += " -> " + args.Destination }
		if definition.mutationOperation == "chmod" { summary += " mode=" + args.Permissions }
		if definition.mutationOperation == "create" { summary += fmt.Sprintf(" (%d bytes)",len(args.Content)) }
	}
	if definition.transferDirection != "" {
		checkCtx, checkCancel := context.WithTimeout(ctx,45*time.Second)
		err := a.aiValidateTransfer(checkCtx,ref,definition.transferDirection,args.Path)
		checkCancel()
		if err != nil { return aiToolFailed("Cannot verify transfer: "+err.Error()) }
		summary = definition.name + ": " + args.Path + " (local path chosen by user; no overwrite)"
	}
	policy := definition.approval(aiToolPolicyContext{
		mode:                          mode,
		program:                       program,
		args:                          args,
		canonicalPath:                 canonicalPath,
		sftpLinked:                    sftpLinked,
		workingDirectoryNeedsApproval: workingDirectoryNeedsApproval,
	})
	if policy.Required {
		approvalID := domain.NewID()
		ch := make(chan bool, 1)
		a.aiMu.Lock()
		if a.aiApprovals == nil {
			a.aiApprovals = make(map[string]chan bool)
		}
		a.aiApprovals[approvalID] = ch
		a.aiMu.Unlock()
		defer func() {
			a.aiMu.Lock()
			delete(a.aiApprovals, approvalID)
			a.aiMu.Unlock()
		}()
		a.emit("ai:approval", a.aiApprovalPayload(taskID, approvalID, summary, args, ref, policy, call.Function.Name, call.ID))
		select {
		case approved := <-ch:
			if !approved {
				return aiToolResult{Output: "The user rejected this action. Do not retry it without asking the user.", Status: "rejected"}
			}
		case <-ctx.Done():
			return aiToolResult{Output: "The task was cancelled.", Status: "cancelled"}
		}
	}

	if err := ctx.Err(); err != nil { return aiToolResult{Output: "The task was cancelled.", Status: "cancelled"} }
	a.emit("ai:tool", map[string]any{"taskId": taskID, "tabId": ref.TabID, "command": summary})
	execCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	return definition.execute(a, execCtx, aiToolExecutionContext{
		taskContext: ctx, processes: registry.processes, transfers: registry.transfers,
		taskID: taskID, ref: ref, args: args, canonicalPath: canonicalPath,
		program: program, terminalLease: terminalLease,
	})
}

func executeAICommandTool(a *App, ctx context.Context, input aiToolExecutionContext) aiToolResult {
	if len(input.args.Command) == 0 || len(input.args.Command) > 8192 {
		return aiToolFailed("invalid command length")
	}
	if input.terminalLease != nil {
		if input.ref != input.terminalLease.Ref() {
			return aiToolFailed("the terminal target is not part of this authorization")
		}
		output, err := input.terminalLease.Run(ctx, input.args.Command)
		if err != nil {
			return aiToolFailed("terminal execution failed: " + err.Error())
		}
		result := aiCommandResult(output)
		if result.Status == "unknown" && (input.program == "redis" || input.program == "python" || input.program == "psql") {
			result.Status = "success"
		}
		return result
	}
	return a.executeAICommand(ctx, input.ref, input.args.Command)
}

func executeSFTPListTool(a *App, ctx context.Context, input aiToolExecutionContext) aiToolResult {
	entries, err := a.sftp.ListContext(ctx, input.ref, "remote", input.canonicalPath)
	if err != nil {
		return aiToolFailed(err.Error())
	}
	if len(entries) > 120 {
		entries = entries[:120]
	}
	data, _ := json.Marshal(entries)
	return aiToolResult{Output: truncateAIOutput(string(data), 65536), Status: "success"}
}

func executeSFTPReadTool(a *App, ctx context.Context, input aiToolExecutionContext) aiToolResult {
	document, err := a.sftp.ReadRemoteTextContext(ctx, input.ref, input.canonicalPath, nil)
	if err != nil {
		return aiToolFailed(err.Error())
	}
	if len(document.Content) > 65536 {
		return aiToolFailed("The file exceeds the AI read limit (64 KiB); narrow the range, for example with head or grep.")
	}
	data, _ := json.Marshal(document)
	return aiToolResult{Output: string(data), Status: "success"}
}

func executeSFTPWriteTool(a *App, ctx context.Context, input aiToolExecutionContext) aiToolResult {
	if len(input.args.Content) > 65536 {
		return aiToolFailed("AI write content exceeds 64 KiB")
	}
	if input.args.Revision == "" {
		return aiToolFailed("missing file revision; call sftp_read first")
	}
	document, err := a.sftp.SaveRemoteTextContext(ctx, input.ref, input.canonicalPath, input.args.Revision, input.args.Content)
	if err != nil {
		return aiToolFailed(err.Error())
	}
	return aiToolResult{Output: fmt.Sprintf("saved, revision=%s", document.Revision), Status: "success"}
}

func (a *App) aiApprovalPayload(taskID, approvalID, summary string, args aiToolArguments, ref domain.ConnectionRef, policy aiApprovalPolicy, toolName, callID string) map[string]any {
	payload := map[string]any{
		"taskId":     taskID,
		"approvalId": approvalID,
		"command":    summary,
		"reason":     args.Reason,
		"tabId":      ref.TabID,
		"policy":     policy.Policy,
		"tool":       toolName,
		"callId":     callID,
	}
	if a != nil && a.ssh != nil {
		if s, err := a.ssh.ConnectedSession(ref); err == nil {
			if s.Name != "" {
				payload["targetName"] = fmt.Sprintf("%s (%s@%s)", s.Name, s.Username, s.Host)
			} else if s.Username != "" || s.Host != "" {
				payload["targetName"] = fmt.Sprintf("%s@%s", s.Username, s.Host)
			}
		}
	}
	if toolName == "sftp_edit" {
		payload["diff"] = map[string]string{
			"old": truncateAIRunes(args.OldText, 1200),
			"new": truncateAIRunes(args.NewText, 1200),
		}
	} else if (toolName == "sftp_write" || toolName == "sftp_create_file") && args.Content != "" {
		payload["contentPreview"] = truncateAIRunes(args.Content, 1600)
	}
	return payload
}
