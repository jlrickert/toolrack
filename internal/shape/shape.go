// Package shape decides, from the arguments of a call, whether the call
// may run at once. A rule is an expression in the Common Expression
// Language over one variable, args, the call's arguments. It is true when
// the call is direct. Anything else, an expression that fails, takes too
// long, or reads an argument that is not there included, is not direct:
// a rule can only ever let a call through that it was written to let
// through.
//
// A rule reads what the agent sent. It is as good as the argument it
// reads, and nothing here knows what a tool does with one.
package shape

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
)

// MaxRule bounds a rule, in characters.
const MaxRule = 1000

const (
	// costLimit bounds the work one evaluation may do, in the units the
	// expression language counts: far more than a rule on a few arguments
	// needs, and little enough that no call waits on one.
	costLimit = 100_000
	// deadline bounds how long one evaluation may take.
	deadline = 100 * time.Millisecond
	// kept is how many compiled rules are kept.
	kept = 1024
	// problemShown bounds what a person is told about a rule that does
	// not compile.
	problemShown = 300
)

// Problem is why a rule cannot be used, in words for the person who wrote
// it. Its text quotes their own expression and nothing else.
type Problem string

func (p Problem) Error() string { return string(p) }

// Rules compiles and evaluates rules. It is safe for concurrent use.
type Rules struct {
	env *cel.Env

	mu       sync.Mutex
	compiled map[string]cel.Program
}

// New returns an evaluator. The language has its standard functions and
// macros and no others: nothing in a rule reaches a file, the network, the
// clock, or anything but the arguments it is given.
//
// It panics if the language cannot be set up, which depends on nothing but
// this package: a build in which it fails has no working rules at all.
func New() *Rules {
	env, err := cel.NewEnv(cel.Variable("args", cel.MapType(cel.StringType, cel.DynType)))
	if err != nil {
		panic("shape: setting up the expression language: " + err.Error())
	}
	return &Rules{env: env, compiled: map[string]cel.Program{}}
}

// Check reports why expr cannot be a rule, as a Problem, or nil.
func (r *Rules) Check(expr string) error {
	_, err := r.program(expr)
	return err
}

// program compiles expr, or returns the one already compiled.
func (r *Rules) program(expr string) (cel.Program, error) {
	switch {
	case strings.TrimSpace(expr) == "":
		return nil, Problem("Write a rule: an expression that is true when the call may run at once.")
	case len([]rune(expr)) > MaxRule:
		return nil, Problem("A rule is at most 1,000 characters.")
	}
	r.mu.Lock()
	p, ok := r.compiled[expr]
	r.mu.Unlock()
	if ok {
		return p, nil
	}
	ast, issues := r.env.Compile(expr)
	if issues != nil && issues.Err() != nil {
		said := strings.Join(strings.Fields(issues.Err().Error()), " ")
		if len(said) > problemShown {
			said = said[:problemShown] + "..."
		}
		return nil, Problem("The rule could not be read: " + said)
	}
	if !ast.OutputType().IsExactType(cel.BoolType) {
		return nil, Problem(`A rule has to be true or false, such as args.environment == "devel". This one is neither.`)
	}
	p, err := r.env.Program(ast, cel.CostLimit(costLimit), cel.InterruptCheckFrequency(100))
	if err != nil {
		return nil, Problem("The rule could not be used.")
	}
	r.mu.Lock()
	// The rules in use are few. Past the bound the cache starts again
	// rather than keep track of which is oldest.
	if len(r.compiled) >= kept {
		r.compiled = map[string]cel.Program{}
	}
	r.compiled[expr] = p
	r.mu.Unlock()
	return p, nil
}

// ErrNotObject is for arguments that are not a JSON object.
var ErrNotObject = errors.New("shape: the arguments are not an object")

// Direct reports whether the rule says a call with these arguments may run
// at once. It is false unless the rule compiles, finishes within its
// bounds, and is true. The error says why it was false when that was not
// the rule's own answer; it is for a log, never for an agent.
func (r *Rules) Direct(ctx context.Context, expr string, args json.RawMessage) (bool, error) {
	p, err := r.program(expr)
	if err != nil {
		return false, err
	}
	var in map[string]any
	if err := json.Unmarshal(args, &in); err != nil || in == nil {
		return false, ErrNotObject
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	out, _, err := p.ContextEval(ctx, map[string]any{"args": in})
	if err != nil {
		return false, err
	}
	return out == types.True, nil
}
