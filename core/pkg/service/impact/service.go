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
	// Stop stops what records run before the change deletes or rewrites them, such as a
	// running task, and waits for it. Service.Stop calls it outside any transaction or
	// snapshot. Nil stops nothing.
	Stop func(ctx context.Context, records []resource.ID) error
	// Entries returns the records beyond the holders of removed that the delete
	// touches, with the effects that Plan returned for removed, such as the tombstones
	// that a channel delete replaces. Its entries offer no choice. The plan drops an
	// entry for a record that the delete removes, and an entry for a record that
	// already holds an effect of the delete gives its notes to that record's entry, so
	// each record has one. It reads snap only. Apply and Stopping skip it when they
	// have no token and no picks. Nil adds none.
	Entries func(
		ctx context.Context,
		snap gorp.Snapshot,
		removed []resource.ID,
		effects gorp.DeleteEffects,
	) ([]Entry, error)
}

// deleteChange names a delete of records in its token, as its API arm does.
const deleteChange = "delete"

// ServiceConfig is the configuration for opening an impact service.
type ServiceConfig struct {
	// Deleters plans and deletes each type of record that a delete may remove: the
	// records that the caller deletes, the records that the caller picks to delete, and
	// the records of these types that a cascade deletes. A cascade deletes a record of
	// any other type with no Deleter.
	//
	// [REQUIRED]
	Deleters map[resource.Type]Deleter
	// Drops are the types of records whose restrict entries may take drop: the delete
	// keeps such a record and removes the part of it that holds each deleted record.
	//
	// [OPTIONAL]
	Drops set.Set[resource.Type]
	// RecordOf returns the record that the holder of a reference stands for.
	//
	// [REQUIRED]
	RecordOf func(holder gorp.Target) resource.ID
	// Names returns the name of each of ids as snap sees it, one for each ID in the
	// order of ids, with an empty name for an ID that names no record.
	//
	// [REQUIRED]
	Names func(ctx context.Context, snap gorp.Snapshot, ids []resource.ID) (
		[]string,
		error,
	)
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Deleters = override.Nil(c.Deleters, other.Deleters)
	c.RecordOf = override.Nil(c.RecordOf, other.RecordOf)
	c.Drops = override.Nil(c.Drops, other.Drops)
	c.Names = override.Nil(c.Names, other.Names)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("deleters", c.Deleters)
	v.NotNil("record_of", c.RecordOf)
	v.NotNil("names", c.Names)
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
	// Picks maps the record of an entry to the pick for it. An entry with no pick takes
	// its default.
	Picks map[resource.ID]Effect
	// Allowed reports whether the caller can retrieve a record. Plan.Kept counts only
	// the records that it accepts, and its error fails the plan. Nil accepts each
	// record.
	Allowed func(resource.ID) (bool, error)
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
	r, err := s.resolve(ctx, snap, records, chosen, true, opts.Allowed)
	if err != nil {
		return Plan{}, err
	}
	if r.plan.Token, err = s.token(ctx, snap, records, r.plan); err != nil {
		return Plan{}, err
	}
	return r.plan, nil
}

// token returns the token of p, the plan of the delete of records, with the name of
// each of records and of the record of each entry of p, as snap sees them.
func (s *Service) token(
	ctx context.Context,
	snap gorp.Snapshot,
	records []resource.ID,
	p Plan,
) (string, error) {
	shown := SortedRecords(records)
	for _, e := range p.Entries {
		shown = append(shown, e.Record)
	}
	names, err := s.cfg.Names(ctx, snap, shown)
	if err != nil {
		return "", err
	}
	return Token(deleteChange, records, p, names...), nil
}

// ApplyOptions are the inputs of the caller to Apply.
type ApplyOptions struct {
	// Token is the token of the plan that the caller saw. Empty skips the check.
	Token string
	// Picks are the picks of PlanOptions.Picks.
	Picks map[resource.ID]Effect
	// Allowed is PlanOptions.Allowed.
	Allowed func(resource.ID) (bool, error)
}

// listed reports whether Apply with o returns or checks the entries of its plan. Only
// then does a pick reach an entry of a Deleter's Entries, which offers no choice, so
// an Apply that is not listed skips them.
func (o ApplyOptions) listed() bool { return o.Token != "" || len(o.Picks) > 0 }

// Picks are the picks of PlanOptions, checked by NewPicks.
type Picks struct{ named map[resource.ID]Effect }

