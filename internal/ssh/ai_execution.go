package sshclient

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/hctty27/openshell/internal/apperror"
	"github.com/hctty27/openshell/internal/domain"
	"golang.org/x/crypto/ssh"
)

// AIExecutionMode decides the command transport before sending an AI command.
// A failed capability probe is never retried as the same user command.
func (m *Manager) AIExecutionMode(ctx context.Context, ref domain.ConnectionRef) (string, error) {
	m.mu.Lock()
	c := m.connections[ref.TabID]
	if c == nil || c.ref != ref {
		m.mu.Unlock()
		return "", apperror.New("sshSessionChangedReconnect", nil)
	}
	if isJumpServerVersion(c.serverVersion) || c.readiness.isJumpServer() {
		m.mu.Unlock()
		return "terminal", nil
	}
	if c.aiExecProbed {
		supported := c.aiExecSupported
		m.mu.Unlock()
		if supported { return "independent", nil }
		return "terminal", nil
	}
	client := c.client
	m.mu.Unlock()

	// This harmless, bounded request confirms exec works on this transport.
	// It never contains the user's command and cannot modify the remote host.
	supported, definitive := probeAIExec(ctx, client)
	if err := ctx.Err(); err != nil { return "", err }

	m.mu.Lock()
	active := m.connections[ref.TabID] == c && c.ref == ref
	if active && definitive {
		c.aiExecProbed = true
		c.aiExecSupported = supported
	}
	m.mu.Unlock()
	if !active { return "", apperror.New("sshSessionChangedReconnect", nil) }
	// A slow server may show the KoKo menu while the probe is in flight.
	if c.readiness.isJumpServer() { return "terminal", nil }
	if supported { return "independent", nil }
	return "terminal", nil
}

func isJumpServerVersion(version string) bool {
	return strings.Contains(strings.ToLower(version), "jumpserver")
}

func (m *Manager) IsJumpServer(ref domain.ConnectionRef) bool {
	m.mu.Lock()
	c := m.connections[ref.TabID]
	if c == nil || c.ref != ref {
		m.mu.Unlock()
		return false
	}
	jump := isJumpServerVersion(c.serverVersion) || c.readiness.isJumpServer()
	m.mu.Unlock()
	return jump
}

type aiProbeOutput struct { data []byte }
func (w *aiProbeOutput) Write(p []byte) (int, error) {
	if remaining := 4096 - len(w.data); remaining > 0 {
		n := len(p)
		if n > remaining { n = remaining }
		w.data = append(w.data, p[:n]...)
	}
	return len(p), nil
}

func probeAIExec(ctx context.Context, client interface{ NewSession() (*ssh.Session, error) }) (bool, bool) {
	return probeAIExecWithTimeout(ctx, client, 5*time.Second)
}

func probeAIExecWithTimeout(ctx context.Context, client interface{ NewSession() (*ssh.Session, error) }, timeout time.Duration) (bool, bool) {
	if client == nil { return false, false }
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type probeResult struct {
		supported  bool
		definitive bool
	}
	result := make(chan probeResult, 1)

	go func() {
		// NewSession itself may block if the SSH peer never replies to the
		// channel-open request. Keep the caller bounded without closing the
		// shared SSH transport or touching the user's visible terminal.
		session, err := client.NewSession()
		if err != nil {
			result <- probeResult{supported: false, definitive: probeCtx.Err() == nil && ctx.Err() == nil}
			return
		}
		defer session.Close()
		if probeCtx.Err() != nil {
			result <- probeResult{supported: false, definitive: false}
			return
		}

		token := "OPEN_SHELL_AI_EXEC_" + strings.ReplaceAll(domain.NewID(), "-", "")
		delimited := "<<<" + token + ">>>"
		output := &aiProbeOutput{}
		session.Stdout = output
		session.Stderr = io.Discard
		done := make(chan error, 1)
		go func() { done <- session.Run("printf '%s' '" + delimited + "'") }()
		select {
		case err := <-done:
			if probeCtx.Err() != nil {
				result <- probeResult{supported: false, definitive: false}
				return
			}
			result <- probeResult{supported: err == nil && strings.Contains(string(output.data), delimited), definitive: true}
		case <-probeCtx.Done():
			_ = session.Close()
			result <- probeResult{supported: false, definitive: false}
		}
	}()

	select {
	case res := <-result:
		return res.supported, res.definitive
	case <-probeCtx.Done():
		return false, false
	}
}
