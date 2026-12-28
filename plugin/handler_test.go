package plugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pluginpkg "github.com/opentalon/opentalon/pkg/plugin"
)

func configured(t *testing.T, extra map[string]any) (*Handler, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := map[string]any{"workdir": dir, "shell": "/bin/sh"}
	for k, v := range extra {
		cfg[k] = v
	}
	b, _ := json.Marshal(cfg)
	h := NewHandler()
	if err := h.Configure(string(b)); err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(dir)
	return h, real
}

func call(h *Handler, action string, args map[string]string) pluginpkg.Response {
	return h.ExecuteWithCallbacks(context.Background(), pluginpkg.Request{ID: "1", Action: action, Args: args}, nil)
}

func TestCapabilities(t *testing.T) {
	h, dir := configured(t, nil)
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("Always answer in German."), 0o644); err != nil {
		t.Fatal(err)
	}
	caps := h.RefreshCapabilities()
	if caps.Name != "cli" || !caps.SupportsCallbacks {
		t.Fatalf("caps: %+v", caps)
	}
	if !strings.Contains(caps.SystemPromptAddition, dir) || !strings.Contains(caps.SystemPromptAddition, "Always answer in German.") {
		t.Fatalf("system prompt:\n%s", caps.SystemPromptAddition)
	}
	readOnly := map[string]bool{}
	for _, a := range caps.Actions {
		readOnly[a.Name] = a.ReadOnly
		for _, p := range a.Parameters {
			if p.Schema != nil && !json.Valid(p.Schema) {
				t.Errorf("%s.%s: invalid schema", a.Name, p.Name)
			}
		}
	}
	want := map[string]bool{"bash": false, "write": false, "edit": false, "read": true, "grep": true, "find": true, "ls": true}
	for name, ro := range want {
		if got, ok := readOnly[name]; !ok || got != ro {
			t.Errorf("action %s: read_only=%v present=%v, want read_only=%v", name, got, ok, ro)
		}
	}
}

func TestWriteEditReadFlow(t *testing.T) {
	h, dir := configured(t, nil)

	if r := call(h, "write", map[string]string{"path": "notes/a.md", "content": "hello world\n"}); r.Error != "" {
		t.Fatal(r.Error)
	}
	edits := `[{"oldText":"world","newText":"talon"}]`
	if r := call(h, "edit", map[string]string{"path": "notes/a.md", "edits": edits}); r.Error != "" {
		t.Fatal(r.Error)
	}
	r := call(h, "read", map[string]string{"path": filepath.Join(dir, "notes", "a.md")})
	if r.Error != "" || r.Content != "hello talon" {
		t.Fatalf("read: %+v", r)
	}
	if r := call(h, "find", map[string]string{"pattern": "*.md"}); r.Content != "notes/a.md" {
		t.Fatalf("find: %+v", r)
	}
	if r := call(h, "grep", map[string]string{"pattern": "talon", "literal": "true"}); !strings.Contains(r.Content, "notes/a.md:1: hello talon") {
		t.Fatalf("grep: %+v", r)
	}
	if r := call(h, "ls", nil); r.Content != "notes/" {
		t.Fatalf("ls: %+v", r)
	}
}

func TestBash(t *testing.T) {
	h, dir := configured(t, map[string]any{"env": map[string]string{"GREETING": "hi"}})
	r := call(h, "bash", map[string]string{"command": "echo $GREETING; pwd", "timeout": "5"})
	if r.Error != "" || !strings.Contains(r.Content, "hi\n"+dir) {
		t.Fatalf("bash: %+v", r)
	}
	var sc struct {
		ExitCode int `json:"exit_code"`
	}
	if err := json.Unmarshal([]byte(r.StructuredContent), &sc); err != nil || sc.ExitCode != 0 {
		t.Fatalf("structured: %v %s", err, r.StructuredContent)
	}
	if r := call(h, "bash", map[string]string{"command": "sudo rm -rf /tmp/x"}); !strings.Contains(r.Error, "deny pattern") {
		t.Fatalf("deny: %+v", r)
	}
}

func TestPathJail(t *testing.T) {
	h, _ := configured(t, nil)
	if r := call(h, "read", map[string]string{"path": "/etc/hosts"}); !strings.Contains(r.Error, "outside the workdir") {
		t.Fatalf("read outside: %+v", r)
	}
	if r := call(h, "write", map[string]string{"path": "../x", "content": "x"}); !strings.Contains(r.Error, "outside the workdir") {
		t.Fatalf("write outside: %+v", r)
	}
}

func TestCheck(t *testing.T) {
	h, _ := configured(t, map[string]any{"deny_patterns": []string{`\bgit\s+push\b`}})
	check := func(action string, args map[string]string) pluginpkg.CheckResult {
		return h.Check(context.Background(), pluginpkg.Request{Action: action, Args: args})
	}
	if c := check("bash", map[string]string{"command": "git push origin master"}); c.Verdict != pluginpkg.CheckRefused || c.Kind != "forbidden" {
		t.Fatalf("custom deny: %+v", c)
	}
	// Custom patterns replace the defaults.
	if c := check("bash", map[string]string{"command": "sudo true"}); c.Verdict != pluginpkg.CheckPassed {
		t.Fatalf("defaults replaced: %+v", c)
	}
	if c := check("write", map[string]string{"path": "/etc/passwd"}); c.Verdict != pluginpkg.CheckRefused || c.Kind != "forbidden" {
		t.Fatalf("write outside: %+v", c)
	}
	if c := check("edit", map[string]string{"path": "a.txt", "edits": "nope"}); c.Verdict != pluginpkg.CheckRefused || c.Kind != "invalid_argument" {
		t.Fatalf("bad edits: %+v", c)
	}
	if c := check("write", map[string]string{"path": "ok.txt"}); c.Verdict != pluginpkg.CheckPassed {
		t.Fatalf("ok: %+v", c)
	}
}

func TestBadConfig(t *testing.T) {
	for _, cfg := range []string{`{"max_timeout":"soon"}`, `{"deny_patterns":["("]}`, `not json`} {
		if err := NewHandler().Configure(cfg); err == nil {
			t.Errorf("config %s: expected error", cfg)
		}
	}
}
