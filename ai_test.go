package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hctty27/openshell/internal/store"
)

func TestAICompletionStreamsTextAndToolCalls(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" { t.Errorf("unexpected path: %s", r.URL.Path) }
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" { t.Errorf("authorization: %s", got) }
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"准备检查。"}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"ssh_exec","arguments":"{\"tab_id\":\""}}]}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"a\",\"command\":\"uptime\",\"needs_confirmation\":false}"}}]}}]}`)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()

	var deltas strings.Builder
	out, err := requestAICompletion(context.Background(), server.URL+"/v1", "test-key", "custom",
		[]store.AIMessage{{Role:"user",Content:"check"}}, nil, func(s string){ deltas.WriteString(s) })
	if err != nil { t.Fatal(err) }
	if out.Content != "准备检查。" || deltas.String() != "准备检查。" { t.Fatalf("unexpected streamed content: %#v",out) }
	if len(out.ToolCalls) != 1 || out.ToolCalls[0].Function.Name != "ssh_exec" {
		t.Fatalf("unexpected tool calls: %#v",out.ToolCalls)
	}
}

func TestAICompletionHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid token", http.StatusUnauthorized)
	}))
	defer server.Close()
	_, err := requestAICompletion(context.Background(), server.URL+"/v1", "bad", "model", nil, nil, func(string){})
	if err == nil || !strings.Contains(err.Error(),"401") { t.Fatalf("want HTTP 401, got %v",err) }
}

func TestAIHistoryContextNeverReplaysHistoricalTools(t *testing.T) {
	oldTab := "obsolete-tab-1234"
	messages := []store.AIMessage{
		{Role: "user", Content: "检查 Docker"},
		{Role: "assistant", Content: "正在检查", ToolCalls: []store.AIToolCall{{
			ID: "call-old", Type: "function",
			Function: store.AIFunction{Name: "ssh_exec", Arguments: `{"tab_id":"obsolete-tab-1234","command":"docker ps"}`},
		}}},
		{Role: "tool", ToolCallID: "call-old", Content: "旧检查结果"},
	}
	history := aiHistoryContext(messages)
	if len(history) != 2 { t.Fatalf("unexpected length: %d", len(history)) }
	for _, m := range history {
		if m.Role == "tool" || len(m.ToolCalls) > 0 || m.ToolCallID != "" {
			t.Fatalf("historical tool call was replayed: %#v", m)
		}
		if strings.Contains(m.Content, oldTab) { t.Fatalf("stale tab ID leaked: %q", m.Content) }
	}
	if !strings.Contains(history[1].Content, "历史工具结果 (ssh_exec)") {
		t.Fatalf("tool output lost historical labeling: %#v", history[1])
	}
}


func TestAIPromptTextUsesCurrentLanguage(t *testing.T) {
	if got := aiPromptText("en", "English", "中文"); got != "English" {
		t.Fatalf("English prompt: %q", got)
	}
	if got := aiPromptText("zh-CN", "English", "中文"); got != "中文" {
		t.Fatalf("Chinese prompt: %q", got)
	}
}

func TestAIConversationScopeLegacyAndExplicit(t *testing.T) {
	cases := []struct {
		name string
		conversation store.AIConversation
		wantScope string
		wantID string
	}{
		{"legacy-global", store.AIConversation{Execution:"independent"}, "global", ""},
		{"legacy-terminal", store.AIConversation{Execution:"terminal", TargetSessionIDs:[]string{"session-a"}}, "terminal", "session-a"},
		{"explicit-global", store.AIConversation{Scope:"global", Execution:"terminal"}, "global", ""},
		{"old-duplicate-terminal", store.AIConversation{Scope:"terminal", ScopeID:"session-a:tab-b", TargetSessionIDs:[]string{"session-a"}}, "terminal", "session-a"},
		{"unbound-terminal", store.AIConversation{Scope:"terminal", ScopeID:"session-a:tab-b"}, "terminal", "session-a:tab-b"},
		{"foreign-terminal-binding", store.AIConversation{Scope:"terminal", ScopeID:"session-a:tab-b", TargetSessionIDs:[]string{"session-z"}}, "terminal", "session-a:tab-b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scope, id := aiConversationScope(tc.conversation)
			if scope != tc.wantScope || id != tc.wantID {
				t.Fatalf("scope=%q id=%q, want scope=%q id=%q", scope, id, tc.wantScope, tc.wantID)
			}
		})
	}
}

func TestAICompletionReasoningStreamAndWire(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"reasoning_content":"Step 1. "}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"reasoning":"Step 2."}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Done.","tool_calls":[{"index":1,"id":"call-anth","type":"function","function":{"name":"ssh_exec","arguments":"{\"command\":\"id\"}"}}]}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{},"finish_reason":"end_turn"}]}`)
	}))
	defer server.Close()

	var deltas, reasonings strings.Builder
	out, _, err := requestAICompletionWithCallbacks(
		context.Background(), server.URL+"/v1", "", "claude-sonnet",
		[]store.AIMessage{{Role: "user", Content: "check"}}, nil,
		func(s string) { deltas.WriteString(s) },
		func(s string) { reasonings.WriteString(s) },
	)
	if err != nil { t.Fatal(err) }
	if reasonings.String() != "Step 1. Step 2." || out.ReasoningContent != "Step 1. Step 2." {
		t.Fatalf("unexpected reasoning: %q / %#v", reasonings.String(), out)
	}
	if deltas.String() != "Done." || out.Content != "Done." {
		t.Fatalf("unexpected content: %q / %#v", deltas.String(), out)
	}
	if len(out.ToolCalls) != 1 || out.ToolCalls[0].ID != "call-anth" {
		t.Fatalf("unexpected Anthropic index-1 tool call: %#v", out.ToolCalls)
	}
	wire := aiWireMessages([]store.AIMessage{out})
	if len(wire) != 1 || wire[0].ReasoningContent != "Step 1. Step 2." {
		t.Fatalf("wire message dropped reasoning_content: %#v", wire)
	}
}

