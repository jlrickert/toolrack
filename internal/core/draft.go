package core

import (
	"context"

	"github.com/jlrickert/toolrack/internal/gateway"
)

// Drafts: lists of calls an agent wrote for a person to read and apply.
//
// An agent writes a draft with toolrack's own tools, through CallTool, and
// only in the rack it is served. Everything here is a person's side of it:
// reading a draft, sending it back, throwing it away, and applying it.
// Those that decide manage, so nothing asked through the agent endpoint
// does any of them: an agent never applies what it wrote.

// A draft and its steps, as the gateway holds them.
type (
	Draft       = gateway.Draft
	DraftStep   = gateway.DraftStep
	DraftFilter = gateway.DraftFilter
)

// MaxRule bounds the rule of a custom tool, in characters.
const MaxRule = gateway.MaxRule

// MaxDraftNote bounds the note a draft is sent back with, in characters.
const MaxDraftNote = gateway.MaxDraftNote

// The states of a draft and of a step.
const (
	DraftOpen      = gateway.DraftOpen
	DraftApplying  = gateway.DraftApplying
	DraftApplied   = gateway.DraftApplied
	DraftDiscarded = gateway.DraftDiscarded

	StepPending   = gateway.StepPending
	StepSkipped   = gateway.StepSkipped
	StepOK        = gateway.StepOK
	StepToolError = gateway.StepToolError
	StepFailed    = gateway.StepFailed
	StepUnknown   = gateway.StepUnknown
)

// DraftsView is a page of a namespace's drafts.
type DraftsView struct {
	Namespace Namespace
	Drafts    []Draft
	// Total is how many drafts the filter matches.
	Total int
}

// Drafts lists a namespace's drafts: those still to decide about first,
// then the newest.
func (s *Service) Drafts(ctx context.Context, a Actor, namespace string, f DraftFilter) (DraftsView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return DraftsView{}, err
	}
	v := DraftsView{Namespace: ns}
	if v.Drafts, v.Total, err = s.gateway.Drafts(ctx, ns.ID, f); err != nil {
		return DraftsView{}, err
	}
	return v, nil
}

// DraftView is one draft with its steps.
type DraftView struct {
	Namespace Namespace
	Draft     Draft
	Steps     []DraftStep
}

// Draft returns one of a namespace's drafts with its steps: what each
// would call, and, once it was applied, how each went.
func (s *Service) Draft(ctx context.Context, a Actor, namespace string, id int64) (DraftView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return DraftView{}, err
	}
	v := DraftView{Namespace: ns}
	if v.Draft, v.Steps, err = s.gateway.Draft(ctx, ns.ID, id); err != nil {
		return DraftView{}, found(err)
	}
	return v, nil
}

// ApplyDraft runs the steps of a draft for the actor, who read it at
// version: a draft its agent changed since is refused in words, and nothing
// runs. steps names the steps to run, by id; the others are skipped. The
// steps run after this returns, in order, each checked again before it
// runs. Draft says how far they got.
func (s *Service) ApplyDraft(ctx context.Context, a Actor, namespace string, id int64, version int, steps []int64) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.gateway.ApplyDraft(ctx, ns.ID, id, a.caller(), version, steps); err != nil {
		return found(err)
	}
	s.log.Info("draft applied", "by", a.Person.Username, "namespace", ns.Name, "draft", id, "version", version, "steps", len(steps))
	return nil
}

// NoteDraft sends an open draft back to its agent with a note, which the
// agent reads with the draft.
func (s *Service) NoteDraft(ctx context.Context, a Actor, namespace string, id int64, note string) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.gateway.NoteDraft(ctx, ns.ID, id, note); err != nil {
		return found(err)
	}
	s.log.Info("draft sent back", "by", a.Person.Username, "namespace", ns.Name, "draft", id)
	return nil
}

// DiscardDraft throws an open draft away. Nothing in it runs.
func (s *Service) DiscardDraft(ctx context.Context, a Actor, namespace string, id int64) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.gateway.DiscardDraft(ctx, ns.ID, id, a.Person.ID); err != nil {
		return found(err)
	}
	s.log.Info("draft discarded", "by", a.Person.Username, "namespace", ns.Name, "draft", id)
	return nil
}
