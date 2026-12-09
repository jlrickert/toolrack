package daemon

import (
	"errors"
	"fmt"

	"github.com/jlrickert/toolrack/internal/api"
)

// Capabilities is an extension's handle on the list of capabilities the
// server reports at /api/v1/server. toolrackd passes one to Init in Env.
//
// A capability is a name for something the server can do for the toolrack
// CLI. The CLI does not compare version numbers with a server: a CLI feature
// asks whether the server offers the name it needs. That is what lets one CLI
// work with every build of the server, so the names are a public contract:
//
//   - A released name never changes meaning. Changed behavior gets a new
//     name; offer both for as long as older CLIs should keep working.
//   - To stop offering something, call Retire with its name instead of just
//     dropping the Add. A CLI that still needs it is then told to update,
//     and not that the server lacks the feature.
type Capabilities struct {
	ext string
	reg *capabilityRegistry
}

// capabilityRegistry collects capabilities while Init runs.
type capabilityRegistry struct {
	offered, retired []string
	sealed           bool
}

func newCapabilityRegistry() *capabilityRegistry {
	return &capabilityRegistry{
		offered: append([]string{}, api.Core...),
		retired: append([]string{}, api.CoreRetired...),
	}
}

// Add reports that the server offers a capability. name is lower-case letters
// and digits in groups joined by single hyphens, such as "invoices" or
// "usage-report". The server lists it as "<extension name>.<name>", so it
// cannot collide with the core's names or another extension's. Call it from
// Init; later calls fail.
func (c *Capabilities) Add(name string) error {
	full, err := c.qualify(name)
	if err != nil {
		return err
	}
	c.reg.offered = append(c.reg.offered, full)
	return nil
}

// Retire reports that the server offered a capability once and no longer
// does. It takes the same name Add took. Call it from Init; later calls fail.
func (c *Capabilities) Retire(name string) error {
	full, err := c.qualify(name)
	if err != nil {
		return err
	}
	c.reg.retired = append(c.reg.retired, full)
	return nil
}

// qualify validates name and returns it with the extension's prefix.
func (c *Capabilities) qualify(name string) (string, error) {
	switch {
	case c == nil || c.reg == nil:
		return "", errors.New("capabilities: no server description to add to")
	case c.reg.sealed:
		return "", errors.New("capabilities: capabilities can only be declared from Init")
	case !api.ValidCapabilityName(name):
		return "", fmt.Errorf("capabilities: name %q is invalid: want lower-case letters and digits in groups joined by single hyphens", name)
	}
	full := c.ext + "." + name
	for _, have := range append(append([]string{}, c.reg.offered...), c.reg.retired...) {
		if have == full {
			return "", fmt.Errorf("capabilities: %q is already declared", full)
		}
	}
	return full, nil
}
