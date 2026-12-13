package rules_test

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/core"
)

// What an asker may do is one of five kinds of thing.
const (
	read = iota
	manage
	widen
	account
	administer
)

var kinds = []string{"read", "manage", "widen", "account", "administer"}

// The three answers to "may they?".
const (
	yes     = "allowed"
	refused = "refused"
	nobody  = "not signed in"
)

// request is a workflow as one door offers it.
type request struct {
	method, path string
	json         string
	form         url.Values
}

// workflow is one thing toolrack does for whoever asks, through each door.
// Every workflow here is asked about something that does not exist or with
// nothing filled in, so that being allowed changes nothing: the answer
// shows only whether the asker got past "may they?".
type workflow struct {
	name string
	kind int
	// method is the core's method, which the last test here holds the
	// table to.
	method string
	// core asks the core. ns names the namespace it is asked in, for a
	// workflow that is in one: the asker's own, or a shared one.
	core func(ctx context.Context, c *core.Service, a core.Actor, ns string) error
	rest *request
	page *request
	// once is true for a workflow that, allowed in a shared namespace,
	// would change it.
	once bool
}

// The asker's own namespace as each door names it. A workflow whose
// address has one of these is in a namespace, and can be asked in another.
const (
	ownInREST = "/api/v1/namespaces/~"
	ownInPage = "/@{me}"
)

// in returns the workflow's request with another namespace in place of
// the asker's own, or nil when the door does not offer the workflow or it
// is in no namespace. own is how the door names the asker's own, and other
// the same address for the other.
func (r *request) in(own, other string) *request {
	if r == nil || !strings.Contains(r.path, own) {
		return nil
	}
	out := *r
	out.path = strings.Replace(r.path, own, other, 1)
	return &out
}

const missing = "999999"

func form(pairs ...string) url.Values {
	v := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		v.Set(pairs[i], pairs[i+1])
	}
	return v
}

var none = url.Values{}

