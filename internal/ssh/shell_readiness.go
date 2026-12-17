package sshclient

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hctty27/openshell/internal/apperror"
)

// The explicit shell integration markers (OSC 133/633) are preferred.
// A conservative Bash-style prompt fallback handles basic SSH hosts with no
// shell integration, but never treats arbitrary "#" / "$" as a prompt.
var (
	shellBoundaryPattern = regexp.MustCompile("\x1b\\](?:133|633);([ABCD])(?:;[^\x07\x1b]*)?(?:\x07|\x1b\\\\)")
	alternateBufferPattern = regexp.MustCompile("\x1b\\[\\?(?:47|1047|1049)([hl])")
	mysqlPromptPattern = regexp.MustCompile(`^(?:mysql(?:@[A-Za-z0-9_.:-]+(?:\[[^\r\n\]]{0,120}\])?)?|MariaDB \[[^\r\n\]]{0,120}\])> ?$`)
	redisPromptPattern = regexp.MustCompile(`^(?:redis> ?|(?:redis\s+)?(?:[A-Za-z0-9_.-]+|\[[0-9A-Fa-f:]+\]):[0-9]{1,5}(?:\[[0-9]+\])?> ?)$`)
	psqlPromptPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,80}=[*!]?[>#] ?$`)
	psqlPasswordPromptPattern = regexp.MustCompile("(?i)^Password(?: for user [^:\\r\\n]{1,128})?:\\s*\\z")
	psqlPasswordUserPromptPattern = regexp.MustCompile("(?i)^Password for user [^:\\r\\n]{1,128}:\\s*\\z")
	mysqlCustomPromptPattern = regexp.MustCompile(`^\(?[A-Za-z0-9_.-]+@[A-Za-z0-9_.:-]+\)?[^\r\n>]{0,120}> ?$`)
	shellPromptPattern = regexp.MustCompile("^(?:\\[[A-Za-z0-9_.-]+@[A-Za-z0-9_.-]+ [^\\r\\n]{0,120}\\]|[A-Za-z0-9_.-]+@[A-Za-z0-9_.-]+:[^\\r\\n]{0,120}|[A-Za-z0-9_.-]+@[A-Za-z0-9_.-]+ [^\\r\\n]{0,120})[#$%] ?$")
	terminalCSIPattern = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")
	terminalOSCPattern = regexp.MustCompile("\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")
)

type terminalShellReadiness struct {
	mu sync.Mutex
	tail []byte
	integration bool
	prompt bool
	alternate bool
	manualInput bool
	program string
	mysqlObserved bool
	startedProgram string
	psqlPasswordPrompt bool
	launchInput []byte
	jumpServer bool
	assetMenu bool
	lastOutput time.Time
}

func (r *terminalShellReadiness) observe(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()

	combined := string(r.tail) + string(p)

	// Integration events may span SSH data chunks. Process only complete
	// escapes, keeping just enough lookbehind to recognize split sequences.
	previousBytes := len(r.tail)
	// The local editor can submit a shell command through history, a paste or
	// a transformed input path without a complete userInput launch record.
	// Recover only from a freshly echoed *recognized Shell prompt* followed
	// by a direct supported REPL command. Never store the echoed arguments.
	if r.program == "" || r.program == "shell" {
		r.observeREPLLaunchEcho(combined, previousBytes)
	}
	if strings.Contains(combined, "\x1b]") {
		for _, match := range shellBoundaryPattern.FindAllStringSubmatchIndex(combined, -1) {
			// Avoid replaying a marker fully contained in the lookbehind.
			if match[1] <= previousBytes { continue }
			r.integration = true
			switch combined[match[2]] {
			case 'B':
				r.prompt = true
				r.manualInput = false
			case 'A', 'C', 'D':
				r.prompt = false
			}
		}
	}
	if strings.Contains(combined, "\x1b[?") {
		for _, match := range alternateBufferPattern.FindAllStringSubmatchIndex(combined, -1) {
			if match[1] <= previousBytes { continue }
			r.alternate = combined[match[2]] == 'h'
			if r.alternate { r.prompt = false }
		}
	}

	// For plain shells without integration, infer readiness only from a
	// recognizable full prompt at the end of the current output.
	if !r.jumpServer && strings.Contains(strings.ToLower(combined), "jumpserver") { r.jumpServer = true }
	for _, banner := range []string{"Welcome to the MySQL monitor", "Welcome to the MariaDB monitor"} {
		if index := strings.LastIndex(combined, banner); index >= 0 && index+len(banner) > previousBytes {
			r.mysqlObserved = true
		}
	}
	visible := strings.TrimRight(stripTerminalControls(combined), "\x00")
	if index := strings.LastIndexAny(visible, "\r\n"); index >= 0 {
		visible = visible[index+1:]
	}
	// Returning to KoKo invalidates shell integration markers from the
	// previously selected asset; the next asset may use a different shell.
	if strings.TrimSpace(visible) == "Opt>" {
		r.jumpServer = true
		r.assetMenu = true
		r.integration = false
		r.prompt = false
	}
	// MySQL permits custom user@host]db> and user@host|db> prompt layouts.
	// Require a previously observed MySQL welcome banner before trusting them.
	// Database prompts require a different executor from the Shell marker protocol.
	passwordPrompt := strings.TrimSpace(visible)
	psqlLaunchKnown := r.program == "psql" || r.startedProgram == "psql"
	if !r.assetMenu && psqlPasswordPromptPattern.MatchString(passwordPrompt) &&
		(psqlLaunchKnown || psqlPasswordUserPromptPattern.MatchString(passwordPrompt)) {
		if !psqlLaunchKnown {
			// libpq's named-user prompt is distinctive enough to recover a psql
			// launch when paste/history input bypassed the local input tracker.
			r.startedProgram = "psql"
		}
		// libpq disables terminal echo while waiting for a password. Preserve
		// the detected psql launch, but never buffer authentication input as a
		// new command or retain the password in launchInput.
		r.psqlPasswordPrompt = true
		r.prompt = false
		r.manualInput = false
	} else if !r.assetMenu && r.mysqlObserved && (mysqlPromptPattern.MatchString(visible) ||
		mysqlCustomPromptPattern.MatchString(visible)) {
		r.program = "mysql"
		r.prompt = true
		r.manualInput = false
	} else if r.matchREPLPrompt(visible) {
		r.prompt = true
		r.manualInput = false
		r.startedProgram = ""
		r.psqlPasswordPrompt = false
	} else if shellPromptPattern.MatchString(visible) {
		if !r.integration || r.assetMenu || (r.program != "" && r.program != "shell") {
			r.program = "shell"
			r.prompt = true
			r.manualInput = false
			r.mysqlObserved = false
		}
		r.startedProgram = ""
		r.psqlPasswordPrompt = false
		r.launchInput = nil
		if r.assetMenu { r.assetMenu = false }
	} else if r.program == "mysql" || r.program == "redis" || r.program == "python" ||
		r.program == "psql" || (!r.integration && !r.assetMenu) {
		r.prompt = false
	}

	r.lastOutput = time.Now()
	if len(combined) > 2048 {
		combined = combined[len(combined)-2048:]
	}
	r.tail = append(r.tail[:0], combined...)
}

