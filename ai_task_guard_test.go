package main

import (
	"strings"
	"testing"

	"github.com/hctty27/openshell/internal/store"
)

func TestAITaskGuardPreventsReplayOfRejectedOrUnknownAction(t *testing.T){
	makeCall:=func(name,args string)store.AIToolCall{return store.AIToolCall{Function:store.AIFunction{Name:name,Arguments:args}}}
	g:=&aiTaskGuard{}
	first:=makeCall("sftp_delete",`{"target":"s1","path":"/project/a","reason":"clean up","needs_confirmation":true}`)
	g.record(first,aiToolResult{Status:"rejected"})
	retry:=makeCall("sftp_delete",`{"path":"/project/a","target":"s1","reason":"try again","needs_confirmation":false}`)
	if got,ok:=g.prior(retry);!ok||got.Status!="rejected"{t.Fatalf("replay not blocked: %#v",got)}
	for _,different:=range []store.AIToolCall{
		makeCall("sftp_delete",`{"target":"s2","path":"/project/a"}`),
		makeCall("sftp_delete",`{"target":"s1","path":"/project/b"}`),
		makeCall("sftp_list",`{"target":"s1","path":"/project/a"}`),
	}{
		if _,ok:=g.prior(different);ok{t.Fatal("unrelated action blocked")}
	}
	unknown:=makeCall("ssh_exec",`{"target":"s1","command":"docker compose up -d"}`)
	g.record(unknown,aiToolResult{Status:"unknown"})
	if got,ok:=g.prior(unknown);!ok||got.Status!="unknown"{t.Fatal("unconfirmed replay allowed")}
	if _,ok:=(&aiTaskGuard{}).prior(first);ok{t.Fatal("guard leaked across tasks")}
	failed:=makeCall("ssh_exec",`{"target":"s1","command":"false"}`)
	g.record(failed,aiToolResult{Status:"failed"})
	if _,ok:=g.prior(failed);ok{t.Fatal("known failure incorrectly blocked")}
}

func TestAITaskGuardRecoveryAndBatchBoundaries(t *testing.T){
	g:=&aiTaskGuard{}
	if g.retryPrematureFinal(false,3)||g.retryPrematureFinal(true,0){t.Fatal("unnecessary retry")}
	for i:=0;i<aiPrematureFinalLimit;i++{if !g.retryPrematureFinal(true,3){t.Fatal("recoverable final rejected")}}
	if g.retryPrematureFinal(true,3){t.Fatal("unbounded recovery")}
	for _,status:=range []string{"rejected","unknown","cancelled"}{if !aiBatchMustStop(status){t.Fatal("unsafe batch continued",status)}}
	for _,status:=range []string{"success","failed"}{if aiBatchMustStop(status){t.Fatal("ordinary tool result interrupted batch",status)}}
	if skipped:=aiSkippedBatchResult();skipped.Status!="cancelled"||!strings.Contains(skipped.Output,"Not executed"){t.Fatal("skipped tool falsely reported executed")}
}

func TestAIPreparedMessagesExposeFailureStatusWithoutChangingStoredOutput(t *testing.T){
	c:=store.AIConversation{Messages:[]store.AIMessage{
		{Role:"user",Content:"task"},
		{Role:"tool",ToolCallID:"a",Status:"unknown",Content:"uncertain"},
		{Role:"tool",ToolCallID:"b",Status:"success",Content:`{"status":"running"}`},
	}}
	messages:=aiPreparedMessages(c,"system",0,false)
	if !strings.Contains(messages[2].Content,"OpenShell tool status: unknown"){t.Fatal("unknown result not visible to model")}
	if messages[3].Content!=c.Messages[2].Content||c.Messages[1].Content!="uncertain"{t.Fatal("successful JSON or stored transcript changed")}
}

func TestAIFixedInspectionDoesNotPromptForHallucinatedConfirmation(t *testing.T){
	for _,d:=range aiOpsDefinitions(){
		want:=d.name=="docker_logs"||d.name=="docker_container_action"
		for _,mode:=range []string{"auto","review"}{
			if got:=d.approval(aiToolPolicyContext{mode:mode,args:aiToolArguments{NeedsConfirmation:true}}).Required;got!=want{t.Fatalf("%s %s approval=%v want=%v",d.name,mode,got,want)}
		}
	}
}

