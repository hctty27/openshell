package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/hctty27/openshell/internal/domain"
	"golang.org/x/crypto/ssh"
)

type fakeAIProcessSession struct {
	started chan struct{}
	wait chan error
	signals chan ssh.Signal
	writer io.Writer
}

func (f *fakeAIProcessSession) Start(string) error { close(f.started); return nil }
func (f *fakeAIProcessSession) Wait() error { return <-f.wait }
func (f *fakeAIProcessSession) Signal(s ssh.Signal) error { f.signals <- s; return nil }
func (f *fakeAIProcessSession) Close() error { return nil }

func startFakeAIProcess(t *testing.T, ctx context.Context, manager *aiProcessManager, ref domain.ConnectionRef) (*aiRemoteProcess, *fakeAIProcessSession) {
	t.Helper()
	f := &fakeAIProcessSession{started:make(chan struct{}), wait:make(chan error,1), signals:make(chan ssh.Signal,4)}
	p, err := manager.start(ctx,ref,"test",func(_ domain.ConnectionRef,w io.Writer)(aiProcessSession,error) { f.writer=w;return f,nil })
	if err != nil { t.Fatal(err) }
	select {case <-f.started: case <-time.After(time.Second):t.Fatal("process did not start")}
	t.Cleanup(func(){ select {case <-p.done: default: select {case f.wait <- io.EOF: default:}} })
	return p,f
}

func TestAIProcessIncrementalOutputAndExit(t *testing.T) {
	ctx,cancel:=context.WithCancel(context.Background());defer cancel()
	m:=newAIProcessManager()
	ref:=domain.ConnectionRef{TabID:"tab",SessionID:"session",Generation:1}
	p,f:=startFakeAIProcess(t,ctx,m,ref)
	if _,err:=f.writer.Write([]byte("first\n"));err!=nil {t.Fatal(err)}
	first,err:=p.output(ctx,0,0)
	if err!=nil || first.Output!="first\n" || first.NextOffset!=6 {t.Fatalf("first output: %#v %v",first,err)}
	_,_=f.writer.Write([]byte("second"))
	second,err:=p.output(ctx,first.NextOffset,0)
	if err!=nil || second.Output!="second" || second.NextOffset!=12 {t.Fatalf("second output: %#v %v",second,err)}
	f.wait<-nil
	state:=p.status(ctx,time.Second)
	if state.State!="succeeded" || state.ExitCode==nil || *state.ExitCode!=0 {t.Fatalf("exit state: %#v",state)}
	if m.hasActive(){t.Fatal("completed process still active")}
	if len(m.list(ref))!=1{t.Fatal("missing process")}
	if _,err=m.lookup(domain.ConnectionRef{TabID:"tab",SessionID:"session",Generation:2},p.id);err==nil {t.Fatal("handle accepted for new generation")}
	if _,err=newAIProcessManager().lookup(ref,p.id);err==nil {t.Fatal("handle accepted across tasks")}
}

func TestAIProcessBoundedOutputReportsDroppedBytes(t *testing.T) {
	ctx,cancel:=context.WithCancel(context.Background());defer cancel()
	p,f:=startFakeAIProcess(t,ctx,newAIProcessManager(),domain.ConnectionRef{})
	_,_=f.writer.Write([]byte(strings.Repeat("a",aiProcessBufferLimit+123)))
	out,err:=p.output(ctx,0,0)
	if err!=nil || out.DroppedBytes!=123 || len(out.Output)!=aiProcessReadLimit || out.NextOffset!=123+aiProcessReadLimit {t.Fatalf("invalid bounded output: %#v %v",out.aiProcessSnapshot,err)}
	_,_=f.writer.Write([]byte("xyz"))
	out,err=p.output(ctx,0,0)
	if err!=nil || out.DroppedBytes!=126 {t.Fatalf("overflow was not tracked: %d %v",out.DroppedBytes,err)}
	if _,err=p.output(ctx,out.EndOffset+1,0);err==nil{t.Fatal("future offset accepted")}
	f.wait<-nil
}

func TestAIProcessCancellationAndUnknownExit(t *testing.T) {
	ctx,cancel:=context.WithCancel(context.Background());defer cancel()
	p,f:=startFakeAIProcess(t,ctx,newAIProcessManager(),domain.ConnectionRef{})
	cancel()
	select {case signal:=<-f.signals:if signal!=ssh.SIGTERM{t.Fatalf("signal=%s",signal)};case <-time.After(time.Second):t.Fatal("no termination request")}
	f.wait<-io.EOF
	state:=p.status(context.Background(),time.Second)
	if state.State!="cancelled" || state.ExitCode!=nil || state.Detail=="" {t.Fatalf("cancellation must not claim remote exit: %#v",state)}
	p2,f2:=startFakeAIProcess(t,context.Background(),newAIProcessManager(),domain.ConnectionRef{})
	f2.wait<-io.EOF
	state=p2.status(context.Background(),time.Second)
	if state.State!="unknown" || state.ExitCode!=nil {t.Fatalf("disconnect must not claim success: %#v",state)}
}

func TestAIProcessStartUsesExistingCommandApproval(t *testing.T) {
	r:=newAIToolRegistry()
	start,_:=r.lookup("process_start")
	sshTool,_:=r.lookup("ssh_exec")
	for _,mode:=range []string{"auto","review"}{
		for _,cmd:=range []string{"uptime","go test ./...","rm -rf /tmp/test","cat /etc/shadow"}{
			input:=aiToolPolicyContext{mode:mode,args:aiToolArguments{Command:cmd}}
			if start.approval(input)!=sshTool.approval(input){t.Fatalf("policy mismatch for %s %s",mode,cmd)}
		}
	}
	stop,_:=r.lookup("process_terminate")
	if !stop.approval(aiToolPolicyContext{mode:"auto"}).Required{t.Fatal("termination bypassed approval")}
}

func TestAIProcessSnapshotResultPreservesUncertainStates(t *testing.T) {
	for _, tc := range []struct{state, want string}{
		{"starting","success"}, {"running","success"}, {"succeeded","success"},
		{"failed","failed"}, {"cancelled","cancelled"}, {"unknown","unknown"},
	} {
		result := aiProcessSnapshotResult(aiProcessSnapshot{ID:"process_1", State:tc.state})
		if result.Status != tc.want { t.Fatalf("%s => %s, want %s", tc.state, result.Status, tc.want) }
	}
}

func TestExecuteAIProcessOutputIncludesLogsAndOffsets(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newAIProcessManager()
	ref := domain.ConnectionRef{TabID: "tab", SessionID: "session", Generation: 1}
	p, f := startFakeAIProcess(t, ctx, m, ref)
	if _, err := f.writer.Write([]byte("build failed: undefined foo\n")); err != nil {
		t.Fatal(err)
	}
	res := executeAIProcessOutput(nil, ctx, aiToolExecutionContext{
		ref:       ref,
		processes: m,
		args:      aiToolArguments{ProcessID: p.id, Offset: 0},
	})
	if res.Status != "success" {
		t.Fatalf("status = %q, output = %q", res.Status, res.Output)
	}
	if !strings.Contains(res.Output, `"output":"build failed: undefined foo\n"`) ||
		!strings.Contains(res.Output, `"next_offset":28`) ||
		!strings.Contains(res.Output, `"dropped_bytes":0`) {
		t.Fatalf("executeAIProcessOutput missing logs or offsets: %s", res.Output)
	}
	f.wait <- nil
}