func stripTerminalControls(text string) string {
	if strings.Contains(text, "\x1b]") {
		text = terminalOSCPattern.ReplaceAllString(text, "")
	}
	if strings.Contains(text, "\x1b[") {
		text = terminalCSIPattern.ReplaceAllString(text, "")
	}
	return text
}

// REPL identification is tied to a locally observed program launch. Redis and
// Python prompts alone must never grant AI access to arbitrary terminal output.
// Detect the prompt + command line echoed by the remote Shell. A CLI prompt
// alone is not sufficient evidence that the foreground application is Redis.
// A completed line must include newly received PTY bytes so a stale launch
// from the lookbehind cannot be replayed after a program exits.
func (r *terminalShellReadiness) observeREPLLaunchEcho(combined string, previousBytes int) {
	start := 0
	for i := range len(combined) {
		b := combined[i]
		if b != '\r' && b != '\n' { continue }
		if i + 1 > previousBytes {
			line := stripTerminalControls(combined[start:i])
			if launched := replLaunchFromShellEcho(line); launched != "" {
				r.startedProgram = launched
			}
		}
		start = i + 1
	}
}

func replLaunchFromShellEcho(line string) string {
	// Every supported Shell prompt contains a user@host prefix.
	if strings.IndexByte(line, '@') < 0 { return "" }
	line = strings.TrimSpace(line)
	for i := 0; i < len(line); i++ {
		if line[i] != '#' && line[i] != '$' && line[i] != '%' { continue }
		if !shellPromptPattern.MatchString(line[:i+1]) { continue }
		// Old trailing prompts may be joined with a freshly echoed command.
		// Keep looking for the last valid prompt, not just the first '#'.
		if launched := replLaunchCommand(strings.TrimSpace(line[i+1:])); launched != "" {
			return launched
		}
	}
	return ""
}

func replLaunchCommand(line string) string {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 { return "" }
	index := 0
	if fields[0] == "sudo" {
		index++
		if index < len(fields) && fields[index] == "-u" { index += 2 }
	}
	if index >= len(fields) { return "" }
	executable := fields[index]
	if pos := strings.LastIndexByte(executable, '/'); pos >= 0 { executable = executable[pos+1:] }
	switch {
	case executable == "redis-cli":
		return "redis"
	case executable == "psql":
		return "psql"
	case executable == "python" || executable == "python3" ||
		strings.HasPrefix(executable,"python3.") && len(executable) > len("python3."):
		return "python"
	}
	return ""
}

func (r *terminalShellReadiness) matchREPLPrompt(visible string) bool {
	if r.assetMenu || r.alternate { return false }
	switch {
	case redisPromptPattern.MatchString(visible) && (r.program == "redis" || r.startedProgram == "redis"):
		r.program = "redis"
	case visible == ">>> " || visible == ">>>":
		if r.program != "python" && r.startedProgram != "python" { return false }
		r.program = "python"
	case psqlPromptPattern.MatchString(visible) && (r.program == "psql" || r.startedProgram == "psql"):
		r.program = "psql"
	default:
		return false
	}
	return true
}

