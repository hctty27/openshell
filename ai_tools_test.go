package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hctty27/openshell/internal/domain"
	"github.com/hctty27/openshell/internal/store"
)

func TestAIToolRegistryKeepsExistingToolContracts(t *testing.T) {
	registry := newAIToolRegistry()
	specs := registry.specs(aiToolSpecContext{language: "zh-CN", terminalMode: true})
	wantNames := []string{"ssh_exec", "sftp_list", "sftp_read", "sftp_write", "sftp_read_range", "sftp_edit", "sftp_search_files", "sftp_search_content", "sftp_create_file", "sftp_mkdir", "sftp_move", "sftp_delete", "sftp_chmod", "sftp_read_chunk", "sftp_upload", "sftp_download", "transfer_status"}
	if len(specs) != len(wantNames) {
		t.Fatalf("got %d tool specs, want %d", len(specs), len(wantNames))
	}

	wantRequired := map[string][]string{
		"ssh_exec":  {"target", "command", "needs_confirmation"},
		"sftp_list": {"target", "path"},
		"sftp_read": {"target", "path"},
		"sftp_write": {"target", "path", "revision", "content", "needs_confirmation"},
		"sftp_read_range": {"target", "path", "start_line", "line_count"},
		"sftp_edit": {"target", "path", "revision", "old_text", "new_text", "expected_replacements", "needs_confirmation"},
		"sftp_search_files": {"target", "path", "query"},
		"sftp_search_content": {"target", "path", "query"},
		"sftp_create_file": {"target", "path", "reason", "content"},
		"sftp_mkdir": {"target", "path", "reason"},
		"sftp_move": {"target", "path", "reason", "destination"},
		"sftp_delete": {"target", "path", "reason"},
		"sftp_chmod": {"target", "path", "reason", "permissions"},
		"sftp_read_chunk": {"target", "path", "offset", "length"},
		"sftp_upload": {"target", "path", "reason"},
		"sftp_download": {"target", "path", "reason"},
		"transfer_status": {"target", "transfer_id"},
	}
	for index, spec := range specs {
		if spec["type"] != "function" {
			t.Fatalf("tool %d type = %v, want function", index, spec["type"])
		}
		function, ok := spec["function"].(map[string]any)
		if !ok {
			t.Fatalf("tool %d has invalid function schema: %#v", index, spec["function"])
		}
		name, _ := function["name"].(string)
		if name != wantNames[index] {
			t.Fatalf("tool %d name = %q, want %q", index, name, wantNames[index])
		}
		definition, ok := registry.lookup(name)
		if !ok {
			t.Fatalf("tool %q is advertised but not registered for execution", name)
		}
		if definition.execute == nil || definition.approval == nil {
			t.Fatalf("tool %q is missing its executor or approval policy", name)
		}
		if description, _ := function["description"].(string); strings.TrimSpace(description) == "" {
			t.Fatalf("tool %q has an empty description", name)
		}
		parameters, ok := function["parameters"].(map[string]any)
		if !ok {
			t.Fatalf("tool %q has invalid parameters schema", name)
		}
		required, ok := parameters["required"].([]string)
		if !ok {
			t.Fatalf("tool %q required fields have type %T", name, parameters["required"])
		}
		if len(required) != len(wantRequired[name]) {
			t.Fatalf("tool %q required fields = %v, want %v", name, required, wantRequired[name])
		}
		for i := range required {
			if required[i] != wantRequired[name][i] {
				t.Fatalf("tool %q required fields = %v, want %v", name, required, wantRequired[name])
			}
		}
		presentation := registry.presentation(name)
		if presentation == nil || presentation.Icon == "" || presentation.TitleKey == "" {
			t.Fatalf("tool %q is missing presentation metadata: %#v", name, presentation)
		}
	}
	if _, ok := registry.lookup("not_registered"); ok {
		t.Fatal("unknown tool unexpectedly exists in the registry")
	}
	if registry.presentation("not_registered") != nil {
		t.Fatal("unknown tool unexpectedly has presentation metadata")
	}
}

func TestAIToolRegistryUsesContextualSSHDescription(t *testing.T) {
	registry := newAIToolRegistry()
	specs := registry.specs(aiToolSpecContext{
		language: "en", terminalMode: true, terminalProgram: "redis",
	})
	function := specs[0]["function"].(map[string]any)
	description, _ := function["description"].(string)
	if !strings.Contains(description, "redis-cli") {
		t.Fatalf("SSH tool description did not reflect the active Redis terminal: %q", description)
	}
}

