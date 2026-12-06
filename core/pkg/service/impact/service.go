// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package impact plans the delete of records: every record that the delete touches, the
// picks for each, and the default. It applies a delete with the caller's picks.
package impact

import (
	"context"
	"fmt"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Deleter plans and applies the delete of the records of one type.
type Deleter struct {
	// Plan returns the records that deleting ids removes, ids included, and what the
	// delete does to each record that holds one of them. It reads snap only.
	Plan func(ctx context.Context, snap gorp.Snapshot, ids []resource.ID) (
		removed []resource.ID,
		effects gorp.DeleteEffects,
		err error,
	)
	// Delete deletes removed in tx, with the effects that Plan returned for them in tx.
	Delete func(
		ctx context.Context,
		tx gorp.Tx,
		removed []resource.ID,
		effects gorp.DeleteEffects,
	) error
	// Stop stops what removed runs before it is deleted, such as a running task, and
	// waits for it. Service.Stop calls it outside any transaction or snapshot. Nil
	// stops nothing.
	Stop func(ctx context.Context, removed []resource.ID) error
	// Entries returns the records beyond the holders of removed that the delete
	// touches, with the effects that Plan returned for removed, such as the tombstones
	// that a channel delete replaces. Its entries offer no choice. hidden holds the
	// entries that visible hides beyond their records, which count in Plan.Hidden. An
	// entry for a record that already holds an effect of the delete gives its notes to
	// that record's entry, so each record has one. It reads snap only. Nil adds none.
	Entries func(
		ctx context.Context,
		snap gorp.Snapshot,
		removed []resource.ID,
		effects gorp.DeleteEffects,
		visible func(resource.ID) bool,
	) (shown, hidden []Entry, err error)
}

// deleteChange names a delete of records in its token, as its API arm does.
const deleteChange = "delete"

// ServiceConfig is the configuration for opening an impact service.
type ServiceConfig struct {
	// Deleters plans and deletes each type of record that a delete may remove: the
	// records that the caller deletes, and the records that the caller picks to delete.
	//
	// [REQUIRED]
	Deleters map[resource.Type]Deleter
	// RecordOf returns the record that the holder of a reference stands for.
	//
	// [REQUIRED]
	RecordOf func(holder gorp.Target) resource.ID
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Deleters = override.Nil(c.Deleters, other.Deleters)
	c.RecordOf = override.Nil(c.RecordOf, other.RecordOf)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New("impact")
	v.NotNil("deleters", c.Deleters)
	v.NotNil("record_of", c.RecordOf)
	return v.Error()
}

// Service plans and applies the delete of records.
type Service struct{ cfg ServiceConfig }

// OpenService opens a Service from cfgs.
func OpenService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// PlanChangedError is the error of an Apply whose plan changed after the caller
// planned.
type PlanChangedError struct {
	// Plan is the plan as it is now, as the caller may see it.
	Plan Plan
}

// Error implements error.
func (PlanChangedError) Error() string {
	return "the records that the change touches changed"
}

// PlanOptions are the inputs of the caller to Plan.
type PlanOptions struct {
	// Picks maps the record of a visible entry to the pick for it. An entry with no
	// pick takes its default.
	Picks map[resource.ID]Effect
	// Hidden is the pick for every entry that Visible hides and that allows it. Nil
	// leaves those entries at their defaults.
	Hidden *Effect
	// Visible reports whether the caller may see a record. An entry whose record it
	// cannot see counts in Plan.Hidden instead. Nil sees every record.
	Visible func(resource.ID) bool
}

// Plan returns every record that the delete of records touches with the picks of opts,
// as seen by snap, and the token that Apply checks. A delete pick on a record adds it
// to the delete, as Apply does. A pick for a record that the plan does not reach has no
// effect, and the token does not hold it. Plan writes nothing. A pick that is not a
// choice, or that no entry of its record offers, fails with a validation error, and so
// does a record of a type that the service cannot delete.
func (s *Service) Plan(
	ctx context.Context,
	snap gorp.Snapshot,
	records []resource.ID,
	opts PlanOptions,
) (Plan, error) {
	chosen, err := NewPicks(opts)
	if err != nil {
		return Plan{}, err
	}
	r, err := s.resolve(ctx, snap, records, chosen)
	if err != nil {
		return Plan{}, err
	}
	r.plan.Token = Token(deleteChange, records, r.plan)
	return r.plan, nil
}

// ApplyOptions are the inputs of the caller to Apply.
type ApplyOptions struct {
	// Token is the token of the plan that the caller saw. Empty skips the check.
	Token string
	// Picks are the picks of PlanOptions.Picks.
	Picks map[resource.ID]Effect
	// Hidden is the pick of PlanOptions.Hidden.
	Hidden *Effect
	// Visible reports whether the caller may see a record, as PlanOptions.Visible does.
	Visible func(resource.ID) bool
}

// Picks are the picks of PlanOptions, checked by NewPicks.
type Picks struct {
	named   map[resource.ID]Effect
	hidden  *Effect
	visible func(resource.ID) bool
}

// NewPicks returns the picks of opts. A pick that is not a choice fails with a
// validation error for the pick with the smallest record.
func NewPicks(opts PlanOptions) (Picks, error) {
	if opts.Hidden != nil && !isChoice(*opts.Hidden) {
		return Picks{}, errors.Wrapf(
			validate.ErrValidation,
			"%s is not a choice",
			*opts.Hidden,
		)
	}
	var invalid []resource.ID
	for id, pick := range opts.Picks {
		if !isChoice(pick) {
			invalid = append(invalid, id)
		}
	}
	if len(invalid) > 0 {
		return Picks{}, errors.Wrapf(
			validate.ErrValidation,
			"%s is not a choice",
			opts.Picks[slices.MinFunc(invalid, compareRecords)],
		)
	}
	return Picks{named: opts.Picks, hidden: opts.Hidden, visible: opts.Visible}, nil
}

// isChoice reports whether e is a word that a pick may take.
func isChoice(e Effect) bool {
	switch e {
	case EffectCancel, EffectDelete, EffectDrop, EffectRetarget, EffectKeep:
		return true
	case EffectRestrict, EffectCascade, EffectDetach, EffectRename, EffectUpdateText:
		return false
	}
	return false
}

// sees reports whether the caller may see r.
func (p Picks) sees(r resource.ID) bool { return p.visible == nil || p.visible(r) }

// Of returns the pick for e when e offers it, else the default of e, or nothing when e
// has no default. A pick names a record and reaches each entry of that record that
// offers it. A pick that names a hidden entry does not reach it, and the hidden pick
// reaches only a hidden entry that offers it. Check refuses a pick that no entry of its
// record offers.
func (p Picks) Of(e Entry) Effect {
	var (
		pick Effect
		ok   bool
	)
	switch {
	case p.sees(e.Record):
		pick, ok = p.named[e.Record]
	case p.hidden != nil:
		pick, ok = *p.hidden, true
	}
	if ok && slices.Contains(e.Choices, pick) {
		return pick
	}
	if e.Default == nil {
		return ""
	}
	return *e.Default
}

// Check fails with a validation error when a pick names a record of entries that no
// entry of that record offers, for the smallest such record. A pick for a record that
// entries do not hold, or that the caller cannot see, has no effect.
func (p Picks) Check(entries []Entry) error {
	if len(p.named) == 0 {
		return nil
	}
	picked, offered := make(set.Set[resource.ID]), make(set.Set[resource.ID])
	for _, e := range entries {
		pick, ok := p.named[e.Record]
		if !ok || !p.sees(e.Record) {
			continue
		}
		picked.Add(e.Record)
		if slices.Contains(e.Choices, pick) {
			offered.Add(e.Record)
		}
	}
	var refused []resource.ID
	for r := range picked {
		if !offered.Contains(r) {
			refused = append(refused, r)
		}
	}
	if len(refused) == 0 {
		return nil
	}
	r := slices.MinFunc(refused, compareRecords)
	return errors.Wrapf(
		validate.ErrValidation,
		"entry %s cannot take %s",
		r,
		p.named[r],
	)
}

// Apply deletes records in tx with the picks of opts. It plans the delete with the
// picks in tx, as Plan does, and fails with a PlanChangedError before any write when
// opts.Token names another plan; an empty token skips the check. With no picks, no
// hidden pick, and no token, it returns a plan with no entries. Otherwise it returns
// the entries that it applied, as opts.Visible lets the caller see them. A restrict
// entry that takes cancel fails Apply with the gorp.RestrictError of its record. Each
// type's records go through its Deleter, each holder before what it holds. Picks fail
// as they fail Plan.
func (s *Service) Apply(
	ctx context.Context,
	tx gorp.Tx,
	records []resource.ID,
	opts ApplyOptions,
) (Plan, error) {
	chosen, err := NewPicks(PlanOptions{
		Picks:   opts.Picks,
		Hidden:  opts.Hidden,
		Visible: opts.Visible,
	})
	if err != nil {
		return Plan{}, err
	}
	r, err := s.resolve(ctx, tx, records, chosen)
	if err != nil {
		return Plan{}, err
	}
	if opts.Token != "" {
		if t := Token(deleteChange, records, r.plan); t != opts.Token {
			r.plan.Token = t
			return Plan{}, PlanChangedError{Plan: r.plan}
		}
		r.plan.Token = opts.Token
	}
	if r.cancel != nil {
		return Plan{}, *r.cancel
	}
	for _, b := range r.last.batches {
		if err = b.deleter.Delete(ctx, tx, b.removed, b.effects); err != nil {
			return Plan{}, err
		}
	}
	if len(opts.Picks) == 0 && opts.Hidden == nil && opts.Token == "" {
		return Plan{Records: records}, nil
	}
	return r.plan, nil
}

// Stopping returns the records that the delete of records with the picks of opts
// removes and whose Deleter has a Stop, as snap sees it and as Apply plans. It returns
// none when the plan cancels the delete or opts.Token names another plan, since Apply
// then deletes nothing. Picks fail as they fail Plan. Stopping writes nothing.
func (s *Service) Stopping(
	ctx context.Context,
	snap gorp.Snapshot,
	records []resource.ID,
	opts ApplyOptions,
) ([]resource.ID, error) {
	chosen, err := NewPicks(PlanOptions{
		Picks:   opts.Picks,
		Hidden:  opts.Hidden,
		Visible: opts.Visible,
	})
	if err != nil {
		return nil, err
	}
	r, err := s.resolve(ctx, snap, records, chosen)
	if err != nil || r.cancel != nil {
		return nil, err
	}
	if opts.Token != "" && Token(deleteChange, records, r.plan) != opts.Token {
		return nil, nil
	}
	var stopping []resource.ID
	for _, b := range r.last.batches {
		if b.deleter.Stop != nil {
			stopping = append(stopping, b.removed...)
		}
	}
	return stopping, nil
}

// Stop runs the Stop of the Deleter of each type on its records of ids, which
// Stopping returned. Run it outside any transaction and snapshot, before Apply, since
// a Stop waits on writes that others commit. Stop deletes nothing.
func (s *Service) Stop(ctx context.Context, ids []resource.ID) error {
	for t, of := range byType(ids) {
		if err := s.cfg.Deleters[t].Stop(ctx, of); err != nil {
			return err
		}
	}
	return nil
}

// Seen returns p for a change to records, with the entries whose records visible hides
// counted in Hidden by effect instead. Nil visible sees every record.
func Seen(p Plan, records []resource.ID, visible func(resource.ID) bool) Plan {
	p.Records = records
	if visible == nil {
		return p
	}
	first := slices.IndexFunc(p.Entries, func(e Entry) bool {
		return !visible(e.Record)
	})
	if first < 0 {
		return p
	}
	entries := make([]Entry, first, len(p.Entries)-1)
	copy(entries, p.Entries)
	for _, e := range p.Entries[first:] {
		if visible(e.Record) {
			entries = append(entries, e)
		} else {
			p.Hidden.count(e.Effect)
		}
	}
	p.Entries = entries
	return p
}

// resolution is the plan of a delete with picks, and what applying it does.
type resolution struct {
	// plan holds the entries that the delete touches with the picks, as the caller sees
	// them, with no token.
	plan Plan
	// last is the plan of the last delete, with every record that picks add.
	last planned
	// cancel is the error of the first entry that takes cancel, or nil.
	cancel *gorp.RestrictError
}

// resolve plans the delete of records in snap with chosen, then plans again with each
// record that picks add to it. The plan holds the entries of the last plan and, for the
// records that picks added, the entries that earlier plans gave them, sorted by record.
func (s *Service) resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	records []resource.ID,
	chosen Picks,
) (resolution, error) {
	var (
		r       resolution
		all     = records
		earlier []Entry
		deleted = set.New(records...)
	)
	for {
		p, err := s.planDelete(ctx, snap, all, chosen.visible)
		if err != nil {
			return resolution{}, err
		}
		picked, cancel, err := choose(p, chosen)
		if err != nil {
			return resolution{}, err
		}
		if r.cancel == nil {
			r.cancel = cancel
		}
		var more []resource.ID
		for _, rec := range picked {
			if !deleted.Contains(rec) {
				deleted.Add(rec)
				more = append(more, rec)
			}
		}
		r.last = p
		if len(more) == 0 {
			break
		}
		earlier = append(earlier, p.Entries...)
		all = append(slices.Clip(all), more...)
	}
	applied := Plan{Entries: r.last.Entries, Kept: r.last.Kept, Hidden: r.last.Hidden}
	if len(earlier) > 0 {
		applied.Entries = withEarlier(r.last.Entries, earlier)
	}
	r.plan = Seen(applied, records, chosen.visible)
	return r, nil
}

