package main

import "testing"

func TestAIToolApprovalAllowsRoutineProjectCommands(t *testing.T) {
	commands := []string{
		"go test ./...",
		"go build ./...",
		"go vet ./...",
		"go mod tidy",
		"cd /srv/app && go test ./...",
		"cd /srv/app && go test ./... && go vet ./...",
		"cd /srv/app && npm run build",
		"cd /srv/app && npm ci",
		"cd /srv/app && pnpm install",
		"cd /srv/app && yarn test",
		"cd /srv/app && bun run lint",
		"cd /srv/app && cargo test",
		"cd /srv/app && mvn -q test",
		"cd /srv/app && ./gradlew test",
		"cd /srv/app && make build",
		"cd /srv/app && docker compose build",
		"docker compose ps",
		"docker compose logs --tail 100",
		"docker build -f Dockerfile .",
		"cd /srv/app && tsc --noEmit",
		"cd /srv/app && eslint .",
		"cd /srv/app && prettier --check .",
		"cd /srv/app && ruff check .",
		"go test ./... | tail -20",
	}
	for _, command := range commands {
		for _, mode := range []string{"review", "auto"} {
			got := aiToolApproval(mode, "ssh_exec", "", command, "", false)
			if got.Required {
				t.Errorf("%s %q unexpectedly needs approval: %+v", mode, command, got)
			}
		}
	}
}

func TestAIReviewModeCanStillAskForRoutineCommandRisk(t *testing.T) {
	command := "cd /srv/app && npm run build"
	if got := aiToolApproval("review", "ssh_exec", "", command, "", true); !got.Required || got.Policy != "model" {
		t.Fatalf("review mode did not honor model risk decision: %+v", got)
	}
	if got := aiToolApproval("auto", "ssh_exec", "", command, "", true); got.Required {
		t.Fatalf("automatic mode unexpectedly honored model prompt: %+v", got)
	}
}

func TestAIModelCannotAddPromptsToVerifiedReadOnlyCommands(t *testing.T) {
	for _, command := range []string{"df -h", "git status", "systemctl status nginx", "ps aux | grep nginx | head -20"} {
		if got := aiToolApproval("review", "ssh_exec", "", command, "", true); got.Required {
			t.Errorf("verified read-only command %q was prompted: %+v", command, got)
		}
	}
	if got := aiToolApproval("review", "ssh_exec", "python", "1 + 1", "", true); got.Required {
		t.Fatalf("pure Python calculation was prompted: %+v", got)
	}
	if got := aiToolApproval("review", "ssh_exec", "psql", "SELECT 1", "", true); got.Required {
		t.Fatalf("validated read-only SQL was prompted: %+v", got)
	}
}

func TestAIRoutineCommandsKeepHardApprovalBoundaries(t *testing.T) {
	cases := []struct {
		command string
		policy  string
	}{
		{"cd /srv/app && rm -rf build", "dangerous"},
		{"cd /srv/app && cat /etc/shadow", "sensitive"},
		{"cd /srv/app && npm install -g vite", "unverified"},
		{"cd /srv/app && npm run deploy", "unverified"},
		{"cd /srv/app && bash ./build.sh", "unverified"},
		{"cd /etc && go test ./...", "unverified"},
		{"cd /srv/app && cat README.md", "unverified"},
		{"cd /srv/app; go test ./...", "unverified"},
	}
	for _, tc := range cases {
		for _, mode := range []string{"review", "auto"} {
			got := aiToolApproval(mode, "ssh_exec", "", tc.command, "", false)
			if !got.Required || got.Policy != tc.policy {
				t.Errorf("%s %q: got %+v, want policy %q", mode, tc.command, got, tc.policy)
			}
		}
	}
}

func TestAIShellRoutineOperationRejectsUnsafeShellForms(t *testing.T) {
	for _, command := range []string{
		"cd /srv/app && npm run deploy",
		"cd /srv/app && bash ./script.sh",
		"cd /srv/app && go test ./...; rm -rf data",
		"cd /srv/app && go test ./... || true",
		"go test ./... && go vet ./...",
		"cd relative && go test ./...",
		"cd /etc && go test ./...",
		"cd /srv/app && npm install -g vite",
		"docker compose logs -f",
		"docker compose logs --follow",
		"cd /srv/app && npm run build --script-shell=/bin/bash",
		"cd /srv/app && go test ./... -exec=sh",
		"cd /srv/app && cargo test --config=build.rustc-wrapper=evil",
		"cd /srv/app && gradle --init-script=evil.gradle test",
		"cd /srv/app && gradle -b evil.gradle test",
		"cd /srv/app && gradle -PbuildDir=/etc test",
		"cd /srv/app && make --eval=evil test",
		"cd /srv/app && make --directory=/tmp test",
		"cd /srv/app && cargo test --manifest-path=/tmp/evil/Cargo.toml",
		"cd /srv/app && tsc",
		"cd /srv/app && tsc --noEmit=false",
		"cd /srv/app && eslint --fix .",
		"cd /srv/app && prettier --write .",
		"cd /srv/app && ruff check --fix .",
		"cd /srv/app && ruff format .",
		"go build -o /etc/cron.d/openshell ./...",
		"go build -o ./bin/openshell ./...",
		"cargo build --target-dir=/etc",
		"cargo build --target-dir=./build-target",
		"docker build --output=type=local,dest=/etc .",
		"cd /srv/app && cat README.md",
	} {
		if aiShellRoutineOperation(command) {
			t.Errorf("%q unexpectedly classified as a routine project operation", command)
		}
	}
	for _, command := range []string{
		"cd /srv/app && go test ./...",
		"cd /srv/app && npm run build",
		"cd /srv/app && go test ./... | tail -20",
	} {
		if !aiShellRoutineOperation(command) {
			t.Errorf("%q should be a routine project operation", command)
		}
	}
}

func TestAIShellWorkingDirectoryExtractionAndReplacement(t *testing.T) {
	command := "cd '/srv/my app' && go test ./..."
	dir, ok := aiShellWorkingDirectory(command)
	if !ok || dir != "/srv/my app" {
		t.Fatalf("got dir=%q ok=%v", dir, ok)
	}
	got, ok := aiShellReplaceWorkingDirectory(command, "/srv/my app")
	if !ok || got != "cd '/srv/my app' && go test ./..." {
		t.Fatalf("got command=%q ok=%v", got, ok)
	}
}

func TestAIRoutineRootProjectSubdir(t *testing.T) {
	if !aiShellRoutineOperation("cd /root/myapp && go test ./...") {
		t.Fatalf("expected /root/myapp routine command to be allowed")
	}
	for _, rejected := range []string{
		"cd /root && go test ./...",
		"cd /root/.ssh && go test ./...",
		"cd /root/.cache && ls",
	} {
		if aiShellRoutineOperation(rejected) {
			t.Fatalf("expected %q to be rejected as a safe working directory", rejected)
		}
	}
}
