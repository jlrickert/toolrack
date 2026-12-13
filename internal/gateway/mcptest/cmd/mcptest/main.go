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
//
// With -sets it serves made-up servers instead, with tools like a real
// server's that answer with their arguments and do nothing, each at
// /NAME/mcp; -set-token puts one behind a bearer token:
//
//	go run ./internal/gateway/mcptest/cmd/mcptest -sets notes,calendar -set-token calendar=example
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9090", "address to listen on")
	token := flag.String("token", "", "bearer token to require, if any")
	stdio := flag.Bool("stdio", false, "serve on standard input and output instead, as a relay's server does")
	connector := flag.Bool("connector", false, "be a connector service instead, the program behind a hosted connection")
	secret := flag.String("secret", "", "with -connector, the secret toolrackd presents")
	names := flag.String("sets", "", "serve these made-up servers instead, each at /NAME/mcp, separated by commas: "+strings.Join(mcptest.Sets(), ", "))
	tokens := map[string]string{}
	flag.Func("set-token", "with -sets, NAME=TOKEN: the bearer token one of them wants (repeatable)", func(v string) error {
		name, value, ok := strings.Cut(v, "=")
		if !ok || name == "" || value == "" {
			return fmt.Errorf("%q is not NAME=TOKEN", v)
		}
		tokens[name] = value
		return nil
	})
	flag.Parse()

	if *names != "" {
		h, err := mcptest.SetsHandler(strings.Split(*names, ","), tokens)
		if err != nil {
			log.Fatal(err)
		}
		srv := &http.Server{Addr: *addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
		log.Printf("mcptest: serving %s on http://%s/NAME/mcp", *names, *addr)
		log.Fatal(srv.ListenAndServe())
	}
	if len(tokens) > 0 {
		log.Fatal("mcptest: -set-token needs -sets")
	}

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