// withEarlier returns entries and each entry of earlier for a record that entries do
// not hold, sorted by record.
func withEarlier(entries, earlier []Entry) []Entry {
	held := set.New[resource.ID]()
	for _, e := range entries {
		held.Add(e.Record)
	}
	merged := slices.Clone(entries)
	for _, e := range earlier {
		if !held.Contains(e.Record) {
			held.Add(e.Record)
			merged = append(merged, e)
		}
	}
	slices.SortFunc(merged, CompareEntries)
	return merged
}

// choose applies chosen to the entries of p. It returns the records that the picks
// delete, and the error of the first entry that takes cancel, in the order that the
// delete reaches the entries. A pick that chosen.Check refuses fails.
func choose(p planned, chosen Picks) ([]resource.ID, *gorp.RestrictError, error) {
	if err := chosen.Check(p.Entries); err != nil {
		return nil, nil, err
	}
	var (
		records   []resource.ID
		cancelled set.Set[resource.ID]
	)
	for _, e := range p.Entries {
		switch pick := chosen.Of(e); pick {
		case EffectCancel:
			if cancelled == nil {
				cancelled = set.New[resource.ID]()
			}
			cancelled.Add(e.Record)
		case EffectDelete:
			records = append(records, e.Record)
		case EffectRestrict, EffectCascade, EffectDetach, EffectRename, EffectDrop,
			EffectRetarget, EffectKeep, EffectUpdateText:
			// No entry of a record delete offers these.
		}
	}
	for _, r := range p.restricts {
		if cancelled.Contains(r) {
			restrict := p.cancels[r]
			return records, &restrict, nil
		}
	}
	return records, nil, nil
}

// count counts one hidden entry with effect e.
func (h *Hidden) count(e Effect) {
	switch e {
	case EffectRestrict:
		h.Restrict++
	case EffectCascade:
		h.Cascade++
	case EffectDetach:
		h.Detach++
	case EffectRename:
		h.Rename++
	case EffectDelete:
		h.Delete++
	case EffectDrop:
		h.Drop++
	case EffectRetarget:
		h.Retarget++
	case EffectKeep:
		h.Keep++
	case EffectUpdateText:
		h.UpdateText++
	case EffectCancel:
		panic(fmt.Sprintf("[impact] - no hidden count for effect %q", e))
	}
}