func TestAICompletionVendorToolCallsLengthAndStreamOptionsCache(t *testing.T) {
	t.Run("gemini repeated index 0 and ollama empty id/args", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"gem-1","type":"function","function":{"name":"system_overview","arguments":"{\"target\":\"s1\"}"}}]}}]}`)
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"gem-2","type":"function","function":{"name":"system_disk","arguments":"{\"target\":\"s1\"}"}}]}}]}`)
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"function":{"name":"list_sessions","arguments":""}}]}}]}`)
			fmt.Fprintln(w, `data: [DONE]`)
		}))
		defer srv.Close()
		out, _, err := requestAICompletionWithUsage(context.Background(), srv.URL, "k", "gemini-2.5", nil, nil, nil)
		if err != nil { t.Fatal(err) }
		if len(out.ToolCalls) != 3 { t.Fatalf("expected 3 tool calls, got %#v", out.ToolCalls) }
		if out.ToolCalls[0].ID != "gem-1" || out.ToolCalls[1].ID != "gem-2" { t.Fatalf("gemini IDs lost: %#v", out.ToolCalls) }
		if !strings.HasPrefix(out.ToolCalls[2].ID, "call_") || out.ToolCalls[2].Function.Arguments != "{}" {
			t.Fatalf("ollama fallback unexpected: %#v", out.ToolCalls[2])
		}
	})

	t.Run("length finish preserves partial text without tool calls", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Partial output"}}]}`)
			fmt.Fprintln(w, `data: {"choices":[{"delta":{},"finish_reason":"length"}]}`)
		}))
		defer srv.Close()
		out, _, err := requestAICompletionWithUsage(context.Background(), srv.URL, "k", "m", nil, nil, nil)
		if err != nil { t.Fatalf("expected partial output on text length, got %v", err) }
		if out.Content != "Partial output" { t.Fatalf("unexpected content: %#v", out) }
	})

	t.Run("non-SSE HTTP 200 JSON error fails without retries", func(t *testing.T) {
		hits := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits++
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintln(w, `{"error":{"message":"invalid deployment key secret-xyz"}}`)
		}))
		defer srv.Close()
		_, _, err := requestAICompletionWithUsage(context.Background(), srv.URL, "secret-xyz", "m", nil, nil, nil)
		if err == nil || hits != 1 { t.Fatalf("expected 1 attempt failure, hits=%d err=%v", hits, err) }
		if strings.Contains(err.Error(), "secret-xyz") { t.Fatalf("key leaked: %v", err) }
	})

	t.Run("stream_options rejection is cached per baseURL", func(t *testing.T) {
		requests := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			buf := make([]byte, 4096)
			n, _ := r.Body.Read(buf)
			hasStreamOpts := strings.Contains(string(buf[:n]), "stream_options")
			if hasStreamOpts {
				http.Error(w, `{"error":"Unknown parameter: stream_options"}`, http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()
		if _, _, err := requestAICompletionWithUsage(context.Background(), srv.URL+"/v1", "k", "m", nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		if _, _, err := requestAICompletionWithUsage(context.Background(), srv.URL+"/v1", "k", "m", nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		if requests != 3 {
			t.Fatalf("expected cached stream_options skip (3 requests total, not 4), got %d", requests)
		}
	})
}

func TestAINormalizeBaseURLAndKeylessCheck(t *testing.T) {
	azure, err := normalizeAIBaseURL("https://my-res.openai.azure.com/openai/deployments/gpt4/?api-version=2024-06-01")
	if err != nil { t.Fatal(err) }
	if got := aiCompletionsEndpoint(azure); got != "https://my-res.openai.azure.com/openai/deployments/gpt4/chat/completions?api-version=2024-06-01" {
		t.Fatalf("unexpected Azure endpoint: %q", got)
	}
	if !aiAllowsKeylessBaseURL("http://127.0.0.1:11434/v1") || !aiAllowsKeylessBaseURL("http://localhost:8000/v1") || !aiAllowsKeylessBaseURL("http://[::1]:11434/v1") {
		t.Fatal("expected loopback URLs to allow keyless")
	}
	if aiAllowsKeylessBaseURL("https://api.openai.com/v1") {
		t.Fatal("did not expect public remote host to allow keyless")
	}
}
