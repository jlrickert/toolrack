package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jlrickert/toolrack/internal/gateway"
)

// Connectors is an extension's handle on the connector services the
// operator configured: the programs behind hosted connections. toolrackd
// passes one to Init in Env.
//
// Without an extension, every configured connector is for everyone. An
// extension that calls Decide answers, for each person, whether they may
// use a connector and which of its features. toolrackd asks every time a
// person is shown a connector, adds a connection to one, or an agent of
// theirs lists or calls a tool that comes from one, and holds no answer
// between requests: an answer that changes takes effect at once. It is
// asked often, so an extension keeps its answers in memory.
type Connectors struct {
	reg *connectorRegistry
}

// Connector is a configured connector service, as it describes itself.
type Connector struct {
	// Name is the operator's name for it, from the configuration. It is
	// what a decision is asked about.
	Name string
	// Title is the service's own text.
	Title    string
	Features []ConnectorFeature
	// Unreachable is true when the service did not answer just now. The
	// rest is then what it last said, which may be nothing.
	Unreachable bool
}

// ConnectorFeature is a part of a connector that is allowed apart from the
// rest: the tools it covers are offered only to a person allowed it.
type ConnectorFeature struct {
	Name string
	// Title is the service's own text.
	Title string
}

// ConnectorAccess is what one person may do with one connector.
type ConnectorAccess struct {
	// Use says the person may add the connector and be offered its tools.
	// When it is false the person is not shown the connector at all.
	Use bool
	// Features names the features the person may use, by ConnectorFeature's
	// Name. A tool that belongs to no feature needs only Use.
	Features []string
}

// Decider answers what a person may do with a connector. userID is the
// stable id of an account (User.ID), and connector a Connector's Name. An
// error fails the request that asked: nothing is offered on a guess.
type Decider func(ctx context.Context, userID int64, connector string) (ConnectorAccess, error)

// connectorRegistry collects deciders while Init runs.
type connectorRegistry struct {
	deciders []Decider
	sealed   bool
	// list is the gateway's, set once it is built.
	list func(ctx context.Context) []gateway.ConnectorInfo
}

// Decide registers the function that answers who may use a connector. Call
// it from Init; later calls fail. When more than one extension decides, a
// person may do what all of them allow.
func (c *Connectors) Decide(fn Decider) error {
	switch {
	case c == nil || c.reg == nil:
		return errors.New("connectors: there is no server to decide for")
	case c.reg.sealed:
		return errors.New("connectors: who decides can only be said from Init")
	case fn == nil:
		return errors.New("connectors: Decide needs a function")
	}
	c.reg.deciders = append(c.reg.deciders, fn)
	return nil
}

// List returns the configured connectors by name, each as its service
// describes it. It asks the services, which may take a moment the first
// time, so call it when a request needs it and not from Init.
func (c *Connectors) List(ctx context.Context) []Connector {
	if c == nil || c.reg == nil || c.reg.list == nil {
		return nil
	}
	infos := c.reg.list(ctx)
	out := make([]Connector, 0, len(infos))
	for _, info := range infos {
		one := Connector{Name: info.Name, Title: info.Title, Unreachable: info.Unreachable}
		for _, f := range info.Features {
			one.Features = append(one.Features, ConnectorFeature{Name: f.Name, Title: f.Title})
		}
		out = append(out, one)
	}
	return out
}

// access is what the gateway asks. With nobody deciding, every configured
// connector, and all of it, is for everyone.
func (r *connectorRegistry) access() gateway.AccessFunc {
	return func(ctx context.Context, userID int64, connector string) (gateway.Access, error) {
		if len(r.deciders) == 0 {
			return gateway.Access{Use: true, All: true}, nil
		}
		out := gateway.Access{Use: true}
		for i, decide := range r.deciders {
			a, err := decide(ctx, userID, connector)
			if err != nil {
				return gateway.Access{}, fmt.Errorf("connectors: decide: %w", err)
			}
			if !a.Use {
				return gateway.Access{}, nil
			}
			if i == 0 {
				out.Features = slices.Clone(a.Features)
				continue
			}
			out.Features = slices.DeleteFunc(out.Features, func(f string) bool { return !slices.Contains(a.Features, f) })
		}
		return out, nil
	}
}
