# opentalon-cli

An [OpenTalon](https://github.com/opentalon/opentalon) plugin that gives the
agent your local command line, the way the [pi](https://github.com/badlogic/pi-mono)
coding agent does: run shell commands and read, write, edit and search files.

| Tool | What it does | Confirmation |
|---|---|---|
| `cli__bash` | Runs a command in the working directory; returns combined output and exit code | yes |
| `cli__read` | Reads a text file, with `offset` / `limit` paging | no (read-only) |
| `cli__write` | Creates or overwrites a file, creating parent directories | yes |
| `cli__edit` | Exact-text replacements (`edits[{oldText,newText}]`), each unique in the file | yes |
| `cli__grep` | Regex search over files (skips `.git`, `node_modules`, virtualenvs) | no |
| `cli__find` | Finds files by glob, with `**` support | no |
| `cli__ls` | Lists a directory | no |

The "Confirmation" column applies when `orchestrator.confirmation` is
configured: actions not marked read-only go to the confirmation gate.

> **This gives an LLM a shell on the machine the plugin runs on.** It is
> meant for local, single-user use. Keep confirmation on for `bash`, and do
> not expose it through a shared channel (Slack, Teams, …) without a sandbox.

## Behaviour

- **Working directory.** Commands run in `workdir` (default `~/opentalon-work`),
  and relative paths resolve against it. File tools refuse paths outside it,
  following symlinks, unless they are listed in `allowed_paths` or
  `allow_outside_workdir` is set. `bash` itself is not sandboxed; it only
  starts in the workdir.
- **Output limits.** Like pi: `read` and the search tools return at most 2000
  lines / 50KB. `bash` keeps the last 2000 lines / 50KB, and saves the full
  output to `<workdir>/.opentalon-cli/output/` with its path in the result.
  This keeps results under the host's `max_response_bytes` (64KB).
- **Timeouts.** Each command runs in its own process group, which is killed
  (background children included) at the timeout. The model can pass
  `timeout` in seconds; `default_timeout` applies otherwise, capped by
  `max_timeout`. The plugin uses the host's streaming call path, which allows
  up to 30 minutes per call instead of the 30 second `callback_timeout`, and
  stops the command when the host cancels the call.
- **Checks.** Every action declares `check`. Before the host asks you to
  confirm a call, the plugin refuses it outright if the path is outside the
  workdir or the command matches a deny pattern. The defaults block `sudo`,
  `rm -rf /` and `rm -rf ~`, `mkfs`, `dd of=/dev/…`, fork bombs and
  shutdown/reboot. The same checks also run at execution time.
- **Environment.** Commands inherit OpenTalon's environment, minus
  `VIRTUAL_ENV`, `CONDA_*`, `PYTHONHOME` and `PYTHONPATH` (and the inherited
  venv's `bin` on `PATH`). `path` replaces `PATH`; `env` adds variables.
- **AGENTS.md.** If the workdir has an `AGENTS.md`, its content (up to 16KB)
  goes into the system prompt, and is re-read when the host refreshes
  capabilities.

## Python and PDF reports

With `python.enabled`, the plugin creates a [uv](https://docs.astral.sh/uv/)
virtualenv in the workdir at startup and installs `python.packages` into it
in the background. Every `bash` command runs inside it, so `python` and
`uv pip install …` never touch the system Python. The system prompt then also
tells the agent how to make PDF reports: write HTML and CSS, draw charts with
matplotlib, and convert with WeasyPrint.

```sh
brew install uv pango   # pango is what WeasyPrint renders with
```

Then ask: *"Make a PDF report of sales.csv with a monthly chart."* The agent
writes the script, runs it, and tells you where the PDF is.

Files are not attached to chat replies yet. OpenTalon channels can carry
files, but tool results cannot pass them on, so the agent gives you the path
(or runs `open report.pdf`).

## Configuration

```yaml
plugins:
  cli:
    enabled: true
    github: "opentalon/opentalon-cli"
    ref: "master"
    config:
      workdir: "~/opentalon-work"
      # allowed_paths: ["~/Documents/reports"]
      # allow_outside_workdir: false
      # shell: "/bin/bash"
      default_timeout: "2m"
      max_timeout: "25m"
      # path: ["/opt/homebrew/bin", "/usr/bin", "/bin"]   # replaces PATH
      # env: { LANG: "en_US.UTF-8" }
      # deny_patterns: ['\bsudo\b', '\bgit\s+push\b']    # replaces the defaults; [] disables
      # agents_file: "AGENTS.md"                         # "-" disables
      python:
        enabled: true
        # version: "3.12"
        packages: ["weasyprint", "matplotlib", "pandas"]

orchestrator:
  confirmation:
    plugin: planner
    action: check_confirmation
```

Use it from the terminal with
[console-channel](https://github.com/opentalon/console-channel).

## Development

```sh
make build   # ./opentalon-cli
make test    # go test -race ./...
make lint    # golangci-lint
```

Prompt text the plugin hands to the host (its system prompt addition and
confirmation hints) lives in `plugin/prompts/*.txt`, not in Go strings.
