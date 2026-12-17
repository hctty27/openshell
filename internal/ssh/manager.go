package sshclient

import (
	"context"
	"errors"
	"github.com/hctty27/openshell/internal/apperror"
	"github.com/hctty27/openshell/internal/domain"
	"golang.org/x/crypto/ssh"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

type HostKeyStore interface {
	Lookup(string) ([]byte, error)
	Trust(string, []byte) error
}
type HostKeyError struct {
	Address             string `json:"address"`
	Fingerprint         string `json:"fingerprint"`
	PreviousFingerprint string `json:"previousFingerprint,omitempty"`
	Key                 []byte `json:"key"`
	PreviousKey         []byte `json:"-"`
	Changed             bool   `json:"changed"`
}

func (e *HostKeyError) Error() string {
	if e.Changed {
		return apperror.New("fingerprintChanged", nil).Error()
	}
	return apperror.New("fingerprintFirst", nil).Error()
}

type AuthInput struct {
	Password   string
	Passphrase string
}
type EmitFunc func(string, any)
type connection struct {
	ref      domain.ConnectionRef
	session  domain.Session
	client   *ssh.Client
	hops     []*ssh.Client
	forwards []*localForward
	terminal *ssh.Session
	stdin    interface{ Write([]byte) (int, error) }
	stdinMu sync.Mutex
	writer   *terminalWriter
	outputGate *terminalOutputGate
	outputGuard *nativeOnlyOutputGuard
	inputGate *terminalInputGate
	nativeTerminalTransfer *nativeTerminalTransferTask
	// Reserved while the native single-file picker is open; normal shell
	// input and terminal AI must not bypass the pending ZMODEM handoff.
	nativeZmodemSelection bool
	// Passive mode is an opt-in remote-handshake experiment; the remote
	// process has already begun, so cancellation must fail closed.
	nativeZmodemSelectionPassive bool
	nativeZmodemPassiveFrame byte
	// Bash completion is trusted only after the connection-scoped challenge
	// and READY acknowledgment have completed before remote rz/sz starts.
	passiveBashHookInstalling bool
	passiveBashHookToken string
	passiveBashHookFilter *nativePassiveBashHookFilter
	// passiveZmodem is set when this PTY is guarded for remote-initiated
	// rz/sz, so a command that OpenShell cannot pre-check is still taken
	// over safely when the handshake starts.
	passiveZmodem bool
	nativeZmodemSelectionID uint64 // per-connection picker generation; never reused while this SSH session lives
	nativeTerminalPoisoned bool
	pendingUploadPaths []string
	pendingUploadExpiry time.Time
	nativeAutoInput nativeAutoInputTracker
	aiController *AITerminalLease
	readiness terminalShellReadiness
	serverVersion string
	aiExecProbed bool
	aiExecSupported bool
	history  *History
	sequence uint64
	keepaliveCancel context.CancelFunc
	disconnectReason string
}
type Manager struct {
	mu          sync.Mutex
	keys        HostKeyStore
	emit        EmitFunc
	connections map[string]*connection
	generations map[string]uint64
	nativeAutoSidecar string
	connecting  map[string]context.CancelFunc
	keepaliveInterval time.Duration
	closed      bool
}

func NewManager(keys HostKeyStore, emit EmitFunc) *Manager {
	if emit == nil {
		emit = func(string, any) {}
	}
	return &Manager{keys: keys, emit: emit, connections: map[string]*connection{}, generations: map[string]uint64{}, connecting: map[string]context.CancelFunc{}, keepaliveInterval: 30 * time.Second}
}
func Address(host string, port int) string {
	return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
}
func (m *Manager) Connect(ctx context.Context, tab string, s domain.Session, auth AuthInput) (domain.ConnectionRef, error) {
	if e := domain.ValidateSession(s); e != nil {
		return domain.ConnectionRef{}, e
	}
	if tab == "" {
		return domain.ConnectionRef{}, apperror.New("invalidTerminal", nil)
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return domain.ConnectionRef{}, apperror.New("applicationIsClosed", nil)
	}
	if cancel := m.connecting[tab]; cancel != nil {
		cancel()
	}
	var oldClient *connection
	var oldAI *AITerminalLease
	if old := m.connections[tab]; old != nil {
		cancelNativeTerminalTransferLocked(old)
		if old.keepaliveCancel != nil { old.keepaliveCancel() }
		oldAI = old.aiController
		oldClient = old
		delete(m.connections, tab)
	}
	m.generations[tab]++
	ref := domain.ConnectionRef{TabID: tab, SessionID: s.ID, Generation: m.generations[tab]}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	m.connecting[tab] = cancel
	m.mu.Unlock()
	if oldAI != nil { oldAI.Release() }
	if oldClient != nil { closeSSHConnection(oldClient) }
	defer func() {
		cancel()
		m.mu.Lock()
		if m.generations[tab] == ref.Generation {
			delete(m.connecting, tab)
		}
		m.mu.Unlock()
	}()
	if s.UseSSHConfig {
		parsed, err := ReadOpenSSHConfig(s.Host)
		if err != nil { return ref, domain.Error("ssh_config", err.Error()) }
		s.Host, s.Username, s.Port, s.PrivateKeyPath, s.ProxyJump = ApplySSHConfig(s.Host, s.Username, s.Port, s.PrivateKeyPath, s.ProxyJump, parsed)
	}
	if err := domain.ValidateSession(s); err != nil { return ref, err }
	address := Address(s.Host, s.Port)
	methods, closeAuth, err := authenticationMethods(ctx, s.AuthType, s.PrivateKeyPath, auth)
	if err != nil { return ref, domain.Error("authentication", err.Error()) }
	defer closeAuth()
	hops, err := parseProxyJump(s.ProxyJump, defaultProxyJumpUser(s.Username))
	if err != nil { return ref, domain.Error("proxy_jump", err.Error()) }
	if s.UseSSHConfig {
		for i := range hops {
			jumpCfg, configErr := ReadOpenSSHConfig(hops[i].alias)
			if configErr != nil { return ref, domain.Error("ssh_config", configErr.Error()) }
			host := hops[i].alias
			if jumpCfg.HostName != "" { host = jumpCfg.HostName }
			port := hops[i].port
			if !hops[i].explicitPort && jumpCfg.Port != 0 { port = jumpCfg.Port }
			if !hops[i].explicitUser && jumpCfg.User != "" { hops[i].user = jumpCfg.User }
			hops[i].address = Address(host, port)
		}
	}
	var hopMethods []ssh.AuthMethod
	if len(hops) > 0 {
		var closeHopAuth func()
		hopMethods, closeHopAuth, err = jumpHopAuthMethods(ctx, s.AuthType, methods, s.JumpReusePassword)
		if err != nil { return ref, domain.Error("authentication", err.Error()) }
		defer closeHopAuth()
	}
	client, jumpClients, err := m.dialRoute(ctx, address, s.Username, methods, hops, hopMethods)
	if err != nil {
		var hostErr *HostKeyError
		if errors.As(err, &hostErr) { return ref, hostErr }
		return ref, domain.Error("connect", apperror.Wrap("sshConnect", err, nil).Error())
	}
	c := &connection{ref: ref, session: s, client: client, serverVersion: string(client.ServerVersion()), hops: jumpClients, history: NewHistory(1024 * 1024)}
	if err := m.prepareLocalForwards(c, s.LocalForwards); err != nil {
		closeSSHConnection(c)
		return ref, domain.Error("local_forward", err.Error())
	}
	m.mu.Lock()
	if m.generations[tab] != ref.Generation || m.closed {
		m.mu.Unlock()
		closeSSHConnection(c)
		return ref, apperror.New("connectionCancelled", nil)
	}
	delete(m.connecting, tab)
	m.connections[tab] = c
	m.startKeepaliveLocked(c)
	m.mu.Unlock()
	go func() {
		err := client.Wait()
		closeForwardListeners(c)
		closeHopClients(c.hops)
		m.mu.Lock()
		if m.connections[tab] == c {
			cancelNativeTerminalTransferLocked(c)
			aiCtrl := c.aiController
			delete(m.connections, tab)
			if c.keepaliveCancel != nil { c.keepaliveCancel() }
			reason := c.disconnectReason
			if reason == "" { reason = classifyDisconnect(err) }
			m.mu.Unlock()
			if aiCtrl != nil { aiCtrl.Release() }
			m.emit("ssh:connection-lost", map[string]any{"ref": ref, "reason": reason})
			m.emit("ssh:disconnected", ref)
		} else {
			m.mu.Unlock()
		}
	}()
	return ref, nil
}
func (m *Manager) OpenSession(ref domain.ConnectionRef) (*ssh.Session, error) {
	m.mu.Lock()
	c := m.connections[ref.TabID]
	if c == nil || c.ref != ref {
		m.mu.Unlock()
		return nil, domain.Error("stale", apperror.New("staleConnection", nil).Error())
	}
	client := c.client
	m.mu.Unlock()
	return client.NewSession()
}
func (m *Manager) ConnectedSession(ref domain.ConnectionRef) (domain.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.connections[ref.TabID]
	if c == nil || c.ref != ref {
		return domain.Session{}, domain.Error("stale", apperror.New("staleConnection", nil).Error())
	}
	return c.session, nil
}
func (m *Manager) Valid(ref domain.ConnectionRef) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.connections[ref.TabID]
	return c != nil && c.ref == ref
}
func (m *Manager) Active(sessionID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.connections {
		if c.ref.SessionID == sessionID {
			return true
		}
	}
	return false
}
func (m *Manager) Disconnect(ref domain.ConnectionRef) error {
	m.mu.Lock()
	if m.generations[ref.TabID] == ref.Generation {
		m.generations[ref.TabID]++
		if cancel := m.connecting[ref.TabID]; cancel != nil {
			cancel()
			delete(m.connecting, ref.TabID)
		}
	}
	c := m.connections[ref.TabID]
	if c == nil || c.ref != ref {
		m.mu.Unlock()
		return nil
	}
	cancelNativeTerminalTransferLocked(c)
	aiCtrl := c.aiController
	delete(m.connections, ref.TabID)
	if c.keepaliveCancel != nil { c.keepaliveCancel() }
	m.mu.Unlock()
	if aiCtrl != nil { aiCtrl.Release() }
	closeForwardListeners(c)
	e := c.client.Close()
	closeHopClients(c.hops)
	m.emit("ssh:disconnected", ref)
	return e
}
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	pending := m.connecting
	live := m.connections
	m.connecting = map[string]context.CancelFunc{}
	m.connections = map[string]*connection{}
	controllers := make([]*AITerminalLease, 0, len(live))
	for _, c := range live {
		cancelNativeTerminalTransferLocked(c)
		if c.keepaliveCancel != nil { c.keepaliveCancel() }
		if c.aiController != nil { controllers = append(controllers, c.aiController) }
	}
	m.mu.Unlock()

	for _, cancel := range pending { cancel() }
	for _, aiCtrl := range controllers { aiCtrl.Release() }
	for _, c := range live {
		closeSSHConnection(c)
	}
}
func (m *Manager) Home(ref domain.ConnectionRef) (string, error) {
	s, e := m.OpenSession(ref)
	if e != nil {
		return "", e
	}
	defer s.Close()
	s.Stdin = strings.NewReader("")
	done := make(chan struct{})
	timer := time.AfterFunc(5*time.Second, func() { s.Close() })
	defer timer.Stop()
	out, e := s.Output("printf '%s' \"$HOME\"")
	close(done)
	home := strings.TrimSpace(string(out))
	if e != nil || !strings.HasPrefix(home, "/") {
		return "", apperror.New("couldNotGetHomeDirectoryEnterAnAbsolute", nil)
	}
	return home, nil
}

