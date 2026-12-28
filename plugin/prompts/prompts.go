// Package prompts holds the text the plugin hands to the host: its system
// prompt addition and confirmation hints. Text lives in the .txt files.
package prompts

import (
	_ "embed"
	"strings"
)

var (
	//go:embed system.txt
	System string
	//go:embed python.txt
	Python string
	//go:embed agents.txt
	Agents string

	//go:embed confirm_bash.txt
	confirmBash string
	//go:embed confirm_file.txt
	confirmFile string

	ConfirmBash = strings.TrimRight(confirmBash, "\n")
	ConfirmFile = strings.TrimRight(confirmFile, "\n")
)
