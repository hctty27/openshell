package main

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hctty27/openshell/internal/store"
)

func TestAICompactToolOutputRetainsContinuationMetadata(t *testing.T) {
	raw,_:=json.Marshal(map[string]any{
		"process_id":"process_abc","state":"succeeded","exit_code":0,
		"next_offset":12345,"dropped_bytes":7,
		"output":"start\n"+strings.Repeat("中文 output\n",1000)+"final error",
	})
	out:=aiCompactToolOutput("process_output",string(raw),1536)
	var got map[string]any
	if err:=json.Unmarshal([]byte(out),&got);err!=nil{t.Fatal(err)}
	if got["context_compacted"]!=true||got["process_id"]!="process_abc"||got["state"]!="succeeded"||got["exit_code"]!=float64(0)||got["next_offset"]!=float64(12345)||got["dropped_bytes"]!=float64(7){t.Fatalf("lost continuation metadata: %s",out)}
	if got["output"]!=nil||got["preview_of"]!="output"{t.Fatal("preview misrepresented as complete output")}
	preview,ok:=got["preview"].(string)
	if !ok||!strings.Contains(preview,"final error")||!strings.Contains(preview,"middle omitted")||!utf8.ValidString(preview){t.Fatalf("bad preview: %q",preview)}
	raw,_=json.Marshal(map[string]any{"revision":"rev123","start_line":1,"next_line":201,"total_lines":500,"content":strings.Repeat("x",20000)})
	out=aiCompactToolOutput("sftp_read_range",string(raw),512)
	if err:=json.Unmarshal([]byte(out),&got);err!=nil{t.Fatal(err)}
	if got["revision"]!="rev123"||got["next_line"]!=float64(201)||got["content"]!=nil{t.Fatalf("unsafe file preview: %s",out)}
}

func TestAIContextPreservesLatestEntireBatchAndStoredTranscript(t *testing.T){
	calls:=func(ids ...string)[]store.AIToolCall{
		out:=[]store.AIToolCall{}
		for _,id:=range ids{out=append(out,store.AIToolCall{ID:id,Function:store.AIFunction{Name:"ssh_exec",Arguments:`{"target":"s1","command":"test"}`}})}
		return out
	}
	old:=strings.Repeat("x",24000)+"OLD TAIL"
	recent:=strings.Repeat("y",12000)
	c:=store.AIConversation{Messages:[]store.AIMessage{
		{Role:"user",Content:"do not truncate my request"},
		{Role:"assistant",ToolCalls:calls("old")},
		{Role:"tool",ToolCallID:"old",Status:"unknown",Content:old},
		{Role:"assistant",ToolCalls:calls("a","b","c","d")},
		{Role:"tool",ToolCallID:"a",Content:recent,Status:"success"},
		{Role:"tool",ToolCallID:"b",Content:recent,Status:"success"},
		{Role:"tool",ToolCallID:"c",Content:recent,Status:"success"},
		{Role:"tool",ToolCallID:"d",Content:recent,Status:"success"},
	}}
	normal:=aiPreparedMessages(c,"system",0,false)
	if len(normal)!=len(c.Messages)+1||!strings.Contains(normal[3].Content,"status: unknown")||!strings.Contains(normal[3].Content,"OLD TAIL")||len(normal[3].Content)>=len(old){t.Fatal("older output not safely compacted")}
	for i:=5;i<len(normal);i++{if normal[i].Content!=recent{t.Fatal("latest batch truncated",i)}}
	pressure:=aiPreparedMessagesWithLimits(c,"system",0,true,512,2048)
	if pressure[1].Content!=c.Messages[0].Content||len(pressure[4].ToolCalls)!=4{t.Fatal("user request or tool calls changed")}
	for i:=5;i<len(pressure);i++{
		if pressure[i].ToolCallID!=normal[i].ToolCallID||len(pressure[i].Content)>2048||!strings.Contains(pressure[i].Content,"middle omitted"){t.Fatal("pressure reduction invalid",i)}
	}
	if c.Messages[2].Content!=old||c.Messages[4].Content!=recent{t.Fatal("stored transcript changed")}
	before,after:=aiEstimateRequest(normal,nil),aiEstimateRequest(pressure,nil)
	if after>=before/2{t.Fatalf("fixture reduction insufficient: %d -> %d",before,after)}
	t.Logf("synthetic fixture estimated tokens: %d -> %d",before,after)
}

func TestAICompactToolOutputKeepsShortResultsAndUTF8(t *testing.T){
	short:=`{"state":"running","process_id":"abc"}`
	if got:=aiCompactToolOutput("process_status",short,512);got!=short{t.Fatal("short JSON changed")}
	long:=strings.Repeat("中文",500)+"last line"
	got:=aiToolPreview(long,513)
	if !utf8.ValidString(got)||len(got)>513||!strings.HasSuffix(got,"last line"){t.Fatalf("bad UTF-8 preview: %q",got)}
}

func TestAIContextRetainsFourKiBOlderToolOutput(t *testing.T) {
	older := strings.Repeat("A", 4096)
	c := store.AIConversation{Messages: []store.AIMessage{
		{Role: "user", Content: "check"},
		{Role: "assistant", ToolCalls: []store.AIToolCall{{ID: "c1", Function: store.AIFunction{Name: "ssh_exec"}}}},
		{Role: "tool", ToolCallID: "c1", Content: older, Status: "success"},
		{Role: "assistant", ToolCalls: []store.AIToolCall{{ID: "c2", Function: store.AIFunction{Name: "ssh_exec"}}}},
		{Role: "tool", ToolCallID: "c2", Content: "latest", Status: "success"},
	}}
	prepared := aiPreparedMessages(c, "sys", 0, false)
	if !strings.Contains(prepared[3].Content, older) {
		t.Fatalf("expected 4 KiB older tool output to be preserved under 6 KiB budget, got len=%d", len(prepared[3].Content))
	}
}
