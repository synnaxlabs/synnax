// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication

import (
	"context"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/slot"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes replication rules, and sets destinations.
type Writer struct {
	svc        *Service
	tx         gorp.Tx
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// Create creates the rule, and gives it a key when it has none. The commit carries a
// create action that holds the rule. Create returns an error wrapping
// validate.ErrValidation in these cases:
//   - A rule has the key, or another rule of the link has one of the targets, or copies
//     everything as this one does.
//   - The link, a target, or an entry of Except does not exist.
//   - The rule names nothing to copy, or has a target or an entry of Except twice.
//   - A target is a folder of another type than channels, or a channel that no rule can
//     copy.
//   - An entry of Except is a target, or is inside none of them.
//   - The rate of samples gives no slot of time.
func (w Writer) Create(ctx context.Context, r *Rule) error {
	if r.Key == uuid.Nil() {
		r.Key = uuid.New()
	}
	if err := w.svc.check(ctx, w.tx, *r); err != nil {
		return err
	}
	if err := w.svc.table.NewCreate().
		Exclusive().
		Entry(r).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, r.Key, NewCreateAction(CreatePayload{Rule: *r}))
	return nil
}

// CreateMany creates the rules, as Create does.
func (w Writer) CreateMany(ctx context.Context, rules *[]Rule) error {
	for i := range *rules {
		if err := w.Create(ctx, &(*rules)[i]); err != nil {
			return err
		}
	}
	return nil
}

// Apply applies the actions to the rule with the given key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Apply
// returns an error wrapping validate.ErrValidation when only the Core sends an action
// or the result is not valid, and an error wrapping query.ErrNotFound when no rule has
// the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	if err := w.svc.table.
		NewUpdate().
		Where(gorp.MatchKeys[Key, *Rule](key)).
		ChangeErr(func(_ gorp.Context, r *Rule) (*Rule, error) {
			next, err := Reduce(*r, acts...)
			if err != nil {
				return nil, err
			}
			if err := w.svc.check(ctx, w.tx, next, *r); err != nil {
				return nil, err
			}
			return &next, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	return nil
}

// Delete deletes the rules with the given keys. The other Core keeps its copies. Delete
// is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.svc.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Rule](keys...)).
		Exec(ctx, w.tx)
}

// check returns a validation error when r cannot be saved, for each reason but those
// that the store finds. stored is the rule whose place r takes, if any. check accepts
// what it names already, since a move can put that where no new rule can name it.
func (s *Service) check(
	ctx context.Context,
	snap gorp.Snapshot,
	r Rule,
	stored ...Rule,
) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if err := checkSamples(r.Samples); err != nil {
		return err
	}
	if err := s.checkTargets(ctx, snap, r, stored); err != nil {
		return err
	}
	had := make(set.Set[resource.ID])
	for _, o := range stored {
		had.Add(o.Except...)
	}
	return checkExcept(ctx, snap, r, had)
}

// copiesNothing reports whether r has lost its last target.
func copiesNothing(r Rule) bool { return !r.Everything && len(r.Targets) == 0 }

// checkTargets returns a validation error when r names nothing to copy, unless stored
// does not either, and for the first target that is in the list twice, that another
// rule of the link has, or that is new and that no rule can copy.
func (s *Service) checkTargets(
	ctx context.Context,
	snap gorp.Snapshot,
	r Rule,
	stored []Rule,
) error {
	if copiesNothing(r) && !slices.ContainsFunc(stored, copiesNothing) {
		return validate.PathedError(
			errors.Wrap(validate.ErrValidation, "must name something to copy"),
			"targets",
		)
	}
	rules, err := s.rulesOf(ctx, snap, r.Link)
	if err != nil {
		return err
	}
	var (
		taken = make(set.Set[resource.ID])
		had   = make(set.Set[resource.ID])
	)
	for _, o := range rules {
		if o.Key == r.Key {
			continue
		}
		taken.Add(o.Targets...)
		if r.Everything && o.Everything {
			return validate.PathedError(
				errors.Wrap(
					validate.ErrValidation,
					"the link already has a policy for everything",
				),
				"everything",
			)
		}
	}
	for _, o := range stored {
		had.Add(o.Targets...)
	}
	seen := make(set.Set[resource.ID], len(r.Targets))
	for i, id := range r.Targets {
		var err error
		switch {
		case seen.Contains(id):
			err = errors.Wrap(validate.ErrValidation, "must not be in the list twice")
		case taken.Contains(id):
			err = errors.Wrap(
				validate.ErrValidation, "the link already has a policy for this target",
			)
		case !had.Contains(id):
			err = s.checkTarget(ctx, snap, id)
		}
		if err != nil {
			return validate.PathedError(err, "targets", strconv.Itoa(i))
		}
		seen.Add(id)
	}
	return nil
}

