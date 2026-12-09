package gateway

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/netguard"
)

// userError reports whether err is written for a person.
func userError(t *testing.T, err error, about string) {
	t.Helper()
	var ue UserError
	require.ErrorAs(t, err, &ue, about)
}

func TestConnectionNames(t *testing.T) {
	for _, ok := range []string{"notes", "a", "my-notes-2", strings.Repeat("a", maxNameLen)} {
		require.NoError(t, checkName(ok), ok)
	}
	for _, bad := range []string{"", "Notes", "my_notes", "my__notes", "-notes", "notes-", "my--notes", "my notes",
		strings.Repeat("a", maxNameLen+1), ReservedName} {
		userError(t, checkName(bad), bad)
	}
}

func TestAddresses(t *testing.T) {
	require.NoError(t, checkAddress("https://mcp.example.com/mcp"))
	require.NoError(t, checkAddress("http://mcp.example.com:8080"))
	for bad, says := range map[string]string{ //nolint:gosec // the address with a password is made up, and refused
		"mcp.example.com":                                               "http or https URL",
		"file:///etc/passwd":                                            "http or https URL",
		"https://sam:secret@mcp.example.com/":                           "username or password",
		"https://mcp.example.com/#part":                                 "fragment",
		"https://mcp.example.com/" + strings.Repeat("a", maxAddressLen): "too long",
	} {
		err := checkAddress(bad)
		userError(t, err, bad)
		require.Contains(t, err.Error(), says, bad)
	}
}

func TestCredentialRules(t *testing.T) {
	stored := func(c Credential) Credential {
		t.Helper()
		out, err := c.check()
		require.NoError(t, err)
		return out
	}
	// No credential, said either way.
	require.Equal(t, Credential{Kind: AuthNone}, stored(Credential{}))
	require.Equal(t, Credential{Kind: AuthNone}, stored(Credential{Kind: AuthNone}))
	// A header name left in the form means nothing without the kind.
	require.Equal(t, Credential{Kind: AuthNone}, stored(Credential{Kind: AuthNone, Header: "X-Api-Key"}))
	require.Equal(t, Credential{Kind: AuthBearer, Value: "t"}, stored(Credential{Kind: AuthBearer, Header: "ignored", Value: "t"}))
	require.Equal(t, Credential{Kind: AuthHeader, Header: "X-Api-Key", Value: "k"},
		stored(Credential{Kind: AuthHeader, Header: " X-Api-Key ", Value: "k"}))

	for name, bad := range map[string]Credential{
		"a value and no kind":     {Value: "x"},
		"a value with none":       {Kind: AuthNone, Value: "x"},
		"bearer without a token":  {Kind: AuthBearer},
		"header without a name":   {Kind: AuthHeader, Value: "x"},
		"header without a value":  {Kind: AuthHeader, Header: "X-Api-Key"},
		"a header toolrackd sets": {Kind: AuthHeader, Header: "Host", Value: "x"},
		"the session header":      {Kind: AuthHeader, Header: "Mcp-Session-Id", Value: "x"},
		"a header with a colon":   {Kind: AuthHeader, Header: "X-Key: y", Value: "x"},
		"a second line":           {Kind: AuthBearer, Value: "x\r\nX-Other: y"},
		"too long":                {Kind: AuthBearer, Value: strings.Repeat("x", maxCredentialLen+1)},
		"an unknown kind":         {Kind: "basic", Value: "x"},
	} {
		_, err := bad.check()
		userError(t, err, name)
	}
}

func TestACredentialGoesOverHTTPSOrToAListedAddress(t *testing.T) {
	s := &Service{guard: netguard.Guard{Allow: []netip.Prefix{
		netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("192.0.2.0/24"),
	}}}
	for address, want := range map[string]bool{
		"https://mcp.example.com/mcp": true,
		"http://mcp.example.com/mcp":  false, // a name, whatever it resolves to
		"http://127.0.0.1:9090/mcp":   true,
		"http://localhost:9090/mcp":   true,
		"http://192.0.2.7/mcp":        true,
		"http://198.51.100.7/mcp":     false, // public, and still in the clear
		"http://[::1]:9090/mcp":       false, // not listed
		"not a url":                   false,
	} {
		require.Equal(t, want, s.mayCarryCredential(address), address)
	}
	// With nothing listed, only https.
	none := &Service{}
	require.False(t, none.mayCarryCredential("http://localhost:9090/mcp"))
	require.True(t, none.mayCarryCredential("https://localhost:9090/mcp"))
}