func TestAIToolPresentationIsPersistedButNotSentToProvider(t *testing.T) {
	presentation := &store.AIToolPresentation{
		Icon: "terminal", TitleKey: "terminalCommand", DetailArg: "command",
	}
	message := store.AIMessage{
		Role: "assistant",
		ToolCalls: []store.AIToolCall{{
			ID: "call-1", Type: "function",
			Function: store.AIFunction{Name: "ssh_exec", Arguments: `{"target":"t1","command":"uptime"}`},
			Presentation: presentation,
		}},
	}

	persisted, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(persisted), `"presentation"`) || !strings.Contains(string(persisted), `"titleKey":"terminalCommand"`) {
		t.Fatalf("presentation metadata was not persisted: %s", persisted)
	}

	wire, err := json.Marshal(aiWireMessages([]store.AIMessage{message}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), "presentation") || strings.Contains(string(wire), "terminalCommand") {
		t.Fatalf("UI-only presentation metadata leaked to the provider: %s", wire)
	}
	if !strings.Contains(string(wire), `"name":"ssh_exec"`) || !strings.Contains(string(wire), `"arguments"`) {
		t.Fatalf("provider tool-call payload lost its protocol fields: %s", wire)
	}
}

func TestAIProcessToolsOnlyAdvertisedForIndependentExecution(t *testing.T) {
	registry := newAIToolRegistry()
	specs := registry.specs(aiToolSpecContext{})
	want := []string{"ssh_exec", "sftp_list", "sftp_read", "sftp_write", "process_start", "process_status", "process_output", "process_list", "process_terminate", "sftp_read_range", "sftp_edit", "sftp_search_files", "sftp_search_content", "sftp_create_file", "sftp_mkdir", "sftp_move", "sftp_delete", "sftp_chmod", "sftp_read_chunk", "sftp_upload", "sftp_download", "transfer_status", "system_overview", "system_disk", "system_processes", "system_network", "docker_containers", "docker_images", "docker_stats", "docker_inspect", "docker_logs", "docker_container_action"}
	if len(specs) != len(want) { t.Fatalf("got %d tools",len(specs)) }
	for i, name := range want {
		fn := specs[i]["function"].(map[string]any)
		if fn["name"] != name { t.Fatalf("unexpected tool: %v",fn["name"]) }
		def, ok := registry.lookup(name)
		if !ok || def.execute == nil || def.approval == nil { t.Fatalf("missing wiring for %s",name) }
		if i >= 4 && i < 9 && (!def.independentOnly || def.presentation.TitleKey == "") { t.Fatalf("invalid process definition: %s",name) }
	}
}

func TestAIToolRegistryHidesSFTPToolsWhenDisabled(t *testing.T) {
	registry := newAIToolRegistry()
	specs := registry.specs(aiToolSpecContext{language: "en", terminalMode: true, disableSFTP: true})
	if len(specs) != 1 {
		t.Fatalf("expected only ssh_exec when terminal+disableSFTP, got %d tools", len(specs))
	}
	fn := specs[0]["function"].(map[string]any)
	if fn["name"] != "ssh_exec" {
		t.Fatalf("unexpected tool when SFTP disabled: %v", fn["name"])
	}
}

func TestAIApprovalPayloadIncludesTargetDiffAndPreview(t *testing.T) {
	app := &App{}
	editPayload := app.aiApprovalPayload(
		"task-1",
		"approval-1",
		"sftp_edit: /etc/nginx/nginx.conf",
		aiToolArguments{OldText: "worker_processes 1;", NewText: "worker_processes auto;", Reason: "tune workers"},
		domain.ConnectionRef{TabID: "tab-1"},
		aiApprovalPolicy{Policy: "write"},
		"sftp_edit",
		"call-1",
	)
	diff, ok := editPayload["diff"].(map[string]string)
	if !ok || diff["old"] != "worker_processes 1;" || diff["new"] != "worker_processes auto;" {
		t.Fatalf("unexpected edit diff payload: %#v", editPayload["diff"])
	}
	if _, hasPreview := editPayload["contentPreview"]; hasPreview {
		t.Fatalf("did not expect contentPreview on sftp_edit")
	}

	writePayload := app.aiApprovalPayload(
		"task-2",
		"approval-2",
		"sftp_write: /tmp/app.env",
		aiToolArguments{Content: "PORT=8080\n", Reason: "update config"},
		domain.ConnectionRef{TabID: "tab-2"},
		aiApprovalPolicy{Policy: "write"},
		"sftp_write",
		"call-2",
	)
	if writePayload["contentPreview"] != "PORT=8080\n" {
		t.Fatalf("unexpected contentPreview payload: %#v", writePayload["contentPreview"])
	}
	if _, hasDiff := writePayload["diff"]; hasDiff {
		t.Fatalf("did not expect diff on sftp_write")
	}
}