// checkSamples returns a validation error when no slot of time has the length that the
// rate of samples gives.
func checkSamples(s Samples) error {
	if _, ok := SlotOf(s); ok {
		return nil
	}
	return validate.PathedError(
		errors.Wrap(
			validate.ErrValidation,
			"must be above 0 and at most 1 billion samples a second, "+
				"and not lower than one sample in 292 years",
		),
		"samples", "rate",
	)
}

// SlotOf returns the slots of time of which a copy with s holds a value, which are zero
// for a copy of every sample. It returns false when s has a rate that no slots fit.
func SlotOf(s Samples) (slot.Slot, bool) {
	reduced, ok := s.Variant.(ReducedSamples)
	if !ok {
		return 0, true
	}
	return slot.New(
		reduced.Rate, int(reduced.Aggregation.PointsPerGroup()),
	)
}

// checkTarget returns a validation error when target is a folder of another type than
// channels, or a channel or a folder that no rule can copy. The store refuses a target
// that does not exist.
func (s *Service) checkTarget(
	ctx context.Context,
	snap gorp.Snapshot,
	target resource.ID,
) error {
	if target.Type == resource.TypeGroup {
		key, err := resource.ParseUUIDKey(target)
		if err != nil {
			return err
		}
		if err := checkFolder(ctx, snap, key); err != nil {
			return errors.Skip(err, query.ErrNotFound)
		}
		paths, err := group.Paths(ctx, snap, key)
		if err != nil {
			return errors.Skip(err, query.ErrNotFound)
		}
		if s.isInMetrics(paths[key]) {
			return errors.Wrap(
				validate.ErrValidation, "the metrics of this Core stay on this Core",
			)
		}
	}
	if target.Type == resource.TypeChannel {
		key, err := channel.ParseKey(target.Key)
		if err != nil {
			return err
		}
		ch, err := retrieve[channel.Key, channel.Channel](ctx, snap, key)
		if err != nil {
			return errors.Skip(err, query.ErrNotFound)
		}
		paths, err := channel.Paths(ctx, snap, []channel.Channel{ch})
		if err != nil {
			return err
		}
		if why := s.whyNot(ch, paths[0], true); why != "" {
			return errors.Wrapf(
				validate.ErrValidation, "%s cannot be copied. %s", ch.Name, why,
			)
		}
	}
	return nil
}

// foreignFolder is why a rule cannot name a folder of another type than channels.
const foreignFolder = "must be a folder of channels"

// checkFolder returns a validation error when the group with key is a folder of another
// type than channels.
func checkFolder(ctx context.Context, snap gorp.Snapshot, key group.Key) error {
	g, err := retrieve[group.Key, group.Group](ctx, snap, key)
	if err != nil {
		return err
	}
	if g.Scope != resource.TypeChannel {
		return errors.Wrap(validate.ErrValidation, foreignFolder)
	}
	return nil
}

// checkExcept returns a validation error for the first entry of Except that is in the
// list twice, or that is not in had and does not exist, is a target of r or outside
// each of them, or is a folder of another type than channels.
func checkExcept(
	ctx context.Context,
	snap gorp.Snapshot,
	r Rule,
	had set.Set[resource.ID],
) error {
	refuse := func(i int, reason string) error {
		return validate.PathedError(
			errors.Wrap(validate.ErrValidation, reason), "except", strconv.Itoa(i),
		)
	}
	seen := make(set.Set[resource.ID], len(r.Except))
	for i, id := range r.Except {
		if seen.Contains(id) {
			return refuse(i, "must not be in the list twice")
		}
		seen.Add(id)
	}
	parts, err := partsOf(ctx, snap, lo.Reject(
		r.Except, func(id resource.ID, _ int) bool { return had.Contains(id) },
	)...)
	if err != nil {
		return validate.PathedError(err, "except")
	}
	targets := set.New(r.Targets...)
	for i, id := range r.Except {
		p, ok := parts[id]
		switch {
		case targets.Contains(id):
			return refuse(i, "must not be a target of the policy")
		case had.Contains(id):
		case !ok:
			return refuse(i, "does not exist")
		case !r.Everything && !slices.ContainsFunc(p.holders, targets.Contains):
			return refuse(i, "must be inside a target of the policy")
		case id.Type == resource.TypeGroup && p.scope != resource.TypeChannel:
			return refuse(i, foreignFolder)
		}
	}
	return nil
}
