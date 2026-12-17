package sshclient

import (
	"context"
	"io"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	zmodemTailWaitDownload = 350 * time.Millisecond
	zmodemTailWaitUpload   = 80 * time.Millisecond
	zmodemTailBufferLimit  = 64 * 1024

	zmodemCancelMaxWait       = 2500 * time.Millisecond
	zmodemCancelQuietWait     = 250 * time.Millisecond
	zmodemCancelCleanQuiet    = 140 * time.Millisecond
	zmodemCancelResendDelay   = 450 * time.Millisecond
	zmodemCancelPollInterval  = 40 * time.Millisecond
	zmodemCancelTrailingLimit = 4096
)

// zmodemCompletionTailDrainer consumes post-ZFIN protocol tail bytes (such as
// the remote peer's "OO" Over-and-Out or duplicate ZFIN header) right after
// the Rust sidecar completes, while preserving any following shell prompt so
// the terminal resumes cleanly on any shell (Bash, Zsh, Fish, JumpServer, tmux).
type zmodemCompletionTailDrainer struct {
	mu        sync.Mutex
	direction string
	buf       []byte
	trailing  []byte
	done      bool
	ready     chan struct{}
}

func newZmodemCompletionTailDrainer(direction string) *zmodemCompletionTailDrainer {
	return &zmodemCompletionTailDrainer{
		direction: direction,
		ready:     make(chan struct{}),
	}
}

func (d *zmodemCompletionTailDrainer) markDoneLocked() {
	if !d.done {
		d.done = true
		close(d.ready)
	}
}

func (d *zmodemCompletionTailDrainer) appendTrailingLocked(p []byte) {
	if len(p) == 0 {
		return
	}
	remaining := zmodemTailBufferLimit - len(d.trailing)
	if remaining <= 0 {
		return
	}
	if len(p) > remaining {
		p = p[:remaining]
	}
	d.trailing = append(d.trailing, p...)
}

func isHexDigitByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// matchDuplicateZFIN checks if buf starts with a ZHEX ZFIN frame (**\x18B08<12 hex>).
// Returns (matchedLen, needMoreBytes).
func matchDuplicateZFIN(buf []byte) (int, bool) {
	prefix := []byte("**\x18B08")
	for i := 0; i < len(buf) && i < len(prefix); i++ {
		if buf[i] != prefix[i] {
			return 0, false
		}
	}
	if len(buf) < nativeZmodemHeaderSize {
		return 0, true
	}
	for i := len(prefix); i < nativeZmodemHeaderSize; i++ {
		if !isHexDigitByte(buf[i]) {
			return 0, false
		}
	}
	consumed := nativeZmodemHeaderSize
	for consumed < len(buf) && (buf[consumed] == '\r' || buf[consumed] == '\n' || buf[consumed] == 0x8a || buf[consumed] == 0x11 || buf[consumed] == 0x00) {
		consumed++
	}
	return consumed, false
}

func (d *zmodemCompletionTailDrainer) processLocked() {
	for !d.done {
		if len(d.buf) == 0 {
			return
		}
		// Skip ZMODEM flow-control / NUL padding bytes.
		switch d.buf[0] {
		case 0x11, 0x13, 0x00:
			d.buf = d.buf[1:]
			continue
		case '*':
			if consumed, needMore := matchDuplicateZFIN(d.buf); needMore {
				return
			} else if consumed > 0 {
				d.buf = d.buf[consumed:]
				continue
			}
		}
		if d.direction == "download" {
			if d.buf[0] == 'O' {
				if len(d.buf) == 1 {
					return
				}
				if d.buf[1] == 'O' {
					d.appendTrailingLocked(d.buf[2:])
					d.buf = nil
					d.markDoneLocked()
					return
				}
			}
		}
		// Any other byte belongs to the remote shell (e.g. prompt or "Oracle@...").
		d.appendTrailingLocked(d.buf)
		d.buf = nil
		d.markDoneLocked()
		return
	}
}

func (d *zmodemCompletionTailDrainer) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.done {
		d.appendTrailingLocked(p)
		return len(p), nil
	}
	if len(p) > 0 {
		d.buf = append(d.buf, p...)
		d.processLocked()
	}
	return len(p), nil
}

func (d *zmodemCompletionTailDrainer) finalize() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.done {
		if !(d.direction == "download" && len(d.buf) == 2 && d.buf[0] == 'O' && d.buf[1] == 'O') {
			d.appendTrailingLocked(d.buf)
		}
		d.buf = nil
		d.markDoneLocked()
	}
}

func (d *zmodemCompletionTailDrainer) replayTrailing() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]byte(nil), d.trailing...)
}

func drainCompletionTail(ctx context.Context, direction string, drainer *zmodemCompletionTailDrainer) {
	wait := zmodemTailWaitUpload
	if direction == "download" {
		wait = zmodemTailWaitDownload
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-drainer.ready:
	case <-timer.C:
	case <-ctx.Done():
	}
	drainer.finalize()
}

// zmodemCancelDrainer drains in-flight ZMODEM frames after sending CAN and
// keeps only clean terminal output that arrives after the last protocol byte.
type zmodemCancelDrainer struct {
	mu           sync.Mutex
	lastActivity time.Time
	discarded    int
	clean        []byte
	skipBytes    int
	zdlePending  bool
	hexWait      bool
	hexRemain    int
	hexTrail     bool
}

func newZmodemCancelDrainer() *zmodemCancelDrainer {
	return &zmodemCancelDrainer{lastActivity: time.Now()}
}

