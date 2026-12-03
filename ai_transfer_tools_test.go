package main

import (
	"context"
	"strings"
	"testing"

	"github.com/hctty27/openshell/internal/domain"
	files "github.com/hctty27/openshell/internal/sftp"
)

func TestAITransferScopeAndLocalPrivacy(t *testing.T){
	a:=&aiTransfers{}
	ref:=domain.ConnectionRef{TabID:"t",SessionID:"s",Generation:1}
	a.add("transfer",ref)
	if !a.owns("transfer",ref)||a.owns("transfer",domain.ConnectionRef{TabID:"t",SessionID:"s",Generation:2})||(&aiTransfers{}).owns("transfer",ref){t.Fatal("transfer authorization failed")}
	result:=aiTransferResult(files.Task{ID:"transfer",Source:"private-local-file",Destination:"private-local-destination",Error:"private-os-error",Status:"failed"})
	for _,secret:=range []string{"private-local-file","private-local-destination","private-os-error"}{if strings.Contains(result.Output,secret){t.Fatal("local data exposed",secret)}}
	if !strings.Contains(result.Output,"failed"){t.Fatal("failed transfer state lost")}
	if result.Status!="unknown"{t.Fatalf("failed transfer must be non-replayable: %s",result.Status)}
	if got:=aiTransferResult(files.Task{ID:"cancelled",Status:"cancelled"});got.Status!="cancelled"{t.Fatalf("cancelled transfer status: %s",got.Status)}
	if got:=aiTransferResult(files.Task{ID:"running",Status:"running"});got.Status!="success"{t.Fatalf("accepted running transfer status: %s",got.Status)}
	if got:=aiTransferResult(files.Task{ID:"done",Status:"completed"});got.Status!="success"{t.Fatalf("completed transfer status: %s",got.Status)}
}

func TestAITransferApprovalAndCancelledPicker(t *testing.T){
	r:=newAIToolRegistry()
	for _,name:=range []string{"sftp_upload","sftp_download"}{
		def,ok:=r.lookup(name)
		if !ok||def.transferDirection==""{t.Fatal("transfer wiring missing",name)}
		for _,mode:=range []string{"auto","review"}{
			if !def.approval(aiToolPolicyContext{mode:mode,args:aiToolArguments{Path:"/project/file"}}).Required{t.Fatal("approval bypass",name,mode)}
		}
	}
	a:=&App{pickAIUploadFile:func()(string,error){return "",nil}}
	result:=executeAITransferStart(a,context.Background(),aiToolExecutionContext{taskContext:context.Background(),transfers:&aiTransfers{},args:aiToolArguments{Path:"/project/file"}},"upload")
	if result.Status!="failed"||!strings.Contains(result.Output,"did not select"){t.Fatalf("picker cancellation: %#v",result)}
}
