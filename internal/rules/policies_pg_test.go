package rules_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

func rackNames(t *testing.T, w *team, username string) []string {
	t.Helper()
	view, err := w.core.Racks(t.Context(), w.as(t, username).actor, "team")
	require.NoError(t, err)
	var out []string
	for _, r := range view.Racks {
		out = append(out, r.Name)
	}
	return out
}

// Rule: a member of a shared namespace is served the racks a policy gives
// them and no other. A policy gives a rack to all members, to a group or
// to one member, and never names a tool. A new namespace gives its default
// rack to all members; a member given no rack is served nothing. A rack a
// member is not given is, to them, not there: its name is not listed, no
// token is made for it, and a token made while it was given stops being
// served when it is taken back. Those who run the namespace use every
// rack, whatever its policy says.
func TestAMemberIsServedTheRacksAPolicyGives(t *testing.T) {
	w := newTeam(t)
	ctx := t.Context()
	w.env.User(t, "mel", false)
	w.joins(t, "sam", core.RoleAdministrator)
	w.joins(t, "mel", core.RoleMember)
	opened, err := w.core.Open(ctx, w.pat.actor, "team")
	require.NoError(t, err)
	c := gatewaytest.Connect(t, w.gw, opened.ID, "test", mcptest.New(t))
	gatewaytest.SetMode(t, w.gw, c, gateway.ModeDirect, "echo")
	_, err = w.core.AddRack(ctx, w.pat.actor, "team", "review")
	require.NoError(t, err)
	_, err = w.core.AddRack(ctx, w.pat.actor, "team", "deploy")
	require.NoError(t, err)

	// How it starts: default to all members, the new racks to nobody.
	view, err := w.core.Policies(ctx, w.pat.actor, "team")
	require.NoError(t, err)
	require.Equal(t, []core.Policy{
		{Rack: "default", Everyone: true, Groups: []string{}, Members: []string{}},
		{Rack: "deploy", Groups: []string{}, Members: []string{}},
		{Rack: "review", Groups: []string{}, Members: []string{}},
	}, view.Policies)
	require.Equal(t, []string{"default"}, rackNames(t, w, "mel"))
	require.Equal(t, []string{"default", "deploy", "review"}, rackNames(t, w, "sam"), "those who run it use every rack")

	// A rack that is not given is not there for a member: served, named
	// in a token, or listed for one.
	mel := w.as(t, "mel")
	_, err = w.core.Serve(ctx, mel.actor, "@team/review")
	require.ErrorIs(t, err, core.ErrNotFound)
	_, err = w.core.Serve(ctx, mel.actor, "@team/nothing")
	require.ErrorIs(t, err, core.ErrNotFound, "as a rack nobody made is")
	_, _, err = w.core.CreateToken(ctx, mel.actor, core.NewToken{Name: "agent", Rack: "@team/review"})
	require.ErrorIs(t, err, core.ErrNotFound)
	account, err := w.core.Account(ctx, mel.actor)
	require.NoError(t, err)
	require.Equal(t, []core.TokenRack{{Namespace: "mel", Own: true, Name: "default"}, {Namespace: "team", Name: "default"}}, account.Racks)

	// Given by name, with a group, and with everybody.
	require.NoError(t, w.core.GiveRack(ctx, w.pat.actor, "team", "review", core.Grantee{Member: "mel"}))
	require.NoError(t, w.core.GiveRack(ctx, w.pat.actor, "team", "review", core.Grantee{Member: "mel"}), "given twice is given once")
	require.Equal(t, []string{"default", "review"}, rackNames(t, w, "mel"))
	_, err = w.core.AddGroup(ctx, w.pat.actor, "team", "releasers")
	require.NoError(t, err)
	require.NoError(t, w.core.GiveRack(ctx, w.pat.actor, "team", "deploy", core.Grantee{Group: "releasers"}))
	require.Equal(t, []string{"default", "review"}, rackNames(t, w, "mel"), "the group has nobody in it yet")
	require.NoError(t, w.core.AddGroupMember(ctx, w.pat.actor, "team", "releasers", "mel"))
	require.Equal(t, []string{"default", "deploy", "review"}, rackNames(t, w, "mel"))

	// A token for a rack is served it while its person is given it.
	mel = w.as(t, "mel")
	secret, _, err := w.core.CreateToken(ctx, mel.actor, core.NewToken{Name: "release agent", Rack: "@team/deploy"})
	require.NoError(t, err)
	served, err := w.core.Serve(ctx, w.program(t, "a member's agent", secret).actor, "")
	require.NoError(t, err)
	rack, _ := served.Rack()
	require.Equal(t, "@team/deploy", rack.Address())
	require.NoError(t, w.core.RemoveGroupMember(ctx, w.pat.actor, "team", "releasers", "mel"))
	_, err = w.core.Serve(ctx, w.program(t, "a member's agent", secret).actor, "")
	require.ErrorIs(t, err, core.ErrNotFound, "out of the group, the rack is no longer theirs")
	require.NoError(t, w.core.AddGroupMember(ctx, w.pat.actor, "team", "releasers", "mel"))
	_, err = w.core.Serve(ctx, w.program(t, "a member's agent", secret).actor, "")
	require.NoError(t, err)
	require.NoError(t, w.core.RemoveGroup(ctx, w.pat.actor, "team", "releasers"))
	_, err = w.core.Serve(ctx, w.program(t, "a member's agent", secret).actor, "")
	require.ErrorIs(t, err, core.ErrNotFound, "what a group was given goes with the group")

	// Taken back from everybody, a member is served nothing by default,
	// and still what they are given by name.
	require.NoError(t, w.core.TakeRack(ctx, w.pat.actor, "team", "default", core.Grantee{Everyone: true}))
	require.ErrorIs(t, w.core.TakeRack(ctx, w.pat.actor, "team", "default", core.Grantee{Everyone: true}), core.ErrNotFound)
	mel = w.as(t, "mel")
	require.Equal(t, []string{"review"}, rackNames(t, w, "mel"))
	_, err = w.core.Serve(ctx, mel.actor, "@team/default")
	require.ErrorIs(t, err, core.ErrNotFound)
	served, err = w.core.Serve(ctx, mel.actor, "@team/review")
	require.NoError(t, err)
	_, err = w.core.OfferedTools(ctx, served)
	require.NoError(t, err)
	require.NoError(t, w.core.TakeRack(ctx, w.pat.actor, "team", "review", core.Grantee{Member: "mel"}))
	require.Empty(t, rackNames(t, w, "mel"), "a member given none is served nothing")
	// Those who run it are held to no policy: an administrator calls a
	// tool through the default rack nobody is given.
	sam := w.as(t, "sam")
	served, err = w.core.Serve(ctx, sam.actor, "@team/default")
	require.NoError(t, err)
	res, err := w.core.CallTool(ctx, served, "test__echo", json.RawMessage(`{"text":"hi"}`))
	require.NoError(t, err)
	require.False(t, res.IsError, gatewaytest.Text(t, res))

	// What cannot be given, and who gives.
	for name, c := range map[string]struct {
		rack string
		to   core.Grantee
		want error
	}{
		"a rack nobody made":          {"nothing", core.Grantee{Everyone: true}, core.ErrNotFound},
		"a group nobody made":         {"review", core.Grantee{Group: "nothing"}, core.ErrNotFound},
		"somebody outside":            {"review", core.Grantee{Member: "ada"}, auth.ErrNotMember},
		"nobody":                      {"review", core.Grantee{}, auth.ErrGrantee},
		"two things at once":          {"review", core.Grantee{Everyone: true, Member: "mel"}, auth.ErrGrantee},
		"a rack of another namespace": {"spare", core.Grantee{Everyone: true}, core.ErrNotFound},
	} {
		require.ErrorIs(t, w.core.GiveRack(ctx, w.pat.actor, "team", c.rack, c.to), c.want, name)
	}
	mel = w.as(t, "mel")
	_, err = w.core.Policies(ctx, mel.actor, "team")
	require.ErrorIs(t, err, core.ErrRefused)
	require.ErrorIs(t, w.core.GiveRack(ctx, mel.actor, "team", "review", core.Grantee{Member: "mel"}), core.ErrRefused, "nobody gives themselves a rack")
	_, err = w.core.Policies(ctx, w.pat.actor, core.Own)
	require.ErrorIs(t, err, core.ErrNotFound, "a person's own namespace has no policies")
	// Nothing through the agent endpoint gives a rack, whoever it is.
	through, err := w.core.Serve(ctx, w.pat.actor, "@team/default")
	require.NoError(t, err)
	require.ErrorIs(t, w.core.GiveRack(ctx, through, "team", "review", core.Grantee{Everyone: true}), core.ErrRefused)

	// Removing a rack takes its policy, and a member who leaves takes
	// what they were given by name.
	require.NoError(t, w.core.GiveRack(ctx, w.pat.actor, "team", "review", core.Grantee{Member: "mel"}))
	require.NoError(t, w.core.RemoveMember(ctx, w.pat.actor, "team", "mel"))
	require.NoError(t, w.core.RemoveRack(ctx, w.pat.actor, "team", "deploy"))
	view, err = w.core.Policies(ctx, w.pat.actor, "team")
	require.NoError(t, err)
	require.Equal(t, []core.Policy{
		{Rack: "default", Groups: []string{}, Members: []string{}},
		{Rack: "review", Groups: []string{}, Members: []string{}},
	}, view.Policies)
}
