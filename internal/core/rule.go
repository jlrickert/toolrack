package core

import (
	"cmp"
	"context"

	"github.com/jlrickert/toolrack/internal/gateway"
)

// The rule of a custom tool, as its person works on it: a working copy
// that is kept as they write, the versions they submitted, and the one a
// call reads. A tool is set to a version with ChangeTools, as every mode
// is set.

type (
	// RuleVersion is one rule a person submitted for a tool in a rack.
	RuleVersion = gateway.RuleVersion
	// RuleView is a tool's rule in a rack as its person works on it.
	RuleView = gateway.RuleView
	// RuleCheck is how a rule being written stands.
	RuleCheck = gateway.RuleCheck
)

// MaxRuleVersions is how many versions of a rule a tool keeps in a rack.
const MaxRuleVersions = gateway.MaxRuleVersions

// RuleRef names one tool of a connection in a rack.
type RuleRef struct {
	// Rack is the rack's name. Empty is the default.
	Rack       string
	Connection ConnectionRef
	Tool       int64
}

// rule settles who may and finds what a RuleRef names.
func (s *Service) rule(ctx context.Context, a Actor, act Action, namespace string, ref RuleRef) (ns Namespace, connection, rack int64, err error) {
	if ns, err = s.tools(a, act, namespace); err != nil {
		return ns, 0, 0, err
	}
	if connection, err = s.find(ctx, ns, ref.Connection); err != nil {
		return ns, 0, 0, err
	}
	rack, err = s.rackID(ctx, ns, ref.Rack)
	return ns, connection, rack, err
}

// Rule returns the rule of a tool in a rack: its versions, which of them a
// call reads, and the actor's own working copy.
func (s *Service) Rule(ctx context.Context, a Actor, namespace string, ref RuleRef) (RuleView, error) {
	ns, connection, rack, err := s.rule(ctx, a, Read, namespace, ref)
	if err != nil {
		return RuleView{}, err
	}
	v, err := s.gateway.Rule(ctx, ns.ID, connection, rack, ref.Tool, a.Person.ID)
	return v, found(err)
}

// EditRule keeps text as the actor's working copy of a tool's rule in a
// rack, and says how it stands: in words why it could not be submitted as
// it is, which arguments it reads that the tool does not list, and how it
// reads tidied. Empty text takes the working copy away. No call reads a
// working copy.
//
// It is a managing act, like everything that leads to a tool's mode:
// nothing that comes through the agent endpoint has it.
func (s *Service) EditRule(ctx context.Context, a Actor, namespace string, ref RuleRef, text string) (RuleCheck, error) {
	ns, connection, rack, err := s.rule(ctx, a, Manage, namespace, ref)
	if err != nil {
		return RuleCheck{}, err
	}
	c, err := s.gateway.EditRule(ctx, ns.ID, connection, rack, ref.Tool, a.Person.ID, text)
	return c, found(err)
}

// TidyRule returns a rule written in the standard layout, which means what
// the rule means. It reads and keeps nothing, so anyone may ask. A rule
// that cannot be tidied is refused in words.
func (s *Service) TidyRule(text string) (string, error) {
	if s.gateway == nil {
		return "", ErrNoGateway
	}
	return s.gateway.TidyRule(text)
}

// SubmitRule makes text the next version of a tool's rule in a rack and
// takes the actor's working copy away. A rule that cannot be used is
// refused in words. The version is read by no call until the tool is set
// to it with ChangeTools.
func (s *Service) SubmitRule(ctx context.Context, a Actor, namespace string, ref RuleRef, text string) (RuleVersion, error) {
	ns, connection, rack, err := s.rule(ctx, a, Manage, namespace, ref)
	if err != nil {
		return RuleVersion{}, err
	}
	v, err := s.gateway.SubmitRule(ctx, ns.ID, connection, rack, ref.Tool, a.Person.ID, text)
	if err != nil {
		return RuleVersion{}, found(err)
	}
	v.MadeBy = a.Person.Username
	s.log.Info("rule submitted", "by", a.Person.Username, "namespace", ns.Name, "connection", connection, "rack", cmp.Or(ref.Rack, DefaultRack), "tool", ref.Tool, "version", v.N)
	return v, nil
}
