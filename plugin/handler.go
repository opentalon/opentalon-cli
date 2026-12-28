// Package plugin implements the OpenTalon plugin.Handler for local CLI access.
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/opentalon/opentalon-cli/config"
	"github.com/opentalon/opentalon-cli/plugin/prompts"
	"github.com/opentalon/opentalon-cli/tools"
	pluginpkg "github.com/opentalon/opentalon/pkg/plugin"
)

const pluginName = "cli"

// maxAgentsFileBytes caps how much of AGENTS.md goes into the system prompt.
const maxAgentsFileBytes = 16 * 1024

// pythonSetupTimeout bounds creating the venv and installing packages.
const pythonSetupTimeout = 10 * time.Minute

// Handler implements pluginpkg.Handler, StreamingHandler (for the longer
// bidi timeout and a cancellable context), Checker and Refreshable.
type Handler struct {
	mu     sync.RWMutex
	s      config.Settings
	ws     *tools.Workspace
	runner *tools.Runner
	python *tools.PythonSetup
}

// NewHandler returns a Handler; the host calls Configure before anything else.
func NewHandler() *Handler { return &Handler{} }

// Configure implements pluginpkg.Configurable.
func (h *Handler) Configure(configJSON string) error {
	s, err := config.Load(configJSON)
	if err != nil {
		return err
	}
	ws, err := tools.NewWorkspace(s.Workdir, s.AllowedPaths, s.AllowOutsideWorkdir)
	if err != nil {
		return err
	}
	s.Workdir = ws.Root()

	envOpts := tools.EnvOptions{Base: os.Environ(), Path: s.Path, Set: s.Env}
	var python *tools.PythonSetup
	if s.Python.Enabled {
		python = tools.StartPython(tools.PythonOptions{
			UV:       s.Python.UV,
			Venv:     s.Python.Venv,
			Version:  s.Python.Version,
			Packages: s.Python.Packages,
			Dir:      s.Workdir,
			Env:      tools.BuildEnv(envOpts),
			Timeout:  pythonSetupTimeout,
		})
		envOpts.Venv = s.Python.Venv
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	h.s = s
	h.ws = ws
	h.python = python
	h.runner = &tools.Runner{
		Shell:     s.Shell,
		Dir:       s.Workdir,
		Env:       tools.BuildEnv(envOpts),
		OutputDir: s.OutputDir,
	}
	return nil
}

// Capabilities declares the actions.
func (h *Handler) Capabilities() pluginpkg.CapabilitiesMsg {
	return pluginpkg.CapabilitiesMsg{
		Name:                 pluginName,
		Description:          "Local command line: run shell commands and read, write, edit and search files in the working directory",
		SupportsCallbacks:    true,
		SystemPromptAddition: h.systemPrompt(),
		Actions: []pluginpkg.ActionMsg{
			{
				Name:             "bash",
				Description:      fmt.Sprintf("Execute a shell command in the working directory. Returns stdout and stderr combined, and the exit code. Output is cut to the last %d lines or %dKB; the full output is then saved to a file. Commands are killed at the timeout.", tools.MaxLines, tools.MaxBytes/1024),
				AlwaysInclude:    true,
				Check:            true,
				ConfirmationHint: prompts.ConfirmBash,
				Parameters: []pluginpkg.ParameterMsg{
					{Name: "command", Description: "Shell command to execute", Type: "string", Required: true},
					{Name: "timeout", Description: "Timeout in seconds (optional)", Type: "number"},
				},
			},
			{
				Name:          "read",
				Description:   fmt.Sprintf("Read a text file. Output is cut to %d lines or %dKB, whichever comes first; use offset and limit for large files and continue with offset until done.", tools.MaxLines, tools.MaxBytes/1024),
				AlwaysInclude: true,
				ReadOnly:      true,
				Check:         true,
				Parameters: []pluginpkg.ParameterMsg{
					{Name: "path", Description: "Path to the file (relative to the working directory, or absolute)", Type: "string", Required: true},
					{Name: "offset", Description: "Line number to start reading from (1-indexed)", Type: "number"},
					{Name: "limit", Description: "Maximum number of lines to read", Type: "number"},
				},
			},
			{
				Name:             "write",
				Description:      "Write content to a file. Creates the file if it does not exist and overwrites it if it does. Creates parent directories.",
				AlwaysInclude:    true,
				Check:            true,
				ConfirmationHint: prompts.ConfirmFile,
				Parameters: []pluginpkg.ParameterMsg{
					{Name: "path", Description: "Path to the file (relative to the working directory, or absolute)", Type: "string", Required: true},
					{Name: "content", Description: "Content to write to the file", Type: "string", Required: true},
				},
			},
			{
				Name:             "edit",
				Description:      "Edit a file with exact text replacement. Every edits[].oldText must match a unique, non-overlapping region of the original file. Merge changes to nearby lines into one edit, and keep oldText short.",
				AlwaysInclude:    true,
				Check:            true,
				ConfirmationHint: prompts.ConfirmFile,
				Parameters: []pluginpkg.ParameterMsg{
					{Name: "path", Description: "Path to the file (relative to the working directory, or absolute)", Type: "string", Required: true},
					{Name: "edits", Description: "One or more targeted replacements, each matched against the original file", Type: "array", Required: true, Schema: editsSchema},
				},
			},
			{
				Name:        "grep",
				Description: fmt.Sprintf("Search file contents for a regular expression. Returns matching lines as path:line: text. Skips .git, node_modules and virtualenvs. Stops at limit matches (default %d).", tools.DefaultGrepLimit),
				ReadOnly:    true,
				Check:       true,
				Parameters: []pluginpkg.ParameterMsg{
					{Name: "pattern", Description: "Regular expression (RE2 syntax) or, with literal, plain text", Type: "string", Required: true},
					{Name: "path", Description: "Directory or file to search (default: working directory)", Type: "string"},
					{Name: "glob", Description: "Only search files matching this glob, e.g. '*.py' or 'src/**/*.ts'", Type: "string"},
					{Name: "ignore_case", Description: "Case-insensitive search", Type: "boolean"},
					{Name: "literal", Description: "Treat pattern as plain text", Type: "boolean"},
					{Name: "context", Description: "Lines to show before and after each match", Type: "number"},
					{Name: "limit", Description: "Maximum number of matches", Type: "number"},
				},
			},
			{
				Name:        "find",
				Description: fmt.Sprintf("Find files by glob pattern. Returns paths relative to the working directory. A pattern without '/' matches file names; '**' matches any number of directories. Stops at limit results (default %d).", tools.DefaultFindLimit),
				ReadOnly:    true,
				Check:       true,
				Parameters: []pluginpkg.ParameterMsg{
					{Name: "pattern", Description: "Glob pattern, e.g. '*.csv', '**/*.json' or 'src/**/*_test.go'", Type: "string", Required: true},
					{Name: "path", Description: "Directory to search (default: working directory)", Type: "string"},
					{Name: "limit", Description: "Maximum number of results", Type: "number"},
				},
			},
			{
				Name:        "ls",
				Description: fmt.Sprintf("List a directory. Directories end with '/'. Includes dotfiles. Stops at limit entries (default %d).", tools.DefaultLsLimit),
				ReadOnly:    true,
				Check:       true,
				Parameters: []pluginpkg.ParameterMsg{
					{Name: "path", Description: "Directory to list (default: working directory)", Type: "string"},
					{Name: "limit", Description: "Maximum number of entries", Type: "number"},
				},
			},
		},
	}
}

var editsSchema = json.RawMessage(`{
  "type": "array",
  "description": "One or more targeted replacements, each matched against the original file",
  "minItems": 1,
  "items": {
    "type": "object",
    "properties": {
      "oldText": {"type": "string", "description": "Exact text to replace; must be unique in the original file and not overlap other edits"},
      "newText": {"type": "string", "description": "Replacement text"}
    },
    "required": ["oldText", "newText"]
  }
}`)

// RefreshCapabilities implements pluginpkg.Refreshable so an edited
// AGENTS.md reaches the system prompt.
func (h *Handler) RefreshCapabilities() pluginpkg.CapabilitiesMsg { return h.Capabilities() }

func (h *Handler) systemPrompt() string {
	h.mu.RLock()
	s := h.s
	h.mu.RUnlock()
	if s.Workdir == "" {
		return ""
	}
	out := strings.ReplaceAll(prompts.System, "{{workdir}}", s.Workdir)
	if s.Python.Enabled {
		out += strings.ReplaceAll(prompts.Python, "{{venv}}", s.Python.Venv)
	}
	if s.AgentsFile != "-" {
		if data, err := os.ReadFile(filepath.Join(s.Workdir, s.AgentsFile)); err == nil && len(data) > 0 {
			if len(data) > maxAgentsFileBytes {
				data = data[:maxAgentsFileBytes]
			}
			block := strings.ReplaceAll(prompts.Agents, "{{file}}", s.AgentsFile)
			out += strings.ReplaceAll(block, "{{content}}", strings.TrimSpace(string(data)))
		}
	}
	return out
}

// Execute serves the unary path. The host uses ExecuteWithCallbacks because
// SupportsCallbacks is set; this stays for direct callers and tests.
func (h *Handler) Execute(req pluginpkg.Request) pluginpkg.Response {
	return h.execute(context.Background(), req)
}

// ExecuteWithCallbacks implements pluginpkg.StreamingHandler. The plugin
// makes no callbacks; the bidi path gives it a context the host cancels and
// a 30 minute cap instead of the unary 30 seconds.
func (h *Handler) ExecuteWithCallbacks(ctx context.Context, req pluginpkg.Request, _ pluginpkg.HostCaller) pluginpkg.Response {
	return h.execute(ctx, req)
}

func (h *Handler) execute(ctx context.Context, req pluginpkg.Request) pluginpkg.Response {
	resp := pluginpkg.Response{CallID: req.ID}
	h.mu.RLock()
	s, ws, runner, python := h.s, h.ws, h.runner, h.python
	h.mu.RUnlock()
	if ws == nil {
		resp.Error = "plugin is not configured"
		return resp
	}
	a := args(req.Args)

	var (
		content string
		err     error
	)
	switch req.Action {
	case "bash":
		var res tools.BashResult
		res, content, err = h.bash(ctx, s, runner, python, a)
		if err == nil {
			if b, jerr := json.Marshal(res); jerr == nil {
				resp.StructuredContent = string(b)
			}
		}
	case "read":
		var path string
		if path, err = resolve(ws, a.str("path"), true); err == nil {
			var offset, limit int
			if offset, err = a.int("offset"); err == nil {
				if limit, err = a.int("limit"); err == nil {
					content, err = tools.ReadFile(path, offset, limit)
				}
			}
		}
	case "write":
		var path string
		if path, err = resolve(ws, a.str("path"), true); err == nil {
			content, err = tools.WriteFile(path, a.str("content"))
		}
	case "edit":
		var path string
		if path, err = resolve(ws, a.str("path"), true); err == nil {
			var edits []tools.Edit
			if edits, err = a.edits(); err == nil {
				content, err = tools.EditFile(path, edits)
			}
		}
	case "grep":
		content, err = grep(ws, a)
	case "find":
		var root string
		var limit int
		if root, err = resolve(ws, a.str("path"), false); err == nil {
			if limit, err = a.int("limit"); err == nil {
				content, err = tools.Find(root, a.str("pattern"), limit, ws.Rel)
			}
		}
	case "ls":
		var dir string
		var limit int
		if dir, err = resolve(ws, a.str("path"), false); err == nil {
			if limit, err = a.int("limit"); err == nil {
				content, err = tools.Ls(dir, limit)
			}
		}
	default:
		err = fmt.Errorf("unknown action %q", req.Action)
	}
	if err != nil {
		resp.Error = err.Error()
		return resp
	}
	resp.Content = content
	return resp
}

func (h *Handler) bash(ctx context.Context, s config.Settings, runner *tools.Runner, python *tools.PythonSetup, a args) (tools.BashResult, string, error) {
	command := a.str("command")
	if err := checkCommand(s, command); err != nil {
		return tools.BashResult{}, "", err
	}
	timeout := s.DefaultTimeout
	if secs, err := a.float("timeout"); err != nil {
		return tools.BashResult{}, "", err
	} else if secs < 0 {
		return tools.BashResult{}, "", errors.New("timeout must be positive")
	} else if secs > 0 {
		timeout = time.Duration(secs * float64(time.Second))
	}
	if timeout > s.MaxTimeout {
		timeout = s.MaxTimeout
	}

	var notice string
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	err := python.Wait(waitCtx)
	cancel()
	if err != nil {
		notice = "[" + err.Error() + "]\n\n"
	}

	res, err := runner.Run(ctx, command, timeout)
	if err != nil {
		return tools.BashResult{}, "", err
	}
	return res, notice + res.Text(), nil
}

func grep(ws *tools.Workspace, a args) (string, error) {
	root, err := resolve(ws, a.str("path"), false)
	if err != nil {
		return "", err
	}
	o := tools.GrepOptions{Pattern: a.str("pattern"), Glob: a.str("glob")}
	if o.IgnoreCase, err = a.bool("ignore_case"); err != nil {
		return "", err
	}
	if o.Literal, err = a.bool("literal"); err != nil {
		return "", err
	}
	if o.Context, err = a.int("context"); err != nil {
		return "", err
	}
	if o.Limit, err = a.int("limit"); err != nil {
		return "", err
	}
	return tools.Grep(root, o, ws.Rel)
}

// Check implements pluginpkg.Checker: it refuses a call the plugin would
// refuse anyway, before the host asks the user to confirm it.
func (h *Handler) Check(_ context.Context, req pluginpkg.Request) pluginpkg.CheckResult {
	h.mu.RLock()
	s, ws := h.s, h.ws
	h.mu.RUnlock()
	if ws == nil {
		return pluginpkg.CheckResult{}
	}
	a := args(req.Args)
	refuse := func(kind string, err error) pluginpkg.CheckResult {
		return pluginpkg.CheckResult{Verdict: pluginpkg.CheckRefused, Kind: kind, Message: err.Error()}
	}
	switch req.Action {
	case "bash":
		if err := checkCommand(s, a.str("command")); err != nil {
			return refuse("forbidden", err)
		}
	case "read", "write", "edit":
		if _, err := resolve(ws, a.str("path"), true); err != nil {
			return refuse(errorKind(err), err)
		}
		if req.Action == "edit" {
			if _, err := a.edits(); err != nil {
				return refuse("invalid_argument", err)
			}
		}
	case "grep", "find", "ls":
		if _, err := resolve(ws, a.str("path"), false); err != nil {
			return refuse(errorKind(err), err)
		}
	default:
		return refuse("invalid_argument", fmt.Errorf("unknown action %q", req.Action))
	}
	return pluginpkg.CheckResult{Verdict: pluginpkg.CheckPassed}
}

func errorKind(err error) string {
	if errors.Is(err, tools.ErrOutsideWorkspace) {
		return "forbidden"
	}
	return "invalid_argument"
}

func checkCommand(s config.Settings, command string) error {
	if strings.TrimSpace(command) == "" {
		return errors.New("command is required")
	}
	for _, re := range s.Deny {
		if re.MatchString(command) {
			return fmt.Errorf("command refused: it matches the deny pattern %q", re.String())
		}
	}
	return nil
}

func resolve(ws *tools.Workspace, path string, required bool) (string, error) {
	if required && strings.TrimSpace(path) == "" {
		return "", errors.New("path is required")
	}
	return ws.Resolve(path)
}

// args reads tool arguments, which the host delivers as strings (non-string
// values as JSON).
type args map[string]string

func (a args) str(k string) string { return a[k] }

func (a args) float(k string) (float64, error) {
	v := strings.TrimSpace(a[k])
	if v == "" || v == "null" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a number, got %q", k, v)
	}
	return f, nil
}

func (a args) int(k string) (int, error) {
	f, err := a.float(k)
	if err != nil {
		return 0, err
	}
	if f < 0 {
		return 0, fmt.Errorf("%s must not be negative", k)
	}
	return int(f), nil
}

func (a args) bool(k string) (bool, error) {
	v := strings.TrimSpace(a[k])
	if v == "" || v == "null" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false, got %q", k, v)
	}
	return b, nil
}

// edits accepts edits as a JSON array, or a single oldText/newText pair.
func (a args) edits() ([]tools.Edit, error) {
	if raw := strings.TrimSpace(a["edits"]); raw != "" {
		var edits []tools.Edit
		if err := json.Unmarshal([]byte(raw), &edits); err != nil {
			return nil, fmt.Errorf("edits must be an array of {oldText, newText}: %w", err)
		}
		if len(edits) == 0 {
			return nil, errors.New("edits is empty")
		}
		return edits, nil
	}
	if old, ok := a["oldText"]; ok {
		return []tools.Edit{{OldText: old, NewText: a["newText"]}}, nil
	}
	return nil, errors.New("edits is required")
}
