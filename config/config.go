// Package config parses the plugins.<name>.config block the OpenTalon host
// delivers to the plugin.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	DefaultShell          = "/bin/bash"
	DefaultTimeout        = 2 * time.Minute
	DefaultMaxTimeout     = 25 * time.Minute // stays under the host's 30 minute cap for bidi calls
	DefaultWorkdirName    = "opentalon-work"
	DefaultVenvName       = ".venv"
	stateDirName          = ".opentalon-cli"
	outputDirName         = "output"
	defaultAgentsFileName = "AGENTS.md"
)

// DefaultDenyPatterns are refused for bash unless deny_patterns is set.
var DefaultDenyPatterns = []string{
	`\bsudo\b`,
	`\brm\s+-[a-zA-Z]*[rR][a-zA-Z]*\s+(/|~|\$HOME)/?(\s|$)`,
	`\bmkfs(\.\w+)?\b`,
	`\bdd\b.*\bof=/dev/`,
	`:\(\)\s*\{.*\};\s*:`,
	`\b(shutdown|reboot|halt|poweroff)\b`,
}

// Config is the plugin configuration as written in config.yaml.
type Config struct {
	// Workdir is the directory commands run in and relative paths resolve
	// against. Default: ~/opentalon-work.
	Workdir string `json:"workdir"`
	// AllowOutsideWorkdir lets file tools touch any path on the machine.
	AllowOutsideWorkdir bool `json:"allow_outside_workdir"`
	// AllowedPaths are extra directories file tools may touch.
	AllowedPaths []string `json:"allowed_paths"`
	// Shell runs bash commands as `<shell> -c <command>`. Default: /bin/bash.
	Shell string `json:"shell"`
	// DefaultTimeout applies when a bash call names none, e.g. "2m".
	DefaultTimeout string `json:"default_timeout"`
	// MaxTimeout caps any bash call, e.g. "25m".
	MaxTimeout string `json:"max_timeout"`
	// Path replaces the inherited PATH when set.
	Path []string `json:"path"`
	// Env sets or overrides environment variables for commands.
	Env map[string]string `json:"env"`
	// DenyPatterns are regular expressions; a bash command matching any is
	// refused. Nil means DefaultDenyPatterns, an empty list means none.
	DenyPatterns *[]string `json:"deny_patterns"`
	// AgentsFile is read from the workdir into the system prompt when
	// present. Default: AGENTS.md. Set to "-" to disable.
	AgentsFile string `json:"agents_file"`
	Python     Python `json:"python"`
}

// Python configures a uv-managed virtualenv that commands run inside.
type Python struct {
	Enabled bool `json:"enabled"`
	// Venv is the virtualenv directory, relative to the workdir. Default: .venv.
	Venv string `json:"venv"`
	// Version is passed to `uv venv --python` when set, e.g. "3.12".
	Version string `json:"version"`
	// Packages are installed into the venv at startup.
	Packages []string `json:"packages"`
	// UV is the uv binary. Default: looked up on PATH.
	UV string `json:"uv"`
}

// Settings is the validated, resolved form of Config.
type Settings struct {
	Workdir             string
	StateDir            string
	OutputDir           string
	AllowOutsideWorkdir bool
	AllowedPaths        []string
	Shell               string
	DefaultTimeout      time.Duration
	MaxTimeout          time.Duration
	Path                []string
	Env                 map[string]string
	Deny                []*regexp.Regexp
	AgentsFile          string
	Python              Python
}

// Load parses configJSON and resolves defaults. An empty string is valid.
func Load(configJSON string) (Settings, error) {
	var c Config
	if strings.TrimSpace(configJSON) != "" {
		if err := json.Unmarshal([]byte(configJSON), &c); err != nil {
			return Settings{}, fmt.Errorf("parse config: %w", err)
		}
	}
	return c.resolve()
}

func (c Config) resolve() (Settings, error) {
	s := Settings{
		AllowOutsideWorkdir: c.AllowOutsideWorkdir,
		Shell:               c.Shell,
		Path:                c.Path,
		Env:                 c.Env,
		AgentsFile:          c.AgentsFile,
		Python:              c.Python,
	}

	workdir := c.Workdir
	if workdir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Settings{}, fmt.Errorf("resolve home dir: %w", err)
		}
		workdir = filepath.Join(home, DefaultWorkdirName)
	}
	workdir, err := ExpandHome(workdir)
	if err != nil {
		return Settings{}, err
	}
	if s.Workdir, err = filepath.Abs(workdir); err != nil {
		return Settings{}, fmt.Errorf("resolve workdir: %w", err)
	}
	s.StateDir = filepath.Join(s.Workdir, stateDirName)
	s.OutputDir = filepath.Join(s.StateDir, outputDirName)

	for _, p := range c.AllowedPaths {
		p, err := ExpandHome(p)
		if err != nil {
			return Settings{}, err
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return Settings{}, fmt.Errorf("resolve allowed path %q: %w", p, err)
		}
		s.AllowedPaths = append(s.AllowedPaths, abs)
	}

	if s.Shell == "" {
		s.Shell = DefaultShell
	}
	if s.DefaultTimeout, err = parseDuration(c.DefaultTimeout, DefaultTimeout, "default_timeout"); err != nil {
		return Settings{}, err
	}
	if s.MaxTimeout, err = parseDuration(c.MaxTimeout, DefaultMaxTimeout, "max_timeout"); err != nil {
		return Settings{}, err
	}
	if s.DefaultTimeout > s.MaxTimeout {
		s.DefaultTimeout = s.MaxTimeout
	}

	patterns := DefaultDenyPatterns
	if c.DenyPatterns != nil {
		patterns = *c.DenyPatterns
	}
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return Settings{}, fmt.Errorf("deny_patterns: %q: %w", p, err)
		}
		s.Deny = append(s.Deny, re)
	}

	if s.AgentsFile == "" {
		s.AgentsFile = defaultAgentsFileName
	}
	if s.Python.Venv == "" {
		s.Python.Venv = DefaultVenvName
	}
	if !filepath.IsAbs(s.Python.Venv) {
		s.Python.Venv = filepath.Join(s.Workdir, s.Python.Venv)
	}
	return s, nil
}

func parseDuration(v string, def time.Duration, key string) (time.Duration, error) {
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s: must be positive", key)
	}
	return d, nil
}

// ExpandHome replaces a leading ~ with the user's home directory.
func ExpandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~")), nil
}
