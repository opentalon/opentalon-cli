package tools

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// maxReadFileSize guards against loading huge files into memory; the model
// should page through those with bash (sed, head, tail) instead.
const maxReadFileSize = 32 * 1024 * 1024

const utf8BOM = "\uFEFF"

// ReadFile returns lines of a text file. offset is 1-indexed (0 means the
// start); limit 0 means as many as fit the output limits.
func ReadFile(path string, offset, limit int) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory; use ls", path)
	}
	if info.Size() > maxReadFileSize {
		return "", fmt.Errorf("%s is %s, too large to read; use bash (head, tail, sed -n) to view parts of it", path, FormatSize(int(info.Size())))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if isBinary(data) {
		return "", fmt.Errorf("%s looks like a binary file (%s); use bash (file, xxd, or a converter) to inspect it", path, FormatSize(len(data)))
	}

	lines := splitLines(string(data))
	total := len(lines)
	if total == 0 {
		return "(empty file)", nil
	}
	start := 0
	if offset > 0 {
		start = offset - 1
	}
	if start >= total {
		return "", fmt.Errorf("offset %d is beyond the end of the file (%d lines)", offset, total)
	}
	end := total
	if limit > 0 && start+limit < total {
		end = start + limit
	}

	t := Head(strings.Join(lines[start:end], "\n"), MaxLines, MaxBytes)
	if t.FirstLineTooLong {
		return fmt.Sprintf("[Line %d is %s, more than the %s limit. Use bash: sed -n '%dp' %s | head -c %d]",
			start+1, FormatSize(len(lines[start])), FormatSize(MaxBytes), start+1, path, MaxBytes), nil
	}
	shownEnd := start + t.OutputLines
	switch {
	case t.Truncated:
		return fmt.Sprintf("%s\n\n[Showing lines %d-%d of %d. Use offset=%d to continue.]", t.Content, start+1, shownEnd, total, shownEnd+1), nil
	case shownEnd < total:
		return fmt.Sprintf("%s\n\n[%d more lines in file. Use offset=%d to continue.]", t.Content, total-shownEnd, shownEnd+1), nil
	default:
		return t.Content, nil
	}
}

func isBinary(data []byte) bool {
	head := data
	if len(head) > 8000 {
		head = head[:8000]
	}
	return bytes.IndexByte(head, 0) >= 0
}

// WriteFile creates or overwrites path, creating parent directories. An
// existing file keeps its permissions.
func WriteFile(path, content string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return "", fmt.Errorf("%s is a directory", path)
		}
		mode = info.Mode().Perm()
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		return "", err
	}
	return fmt.Sprintf("Wrote %s to %s", FormatSize(len(content)), path), nil
}

// Edit is one exact-text replacement.
type Edit struct {
	OldText string `json:"oldText"`
	NewText string `json:"newText"`
}

// EditFile applies edits to path. Every OldText must match exactly one
// region of the original file, and regions must not overlap. Edits are
// matched against the original content, not one after another. Line endings
// and a BOM are preserved.
func EditFile(path string, edits []Edit) (string, error) {
	if len(edits) == 0 {
		return "", errors.New("no edits given")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}

	content := string(data)
	bom := strings.HasPrefix(content, utf8BOM)
	content = strings.TrimPrefix(content, utf8BOM)
	crlf := strings.Contains(content, "\r\n")
	if crlf {
		content = strings.ReplaceAll(content, "\r\n", "\n")
	}

	type span struct {
		start, end int
		edit       Edit
		n          int
	}
	spans := make([]span, 0, len(edits))
	for i, e := range edits {
		old := strings.ReplaceAll(e.OldText, "\r\n", "\n")
		repl := strings.ReplaceAll(e.NewText, "\r\n", "\n")
		if old == "" {
			return "", fmt.Errorf("edit %d: oldText is empty", i+1)
		}
		switch c := strings.Count(content, old); c {
		case 0:
			return "", fmt.Errorf("edit %d: oldText not found in %s; read the file and copy the text exactly", i+1, path)
		case 1:
		default:
			return "", fmt.Errorf("edit %d: oldText matches %d places in %s; include more surrounding text to make it unique", i+1, c, path)
		}
		start := strings.Index(content, old)
		spans = append(spans, span{start: start, end: start + len(old), edit: Edit{OldText: old, NewText: repl}, n: i + 1})
	}
	sort.Slice(spans, func(a, b int) bool { return spans[a].start < spans[b].start })
	for i := 1; i < len(spans); i++ {
		if spans[i].start < spans[i-1].end {
			return "", fmt.Errorf("edits %d and %d overlap; merge them into one edit", spans[i-1].n, spans[i].n)
		}
	}

	var sb strings.Builder
	var diff strings.Builder
	prev := 0
	for _, s := range spans {
		sb.WriteString(content[prev:s.start])
		line := strings.Count(content[:s.start], "\n") + 1
		fmt.Fprintf(&diff, "@@ line %d @@\n", line)
		for _, l := range splitLines(s.edit.OldText) {
			diff.WriteString("-" + l + "\n")
		}
		for _, l := range splitLines(s.edit.NewText) {
			diff.WriteString("+" + l + "\n")
		}
		sb.WriteString(s.edit.NewText)
		prev = s.end
	}
	sb.WriteString(content[prev:])

	out := sb.String()
	if crlf {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	if bom {
		out = utf8BOM + out
	}
	if err := os.WriteFile(path, []byte(out), info.Mode().Perm()); err != nil {
		return "", err
	}
	d := Head(diff.String(), 200, 16*1024)
	summary := fmt.Sprintf("Applied %d edit(s) to %s\n\n%s", len(edits), path, d.Content)
	if d.Truncated {
		summary += "\n[diff truncated]"
	}
	return summary, nil
}
