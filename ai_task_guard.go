package main

import (
	"crypto/sha256"
	"encoding/json"

	"github.com/hctty27/openshell/internal/store"
)

const aiPrematureFinalLimit = 2

// Task-local guard. A rejected or unconfirmed action cannot be replayed by
// changing the model's explanation/confirmation flag. This is deliberately
// not a semantic shell equivalence checker or a replacement for tool policy.
type aiTaskGuard struct {
	blocked map[[32]byte]string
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
	status,ok:=g.blocked[key]
	if !ok{return aiToolResult{},false}
	return aiToolResult{Status:status,Output:"This action was rejected or its outcome was unconfirmed earlier in this task. Do not replay it. Inspect the current state or ask the user in a new task."},true
}

func(g *aiTaskGuard) record(call store.AIToolCall,result aiToolResult){
	if result.Status!="rejected"&&result.Status!="unknown"{return}
	key,ok:=aiActionFingerprint(call)
	if !ok{return}
	if g.blocked==nil{g.blocked=make(map[[32]byte]string)}
	g.blocked[key]=result.Status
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
