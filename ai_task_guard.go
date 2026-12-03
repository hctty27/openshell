package main

import (
	"crypto/sha256"
	"strings"
	"encoding/json"

	"github.com/hctty27/openshell/internal/store"
)

const aiPrematureFinalLimit = 2

// Task-local guard. A rejected or unconfirmed action cannot be replayed by
// changing the model's explanation/confirmation flag. This is deliberately
// not a semantic shell equivalence checker or a replacement for tool policy.
type aiTaskGuard struct {
	blocked map[[32]byte]string
	processStarts map[string][32]byte
	transferStarts map[string][32]byte
	activeProcesses map[[32]byte]string
	activeTransfers map[[32]byte]string
	prematureFinals int
}

func aiActionFingerprint(call store.AIToolCall) ([32]byte,bool) {
	var args aiToolArguments
	if json.Unmarshal([]byte(call.Function.Arguments),&args)!=nil{return [32]byte{},false}
	args.Reason=""
	args.NeedsConfirmation=false
	raw,err:=json.Marshal(args)
	if err!=nil{return [32]byte{},false}
	return sha256.Sum256(append([]byte(call.Function.Name+"\x00"),raw...)),true
}

func(g *aiTaskGuard) prior(call store.AIToolCall)(aiToolResult,bool){
	key,ok:=aiActionFingerprint(call)
	if !ok{return aiToolResult{},false}
	status,blocked:=g.blocked[key]
	if blocked {
		return aiToolResult{Status:status,Output:"This action was rejected or its outcome was unconfirmed earlier in this task. Do not replay it. Inspect the current state or ask the user in a new task."},true
	}
	if call.Function.Name=="process_start"&&g.activeProcesses[key]!="" {
		return aiToolResult{Status:"unknown",Output:"An identical process is already active in this task. Query its existing process_id; do not start it again."},true
	}
	if (call.Function.Name=="sftp_upload"||call.Function.Name=="sftp_download")&&g.activeTransfers[key]!="" {
		return aiToolResult{Status:"unknown",Output:"An identical file transfer is already queued or running in this task. Query its existing transfer_id; do not start it again."},true
	}
	return aiToolResult{},false
}

func aiResultHandle(output,key string) string {
	var value map[string]json.RawMessage
	if json.Unmarshal([]byte(output),&value)!=nil{return ""}
	var id string
	if json.Unmarshal(value[key],&id)!=nil{return ""}
	return strings.TrimSpace(id)
}
func aiResultState(output string) string {
	var value struct { State string `json:"state"` }
	if json.Unmarshal([]byte(output),&value)!=nil{return ""}
	return value.State
}

func(g *aiTaskGuard) block(key [32]byte,status string){
	if g.blocked==nil{g.blocked=make(map[[32]byte]string)}
	g.blocked[key]=status
}

func(g *aiTaskGuard) record(call store.AIToolCall,result aiToolResult){
	key,valid:=aiActionFingerprint(call)
	switch call.Function.Name {
	case "process_start":
		if result.Status=="success"||result.Status=="unknown"||result.Status=="cancelled" {
			if id:=aiResultHandle(result.Output,"process_id");id!="" {
				if valid {
					if g.processStarts==nil{g.processStarts=make(map[string][32]byte)}
					g.processStarts[id]=key
					switch aiResultState(result.Output) {
					case "starting","running","stopping":
						if g.activeProcesses==nil{g.activeProcesses=make(map[[32]byte]string)}
						g.activeProcesses[key]=id
					case "unknown","cancelled":
						g.block(key,result.Status)
					}
				}
			}
		}
	case "sftp_upload","sftp_download":
		if result.Status=="success"||result.Status=="unknown"||result.Status=="cancelled" {
			if id:=aiResultHandle(result.Output,"transfer_id");id!="" {
				if valid {
					if g.transferStarts==nil{g.transferStarts=make(map[string][32]byte)}
					g.transferStarts[id]=key
					switch aiResultState(result.Output) {
					case "queued","running":
						if g.activeTransfers==nil{g.activeTransfers=make(map[[32]byte]string)}
						g.activeTransfers[key]=id
					case "failed","cancelled","unknown":
						g.block(key,result.Status)
					}
				}
			}
		}
	}
	if result.Status=="rejected"||result.Status=="unknown"||result.Status=="cancelled" {
		if valid { g.block(key,result.Status) }
	}
	// A later status/output call can reveal that an earlier asynchronous
	// operation ended without a trustworthy result. Block replay of the
	// original start request, not just the harmless polling request.
	switch call.Function.Name {
	case "process_status","process_output","process_terminate":
		if id:=aiResultHandle(result.Output,"process_id");id!="" {
			if start,ok:=g.processStarts[id];ok {
				state:=aiResultState(result.Output)
				switch state {
				case "starting","running","stopping":
					if g.activeProcesses==nil{g.activeProcesses=make(map[[32]byte]string)}
					g.activeProcesses[start]=id
				case "succeeded","failed":
					delete(g.activeProcesses,start)
				case "unknown","cancelled":
					delete(g.activeProcesses,start)
					g.block(start,result.Status)
				}
			}
		}
	case "transfer_status":
		if id:=aiResultHandle(result.Output,"transfer_id");id!="" {
			if start,ok:=g.transferStarts[id];ok {
				state:=aiResultState(result.Output)
				switch state {
				case "queued","running":
					if g.activeTransfers==nil{g.activeTransfers=make(map[[32]byte]string)}
					g.activeTransfers[start]=id
				case "completed":
					delete(g.activeTransfers,start)
				case "failed","cancelled","unknown":
					delete(g.activeTransfers,start)
					g.block(start,result.Status)
				}
			}
		}
	}
}

// Remaining calls from the same model response may depend on a rejected
// mutation or an unknown outcome. Supply an explicit result for each call,
// but do not run the rest of that batch. The next model step may re-plan.
func aiBatchMustStop(status string)bool{
	return status=="rejected"||status=="unknown"||status=="cancelled"
}
func aiSkippedBatchResult()aiToolResult{
	return aiToolResult{Status:"cancelled",Output:"Not executed: an earlier call in this batch was rejected, cancelled or unconfirmed. Re-evaluate the state before issuing further tools."}
}

func(g *aiTaskGuard) retryPrematureFinal(active bool,remainingSteps int)bool{
	if !active||remainingSteps<=0||g.prematureFinals>=aiPrematureFinalLimit{return false}
	g.prematureFinals++
	return true
}

func aiModelToolResult(msg store.AIMessage)string{
	// Preserve ordinary successful JSON/text, while making failures visible
	// to the model even when the provider ignores UI-only Status/ExitCode.
	switch msg.Status{
	case "failed","unknown","rejected","cancelled":
		return "[OpenShell tool status: "+msg.Status+"]\n"+msg.Content
	default:return msg.Content
	}
}