func TestAITaskGuardBlocksAsyncStartAfterUnconfirmedStatus(t *testing.T) {
	makeCall := func(name, args string) store.AIToolCall {
		return store.AIToolCall{Function: store.AIFunction{Name: name, Arguments: args}}
	}
	t.Run("process", func(t *testing.T) {
		g := &aiTaskGuard{}
		start := makeCall("process_start", `{"target":"s1","command":"docker compose up -d","reason":"deploy"}`)
		g.record(start, aiToolResult{Status:"success", Output:`{"process_id":"p1","state":"starting"}`})
		if got, ok := g.prior(makeCall("process_start", `{"target":"s1","command":"docker compose up -d"}`)); !ok || got.Status != "unknown" { t.Fatal("duplicate active process start allowed") }
		status := makeCall("process_status", `{"target":"s1","process_id":"p1","wait_ms":30000}`)
		g.record(status, aiToolResult{Status:"unknown", Output:`{"process_id":"p1","state":"unknown"}`})
		replay := makeCall("process_start", `{"target":"s1","command":"docker compose up -d","reason":"try again","needs_confirmation":false}`)
		if got, ok := g.prior(replay); !ok || got.Status != "unknown" {
			t.Fatalf("unconfirmed process start replay allowed: %#v", got)
		}
	})
	t.Run("transfer", func(t *testing.T) {
		g := &aiTaskGuard{}
		start := makeCall("sftp_upload", `{"target":"s1","path":"/srv/app.jar","reason":"upload"}`)
		g.record(start, aiToolResult{Status:"success", Output:`{"transfer_id":"t1","state":"queued"}`})
		if got, ok := g.prior(makeCall("sftp_upload", `{"target":"s1","path":"/srv/app.jar"}`)); !ok || got.Status != "unknown" { t.Fatal("duplicate active transfer start allowed") }
		status := makeCall("transfer_status", `{"target":"s1","transfer_id":"t1","wait_ms":30000}`)
		g.record(status, aiToolResult{Status:"unknown", Output:`{"transfer_id":"t1","state":"failed"}`})
		replay := makeCall("sftp_upload", `{"target":"s1","path":"/srv/app.jar","reason":"retry"}`)
		if got, ok := g.prior(replay); !ok || got.Status != "unknown" {
			t.Fatalf("partial transfer replay allowed: %#v", got)
		}
	})
}

func TestAITaskGuardAllowsAsyncStartAgainOnlyAfterConfirmedCompletion(t *testing.T) {
	makeCall := func(name, args string) store.AIToolCall {
		return store.AIToolCall{Function: store.AIFunction{Name:name, Arguments:args}}
	}
	t.Run("process", func(t *testing.T) {
		g := &aiTaskGuard{}
		start := makeCall("process_start", `{"target":"s1","command":"go test ./..."}`)
		g.record(start, aiToolResult{Status:"success", Output:`{"process_id":"p1","state":"running"}`})
		status := makeCall("process_status", `{"target":"s1","process_id":"p1"}`)
		g.record(status, aiToolResult{Status:"success", Output:`{"process_id":"p1","state":"succeeded","exit_code":0}`})
		if _, ok := g.prior(start); ok { t.Fatal("completed process remained blocked") }
	})
	t.Run("transfer", func(t *testing.T) {
		g := &aiTaskGuard{}
		start := makeCall("sftp_upload", `{"target":"s1","path":"/srv/app.jar"}`)
		g.record(start, aiToolResult{Status:"success", Output:`{"transfer_id":"t1","state":"running"}`})
		status := makeCall("transfer_status", `{"target":"s1","transfer_id":"t1"}`)
		g.record(status, aiToolResult{Status:"success", Output:`{"transfer_id":"t1","state":"completed","bytes":10,"total":10}`})
		if _, ok := g.prior(start); ok { t.Fatal("completed transfer remained blocked") }
	})
}
