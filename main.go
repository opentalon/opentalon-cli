package main

import (
	"log"

	cliplugin "github.com/opentalon/opentalon-cli/plugin"
	pluginpkg "github.com/opentalon/opentalon/pkg/plugin"
)

func main() {
	if err := pluginpkg.Serve(cliplugin.NewHandler()); err != nil {
		log.Fatalf("opentalon-cli: serve: %v", err)
	}
}