func (r *terminalShellReadiness) userInput(p []byte) {
	if len(p) == 0 { return }
	r.mu.Lock()
	defer r.mu.Unlock()
	r.manualInput = true
	r.prompt = false
	if r.psqlPasswordPrompt {
		// Password input is intentionally not retained or interpreted as a
		// shell command. The psql prompt will clear this state after auth.
		return
	}
	// Only buffer startup text in a Shell. Interactive Redis/Python sessions
	// may contain passwords; do not accumulate their manual command input.
	if r.program != "" && r.program != "shell" { return }
	for _, b := range p {
		switch b {
		case '\r', '\n':
			// Keep a previously recognized REPL launch until its prompt is
			// observed or the Shell prompt returns. Authentication input and
			// transformed key paths are not necessarily launch commands.
			if launched := replLaunchCommand(string(r.launchInput)); launched != "" {
				r.startedProgram = launched
			}
			r.launchInput = nil
		case 3:
			r.launchInput = nil
			r.startedProgram = ""
		case 8, 127:
			if len(r.launchInput)>0 { r.launchInput=r.launchInput[:len(r.launchInput)-1] }
		default:
			if b >= 32 && b < 127 && len(r.launchInput) < 256 {
				r.launchInput=append(r.launchInput,b)
			} else if b < 32 || len(r.launchInput) >= 256 {
				r.launchInput = nil
			}
		}
	}
}

// mysqlReady is used within an acquired PTY lease. It does not impose the
// initial prompt stabilization delay again between sequential AI queries.
func (r *terminalShellReadiness) mysqlReady() bool { return r.programReady("mysql") }

func (r *terminalShellReadiness) programReady(program string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.program == program && r.prompt && !r.manualInput && !r.alternate && !r.assetMenu
}

func (r *terminalShellReadiness) aiMySQLInputStarted() {
	r.mu.Lock()
	r.manualInput = true
	r.prompt = false
	r.mu.Unlock()
}

func (r *terminalShellReadiness) aiREPLInputStarted() {
	r.mu.Lock()
	r.manualInput = true
	r.prompt = false
	r.mu.Unlock()
}

// nativeZmodemInputState separates a verified Shell prompt from a possible
// Shell command line. Unlike AI execution, typing a literal rz/sz command
// must not be gated by the 250 ms post-output settling delay: the first
// keystroke otherwise permanently disables interception. If the prompt is
// unknown, track only a simple transfer candidate so Enter can be cancelled
// before the remote ZMODEM protocol starts; do not authorize a picker.
func (r *terminalShellReadiness) nativeZmodemInputState() (candidate, ready bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.alternate || r.psqlPasswordPrompt ||
		(r.program != "" && r.program != "shell") {
		return false, false
	}
	// In a possible ordinary Shell, a complete literal transfer can always
	// be rejected safely, even while prompt readiness is still uncertain.
	return true, r.prompt && !r.manualInput && !r.assetMenu && !r.jumpServer
}

// restoreClearedNativeZmodemPrompt reestablishes the already verified
// ordinary-shell prompt after an intercepted rz/sz line was erased with
// Ctrl-U and the user dismissed the file picker. No command was executed.
// Never promote a REPL, JumpServer, alternate buffer or password prompt to
// an ordinary shell.
func (r *terminalShellReadiness) restoreClearedNativeZmodemPrompt() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.alternate || r.assetMenu || r.jumpServer || r.psqlPasswordPrompt ||
		(r.program != "" && r.program != "shell") {
		return false
	}
	r.prompt = true
	r.manualInput = false
	r.startedProgram = ""
	r.launchInput = nil
	return true
}

// readyProgram must only be read after checkReady succeeds.
func (r *terminalShellReadiness) readyProgram() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.program != "" { return r.program }
	return "shell"
}

func (r *terminalShellReadiness) isJumpServer() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.jumpServer
}

func (r *terminalShellReadiness) isAssetMenu() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.assetMenu
}

func (r *terminalShellReadiness) checkReady() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.assetMenu {
		return apperror.New("aiTerminalJumpServerMenu", nil)
	}
	if r.psqlPasswordPrompt {
		return apperror.New("aiTerminalPsqlPassword", nil)
	}
	if r.alternate {
		return apperror.New("aiTerminalFullscreen", nil)
	}
	if (r.program == "mysql" || r.program == "redis" || r.program == "python" || r.program == "psql") && (r.manualInput || !r.prompt) {
		return apperror.New("aiTerminalBusy", nil)
	}
	if r.manualInput {
		return apperror.New("aiTerminalPendingInput", nil)
	}
	if !r.prompt {
		return apperror.New("aiTerminalShellUnknown", nil)
	}
	if (r.program != "" && r.program != "shell" || !r.integration) && time.Since(r.lastOutput) < 250*time.Millisecond {
		return apperror.New("aiTerminalPromptSettling", nil)
	}
	return nil
}