// NewPicks returns the picks of opts. A pick that is not a choice fails with a
// validation error for the pick with the smallest record.
func NewPicks(opts PlanOptions) (Picks, error) {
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
			opts.Picks[slices.MinFunc(invalid, resource.ID.Compare)],
		)
	}
	return Picks{named: opts.Picks}, nil
}

// isChoice reports whether e is a word that a pick may take.
func isChoice(e Effect) bool {
	switch e {
	case EffectCancel, EffectDelete, EffectDrop, EffectRetarget, EffectKeep:
		return true
	case EffectRestrict, EffectCascade, EffectDetach, EffectRename, EffectUpdateText:
		fallthrough
	default:
		return false
	}
}

// Of returns the pick for e when e offers it, else the default of e, or nothing when e
// has no default. A pick names a record and reaches each entry of that record that
// offers it. Check refuses a pick that no entry of its record offers.
func (p Picks) Of(e Entry) Effect {
	if pick, ok := p.named[e.Record]; ok && slices.Contains(e.Choices, pick) {
		return pick
	}
	if e.Default == nil {
		return ""
	}
	return *e.Default
}

// Check fails with a validation error when a pick names a record of entries that no
// entry of that record offers, for the smallest such record. A pick for a record that
// entries do not hold has no effect.
func (p Picks) Check(entries []Entry) error {
	if len(p.named) == 0 {
		return nil
	}
	picked, offered := make(set.Set[resource.ID]), make(set.Set[resource.ID])
	for _, e := range entries {
		pick, ok := p.named[e.Record]
		if !ok {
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
	r := slices.MinFunc(refused, resource.ID.Compare)
	return errors.Wrapf(
		validate.ErrValidation,
		"entry %s cannot take %s",
		r,
		p.named[r],
	)
}

// Apply deletes records in tx with the picks of opts. It plans the delete with the
// picks in tx, as Plan does, and fails with a PlanChangedError before any write when
// opts.Token names another plan; an empty token skips the check. With no picks and no
// token, it returns a plan with no entries and calls no Deleter's Entries. Otherwise it
// returns the entries that it applied. A restrict entry that takes cancel fails Apply
// with the gorp.RestrictError of its record. Each type's records go through its
// Deleter, each holder before what it holds. Picks fail as they fail Plan.
func (s *Service) Apply(
	ctx context.Context,
	tx gorp.Tx,
	records []resource.ID,
	opts ApplyOptions,
) (Plan, error) {
	chosen, err := NewPicks(PlanOptions{Picks: opts.Picks})
	if err != nil {
		return Plan{}, err
	}
	r, err := s.resolve(ctx, tx, records, chosen, opts.listed(), opts.Allowed)
	if err != nil {
		return Plan{}, err
	}
	if opts.Token != "" {
		if r.plan.Token, err = s.token(ctx, tx, records, r.plan); err != nil {
			return Plan{}, err
		}
		if r.plan.Token != opts.Token {
			return Plan{}, PlanChangedError{Plan: r.plan}
		}
	}
	if r.cancel != nil {
		return Plan{}, *r.cancel
	}
	dropped := set.New(r.drops...)
	drop := func(holder gorp.Target) bool {
		return dropped.Contains(s.cfg.RecordOf(holder))
	}
	for _, b := range r.last.batches {
		effects := b.effects
		if len(dropped) > 0 {
			if effects, err = effects.Drop(drop); err != nil {
				return Plan{}, err
			}
		}
		if err := b.deleter.Delete(ctx, tx, b.removed, effects); err != nil {
			return Plan{}, err
		}
	}
	if !opts.listed() {
		return Plan{Records: records}, nil
	}
	return r.plan, nil
}

// Stopping returns the records that the delete of records with the picks of opts
// removes or drops from and whose Deleter has a Stop, as snap sees it and as Apply
// plans. It returns none when the plan cancels the delete or opts.Token names another
// plan, since Apply then deletes nothing. Picks fail as they fail Plan. Stopping writes
// nothing.
func (s *Service) Stopping(
	ctx context.Context,
	snap gorp.Snapshot,
	records []resource.ID,
	opts ApplyOptions,
) ([]resource.ID, error) {
	chosen, err := NewPicks(PlanOptions{Picks: opts.Picks})
	if err != nil {
		return nil, err
	}
	r, err := s.resolve(ctx, snap, records, chosen, opts.listed(), opts.Allowed)
	if err != nil || r.cancel != nil {
		return nil, err
	}
	if opts.Token != "" {
		token, err := s.token(ctx, snap, records, r.plan)
		if err != nil || token != opts.Token {
			return nil, err
		}
	}
	var stopping []resource.ID
	for _, b := range r.last.batches {
		if b.deleter.Stop != nil {
			stopping = append(stopping, b.removed...)
		}
	}
	for _, rec := range r.drops {
		if s.cfg.Deleters[rec.Type].Stop != nil {
			stopping = append(stopping, rec)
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

// resolution is the plan of a delete with picks, and what applying it does.
type resolution struct {
	// plan holds the entries that the delete touches with the picks, with no token.
	plan Plan
	// last is the plan of the last delete, with every record that picks add.
	last planned
	// cancel is the error of the first entry that takes cancel, or nil.
	cancel *gorp.RestrictError
	// drops are the records of the entries that take drop, in entry order.
	drops []resource.ID
}

// resolve plans the delete of records in snap with chosen, then plans again with each
// record that picks add to it and each record that it cascades to whose type has a
// Deleter, so that a cascade stops and deletes such a record as a delete of it does.
// The plan holds the entries of the last plan and, for the records added, the entries
// that earlier plans gave them with no notes, sorted by record. listed reports whether
// the caller returns, checks, or picks from the entries, as planDelete takes it, and so
// does allowed.
func (s *Service) resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	records []resource.ID,
	chosen Picks,
	listed bool,
	allowed func(resource.ID) (bool, error),
) (resolution, error) {
	var (
		r       resolution
		all     = records
		earlier []Entry
		deleted = set.New(records...)
	)
	for {
		p, err := s.planDelete(ctx, snap, all, listed, allowed)
		if err != nil {
			return resolution{}, err
		}
		picked, drops, cancel, err := choose(p, chosen)
		if err != nil {
			return resolution{}, err
		}
		r.drops = drops
		if r.cancel == nil {
			r.cancel = cancel
		}
		var more []resource.ID
		for _, rec := range slices.Concat(picked, s.cascaded(p)) {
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
	r.plan = Plan{Records: records, Entries: r.last.Entries, Kept: r.last.Kept}
	if len(earlier) > 0 {
		r.plan.Entries = withEarlier(r.last.Entries, earlier)
	}
	return r, nil
}

// cascaded returns the records that p deletes by a cascade and whose type has a
// Deleter.
func (s *Service) cascaded(p planned) []resource.ID {
	var records []resource.ID
	for _, e := range p.Entries {
		if e.Effect != EffectCascade {
			continue
		}
		if _, ok := s.cfg.Deleters[e.Record.Type]; ok {
			records = append(records, e.Record)
		}
	}
	return records
}

// withEarlier returns entries and each entry of earlier for a record that entries do
// not hold, with no notes, sorted by record. The last plan removes each such record,
// and a note tells only of a record that the delete keeps.
func withEarlier(entries, earlier []Entry) []Entry {
	held := set.New[resource.ID]()
	for _, e := range entries {
		held.Add(e.Record)
	}
	merged := slices.Clone(entries)
	for _, e := range earlier {
		if !held.Contains(e.Record) {
			held.Add(e.Record)
			e.Notes = nil
			merged = append(merged, e)
		}
	}
	slices.SortFunc(merged, CompareEntries)
	return merged
}

// choose applies chosen to the entries of p. It returns the records that the picks
// delete and drop from, and the error of the first entry that takes cancel, in the
// order that the delete reaches the entries. A pick that chosen.Check refuses fails.
func choose(
	p planned,
	chosen Picks,
) (records, drops []resource.ID, cancel *gorp.RestrictError, err error) {
	if err = chosen.Check(p.Entries); err != nil {
		return nil, nil, nil, err
	}
	var cancelled set.Set[resource.ID]
	for _, e := range p.Entries {
		switch pick := chosen.Of(e); pick {
		case EffectCancel:
			if cancelled == nil {
				cancelled = set.New[resource.ID]()
			}
			cancelled.Add(e.Record)
		case EffectDelete:
			records = append(records, e.Record)
		case EffectDrop:
			drops = append(drops, e.Record)
		case EffectRestrict, EffectCascade, EffectDetach, EffectRename, EffectRetarget,
			EffectKeep, EffectUpdateText:
			// No entry of a record delete offers these.
		case "":
			// The entry allows no pick.
		default:
			panic(errors.Newf("[impact] - unknown effect %q", pick))
		}
	}
	for _, r := range p.restricts {
		if cancelled.Contains(r) {
			restrict := p.cancels[r]
			return records, drops, &restrict, nil
		}
	}
	return records, drops, nil, nil
}
