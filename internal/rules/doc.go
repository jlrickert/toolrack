// Package rules holds the tests that prove toolrack's rules across its
// whole surface: the core library, the REST API and the web pages over one
// database, with the test MCP server as the upstream.
//
// A test here proves one rule and is named for it. It does not test a
// function: a rule that holds is one that holds through every way in, so
// each test asks the same thing of the core, of REST and of the pages and
// requires the same answer. A test also says what the rule costs, in
// statements sent to the database and requests sent to the server, so a
// change that makes a workflow slower fails as one that breaks it does.
//
// The package has no code of its own.
package rules
