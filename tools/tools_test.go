package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newWS(t *testing.T) *Workspace {
	t.Helper()
	ws, err := NewWorkspace(t.TempDir(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestWorkspaceResolve(t *testing.T) {
	ws := newWS(t)
	outside := t.TempDir()

	if got, err := ws.Resolve("a/b.txt"); err != nil || got != filepath.Join(ws.Root(), "a", "b.txt") {
		t.Fatalf("relative path: got %q, %v", got, err)
	}
	if _, err := ws.Resolve("../escape.txt"); !errors.Is(err, ErrOutsideWorkspace) {
		t.Fatalf("dot-dot escape: got %v", err)
	}
	if _, err := ws.Resolve(filepath.Join(outside, "x")); !errors.Is(err, ErrOutsideWorkspace) {
		t.Fatalf("absolute outside: got %v", err)
	}

	// A symlink inside the workdir that points outside must not be followed,
	// also for a file that does not exist yet.
	if err := os.Symlink(outside, filepath.Join(ws.Root(), "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Resolve("link/new.txt"); !errors.Is(err, ErrOutsideWorkspace) {
		t.Fatalf("symlink escape: got %v", err)
	}

	allowed, err := NewWorkspace(ws.Root(), []string{outside}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := allowed.Resolve(filepath.Join(outside, "x")); err != nil {
		t.Fatalf("allowed path: %v", err)
	}
	open, err := NewWorkspace(ws.Root(), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open.Resolve("/etc/hosts"); err != nil {
		t.Fatalf("allow outside: %v", err)
	}
}

func TestHeadAndTail(t *testing.T) {
	var lines []string
	for i := 1; i <= 10; i++ {
		lines = append(lines, strings.Repeat("x", 9)) // 10 bytes with newline
	}
	s := strings.Join(lines, "\n")

	h := Head(s, 3, 1000)
	if !h.Truncated || h.OutputLines != 3 || h.TotalLines != 10 {
		t.Fatalf("head by lines: %+v", h)
	}
	h = Head(s, 100, 25)
	if h.OutputLines != 2 {
		t.Fatalf("head by bytes: %+v", h)
	}
	if h := Head("short", 10, 100); h.Truncated || h.Content != "short" {
		t.Fatalf("head untouched: %+v", h)
	}
	if h := Head(strings.Repeat("y", 50), 10, 10); !h.FirstLineTooLong {
		t.Fatalf("head long first line: %+v", h)
	}

	tl := Tail("a\nb\nc\nd", 2, 1000)
	if tl.Content != "c\nd" || !tl.Truncated {
		t.Fatalf("tail: %+v", tl)
	}
	if tl := Tail(strings.Repeat("z", 30)+"END", 10, 5); tl.Content != "zzEND" {
		t.Fatalf("tail long line: %q", tl.Content)
	}
}

func runner(t *testing.T, ws *Workspace) *Runner {
	return &Runner{
		Shell:     "/bin/sh",
		Dir:       ws.Root(),
		Env:       BuildEnv(EnvOptions{Base: os.Environ()}),
		OutputDir: filepath.Join(ws.Root(), ".opentalon-cli", "output"),
	}
}

func TestBashRun(t *testing.T) {
	ws := newWS(t)
	r := runner(t, ws)

	res, err := r.Run(context.Background(), "pwd; echo err >&2; exit 3", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 || !strings.Contains(res.Output, ws.Root()) || !strings.Contains(res.Output, "err") {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(res.Text(), "[exit code 3,") {
		t.Fatalf("text: %s", res.Text())
	}
}

func TestBashTimeoutKillsProcessGroup(t *testing.T) {
	ws := newWS(t)
	r := runner(t, ws)
	marker := filepath.Join(ws.Root(), "marker")

	start := time.Now()
	res, err := r.Run(context.Background(), "(sleep 2; touch "+marker+") & sleep 30", 300*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut || time.Since(start) > 5*time.Second {
		t.Fatalf("expected a timeout, got %+v after %s", res, time.Since(start))
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("background child survived the timeout")
	}
}

func TestBashCancel(t *testing.T) {
	ws := newWS(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	if _, err := runner(t, ws).Run(ctx, "sleep 30", time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestBashTruncationSavesFullOutput(t *testing.T) {
	ws := newWS(t)
	res, err := runner(t, ws).Run(context.Background(), "seq 1 5000", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || res.FullOutputPath == "" {
		t.Fatalf("expected truncation: %+v", res)
	}
	if !strings.HasSuffix(res.Output, "5000") || strings.HasPrefix(res.Output, "1\n") {
		t.Fatal("tail should keep the end of the output")
	}
	full, err := os.ReadFile(res.FullOutputPath)
	if err != nil || !strings.HasPrefix(string(full), "1\n2\n") {
		t.Fatalf("full output: %v", err)
	}
}

func TestReadFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	var b strings.Builder
	for i := 1; i <= 3000; i++ {
		b.WriteString("line\n")
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := ReadFile(p, 0, 0)
	if err != nil || !strings.Contains(out, "[Showing lines 1-2000 of 3000. Use offset=2001 to continue.]") {
		t.Fatalf("default read: %v\n%s", err, out[len(out)-100:])
	}
	out, err = ReadFile(p, 2990, 5)
	if err != nil || !strings.Contains(out, "Use offset=2995") {
		t.Fatalf("offset read: %v %q", err, out)
	}
	if _, err := ReadFile(p, 4000, 0); err == nil {
		t.Fatal("offset past end should fail")
	}
	bin := filepath.Join(dir, "b.bin")
	_ = os.WriteFile(bin, []byte{1, 0, 2}, 0o644)
	if _, err := ReadFile(bin, 0, 0); err == nil {
		t.Fatal("binary should fail")
	}
}

func TestWriteFileCreatesParents(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a", "b", "c.txt")
	if _, err := WriteFile(p, "hi"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(p); string(data) != "hi" {
		t.Fatalf("got %q", data)
	}
}

func TestEditFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "e.txt")
	write := func(s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("alpha\nbeta\ngamma\n")
	if _, err := EditFile(p, []Edit{{"alpha", "ALPHA"}, {"gamma", "GAMMA"}}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(p); string(data) != "ALPHA\nbeta\nGAMMA\n" {
		t.Fatalf("got %q", data)
	}
	if info, _ := os.Stat(p); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode changed to %v", info.Mode().Perm())
	}

	write("x\nx\n")
	if _, err := EditFile(p, []Edit{{"x", "y"}}); err == nil || !strings.Contains(err.Error(), "matches 2 places") {
		t.Fatalf("ambiguous: %v", err)
	}
	write("abcdef")
	if _, err := EditFile(p, []Edit{{"abcd", "1"}, {"cdef", "2"}}); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("overlap: %v", err)
	}
	if _, err := EditFile(p, []Edit{{"nope", "1"}}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing: %v", err)
	}

	write("\uFEFFone\r\ntwo\r\n")
	if _, err := EditFile(p, []Edit{{"one\ntwo", "1\n2"}}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(p); string(data) != "\uFEFF1\r\n2\r\n" {
		t.Fatalf("crlf/bom not preserved: %q", data)
	}
}

func TestMatchGlob(t *testing.T) {
	cases := []struct {
		glob, path string
		want       bool
	}{
		{"*.go", "a/b/c.go", true},
		{"*.go", "a/b/c.py", false},
		{"**/*.json", "x.json", true},
		{"**/*.json", "a/b/x.json", true},
		{"src/**/*_test.go", "src/a/b/x_test.go", true},
		{"src/**/*_test.go", "lib/x_test.go", false},
		{"src/*.ts", "src/a/x.ts", false},
	}
	for _, c := range cases {
		if got := matchGlob(c.glob, c.path); got != c.want {
			t.Errorf("matchGlob(%q, %q) = %v, want %v", c.glob, c.path, got, c.want)
		}
	}
}

func TestGrepFindLs(t *testing.T) {
	ws := newWS(t)
	root := ws.Root()
	files := map[string]string{
		"a.py":                "import os\nprint('Hello')\n",
		"sub/b.py":            "x = 1\nhello = 2\n",
		"sub/c.txt":           "hello text\n",
		"node_modules/n.py":   "hello\n",
		".venv/lib/site.py":   "hello\n",
		"sub/deep/report.csv": "a,b\n",
	}
	for name, content := range files {
		p := filepath.Join(root, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	out, err := Grep(root, GrepOptions{Pattern: "hello", IgnoreCase: true, Glob: "*.py"}, ws.Rel)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.py:2: print('Hello')") || !strings.Contains(out, "sub/b.py:2: hello = 2") {
		t.Fatalf("grep:\n%s", out)
	}
	if strings.Contains(out, "node_modules") || strings.Contains(out, ".venv") || strings.Contains(out, "c.txt") {
		t.Fatalf("grep should skip noise dirs and other globs:\n%s", out)
	}
	if out, _ := Grep(root, GrepOptions{Pattern: "hello", Limit: 1}, ws.Rel); !strings.Contains(out, "Stopped at 1 matches") {
		t.Fatalf("grep limit:\n%s", out)
	}

	out, err = Find(root, "**/*.csv", 0, ws.Rel)
	if err != nil || out != "sub/deep/report.csv" {
		t.Fatalf("find: %v %q", err, out)
	}

	out, err = Ls(filepath.Join(root, "sub"), 0)
	if err != nil || out != "b.py\nc.txt\ndeep/" {
		t.Fatalf("ls: %v %q", err, out)
	}
}

func TestBuildEnv(t *testing.T) {
	env := BuildEnv(EnvOptions{
		Base: []string{"PATH=/old/venv/bin:/usr/bin", "VIRTUAL_ENV=/old/venv", "HOME=/h"},
		Venv: "/work/.venv",
		Set:  map[string]string{"FOO": "bar"},
	})
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	if got["PATH"] != "/work/.venv/bin:/usr/bin" {
		t.Errorf("PATH = %q", got["PATH"])
	}
	if got["VIRTUAL_ENV"] != "/work/.venv" || got["FOO"] != "bar" || got["HOME"] != "/h" {
		t.Errorf("env = %v", got)
	}

	env = BuildEnv(EnvOptions{Base: []string{"PATH=/x", "CONDA_PREFIX=/c"}, Path: []string{"/a", "/b"}})
	if strings.Join(env, " ") != "PATH=/a:/b" {
		t.Errorf("env = %v", env)
	}
}

func TestPythonSetup(t *testing.T) {
	env := BuildEnv(EnvOptions{Base: os.Environ()})
	if _, err := LookPath("uv", env); err != nil {
		t.Skip("uv not installed")
	}
	dir := t.TempDir()
	venv := filepath.Join(dir, ".venv")
	s := StartPython(PythonOptions{Venv: venv, Dir: dir, Env: env, Timeout: 2 * time.Minute})
	if err := s.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Shell: "/bin/sh", Dir: dir, Env: BuildEnv(EnvOptions{Base: os.Environ(), Venv: venv})}
	res, err := r.Run(context.Background(), `python -c 'import sys; print(sys.prefix)'`, 30*time.Second)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("%v %+v", err, res)
	}
	real, _ := filepath.EvalSymlinks(venv)
	if got := strings.TrimSpace(res.Output); got != venv && got != real {
		t.Fatalf("python runs outside the venv: %s", got)
	}
}
