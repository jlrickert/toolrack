// Command toolrack is the toolrack CLI and stdio MCP server.
package main

import (
	"os"

	"github.com/jlrickert/toolrack/internal/cli"
)

// version is stamped at build time with -ldflags "-X main.version=…".
var version = "dev"

func main() { os.Exit(cli.Main(version)) }
