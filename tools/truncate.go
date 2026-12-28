package tools

import (
	"fmt"
	"strings"
)

// Output limits for what reaches the model. They keep every result well
// under the host's 64KB max_response_bytes guard.
const (
	MaxLines      = 2000
	MaxBytes      = 50 * 1024
	MaxLineLength = 500 // grep match lines
)

// Truncation is a limited view of a text.
type Truncation struct {
	Content     string
	Truncated   bool
	TotalLines  int
	OutputLines int
	// FirstLineTooLong is set by Head when the first line alone exceeds the
	// byte limit, so nothing could be shown.
	FirstLineTooLong bool
}

// Head keeps the first lines of s within maxLines and maxBytes. Lines are
// never cut in half.
func Head(s string, maxLines, maxBytes int) Truncation {
	lines := splitLines(s)
	t := Truncation{TotalLines: len(lines)}
	if len(lines) <= maxLines && len(s) <= maxBytes {
		t.Content, t.OutputLines = s, len(lines)
		return t
	}
	t.Truncated = true
	size := 0
	n := 0
	for n < len(lines) && n < maxLines {
		add := len(lines[n])
		if n > 0 {
			add++ // newline
		}
		if size+add > maxBytes {
			break
		}
		size += add
		n++
	}
	if n == 0 {
		t.FirstLineTooLong = true
		return t
	}
	t.Content = strings.Join(lines[:n], "\n")
	t.OutputLines = n
	return t
}

// Tail keeps the last lines of s within maxLines and maxBytes. When even the
// last line exceeds maxBytes, its end is kept.
func Tail(s string, maxLines, maxBytes int) Truncation {
	lines := splitLines(s)
	t := Truncation{TotalLines: len(lines)}
	if len(lines) <= maxLines && len(s) <= maxBytes {
		t.Content, t.OutputLines = s, len(lines)
		return t
	}
	t.Truncated = true
	size := 0
	start := len(lines)
	for start > 0 && len(lines)-start < maxLines {
		add := len(lines[start-1])
		if start < len(lines) {
			add++
		}
		if size+add > maxBytes {
			break
		}
		size += add
		start--
	}
	if start == len(lines) {
		last := lines[len(lines)-1]
		t.Content = last[len(last)-maxBytes:]
		t.OutputLines = 1
		return t
	}
	t.Content = strings.Join(lines[start:], "\n")
	t.OutputLines = len(lines) - start
	return t
}

// splitLines splits on \n, dropping one trailing newline.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func shortenLine(s string) string {
	if len(s) <= MaxLineLength {
		return s
	}
	return s[:MaxLineLength] + "…"
}

// FormatSize renders a byte count for notes shown to the model.
func FormatSize(n int) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1fMB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1fKB", float64(n)/1024)
	default:
		return fmt.Sprintf("%dB", n)
	}
}
