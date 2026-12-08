// Command toolrackd is the toolrack daemon.
package main

import (
	"os"

	"github.com/jlrickert/toolrack/pkg/daemon"
)

// version is stamped at build time with -ldflags "-X main.version=…".
var version = "dev"

func main() { os.Exit(daemon.Main(version)) }