var workflows = []workflow{
	{
		name: "see a namespace", kind: read, method: "Namespace",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Namespace(ctx, a, ns)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~"},
		page: &request{method: "GET", path: "/@{me}/connections"},
	},
	{
		name: "open a namespace", kind: read, method: "Open",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Open(ctx, a, ns)
			return err
		},
		// Neither REST nor a page of a person's own namespace asks for it
		// alone: seeing a namespace opens it.
	},
	{
		name: "list the drafts", kind: read, method: "Drafts",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Drafts(ctx, a, ns, core.DraftFilter{})
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/drafts"},
		page: &request{method: "GET", path: "/@{me}/drafts"},
	},
	{
		name: "see a draft", kind: read, method: "Draft",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Draft(ctx, a, ns, 1)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/drafts/1"},
		page: &request{method: "GET", path: "/@{me}/drafts/1"},
	},
	{
		name: "apply a draft", kind: manage, method: "ApplyDraft",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.ApplyDraft(ctx, a, ns, 1, 1, nil)
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/drafts/1/apply", json: `{"version":1}`},
		page: &request{method: "POST", path: "/@{me}/drafts/1/apply", form: form("version", "1")},
	},
	{
		name: "send a draft back with a note", kind: manage, method: "NoteDraft",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.NoteDraft(ctx, a, ns, 1, "absent")
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/drafts/1/note", json: `{"note":"absent"}`},
		page: &request{method: "POST", path: "/@{me}/drafts/1/note", form: form("note", "absent")},
	},
	{
		name: "discard a draft", kind: manage, method: "DiscardDraft",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.DiscardDraft(ctx, a, ns, 1)
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/drafts/1"},
		page: &request{method: "POST", path: "/@{me}/drafts/1/discard", form: none},
	},
	{
		name: "see a connection", kind: read, method: "Connection",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Connection(ctx, a, ns, core.ByName("absent"), "", core.ToolFilter{})
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/connections/absent"},
		page: &request{method: "GET", path: "/@{me}/connections/absent"},
	},
	{
		name: "see a tool of a connection", kind: read, method: "Tool",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Tool(ctx, a, ns, core.ByName("absent"), "", 1)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/connections/absent/tools/1"},
		page: &request{method: "GET", path: "/@{me}/connections/absent/tools/1"},
	},
	{
		name: "list the calls", kind: read, method: "Calls",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Calls(ctx, a, ns, core.CallFilter{})
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/calls"},
		page: &request{method: "GET", path: "/@{me}/calls"},
	},
	{
		name: "list the tools an agent is offered", kind: read, method: "OfferedTools",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.OfferedTools(ctx, a)
			return err
		},
	},
	{
		name: "call a tool", kind: read, method: "CallTool",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.CallTool(ctx, a, "absent__tool", nil)
			return err
		},
	},
	{
		name: "list the racks", kind: read, method: "Racks",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Racks(ctx, a, ns)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/racks"},
		page: &request{method: "GET", path: "/@{me}/racks"},
	},
	{
		name: "list the relays", kind: read, method: "Relays",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Relays(ctx, a, ns)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/relays"},
		page: &request{method: "GET", path: "/@{me}/relays"},
	},
	{
		name: "see a relay", kind: read, method: "Relay",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Relay(ctx, a, ns, "absent")
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/relays/absent"},
		page: &request{method: "GET", path: "/@{me}/relays/absent"},
	},
	{
		name: "disconnect a relay", kind: manage, method: "DisconnectRelay",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.DisconnectRelay(ctx, a, ns, "absent")
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/relays/absent/disconnect"},
		page: &request{method: "POST", path: "/@{me}/relays/absent/disconnect", form: none},
	},
	{
		name: "forget a relay", kind: manage, method: "ForgetRelay",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.ForgetRelay(ctx, a, ns, "absent")
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/relays/absent"},
		page: &request{method: "POST", path: "/@{me}/relays/absent/forget", form: none},
	},
	{
		name: "see a rack", kind: read, method: "Rack",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Rack(ctx, a, ns, "absent", "", core.ToolFilter{})
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/racks/absent"},
		page: &request{method: "GET", path: "/@{me}/racks/absent"},
	},
	{
		name: "see a connection in a rack", kind: read, method: "RackConnection",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.RackConnection(ctx, a, ns, "absent", core.ByName("absent"), core.ToolFilter{})
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/racks/absent/connections/absent"},
		page: &request{method: "GET", path: "/@{me}/racks/absent/connections/absent"},
	},
	{
		name: "include a connection in a rack", kind: manage, method: "IncludeConnection",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.IncludeConnection(ctx, a, ns, "absent", core.ByName("absent"), core.ModeOff)
		},
		rest: &request{method: "PUT", path: "/api/v1/namespaces/~/racks/absent/connections/absent", json: `{"mode":"off"}`},
		page: &request{method: "POST", path: "/@{me}/racks/absent/connections", form: form("connection", "absent", "mode", "off")},
	},
	{
		name: "see what is raised in a rack", kind: read, method: "Raises",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Raises(ctx, a, ns, "absent")
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/racks/absent/raises"},
	},
	{
		name: "raise a tool in a rack", kind: manage, method: "Raise",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Raise(ctx, a, ns, "absent", []string{"absent__tool"}, 0)
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/racks/absent/raises", json: `{"tools":["absent__tool"]}`},
		page: &request{method: "POST", path: "/@{me}/racks/absent/connections/absent/raise", form: form("tool", "absent__tool", "for", "30")},
	},
	{
		name: "end a raise in a rack", kind: manage, method: "EndRaises",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.EndRaises(ctx, a, ns, "absent", nil)
			return err
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/racks/absent/raises"},
		page: &request{method: "POST", path: "/@{me}/racks/absent/connections/absent/lower", form: form("tool", "absent__tool")},
	},
	{
		name: "take a connection out of a rack", kind: manage, method: "ExcludeConnection",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.ExcludeConnection(ctx, a, ns, "absent", core.ByName("absent"))
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/racks/absent/connections/absent"},
		page: &request{method: "POST", path: "/@{me}/racks/absent/connections/absent/remove", form: none},
	},
	{
		name: "make a rack", kind: manage, method: "AddRack",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.AddRack(ctx, a, ns, "")
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/racks", json: `{}`},
		page: &request{method: "POST", path: "/@{me}/racks", form: none},
	},
	{
		name: "remove a rack", kind: manage, method: "RemoveRack",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.RemoveRack(ctx, a, ns, "absent")
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/racks/absent"},
		page: &request{method: "POST", path: "/@{me}/racks/absent/remove", form: none},
	},
	{
		name: "add a connection", kind: manage, method: "AddConnection",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.AddConnection(ctx, a, ns, core.NewConnection{})
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/connections", json: `{}`},
		page: &request{method: "POST", path: "/@{me}/connections", form: none},
	},
	{
		name: "add a relay's server", kind: manage, method: "AddRelayConnection",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.AddRelayConnection(ctx, a, ns, "absent", "absent", "absent")
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/connections", json: `{"name":"absent","relay":"absent","server":"absent"}`},
		page: &request{method: "POST", path: "/@{me}/connections", form: form("name", "absent", "relay", "absent", "server", "absent")},
	},
	{
		name: "add a hosted connection", kind: manage, method: "AddHostedConnection",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.AddHostedConnection(ctx, a, ns, "absent", "absent")
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/connections", json: `{"name":"absent","connector":"absent"}`},
		page: &request{method: "POST", path: "/@{me}/connections", form: form("name", "absent", "connector", "absent")},
	},
	{
		name: "see where a hosted connection's account stands", kind: read, method: "ConnectionSetup",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.ConnectionSetup(ctx, a, ns, core.ByName("absent"))
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/connections/absent/setup"},
		page: &request{method: "GET", path: "/@{me}/connections/absent" + "/setup/image/0"},
	},
	{
		name: "set up a hosted connection's account", kind: manage, method: "SetUpConnection",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.SetUpConnection(ctx, a, ns, core.ByName("absent"), "absent", nil)
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/connections/absent/setup", json: `{"action":"absent"}`},
		page: &request{method: "POST", path: "/@{me}/connections/absent" + "/setup", form: form("action", "absent")},
	},
	{
		name: "list a connection's tools again", kind: manage, method: "RefreshConnection",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.RefreshConnection(ctx, a, ns, core.ByName("absent"))
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/connections/absent/refresh"},
		page: &request{method: "POST", path: "/@{me}/connections/absent" + "/refresh", form: none},
	},
	{
		name: "set a connection's credential", kind: manage, method: "SetCredential",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.SetCredential(ctx, a, ns, core.ByName("absent"), core.Credential{})
		},
		rest: &request{method: "PUT", path: "/api/v1/namespaces/~/connections/absent/credential", json: `{"kind":"none"}`},
		page: &request{method: "POST", path: "/@{me}/connections/absent" + "/credential", form: form("auth", "none")},
	},
	{
		name: "decide which tools are offered", kind: manage, method: "ChangeTools",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.ChangeTools(ctx, a, ns, core.ByName("absent"), core.ToolChanges{})
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/connections/absent/tools", json: `{}`},
		page: &request{method: "POST", path: "/@{me}/racks/absent/connections/absent/tools/1/mode", form: none},
	},
	{
		name: "see the rule of a tool in a rack", kind: read, method: "Rule",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Rule(ctx, a, ns, core.RuleRef{Rack: "absent", Connection: core.ByName("absent"), Tool: 1})
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/racks/absent/connections/absent/tools/1/rule"},
		page: &request{method: "GET", path: "/@{me}/racks/absent/connections/absent/tools/1/rule"},
	},
	{
		name: "keep a rule that is being written", kind: manage, method: "EditRule",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.EditRule(ctx, a, ns, core.RuleRef{Rack: "absent", Connection: core.ByName("absent"), Tool: 1}, "true")
			return err
		},
		rest: &request{method: "PUT", path: "/api/v1/namespaces/~/racks/absent/connections/absent/tools/1/rule/edit", json: `{"rule":"true"}`},
		page: &request{method: "POST", path: "/@{me}/racks/absent/connections/absent/tools/1/rule/edit", form: form("rule", "true")},
	},
	{
		name: "submit a version of a rule", kind: manage, method: "SubmitRule",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.SubmitRule(ctx, a, ns, core.RuleRef{Rack: "absent", Connection: core.ByName("absent"), Tool: 1}, "true")
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/racks/absent/connections/absent/tools/1/rule/versions", json: `{"rule":"true"}`},
		page: &request{method: "POST", path: "/@{me}/racks/absent/connections/absent/tools/1/rule/submit", form: form("rule", "true")},
	},
	{
		name: "remove a connection", kind: manage, method: "RemoveConnection",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.RemoveConnection(ctx, a, ns, core.ByName("absent"))
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/connections/absent"},
		page: &request{method: "POST", path: "/@{me}/connections/absent" + "/remove", form: none},
	},
	{
		name: "publish a connection", kind: manage, method: "Publish",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.Publish(ctx, a, ns, core.ByName("absent"), "x")
		},
		rest: &request{method: "PUT", path: "/api/v1/namespaces/~/connections/absent/publication", json: `{"description":"x"}`},
		page: &request{method: "POST", path: "/@{me}/connections/absent/publish", form: form("description", "x")},
	},
	{
		name: "stop publishing a connection", kind: manage, method: "Unpublish",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Unpublish(ctx, a, ns, core.ByName("absent"))
			return err
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/connections/absent/publication"},
		page: &request{method: "POST", path: "/@{me}/connections/absent/unpublish", form: none},
	},
	{
		name: "add a published connection", kind: manage, method: "AddPublished",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.AddPublished(ctx, a, ns, "absent", "absent", "")
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/connections", json: `{"published":"@absent/absent"}`},
		page: &request{method: "POST", path: "/@{me}/connections", form: form("published", "@absent/absent")},
	},
	{
		name: "make an access token", kind: widen, method: "CreateToken",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, _, err := c.CreateToken(ctx, a, core.NewToken{})
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/account/tokens", json: `{}`},
		page: &request{method: "POST", path: "/account/tokens", form: form("lifetime", "90")},
	},
	{
		name: "see their own account", kind: account, method: "Account",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Account(ctx, a)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/account"},
		page: &request{method: "GET", path: "/account"},
	},
	{
		name: "list their tokens", kind: widen, method: "Tokens",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Tokens(ctx, a)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/account/tokens"},
	},
	{
		name: "revoke one of their tokens", kind: widen, method: "RevokeToken",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.RevokeToken(ctx, a, 999999)
		},
		rest: &request{method: "DELETE", path: "/api/v1/account/tokens/" + missing},
		page: &request{method: "POST", path: "/account/tokens/" + missing + "/revoke", form: none},
	},
	{
		name: "sign a machine out", kind: account, method: "CloseCLISignIn",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.CloseCLISignIn(ctx, a, 999999)
		},
		rest: &request{method: "DELETE", path: "/api/v1/account/sign-ins/" + missing},
		page: &request{method: "POST", path: "/account/cli/" + missing + "/close", form: none},
	},
	{
		name: "sign their other browsers out", kind: account, method: "CloseOtherSessions",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.CloseOtherSessions(ctx, a)
		},
		rest: &request{method: "DELETE", path: "/api/v1/account/sessions"},
		page: &request{method: "POST", path: "/account/sessions/close-others", form: none},
	},
	{
		name: "choose their theme", kind: account, method: "SetTheme",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.SetTheme(ctx, a, "not a theme")
		},
		page: &request{method: "POST", path: "/account/theme", form: form("theme", "not a theme")},
	},
	{
		name: "change their password", kind: account, method: "ChangePassword",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.ChangePassword(ctx, a, "not the password", "one new password", "another new password")
		},
		rest: &request{method: "PUT", path: "/api/v1/account/password", json: `{"current":"not the password","new":"a new password"}`},
		page: &request{method: "POST", path: "/account/password", form: form("current", "not the password", "new", "one", "confirm", "another")},
	},
	{
		name: "look up a CLI that asks to sign in", kind: account, method: "LookupCLISignIn",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.LookupCLISignIn(ctx, a, "")
			return err
		},
		page: &request{method: "POST", path: "/device/check", form: form("user_code", "")},
	},
	{
		name: "answer a CLI that asks to sign in", kind: account, method: "DecideCLISignIn",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.DecideCLISignIn(ctx, a, "", false)
		},
		rest: &request{method: "POST", path: "/api/v1/account/sign-ins", json: `{"user_code":""}`},
		page: &request{method: "POST", path: "/device", form: form("user_code", "", "decision", "deny")},
	},
	{
		name: "see the service's totals", kind: administer, method: "Totals",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Totals(ctx, a)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/admin"},
		page: &request{method: "GET", path: "/admin"},
	},
	{
		name: "list everyone", kind: administer, method: "People",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, _, err := c.People(ctx, a, core.PersonFilter{})
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/admin/users"},
		page: &request{method: "GET", path: "/admin/users"},
	},
	{
		name: "create an account", kind: administer, method: "CreatePerson",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.CreatePerson(ctx, a, core.NewPerson{})
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/admin/users", json: `{}`},
		page: &request{method: "POST", path: "/admin/users", form: none},
	},
	{
		name: "see someone's account", kind: administer, method: "Person",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Person(ctx, a, 999999)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/admin/users/" + missing},
		page: &request{method: "GET", path: "/admin/users/" + missing},
	},
	{
		name: "make someone an administrator", kind: administer, method: "SetAdmin",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.SetAdmin(ctx, a, 999999, true)
		},
		rest: &request{method: "PATCH", path: "/api/v1/admin/users/" + missing, json: `{"admin":true}`},
		page: &request{method: "POST", path: "/admin/users/" + missing + "/admin", form: form("admin", "1")},
	},
	{
		name: "disable someone's account", kind: administer, method: "SetDisabled",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.SetDisabled(ctx, a, 999999, true)
		},
		rest: &request{method: "PATCH", path: "/api/v1/admin/users/" + missing, json: `{"disabled":true}`},
		page: &request{method: "POST", path: "/admin/users/" + missing + "/disabled", form: form("disabled", "1")},
	},
	{
		name: "set someone's password", kind: administer, method: "ResetPassword",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.ResetPassword(ctx, a, 999999, "")
		},
		rest: &request{method: "PATCH", path: "/api/v1/admin/users/" + missing, json: `{"password":""}`},
		page: &request{method: "POST", path: "/admin/users/" + missing + "/password", form: none},
	},
	{
		name: "end all of someone's sign-ins", kind: administer, method: "RevokeCredentials",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.RevokeCredentials(ctx, a, 999999)
		},
		rest: &request{method: "DELETE", path: "/api/v1/admin/users/" + missing + "/credentials"},
		page: &request{method: "POST", path: "/admin/users/" + missing + "/tokens/revoke", form: none},
	},
	{
		name: "revoke someone's token", kind: administer, method: "RevokePersonToken",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.RevokePersonToken(ctx, a, 999999, 999999)
		},
		rest: &request{method: "DELETE", path: "/api/v1/admin/users/" + missing + "/tokens/" + missing},
		page: &request{method: "POST", path: "/admin/users/" + missing + "/tokens/" + missing + "/revoke", form: none},
	},
	{
		name: "sign someone's machine out", kind: administer, method: "ClosePersonSignIn",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.ClosePersonSignIn(ctx, a, 999999, 999999)
		},
		rest: &request{method: "DELETE", path: "/api/v1/admin/users/" + missing + "/sign-ins/" + missing},
		page: &request{method: "POST", path: "/admin/users/" + missing + "/cli/" + missing + "/close", form: none},
	},
	{
		name: "list their namespaces", kind: read, method: "Namespaces",
		core: func(ctx context.Context, c *core.Service, a core.Actor, _ string) error {
			_, err := c.Namespaces(ctx, a)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces"},
		page: &request{method: "GET", path: "/namespaces"},
	},
	{
		// With no name, nothing is made.
		name: "make a shared namespace", kind: widen, method: "AddNamespace",
		core: func(ctx context.Context, c *core.Service, a core.Actor, _ string) error {
			_, err := c.AddNamespace(ctx, a, core.NewNamespace{})
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces", json: `{}`},
		page: &request{method: "POST", path: "/namespaces", form: none},
	},
	{
		// Naming somebody else as its owner is running the service.
		name: "make a shared namespace for someone", kind: administer, method: "AddNamespace",
		core: func(ctx context.Context, c *core.Service, a core.Actor, _ string) error {
			_, err := c.AddNamespace(ctx, a, core.NewNamespace{Owner: "absent"})
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces", json: `{"owner":"absent"}`},
		page: &request{method: "POST", path: "/admin/namespaces", form: form("owner", "absent")},
	},
	{
		// A person's own namespace is never removed, so asking changes
		// nothing. once: asked of a shared namespace by its owner, it
		// would be gone.
		name: "remove a namespace", kind: widen, method: "RemoveNamespace", once: true,
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.RemoveNamespace(ctx, a, ns)
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~"},
		page: &request{method: "POST", path: "/@{me}/remove", form: none},
	},
	{
		name: "see who may make shared namespaces", kind: administer, method: "Sharing",
		core: func(ctx context.Context, c *core.Service, a core.Actor, _ string) error {
			_, err := c.Sharing(ctx, a)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/admin/sharing"},
		page: &request{method: "GET", path: "/admin/namespaces"},
	},
	{
		// With no number, nothing is decided.
		name: "decide who may make shared namespaces", kind: administer, method: "SetSharing",
		core: func(ctx context.Context, c *core.Service, a core.Actor, _ string) error {
			return c.SetSharing(ctx, a, core.Sharing{})
		},
		rest: &request{method: "PUT", path: "/api/v1/admin/sharing", json: `{}`},
		page: &request{method: "POST", path: "/admin/namespaces/sharing", form: none},
	},
	{
		name: "see whether people may publish", kind: administer, method: "Publishing",
		core: func(ctx context.Context, c *core.Service, a core.Actor, _ string) error {
			_, err := c.Publishing(ctx, a)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/admin/publishing"},
		page: &request{method: "GET", path: "/admin/publishing"},
	},
	{
		// Turned off, as it is: nothing changes.
		name: "decide whether people may publish", kind: administer, method: "SetPublishing",
		core: func(ctx context.Context, c *core.Service, a core.Actor, _ string) error {
			return c.SetPublishing(ctx, a, false)
		},
		rest: &request{method: "PUT", path: "/api/v1/admin/publishing", json: `{"people_may_publish":false}`},
		page: &request{method: "POST", path: "/admin/publishing", form: none},
	},
	{
		// A person's own namespace has no members: asked there, every
		// workflow below finds nothing once the asker is past "may they?".
		name: "list a namespace's members", kind: read, method: "Members",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Members(ctx, a, ns)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/members"},
		page: &request{method: "GET", path: "/@{me}/members"},
	},
	{
		// With no username, nobody is invited.
		name: "invite a person to a namespace", kind: manage, method: "Invite",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.Invite(ctx, a, ns, "", "")
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/invitations", json: `{}`},
		page: &request{method: "POST", path: "/@{me}/members/invite", form: none},
	},
	{
		name: "withdraw an invitation", kind: manage, method: "WithdrawInvitation",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.WithdrawInvitation(ctx, a, ns, 999999)
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/invitations/" + missing},
		page: &request{method: "POST", path: "/@{me}/members/invitations/" + missing + "/withdraw", form: none},
	},
	{
		name: "give a member a role", kind: manage, method: "SetMemberRole",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.SetMemberRole(ctx, a, ns, "absent", core.RoleMember)
		},
		rest: &request{method: "PATCH", path: "/api/v1/namespaces/~/members/absent", json: `{"role":"member"}`},
		page: &request{method: "POST", path: "/@{me}/members/absent/role", form: form("role", "member")},
	},
	{
		name: "remove a member", kind: manage, method: "RemoveMember",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.RemoveMember(ctx, a, ns, "absent")
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/members/absent"},
		page: &request{method: "POST", path: "/@{me}/members/absent/remove", form: none},
	},
	{
		name: "list a namespace's groups", kind: read, method: "Groups",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Groups(ctx, a, ns)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/groups"},
		page: &request{method: "GET", path: "/@{me}/groups"},
	},
	{
		// With no name, no group is made.
		name: "make a group", kind: manage, method: "AddGroup",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.AddGroup(ctx, a, ns, "")
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/namespaces/~/groups", json: `{}`},
		page: &request{method: "POST", path: "/@{me}/groups", form: none},
	},
	{
		name: "remove a group", kind: manage, method: "RemoveGroup",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.RemoveGroup(ctx, a, ns, "absent")
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/groups/absent"},
		page: &request{method: "POST", path: "/@{me}/groups/absent/remove", form: none},
	},
	{
		name: "put a member in a group", kind: manage, method: "AddGroupMember",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.AddGroupMember(ctx, a, ns, "absent", "absent")
		},
		rest: &request{method: "PUT", path: "/api/v1/namespaces/~/groups/absent/members/absent"},
		page: &request{method: "POST", path: "/@{me}/groups/absent/members", form: form("username", "absent")},
	},
	{
		name: "take a member out of a group", kind: manage, method: "RemoveGroupMember",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.RemoveGroupMember(ctx, a, ns, "absent", "absent")
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/groups/absent/members/absent"},
		page: &request{method: "POST", path: "/@{me}/groups/absent/members/absent/remove", form: none},
	},
	{
		name: "list who is given a namespace's racks", kind: read, method: "Policies",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			_, err := c.Policies(ctx, a, ns)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/namespaces/~/policies"},
		page: &request{method: "GET", path: "/@{me}/policies"},
	},
	{
		name: "give a rack to members", kind: manage, method: "GiveRack",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.GiveRack(ctx, a, ns, "absent", core.Grantee{Everyone: true})
		},
		rest: &request{method: "PUT", path: "/api/v1/namespaces/~/policies/absent/everyone"},
		page: &request{method: "POST", path: "/@{me}/policies/absent/give", form: form("to", "everyone")},
	},
	{
		name: "take a rack back from members", kind: manage, method: "TakeRack",
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.TakeRack(ctx, a, ns, "absent", core.Grantee{Everyone: true})
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/policies/absent/everyone"},
		page: &request{method: "POST", path: "/@{me}/policies/absent/take", form: form("to", "everyone")},
	},
	{
		// once: asked of a shared namespace by one of several in it, they
		// would be out of it.
		name: "leave a namespace", kind: account, method: "LeaveNamespace", once: true,
		core: func(ctx context.Context, c *core.Service, a core.Actor, ns string) error {
			return c.LeaveNamespace(ctx, a, ns)
		},
		rest: &request{method: "DELETE", path: "/api/v1/namespaces/~/membership"},
		page: &request{method: "POST", path: "/@{me}/leave", form: none},
	},
	{
		// The Namespaces page shows them, so no page asks for them alone.
		name: "list their invitations", kind: account, method: "Invitations",
		core: func(ctx context.Context, c *core.Service, a core.Actor, _ string) error {
			_, err := c.Invitations(ctx, a)
			return err
		},
		rest: &request{method: "GET", path: "/api/v1/account/invitations"},
	},
	{
		name: "answer an invitation", kind: account, method: "AnswerInvitation",
		core: func(ctx context.Context, c *core.Service, a core.Actor, _ string) error {
			_, err := c.AnswerInvitation(ctx, a, 999999, true)
			return err
		},
		rest: &request{method: "POST", path: "/api/v1/account/invitations/" + missing, json: `{"accept":true}`},
		page: &request{method: "POST", path: "/namespaces/invitations/" + missing, form: form("answer", "accept")},
	},
}

// Rule: who may do what depends on how they signed in, and on nothing
// else. A browser session and a CLI sign-in are the person. An access
// token reads and calls, and manages when its maker let it. Nothing that
// comes through the agent endpoint does more than read and call, whoever
// it is from. Only an administrator administers, and never with a token.
//
// And the rule that makes the first one worth stating: the answer is the
// same through every door. What the core refuses, REST and the pages
// refuse; what it allows, they allow.
func TestEveryDoorGivesTheSameAnswer(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	pat := w.env.User(t, "pat", false)
	ada := w.env.User(t, "ada", true)
	patCLI, _ := w.env.CLISignIn(t, pat.ID, "laptop")
	adaCLI, _ := w.env.CLISignIn(t, ada.ID, "desktop")
	plain, _, err := w.core.CreateToken(ctx, w.program(t, "", adaCLI).actor, core.NewToken{Name: "reader"})
	require.NoError(t, err)
	managing, _, err := w.core.CreateToken(ctx, w.program(t, "", adaCLI).actor, core.NewToken{Name: "manager", Manage: true})
	require.NoError(t, err)

	adaBrowser := w.browser(t, "an administrator's browser", "ada")
	adaProgram := w.program(t, "an administrator's CLI sign-in", adaCLI)
	adaManaging := w.program(t, "an administrator's token that may manage", managing)

	// The rule, written out: one line for each way of asking, one column
	// for each kind of thing asked.
	type line struct {
		who asker
		//          read     manage   widen    account  administer
		may [5]string
	}
	table := []line{
		{asker{name: "nobody"}, [5]string{nobody, nobody, nobody, nobody, nobody}},
		{w.browser(t, "a person's browser", "pat"), [5]string{yes, yes, yes, yes, refused}},
		{adaBrowser, [5]string{yes, yes, yes, yes, yes}},
		{w.program(t, "a person's CLI sign-in", patCLI), [5]string{yes, yes, yes, yes, refused}},
		{adaProgram, [5]string{yes, yes, yes, yes, yes}},
		{w.program(t, "an administrator's token", plain), [5]string{yes, refused, refused, refused, refused}},
		{adaManaging, [5]string{yes, yes, yes, refused, refused}},
		{w.throughRack(t, adaBrowser), [5]string{yes, refused, refused, refused, refused}},
		{w.throughRack(t, adaProgram), [5]string{yes, refused, refused, refused, refused}},
		{w.throughRack(t, adaManaging), [5]string{yes, refused, refused, refused, refused}},
	}

	for _, l := range table {
		for _, wf := range workflows {
			want := l.may[wf.kind]
			what := l.who.name + " asks to " + wf.name + " (" + kinds[wf.kind] + ")"

			require.Equal(t, want, coreAnswer(wf.core(ctx, w.core, l.who.actor, core.Own)), "the core: %s", what)
			if l.who.rack {
				continue
			}
			if wf.rest != nil {
				got := w.send(ctx, t, l.who, wf.rest.method, wf.rest.path, wf.rest.json, nil)
				require.Equal(t, want, httpAnswer(t, got), "REST: %s: %d %s", what, got.code, got.body)
				if got.code >= 400 {
					require.Contains(t, got.body, `"error":"`, "REST says what went wrong in JSON: %s", what)
				}
			}
			// A page is made for a browser, so only a browser, or nobody,
			// asks one. TestEveryRouteOutsideTheAPIRefusesAToken is the
			// rule for a program that tries.
			if wf.page != nil && l.who.credential == "" {
				// A namespace's pages are under its name: the asker's own.
				path := strings.ReplaceAll(wf.page.path, "{me}", cmp.Or(l.who.actor.Person.Username, "nobody"))
				got := w.send(ctx, t, l.who, wf.page.method, path, "", wf.page.form)
				require.Equal(t, want, httpAnswer(t, got), "the pages: %s: %d", what, got.code)
			}
		}
	}

	// Nothing above changed anything: every request was about something
	// that is not there.
	people, _, err := w.core.People(ctx, adaBrowser.actor, core.PersonFilter{})
	require.NoError(t, err)
	require.Len(t, people, 2)
	view, err := w.core.Account(ctx, adaBrowser.actor)
	require.NoError(t, err)
	require.Len(t, view.Tokens, 2)
	ns, err := w.core.Namespace(ctx, adaBrowser.actor, core.Own)
	require.NoError(t, err)
	require.Empty(t, ns.Connections)
}

// coreAnswer reads the core's error as one of the three answers. Any other
// error means the asker got past "may they?" and the workflow then found
// nothing to do, which is what every workflow in the table is set up for.
func coreAnswer(err error) string {
	switch {
	case errors.Is(err, core.ErrNotSignedIn):
		return nobody
	case errors.Is(err, core.ErrRefused):
		return refused
	}
	return yes
}

// httpAnswer reads a response as one of the three answers. Being sent to
// the sign-in page is a page's way of saying "not signed in".
func httpAnswer(t *testing.T, a answer) string {
	t.Helper()
	require.Less(t, a.code, 500, "the server failed: %s", a.body)
	switch {
	case a.code == http.StatusUnauthorized:
		return nobody
	case a.code == http.StatusSeeOther && strings.HasPrefix(a.location, core.LoginPath):
		return nobody
	case a.code == http.StatusForbidden:
		return refused
	}
	return yes
}

// Rule: there is no workflow the table above leaves out. A method added to
// the core that takes an actor is either in the table, with what it takes
// to be allowed, or listed here with the reason it has a rule of its own.
func TestEveryWorkflowIsInTheTable(t *testing.T) {
	apart := map[string]string{ //nolint:gosec // names of methods and why, no credential
		"SignIn":               "takes the session being replaced, and anyone may sign in",
		"SignOut":              "ends the asker's own session, whoever they are",
		"FinishProviderSignIn": "takes the session being replaced, and anyone may sign in",
		"ChooseUsername":       "takes the session being replaced, and anyone the provider vouched for may choose: TestAPersonChoosesTheirUsernameAtTheirFirstSignIn",
		"EndCredential":        "a credential may always end itself: TestLoginWhoamiLogout",
		"AttachRelay":          "a CLI sign-in or a managing token runs a relay, of a machine or of a project: TestRelayEndpointRefuses, TestAProjectIsForwardedWithWhatARelayNeeds",
		"ServeProject":         "chooses the rack and the project a request is served: TestAProjectsToolsAreOfferedOnlyWithItsName",
		"Serve":                "chooses the rack a request is served, and holds a token that cannot manage to its own: TestAnAgentIsServedOneRack",
		"PublishedConnections": "anybody reads what its owner published: TestAPublishedConnectionIsCalledAsItsPublisher",
		"PublishedConnection":  "anybody reads what its owner published: TestAPublishedConnectionIsCalledAsItsPublisher",
	}
	covered := map[string]bool{}
	for _, wf := range workflows {
		covered[wf.method] = true
	}
	actor := reflect.TypeFor[core.Actor]()
	service := reflect.TypeFor[*core.Service]()
	var takesAnActor []string
	for m := range service.Methods() {
		takes := false
		for i := range m.Type.NumIn() {
			takes = takes || m.Type.In(i) == actor
		}
		if !takes {
			continue
		}
		takesAnActor = append(takesAnActor, m.Name)
		if _, ok := apart[m.Name]; ok {
			require.False(t, covered[m.Name], "%s is in the table and listed as apart from it", m.Name)
			continue
		}
		require.True(t, covered[m.Name], "core.Service.%s takes an actor and is not in the table of workflows", m.Name)
	}
	for name := range apart {
		require.True(t, slices.Contains(takesAnActor, name), "%s is listed as apart and is not a workflow", name)
	}
	for name := range covered {
		require.True(t, slices.Contains(takesAnActor, name), "the table names %s, which is not a workflow", name)
	}
}
