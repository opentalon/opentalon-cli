package tools

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Defaults for the search tools.
const (
	DefaultGrepLimit = 100
	DefaultFindLimit = 1000
	DefaultLsLimit   = 500
	maxGrepFileSize  = 4 * 1024 * 1024
)

// skipDirs are never descended into by grep and find.
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, ".venv": true, "venv": true,
	"__pycache__": true, ".opentalon-cli": true, ".mypy_cache": true,
	".pytest_cache": true, ".tox": true, ".idea": true,
}

var errLimit = errors.New("limit reached")

// GrepOptions configures Grep.
type GrepOptions struct {
	Pattern    string
	Glob       string
	IgnoreCase bool
	Literal    bool
	Context    int
	Limit      int
}

// Grep searches files under root (a file or directory) for lines matching
// the pattern. Paths are shown relative to rel.
func Grep(root string, o GrepOptions, rel func(string) string) (string, error) {
	if o.Pattern == "" {
		return "", errors.New("pattern is empty")
	}
	expr := o.Pattern
	if o.Literal {
		expr = regexp.QuoteMeta(expr)
	}
	if o.IgnoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return "", fmt.Errorf("invalid pattern: %w", err)
	}
	if o.Limit <= 0 {
		o.Limit = DefaultGrepLimit
	}

	var sb strings.Builder
	matches := 0
	err = walkFiles(root, func(p, relToRoot string) error {
		if o.Glob != "" && !matchGlob(o.Glob, relToRoot) {
			return nil
		}
		lines, ok := readTextLines(p)
		if !ok {
			return nil
		}
		lastPrinted := -1
		for i, line := range lines {
			if !re.MatchString(line) {
				continue
			}
			from := max(i-o.Context, lastPrinted+1)
			if lastPrinted >= 0 && from > lastPrinted+1 && o.Context > 0 {
				sb.WriteString("--\n")
			}
			to := min(i+o.Context, len(lines)-1)
			for j := from; j <= to; j++ {
				sep := "-"
				if j == i {
					sep = ":"
				}
				fmt.Fprintf(&sb, "%s%s%d%s %s\n", rel(p), sep, j+1, sep, shortenLine(lines[j]))
			}
			lastPrinted = to
			matches++
			if matches >= o.Limit {
				return errLimit
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errLimit) {
		return "", err
	}
	if matches == 0 {
		return "No matches found.", nil
	}
	return finish(sb.String(), errors.Is(err, errLimit), fmt.Sprintf("%d matches", o.Limit)), nil
}

// Find lists files under root whose path relative to root matches glob.
// A glob without a slash matches against the file name only.
func Find(root, glob string, limit int, rel func(string) string) (string, error) {
	if glob == "" {
		return "", errors.New("pattern is empty")
	}
	if limit <= 0 {
		limit = DefaultFindLimit
	}
	var found []string
	err := walkFiles(root, func(p, relToRoot string) error {
		if matchGlob(glob, relToRoot) {
			found = append(found, rel(p))
			if len(found) >= limit {
				return errLimit
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errLimit) {
		return "", err
	}
	if len(found) == 0 {
		return "No files found.", nil
	}
	sort.Strings(found)
	return finish(strings.Join(found, "\n")+"\n", errors.Is(err, errLimit), fmt.Sprintf("%d results", limit)), nil
}

// Ls lists a directory, directories suffixed with "/". Dotfiles included.
func Ls(dir string, limit int) (string, error) {
	if limit <= 0 {
		limit = DefaultLsLimit
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return "(empty directory)", nil
	}
	var sb strings.Builder
	for i, e := range entries {
		if i >= limit {
			break
		}
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		sb.WriteString(name + "\n")
	}
	return finish(sb.String(), len(entries) > limit, fmt.Sprintf("%d of %d entries", limit, len(entries))), nil
}

func finish(s string, hitLimit bool, limitNote string) string {
	t := Head(s, MaxLines, MaxBytes)
	out := t.Content
	switch {
	case hitLimit:
		out += fmt.Sprintf("\n[Stopped at %s. Narrow the search or raise limit.]", limitNote)
	case t.Truncated:
		out += fmt.Sprintf("\n[Output truncated to %d lines. Narrow the search.]", t.OutputLines)
	}
	return strings.TrimRight(out, "\n")
}

// walkFiles calls fn for every regular file under root, skipping noise
// directories. root may be a single file.
func walkFiles(root string, fn func(p, relToRoot string) error) error {
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fn(root, filepath.Base(root))
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			return nil // unreadable entries are skipped
		}
		if d.IsDir() {
			if p != root && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		r, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		return fn(p, filepath.ToSlash(r))
	})
}

func readTextLines(p string) ([]string, bool) {
	info, err := os.Stat(p)
	if err != nil || info.Size() > maxGrepFileSize {
		return nil, false
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), maxGrepFileSize)
	for sc.Scan() {
		line := sc.Text()
		if strings.IndexByte(line, 0) >= 0 {
			return nil, false
		}
		lines = append(lines, line)
	}
	return lines, sc.Err() == nil
}

// matchGlob matches a slash-separated relative path against a glob that
// supports ** for any number of directories. A glob without a slash is
// matched against the base name.
func matchGlob(glob, rel string) bool {
	if !strings.Contains(glob, "/") {
		ok, _ := path.Match(glob, path.Base(rel))
		return ok
	}
	return matchSegments(strings.Split(glob, "/"), strings.Split(rel, "/"))
}

func matchSegments(g, p []string) bool {
	for len(g) > 0 {
		if g[0] == "**" {
			for i := 0; i <= len(p); i++ {
				if matchSegments(g[1:], p[i:]) {
					return true
				}
			}
			return false
		}
		if len(p) == 0 {
			return false
		}
		if ok, _ := path.Match(g[0], p[0]); !ok {
			return false
		}
		g, p = g[1:], p[1:]
	}
	return len(p) == 0
}