func (m *Manager) CancelTab(tab string) {
	m.mu.Lock()
	m.generations[tab]++
	if cancel := m.connecting[tab]; cancel != nil {
		cancel()
		delete(m.connecting, tab)
	}
	c := m.connections[tab]
	var aiCtrl *AITerminalLease
	if c != nil {
		cancelNativeTerminalTransferLocked(c)
		aiCtrl = c.aiController
		delete(m.connections, tab)
		if c.keepaliveCancel != nil { c.keepaliveCancel() }
	}
	m.mu.Unlock()
	if aiCtrl != nil { aiCtrl.Release() }
	if c != nil {
		closeSSHConnection(c)
	}
}

// Client returns the authenticated SSH transport for a live tab reference.
func (m *Manager) Client(ref domain.ConnectionRef) (*ssh.Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.connections[ref.TabID]
	if c == nil || c.ref != ref {
		return nil, domain.Error("stale", apperror.New("staleConnection", nil).Error())
	}
	return c.client, nil
}

func classifyDisconnect(err error) string {
	if err == nil { return "remote_closed" }
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() { return "network_timeout" }
	return "connection_lost"
}

// SetKeepAliveInterval reconfigures active sessions without closing the transport.
// A zero interval disables protocol-level keepalive.
func (m *Manager) SetKeepAliveInterval(interval time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keepaliveInterval = interval
	for _, c := range m.connections {
		if c.keepaliveCancel != nil { c.keepaliveCancel() }
		m.startKeepaliveLocked(c)
	}
}

