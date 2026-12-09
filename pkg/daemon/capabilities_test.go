package daemon

import (
	"testing"

	"github.com/jlrickert/toolrack/internal/api"

	"github.com/stretchr/testify/require"
)

func TestCapabilitiesValidate(t *testing.T) {
	reg := newCapabilityRegistry()
	c := &Capabilities{ext: "billing", reg: reg}

	require.NoError(t, c.Add("invoices"))
	require.NoError(t, c.Retire("invoices-preview"))
	// The extension's name joins the ones every toolrackd offers.
	require.Equal(t, append(append([]string{}, api.Core...), "billing.invoices"), reg.offered)
	require.Equal(t, []string{"billing.invoices-preview"}, reg.retired)

	require.ErrorContains(t, c.Add("invoices"), "already declared")
	require.ErrorContains(t, c.Retire("invoices"), "already declared", "a name is offered or retired, not both")
	require.ErrorContains(t, c.Add("billing.usage"), "invalid", "the prefix is added, not chosen")
	require.ErrorContains(t, c.Add("Usage"), "invalid")
	require.ErrorContains(t, c.Add(""), "invalid")

	// Another extension may use the same name: each has its own prefix.
	require.NoError(t, (&Capabilities{ext: "audit", reg: reg}).Add("invoices"))

	reg.sealed = true
	require.ErrorContains(t, c.Add("late"), "Init")
	require.ErrorContains(t, c.Retire("late"), "Init")

	var none *Capabilities
	require.Error(t, none.Add("anything"))
}
