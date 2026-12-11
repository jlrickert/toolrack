package shape_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/shape"
)

func rules(t *testing.T) *shape.Rules {
	t.Helper()
	return shape.New()
}

// Rule: a call is direct when its rule is true of its arguments, and is
// not direct for anything else: false, an argument that is not there, a
// value of another kind, arguments that are not an object.
func TestACallIsDirectOnlyWhenItsRuleIsTrue(t *testing.T) {
	r := rules(t)
	for _, c := range []struct {
		rule, args string
		direct     bool
	}{
		{`args.environment == "devel"`, `{"environment":"devel"}`, true},
		{`args.environment == "devel"`, `{"environment":"production"}`, false},
		{`args.environment == "devel"`, `{}`, false},
		{`args.environment == "devel"`, `{"environment":7}`, false},
		{`args.environment == "devel"`, `{"environment":null}`, false},
		{`args.environment == "devel"`, `{"environment":["devel"]}`, false},
		{`args.environment == "devel"`, `{"Environment":"devel"}`, false},
		{`args.environment == "devel"`, `[]`, false},
		{`args.environment == "devel"`, `null`, false},
		{`args.environment == "devel"`, `"devel"`, false},
		{`args.environment == "devel"`, `{"environment":"devel"`, false},
		{`has(args.dry_run) && args.dry_run == true`, `{"dry_run":true}`, true},
		{`has(args.dry_run) && args.dry_run == true`, `{"dry_run":"true"}`, false},
		{`has(args.dry_run) && args.dry_run == true`, `{}`, false},
		{`args.count <= 10`, `{"count":3}`, true},
		{`args.count <= 10`, `{"count":30}`, false},
		{`args.to in ["me@example.com"]`, `{"to":"me@example.com"}`, true},
		{`args.to in ["me@example.com"]`, `{"to":"you@example.com"}`, false},
		{`args.target.host.endsWith(".test")`, `{"target":{"host":"db.test"}}`, true},
		{`args.target.host.endsWith(".test")`, `{"target":{"host":"db.test.example.com"}}`, false},
		{`args.target.host.endsWith(".test")`, `{"target":"db.test"}`, false},
		{`args.paths.all(p, p.startsWith("/tmp/"))`, `{"paths":["/tmp/a","/tmp/b"]}`, true},
		{`args.paths.all(p, p.startsWith("/tmp/"))`, `{"paths":["/tmp/a","/etc/passwd"]}`, false},
		// One side failing does not make the other side's true count.
		{`args.environment == "devel" && args.missing == 1`, `{"environment":"devel"}`, false},
		{`!(args.environment == "production")`, `{}`, false},
		{`true`, `{}`, true},
		{`false`, `{}`, false},
	} {
		got, _ := r.Direct(t.Context(), c.rule, json.RawMessage(c.args))
		require.Equal(t, c.direct, got, "%s with %s", c.rule, c.args)
	}
}

// Rule: an expression that is not true or false, cannot be read, is empty
// or is too long is refused when it is saved, in words, and is never
// direct if it is met anyway.
func TestARuleThatIsNotTrueOrFalseIsRefused(t *testing.T) {
	r := rules(t)
	for name, rule := range map[string]string{
		"empty":             "  ",
		"a string":          `args.environment`,
		"text":              `"devel"`,
		"a number":          `1 + 1`,
		"not an expression": `args.environment ==`,
		"another variable":  `env.HOME == "x"`,
		"no such function":  `shell("id") == ""`,
		"too long":          `args.a == "` + strings.Repeat("x", shape.MaxRule) + `"`,
	} {
		err := r.Check(rule)
		var problem shape.Problem
		require.ErrorAs(t, err, &problem, name)
		require.NotEmpty(t, string(problem), name)
		require.Less(t, len(problem), 500, name)
		direct, _ := r.Direct(t.Context(), rule, json.RawMessage(`{"environment":"devel"}`))
		require.False(t, direct, name)
	}
	require.NoError(t, r.Check(`args.environment == "devel"`))
}

// Rule: a rule that does more work than a rule needs is cut short, and the
// call is not direct.
func TestARuleThatCostsTooMuchIsNotDirect(t *testing.T) {
	r := rules(t)
	list, err := json.Marshal(map[string]any{"n": make([]int, 400)})
	require.NoError(t, err)
	costly := `args.n.all(a, args.n.all(b, args.n.all(c, a == b || b == c || true)))`
	require.NoError(t, r.Check(costly))
	direct, err := r.Direct(t.Context(), costly, list)
	require.False(t, direct)
	require.Error(t, err)
	// The same shape on a few values is within bounds.
	direct, err = r.Direct(t.Context(), costly, json.RawMessage(`{"n":[1,2]}`))
	require.NoError(t, err)
	require.True(t, direct)
}

// Rule: a rule is compiled once and gives the same answer every time, from
// many callers at once.
func TestARuleAnswersTheSameFromManyCallers(t *testing.T) {
	r := rules(t)
	done := make(chan bool)
	for range 16 {
		go func() {
			ok := true
			for i := range 200 {
				want := i%2 == 0
				args := `{"environment":"production"}`
				if want {
					args = `{"environment":"devel"}`
				}
				got, err := r.Direct(t.Context(), `args.environment == "devel"`, json.RawMessage(args))
				ok = ok && err == nil && got == want
			}
			done <- ok
		}()
	}
	for range 16 {
		require.True(t, <-done)
	}
}
