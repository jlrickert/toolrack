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

// Rule: tidying a rule changes how it is written and never what it means.
// A rule that cannot be used, and one with a comment, come back as a
// problem and are not rewritten.
func TestTidyRewritesARuleInOneLayout(t *testing.T) {
	r := shape.New()
	for in, want := range map[string]string{
		`args.text=="a"&&true`:                `args.text == "a" && true`,
		`  ( args.count<=10 )&&!args.force `:  `args.count <= 10 && !args.force`,
		`args.environment in['devel','test']`: `args.environment in ["devel", "test"]`,
		`has( args.dry_run )&&args.dry_run`:   `has(args.dry_run) && args.dry_run`,
		`args.path.startsWith( "/tmp/" )`:     `args.path.startsWith("/tmp/")`,
		`args.url == "http://example.com//a"`: `args.url == "http://example.com//a"`,
		// What reads every item of a list is written as it was.
		`args.to.all(r,r.endsWith('@example.com'))`:  `args.to.all(r, r.endsWith("@example.com"))`,
		`args.tags.exists( t, t=="urgent" )`:         `args.tags.exists(t, t == "urgent")`,
		`args.n.filter(x,x>1).map(x,x*2).size()==1`:  `args.n.filter(x, x > 1).map(x, x * 2).size() == 1`,
		`args["a b"] == 'it''s'.size() > 0 || false`: ``,
	} {
		got, err := r.Tidy(in)
		if want == "" {
			require.Error(t, err, in)
			continue
		}
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
		// Tidying what is tidy changes nothing.
		again, err := r.Tidy(got)
		require.NoError(t, err)
		require.Equal(t, got, again)
	}

	long := `args.environment == "devel" && args.region == "eu-west-1" && args.count <= 10 && !args.force`
	got, err := r.Tidy(long)
	require.NoError(t, err)
	require.Contains(t, got, "\n", "a long rule is broken at its operators")
	require.NoError(t, r.Check(got))
	for _, args := range []string{`{"environment":"devel","region":"eu-west-1","count":3,"force":false}`, `{"environment":"devel","region":"eu-west-1","count":30,"force":false}`} {
		before, _ := r.Direct(t.Context(), long, json.RawMessage(args))
		after, _ := r.Direct(t.Context(), got, json.RawMessage(args))
		require.Equal(t, before, after, args)
	}

	var problem shape.Problem
	for _, bad := range []string{``, `args.text ==`, `args.count + 1`, "args.a == 1 // only one\n&& true", `true // done`} {
		_, err := r.Tidy(bad)
		require.ErrorAs(t, err, &problem, bad)
	}
	_, err = r.Tidy("args.a == 1 // only one")
	require.ErrorContains(t, err, "comment")
}

func TestReadsNamesTheArgumentsARuleReads(t *testing.T) {
	r := shape.New()
	require.Equal(t, []string{"environment", "dry_run", "a b"},
		r.Reads(`args.environment == "devel" && has(args.dry_run) && args["a b"] == 1 && args.environment != "x"`))
	require.Equal(t, []string{"path"}, r.Reads(`args.path.startsWith("/tmp/") && other.name == "args.no"`))
	require.Empty(t, r.Reads(`true`))
	require.Empty(t, r.Reads(`args.text ==`))
}
