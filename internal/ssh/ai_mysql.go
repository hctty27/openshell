package sshclient

import (
	"context"
	"fmt"
	"strings"

	"github.com/hctty27/openshell/internal/apperror"
	"github.com/hctty27/openshell/internal/domain"
)

// mysqlAIState tracks the completion query independently of the displayed
// terminal output. Echoed input is never treated as a completion marker.
type mysqlAIState struct {
	marker string
	tail []byte
	seenResult bool
}

var mysqlReadCommands = map[string]bool{"SHOW": true, "DESCRIBE": true, "DESC": true, "SELECT": true, "EXPLAIN": true}

func mysqlReadOnlyQuery(command string) (string, error) {
	query := strings.TrimSpace(command)
	if query == "" || len(query) > 8192 || strings.ContainsAny(query, "\r\x00") {
		return "", apperror.New("aiSQLInvalidOrTooLong", nil)
	}
	for _, ch := range query {
		if (ch < 0x20 && ch != '\n' && ch != '\t') || ch == 0x7f {
			return "", apperror.New("aiSQLControlCharacters", nil)
		}
	}
	// Deliberately conservative: only one statement and no client-side
	// commands or comments. SQL is not a security boundary: server grants
	// remain authoritative.
	terminator := ";"
	switch {
	case strings.HasSuffix(query, "\\G"), strings.HasSuffix(query, "\\g"):
		terminator = query[len(query)-2:]
		query = strings.TrimSpace(query[:len(query)-2])
	case strings.HasSuffix(query, ";"):
		query = strings.TrimSpace(query[:len(query)-1])
	}
	if query == "" {
		return "", apperror.New("aiSQLEmpty", nil)
	}
	if err := validateReadOnlySQL(query, "mysql", mysqlReadCommands); err != nil {
		return "", apperror.Wrap("aiMySQLReadOnlyOnly", err, nil)
	}
	return query + terminator, nil
}

func (cmd *terminalAICommand) consumeMySQL(p []byte) {
	state := cmd.mysql
	cmd.appendOutput(p)
	state.tail = append(state.tail, p...)
	if len(state.tail) > 8192 {
		state.tail = append([]byte(nil), state.tail[len(state.tail)-8192:]...)
	}
	visible := stripTerminalControls(string(state.tail))
	visible = strings.ReplaceAll(visible, "\r", "")
	lines := strings.Split(visible, "\n")
	if !state.seenResult {
		var nonEcho strings.Builder
		for _, line := range lines {
			row := strings.TrimSpace(line)
			isEcho := strings.Contains(line, "SELECT '") || (strings.Contains(line, "__openshell_ai_done") && !strings.Contains(row, "__openshell_ai_done: "))
			if isEcho {
				continue
			}
			nonEcho.WriteString(strings.TrimRight(line, " \t"))
			// Standard table row, vertical (\G) row, or batch (-N/-B) marker line.
			if row == "| "+state.marker+" |" ||
				row == state.marker ||
				strings.HasSuffix(row, "__openshell_ai_done: "+state.marker) {
				state.seenResult = true
				break
			}
		}
		if !state.seenResult && strings.Contains(nonEcho.String(), "| "+state.marker+" |") {
			state.seenResult = true
		}
	}
	if !state.seenResult { return }
	lastLine := lines[len(lines)-1]
	if !mysqlPromptPattern.MatchString(lastLine) && !mysqlCustomPromptPattern.MatchString(lastLine) {
		return
	}
	output := cleanAITerminalOutput(cmd.output, cmd.truncated)
	sentinel := "SELECT '" + state.marker + "' AS __openshell_ai_done;"
	if index := strings.Index(output, sentinel); index >= 0 {
		output = strings.TrimSpace(output[:index])
	} else {
		var cleaned []string
		for _, line := range strings.Split(output, "\n") {
			if strings.Contains(line, state.marker) {
				continue
			}
			cleaned = append(cleaned, line)
		}
		output = strings.TrimSpace(strings.Join(cleaned, "\n"))
	}
	code := 0
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "ERROR ") {
			code = 1
			break
		}
	}
	cmd.finished = true
	cmd.done <- terminalAIResult{output:output, code:code}
}

func (lease *AITerminalLease) runMySQL(ctx context.Context, command string) (string, error) {
	query, err := mysqlReadOnlyQuery(command)
	if err != nil { return "", err }
	if !lease.connection.readiness.mysqlReady() {
		return "", apperror.New("aiMySQLNotAtPrompt", nil)
	}
	lease.mu.Lock()
	if lease.poisoned {
		lease.mu.Unlock()
		return "", apperror.New("aiTerminalStateUnknown", nil)
	}
	if lease.current != nil {
		lease.mu.Unlock()
		return "", apperror.New("aiTerminalCommandRunning", nil)
	}
	rawID := strings.ReplaceAll(domain.NewID(), "-", "")
	if len(rawID) > 12 {
		rawID = rawID[:12]
	}
	marker := "OPEN_SHELL_AI_MYSQL_" + rawID
	running := &terminalAICommand{
		done:make(chan terminalAIResult,1),
		mysql:&mysqlAIState{marker:marker},
	}
	lease.current = running
	lease.mu.Unlock()
	defer func() {
		lease.mu.Lock()
		if lease.current == running { lease.current = nil }
		lease.mu.Unlock()
	}()

	// Both statements run inside the user's current mysql client, reusing its
	// authenticated connection, selected database and transaction context.
	source := query + "\rSELECT '" + marker + "' AS __openshell_ai_done;\r"
	lease.connection.readiness.aiMySQLInputStarted()
	if err := lease.send([]byte(source)); err != nil {
		lease.markFailed()
		return "", err
	}
	select {
	case result := <-running.done:
		return fmt.Sprintf("%s\nexit status: %d", result.output, result.code), nil
	case <-ctx.Done():
		lease.markFailed()
		lease.interrupt()
		return "", ctx.Err()
	case <-lease.closed:
		lease.markFailed()
		return "", apperror.New("aiTerminalReleased", nil)
	}
}

// MySQL only uses the visible PTY. It must never send the OSC Shell probe.
func (lease *AITerminalLease) Program() string { return lease.program }

