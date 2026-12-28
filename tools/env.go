package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// pythonVars point a shell at a particular Python install; they are dropped
// from the inherited environment so commands do not run inside whatever
// virtualenv or conda env OpenTalon itself was started from.
var pythonVars = []string{"VIRTUAL_ENV", "CONDA_PREFIX", "CONDA_DEFAULT_ENV", "PYTHONHOME", "PYTHONPATH"}

// EnvOptions describes the environment commands run with.
type EnvOptions struct {
	Base []string          // usually os.Environ()
	Path []string          // replaces PATH when non-empty
	Venv string            // virtualenv to activate, "" for none
	Set  map[string]string // applied last
}

// BuildEnv returns the environment for commands as KEY=VALUE pairs.
func BuildEnv(o EnvOptions) []string {
	vars := map[string]string{}
	var order []string
	set := func(k, v string) {
		if _, ok := vars[k]; !ok {
			order = append(order, k)
		}
		vars[k] = v
	}
	for _, kv := range o.Base {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			set(k, v)
		}
	}

	inheritedVenv := vars["VIRTUAL_ENV"]
	for _, k := range pythonVars {
		delete(vars, k)
	}

	var pathList []string
	if len(o.Path) > 0 {
		pathList = o.Path
	} else {
		for _, p := range filepath.SplitList(vars["PATH"]) {
			if inheritedVenv != "" && p == filepath.Join(inheritedVenv, "bin") {
				continue
			}
			pathList = append(pathList, p)
		}
	}
	if o.Venv != "" {
		pathList = append([]string{filepath.Join(o.Venv, "bin")}, pathList...)
		set("VIRTUAL_ENV", o.Venv)
		// uv pip install targets the active venv through this variable.
		set("UV_PYTHON", filepath.Join(o.Venv, "bin", "python"))
	}
	set("PATH", strings.Join(pathList, string(os.PathListSeparator)))
	for k, v := range o.Set {
		set(k, v)
	}

	out := make([]string, 0, len(order))
	for _, k := range order {
		if v, ok := vars[k]; ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// LookPath finds a binary on the PATH of env.
func LookPath(name string, env []string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	for _, kv := range env {
		if p, ok := strings.CutPrefix(kv, "PATH="); ok {
			for _, dir := range filepath.SplitList(p) {
				candidate := filepath.Join(dir, name)
				if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
					return candidate, nil
				}
			}
		}
	}
	return "", fmt.Errorf("%s not found on PATH", name)
}

// PythonSetup creates a uv virtualenv and installs packages into it in the
// background, so that plugin startup stays fast. Commands wait for it.
type PythonSetup struct {
	done chan struct{}
	once sync.Once
	err  error
	log  string
}

// PythonOptions configures StartPython.
type PythonOptions struct {
	UV       string
	Venv     string
	Version  string
	Packages []string
	Dir      string
	Env      []string // environment without the venv activated
	Timeout  time.Duration
}

// StartPython begins setting up the venv and returns at once.
func StartPython(o PythonOptions) *PythonSetup {
	s := &PythonSetup{done: make(chan struct{})}
	go func() {
		defer close(s.done)
		s.log, s.err = setupPython(o)
	}()
	return s
}

// Wait blocks until setup finished or ctx is done. It returns the setup
// error, if any, only once; later calls return nil so a broken setup does
// not fail every command.
func (s *PythonSetup) Wait(ctx context.Context) error {
	if s == nil {
		return nil
	}
	select {
	case <-s.done:
	case <-ctx.Done():
		return fmt.Errorf("python environment is still being set up: %w", ctx.Err())
	}
	var err error
	s.once.Do(func() {
		if s.err != nil {
			err = fmt.Errorf("python environment setup failed: %w\n%s", s.err, strings.TrimSpace(s.log))
		}
	})
	return err
}

func setupPython(o PythonOptions) (string, error) {
	uv := o.UV
	if uv == "" {
		uv = "uv"
	}
	uv, err := LookPath(uv, o.Env)
	if err != nil {
		return "", fmt.Errorf("uv is required for python support (brew install uv): %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.Timeout)
	defer cancel()

	var log strings.Builder
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, uv, args...)
		cmd.Dir = o.Dir
		cmd.Env = o.Env
		out, err := cmd.CombinedOutput()
		log.Write(out)
		if err != nil {
			return fmt.Errorf("uv %s: %w", strings.Join(args, " "), err)
		}
		return nil
	}

	python := filepath.Join(o.Venv, "bin", "python")
	if _, err := os.Stat(python); err != nil {
		args := []string{"venv", o.Venv}
		if o.Version != "" {
			args = append(args, "--python", o.Version)
		}
		if err := run(args...); err != nil {
			return log.String(), err
		}
	}
	if len(o.Packages) > 0 {
		args := append([]string{"pip", "install", "--python", python}, o.Packages...)
		if err := run(args...); err != nil {
			return log.String(), err
		}
	}
	return log.String(), nil
}
