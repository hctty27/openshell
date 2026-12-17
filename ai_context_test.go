package main

import (
 "testing"
 "github.com/hctty27/openshell/internal/store"
)

func TestAIContextModelWindow(t *testing.T) {
 p := store.AIProvider{Models: []store.AIModel{{ID:"large", ContextWindow:262144},{ID:"ultra", ContextWindow:2000000},{ID:"small",ContextWindow:8192}}}
 if aiModelWindow(p,"large") != 262144 || aiModelWindow(p,"ultra") != 2000000 || aiModelWindow(p,"small") != 8192 { t.Fatal("window mismatch") }
 if aiModelWindow(p,"missing") != aiDefaultContextTokens { t.Fatal("default window mismatch") }
}

func TestAIContextHistoryRetentionAndBoundary(t *testing.T) {
 messages := make([]store.AIMessage,0,80)
 for i:=0;i<40;i++ {
  messages=append(messages,store.AIMessage{Role:"user",Content:"question"})
  messages=append(messages,store.AIMessage{Role:"assistant",Content:"answer"})
 }
 if len(aiHistoryContext(messages)) != 80 { t.Fatal("history silently truncated") }
 c:=store.AIConversation{Messages:messages}
 if got:=aiCompactBoundary(c,len(messages));got!=68 {t.Fatalf("boundary %d",got)}
 c.CompactedThrough=68
 if got:=aiCompactBoundary(c,len(messages));got!=76 {t.Fatalf("incremental boundary %d",got)}
}

func TestAIContextEstimateAndLiveToolSafety(t *testing.T) {
 if aiEstimateTokens("服务器 abc") == 0 {t.Fatal("empty estimate")}
 call:=store.AIToolCall{ID:"new",Function:store.AIFunction{Name:"ssh_exec"}}
 c:=store.AIConversation{Messages:[]store.AIMessage{
  {Role:"user",Content:"old"},
  {Role:"assistant",ToolCalls:[]store.AIToolCall{{ID:"old"}}},
  {Role:"tool",Content:"old result",ToolCallID:"old"},
  {Role:"user",Content:"current"},
  {Role:"assistant",ToolCalls:[]store.AIToolCall{call}},
  {Role:"tool",ToolCallID:"new",Content:"new result"},
 }}
 chat:=aiPreparedMessages(c,"system",3,false)
 if len(chat)!=6 || chat[2].Role!="assistant" ||
  chat[2].Content!="[历史工具结果，仅供参考，不代表当前连接状态]\nold result" ||
  chat[3].Role!="user" || len(chat[4].ToolCalls)!=1 || chat[5].ToolCallID!="new" {
  t.Fatalf("unsafe history %#v",chat)
 }
}

func TestAIHistoryDoesNotInventStaleTargetWarnings(t *testing.T) {
 messages := []store.AIMessage{
  {Role:"assistant",ToolCalls:[]store.AIToolCall{{ID:"old",Function:store.AIFunction{Name:"ssh_exec"}}}},
  {Role:"assistant",Content:"已查询数据库。",ToolCalls:[]store.AIToolCall{{ID:"old-2",Function:store.AIFunction{Name:"ssh_exec"}}}},
  {Role:"tool",Content:"private-chat=#"},
 }
 history := aiHistoryContext(messages)
 if len(history)!=1 || history[0].Role!="assistant" {
  t.Fatalf("unexpected historical messages: %#v",history)
 }
 want := "已查询数据库。\n\n[历史工具结果，仅供参考，不代表当前连接状态]\nprivate-chat=#"
 if history[0].Content != want {
  t.Fatalf("historical tool result was not merged cleanly: got %q want %q", history[0].Content, want)
 }
}

func TestAIContextSummaryFoldsIntoSystemMessage(t *testing.T) {
 c := store.AIConversation{
  Summary: "Checked docker containers on prod-1",
  CompactedThrough: 2,
  Messages: []store.AIMessage{
   {Role: "user", Content: "old turn"},
   {Role: "assistant", Content: "old reply"},
   {Role: "user", Content: "new turn"},
  },
 }
 chat := aiPreparedMessages(c, "base system prompt", len(c.Messages), false)
 if len(chat) != 2 || chat[0].Role != "system" || chat[1].Role != "user" {
  t.Fatalf("expected system followed directly by user, got %#v", chat)
 }
 if chat[0].Content == "base system prompt" {
  t.Fatalf("expected summary to fold into system message: %#v", chat[0])
 }
}

func TestAICJKEstimationCalibrationAndSecondPassCompaction(t *testing.T) {
 hanText := "服务器部署检查" // 7 Han chars * 1.2 -> 9 tokens (< 14, > 7)
 for range 10 { hanText += "日志状态分析异常报告处理完成" }
 runes := len([]rune(hanText))
 est := aiEstimateTokens(hanText)
 if est <= runes || est >= runes*2 {
  t.Fatalf("CJK estimate out of realistic range: runes=%d est=%d", runes, est)
 }
 if got := aiCalibratedTokenEstimate(1000, 0, 0); got != 1000 {
  t.Fatalf("uncalibrated=%d", got)
 }
 if got := aiCalibratedTokenEstimate(1200, 1000, 1400); got != 1600 {
  t.Fatalf("upward calibrated=%d want 1600", got)
 }
 if got := aiCalibratedTokenEstimate(500, 1000, 1400); got != 700 {
  t.Fatalf("downward calibrated=%d want 700", got)
 }
 if got := aiCalibratedTokenEstimate(1000, 1000, 5000); got != 2000 {
  t.Fatalf("upper clamp failed=%d want 2000", got)
 }

 // Second pass with keepTurns=3 advances beyond a keepTurns=6 cutoff.
 msgs := make([]store.AIMessage, 0, 16)
 for range 8 {
  msgs = append(msgs, store.AIMessage{Role: "user", Content: "q"}, store.AIMessage{Role: "assistant", Content: "a"})
 }
 conv := store.AIConversation{Messages: msgs}
 first := aiCompactBoundary(conv, len(msgs), 6)
 conv.CompactedThrough = first
 if same := aiCompactBoundary(conv, len(msgs), 6); same != first {
  t.Fatalf("expected same keepTurns to not advance: %d -> %d", first, same)
 }
 if second := aiCompactBoundary(conv, len(msgs), 3); second <= first {
  t.Fatalf("halved keepTurns failed to advance 2nd pass: %d -> %d", first, second)
 }
}
