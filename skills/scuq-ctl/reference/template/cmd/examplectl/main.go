// Command examplectl installs, updates, and operates the example service.
package main

import (
	"os"

	"examplectl/internal/ctlkit"
	"examplectl/internal/examplectl"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	examplectl.Version = version
	os.Exit(examplectl.Main(os.Args[1:], ctlkit.DefaultEnv()))
}
