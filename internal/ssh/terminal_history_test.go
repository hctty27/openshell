package sshclient

import (
	"fmt"
	"testing"
)

func TestTerminalHistoryRetainsTailAcrossWraps(t *testing.T) {
	history := NewHistory(8)
	for _, step := range []struct {
		input string
		want  string
	}{
		{"abcdef", "abcdef"},
		{"ghi", "bcdefghi"},
		{"jk", "defghijk"},
		{"0123456789", "23456789"},
		{"!", "3456789!"},
	} {
		if n, err := history.Write([]byte(step.input)); n != len(step.input) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", step.input, n, err)
		}
		if got := history.Text(1, 8); got != step.want {
			t.Fatalf("after writing %q: history = %q, want %q", step.input, got, step.want)
		}
	}
}

func TestTerminalHistoryUTF8AcrossRingBoundary(t *testing.T) {
	history := NewHistory(8)
	for _, input := range []string{"abcdefgh", "1234567", "你"} {
		_, _ = history.Write([]byte(input))
	}
	if got := history.Text(1, 8); got != "34567你" {
		t.Fatalf("history = %q, want %q", got, "34567你")
	}
	_, _ = history.Write([]byte("好\n尾"))
	if got := history.Text(2, 8); got != "好\n尾" {
		t.Fatalf("history = %q, want %q", got, "好\n尾")
	}
	if got := history.Text(1, 3); got != "尾" {
		t.Fatalf("last line = %q, want %q", got, "尾")
	}
}

func BenchmarkTerminalHistorySaturatedWrite(b *testing.B) {
	const historyLimit = 1024 * 1024
	for _, size := range []int{512, 4 * 1024, 32 * 1024} {
		b.Run(fmt.Sprintf("%dB", size), func(b *testing.B) {
			history := NewHistory(historyLimit)
			_, _ = history.Write(make([]byte, historyLimit))
			chunk := make([]byte, size)
			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				_, _ = history.Write(chunk)
			}
		})
	}
}