// Caller holds m.mu.
func (m *Manager) startKeepaliveLocked(c *connection) {
	c.keepaliveCancel = nil
	if m.keepaliveInterval <= 0 { return }
	ctx, cancel := context.WithCancel(context.Background())
	c.keepaliveCancel = cancel
	interval := m.keepaliveInterval
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				done := make(chan error, 1)
				go func() {
					// A negative reply still proves the SSH peer is reachable.
					_, _, err := c.client.SendRequest("keepalive@openssh.com", true, nil)
					done <- err
				}()
				select {
				case <-ctx.Done():
					return
				case err := <-done:
					if err == nil { continue }
					m.failKeepalive(c, ctx, "keepalive_failed")
					return
				case <-time.After(10 * time.Second):
					m.failKeepalive(c, ctx, "keepalive_timeout")
					return
				}
			}
		}
	}()
}


// failKeepalive closes only the still-active transport. Never hold the
// manager lock while closing a socket: SSH teardown can wake other callbacks.
func (m *Manager) failKeepalive(c *connection, ctx context.Context, reason string) {
	m.mu.Lock()
	active := ctx.Err() == nil && m.connections[c.ref.TabID] == c
	if active { c.disconnectReason = reason; cancelNativeTerminalTransferLocked(c) }
	m.mu.Unlock()
	if active { closeSSHConnection(c) }
}