func isProtocolControlByte(b byte) bool {
	if b == 0x7f {
		return true
	}
	if b < 0x20 {
		return b != '\r' && b != '\n' && b != '\t' && b != '\x1b' && b != '\x07'
	}
	return false
}

func (d *zmodemCancelDrainer) resetCleanLocked() {
	d.discarded += len(d.clean) + 1
	d.clean = d.clean[:0]
}

func (d *zmodemCancelDrainer) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	d.lastActivity = time.Now()
	for _, b := range p {
		if d.skipBytes > 0 {
			if b == 0x18 {
				// Escaped ZDLE byte in CRC tail.
				d.zdlePending = true
			} else if d.zdlePending {
				d.zdlePending = false
			} else {
				d.skipBytes--
			}
			d.resetCleanLocked()
			continue
		}
		if d.hexWait {
			if isHexDigitByte(b) && d.hexRemain > 0 {
				d.hexRemain--
				d.resetCleanLocked()
				continue
			}
			d.hexWait = false
			d.hexRemain = 0
			if b == '\r' || b == '\n' || b == 0x8a || b == 0x11 || b == 0x00 {
				d.hexTrail = true
				d.resetCleanLocked()
				continue
			}
		}
		if d.hexTrail {
			if b == '\r' || b == '\n' || b == 0x8a || b == 0x11 || b == 0x00 {
				d.resetCleanLocked()
				continue
			}
			d.hexTrail = false
		}
		if d.zdlePending {
			d.zdlePending = false
			switch b {
			case 'B':
				d.hexWait = true
				d.hexRemain = 14
			case 'h', 'i', 'j', 'k':
				// ZCRCE / ZCRCG / ZCRCQ / ZCRCW followed by 2- or 4-byte CRC.
				d.skipBytes = 4
			}
			d.resetCleanLocked()
			continue
		}
		if b == 0x18 {
			d.zdlePending = true
			d.resetCleanLocked()
			continue
		}
		if isProtocolControlByte(b) {
			d.resetCleanLocked()
			continue
		}
		if len(d.clean) >= zmodemCancelTrailingLimit {
			copy(d.clean, d.clean[1:])
			d.clean[len(d.clean)-1] = b
		} else {
			d.clean = append(d.clean, b)
		}
	}
	// If invalid UTF-8 fragments slipped in from binary payload bytes before
	// a ZDLE boundary, drop invalid leading bytes while preserving an
	// incomplete multi-byte UTF-8 rune split at the very end of the chunk.
	for len(d.clean) > 0 && !utf8.Valid(d.clean) {
		incompleteTail := false
		maxTail := len(d.clean)
		if maxTail > 3 {
			maxTail = 3
		}
		for k := 1; k <= maxTail; k++ {
			split := len(d.clean) - k
			if utf8.Valid(d.clean[:split]) && !utf8.FullRune(d.clean[split:]) {
				incompleteTail = true
				break
			}
		}
		if incompleteTail {
			break
		}
		d.discarded++
		d.clean = d.clean[1:]
	}
	return len(p), nil
}

func (d *zmodemCancelDrainer) status() (last time.Time, hasClean bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lastActivity, len(d.clean) > 0
}

func (d *zmodemCancelDrainer) replayTrailing() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.clean) == 0 {
		return nil
	}
	// Trim any invalid incomplete trailing UTF-8 sequence.
	clean := d.clean
	for len(clean) > 0 && !utf8.Valid(clean) {
		clean = clean[:len(clean)-1]
	}
	if len(clean) == 0 {
		return nil
	}
	if d.discarded > 0 && clean[0] != '\r' && clean[0] != '\n' {
		out := make([]byte, 0, len(clean)+2)
		out = append(out, '\r', '\n')
		out = append(out, clean...)
		return out
	}
	return append([]byte(nil), clean...)
}

func recoverAfterCancelOrFailure(
	input *terminalInputGate,
	inputLease uint64,
	output *terminalOutputGate,
	outputLease uint64,
	guard *nativeOnlyOutputGuard,
	existingDrainer *zmodemCancelDrainer,
) bool {
	if input == nil || output == nil || inputLease == 0 || outputLease == 0 {
		return false
	}
	drainer := existingDrainer
	if drainer == nil {
		drainer = newZmodemCancelDrainer()
		if err := output.switchNative(outputLease, drainer); err != nil {
			return false
		}
	}
	if n, err := input.writeNative(inputLease, zmodemCancelSequence); err != nil || n != len(zmodemCancelSequence) {
		return false
	}

	started := time.Now()
	resent := false
	ticker := time.NewTicker(zmodemCancelPollInterval)
	defer ticker.Stop()

	for {
		last, hasClean := drainer.status()
		quietFor := time.Since(last)
		requiredQuiet := zmodemCancelQuietWait
		if hasClean {
			requiredQuiet = zmodemCancelCleanQuiet
		}
		if quietFor >= requiredQuiet {
			break
		}
		elapsed := time.Since(started)
		if elapsed >= zmodemCancelMaxWait {
			break
		}
		if !resent && elapsed >= zmodemCancelResendDelay && quietFor < 150*time.Millisecond {
			resent = true
			_, _ = input.writeNative(inputLease, zmodemCancelSequence)
		}
		<-ticker.C
	}

	if err := output.restoreFromProtocol(outputLease, drainer.replayTrailing, guard); err != nil {
		return false
	}
	if err := input.restoreProtocol(inputLease); err != nil {
		return false
	}
	return true
}

var (
	_ io.Writer = (*zmodemCompletionTailDrainer)(nil)
	_ io.Writer = (*zmodemCancelDrainer)(nil)
)
