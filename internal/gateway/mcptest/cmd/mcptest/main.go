// Command mcptest runs the test MCP server, for trying toolrack by hand:
//
//	go run ./internal/gateway/mcptest/cmd/mcptest -addr 127.0.0.1:9090 -token example
//
// Add http://127.0.0.1:9090/mcp as a connection. Calling its change tool
// rewrites the description of echo.
//
// With -stdio it serves on standard input and output, which is what a relay
// starts:
//
//	servers:
//	  test:
//	    command: go
//	    args: [run, ./internal/gateway/mcptest/cmd/mcptest, -stdio]
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9090", "address to listen on")
	token := flag.String("token", "", "bearer token to require, if any")
	stdio := flag.Bool("stdio", false, "serve on standard input and output instead, as a relay's server does")
	flag.Parse()

	s := mcptest.NewServer()
	if *stdio {
		if err := s.ServeStdio(context.Background()); err != nil {
			log.Fatal(err)
		}
		return
	}
	s.RequireToken(*token)
	srv := &http.Server{Addr: *addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("mcptest: listening on http://%s/mcp", *addr)
	log.Fatal(srv.ListenAndServe())
}
