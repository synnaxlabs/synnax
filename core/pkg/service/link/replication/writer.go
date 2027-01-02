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
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/reduce"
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

// Create creates the rule, and gives it a key when it has none. It returns an error
// wrapping validate.ErrValidation in these cases: a rule has the key, or the link has a
// rule for the target; the link or the target does not exist; the target is a folder of
// another type than channels, or a channel that no rule can copy; an entry of Except is
// not inside the target; or groups of samples cannot give a minimum and a maximum. The
// commit carries a create action that holds the rule.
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
		return placeError(err)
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

// DeleteGroups deletes the rules of the groups with the given keys. A group delete
// calls it first, as the Core refuses to delete a group that a record still sits in.
func (w Writer) DeleteGroups(ctx context.Context, keys ...group.Key) error {
	targets := lo.Map(keys, func(k group.Key, _ int) gorp.Target {
		return resourceTarget(group.ResourceID(k))
	})
	return w.svc.table.NewDelete().
		Where(w.svc.indexes.target.Filter(targets...)).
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
	had := make(set.Set[resource.ID])
	for _, o := range stored {
		had.Add(o.Except...)
	}
	if r.Target != nil && len(stored) == 0 {
		if err := s.checkTarget(ctx, snap, *r.Target); err != nil {
			return validate.PathedError(err, "target")
		}
	}
	return checkExcept(ctx, snap, r, had)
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
func SlotOf(s Samples) (reduce.Slot, bool) {
	reduced, ok := s.Variant.(ReducedSamples)
	if !ok {
		return 0, true
	}
	return reduce.NewSlot(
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
// list twice, or that is not in had and does not exist, is outside the target of r, or
// is a folder of another type than channels.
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
	for i, id := range r.Except {
		if had.Contains(id) {
			continue
		}
		p, ok := parts[id]
		switch {
		case !ok:
			return refuse(i, "does not exist")
		case r.Target != nil && !slices.Contains(p.holders, *r.Target):
			return refuse(i, "must be inside the target of the policy")
		case id.Type == resource.TypeGroup && p.scope != resource.TypeChannel:
			return refuse(i, foreignFolder)
		}
	}
	return nil
}

// placeError returns err as a validation error when it refuses a second rule of a link
// for one target. It returns err unchanged otherwise.
func placeError(err error) error {
	if !errors.Is(err, query.ErrUniqueViolation) {
		return err
	}
	return validate.PathedError(
		errors.Wrap(
			validate.ErrValidation, "the link already has a policy for this target",
		),
		"target",
	)
}
