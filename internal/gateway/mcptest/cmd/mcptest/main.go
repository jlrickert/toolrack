// Command mcptest runs the test MCP server, for trying toolrack by hand:
//
//	go run ./internal/gateway/mcptest/cmd/mcptest -addr 127.0.0.1:9090 -token example
//
// Add http://127.0.0.1:9090/mcp as a connection. Calling its change tool
// rewrites the description of echo.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9090", "address to listen on")
	token := flag.String("token", "", "bearer token to require, if any")
	flag.Parse()

	s := mcptest.NewServer()
	s.RequireToken(*token)
	srv := &http.Server{Addr: *addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("mcptest: listening on http://%s/mcp", *addr)
	log.Fatal(srv.ListenAndServe())
}
