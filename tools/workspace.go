// Package tools implements the pi-style CLI tools: bash, read, write, edit,
// grep, find and ls. It knows nothing about the plugin protocol.
package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrOutsideWorkspace is returned for a path the workspace does not allow.
var ErrOutsideWorkspace = errors.New("path is outside the workdir")

// Workspace resolves tool paths against a root directory and keeps them
// inside it (or inside one of the allowed paths).
type Workspace struct {
	root         string
	allowed      []string
	allowOutside bool
}

// NewWorkspace creates root when it is missing. Root and allowed paths are
// resolved through symlinks so that later containment checks compare real
// paths (on macOS /var is a symlink to /private/var).
func NewWorkspace(root string, allowed []string, allowOutside bool) (*Workspace, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("create workdir: %w", err)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("resolve workdir: %w", err)
	}
	w := &Workspace{root: real, allowOutside: allowOutside}
	for _, a := range allowed {
		r, err := realPath(a)
		if err != nil {
			return nil, fmt.Errorf("resolve allowed path %q: %w", a, err)
		}
		w.allowed = append(w.allowed, r)
	}
	return w, nil
}

// Root is the resolved workdir.
func (w *Workspace) Root() string { return w.root }

// Resolve turns a tool path into an absolute, symlink-resolved path and
// checks that the workspace allows it. The path need not exist.
func (w *Workspace) Resolve(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		p = "."
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(w.root, p)
	}
	real, err := realPath(p)
	if err != nil {
		return "", err
	}
	if w.allowOutside || within(real, w.root) {
		return real, nil
	}
	for _, a := range w.allowed {
		if within(real, a) {
			return real, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrOutsideWorkspace, p)
}

// Rel renders an absolute path relative to the workdir when it is inside it.
func (w *Workspace) Rel(abs string) string {
	if within(abs, w.root) {
		if rel, err := filepath.Rel(w.root, abs); err == nil {
			return rel
		}
	}
	return abs
}

// realPath resolves symlinks in the longest existing prefix of p and joins
// the rest, so a symlink inside the workdir that points outside it is seen
// for what it is even when the final file does not exist yet.
func realPath(p string) (string, error) {
	p = filepath.Clean(p)
	var rest []string
	cur := p
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			parts := append([]string{real}, reverse(rest)...)
			return filepath.Join(parts...), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p, nil
		}
		rest = append(rest, filepath.Base(cur))
		cur = parent
	}
}

func reverse(s []string) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[len(s)-1-i] = v
	}
	return out
}

func within(p, dir string) bool {
	if p == dir {
		return true
	}
	return strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}
