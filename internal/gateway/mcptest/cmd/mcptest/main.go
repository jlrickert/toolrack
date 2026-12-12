// Command mcptest runs the test MCP server, for trying toolrack by hand:
//
//	go run ./internal/gateway/mcptest/cmd/mcptest -addr 127.0.0.1:9090 -token example
//
// Add http://127.0.0.1:9090/mcp as a connection. Calling its change tool
// rewrites the description of echo. Beside the tools of every test server
// it has release, a tool with arguments of several kinds, for a rule to
// read and a page to show. It answers with its arguments and releases
// nothing.
//
// With -stdio it serves on standard input and output, which is what a relay
// starts:
//
//	servers:
//	  test:
//	    command: go
//	    args: [run, ./internal/gateway/mcptest/cmd/mcptest, -stdio]
//
// With -connector it is a connector service instead, the program behind a
// hosted connection, which signs in to nothing:
//
//	go run ./internal/gateway/mcptest/cmd/mcptest -connector -addr 127.0.0.1:9091 -secret example-secret
//
// Start toolrackd with TOOLRACK_CONNECTOR_TEST_URL=http://127.0.0.1:9091
// and TOOLRACK_CONNECTOR_TEST_SECRET=example-secret.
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
	connector := flag.Bool("connector", false, "be a connector service instead, the program behind a hosted connection")
	secret := flag.String("secret", "", "with -connector, the secret toolrackd presents")
	flag.Parse()

	if *connector {
		if *secret == "" {
			log.Fatal("mcptest: -connector needs -secret")
		}
		srv := &http.Server{Addr: *addr, Handler: mcptest.NewConnectorService(*secret).Handler(), ReadHeaderTimeout: 10 * time.Second}
		log.Printf("mcptest: a connector service is listening on http://%s", *addr)
		log.Fatal(srv.ListenAndServe())
	}

	s := mcptest.NewServer()
	s.Describe(mcptest.ReleaseTool())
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
