// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cleanup

import (
	"context"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// startDelay is how long a person has to correct a rule before it deletes.
const startDelay = 24 * telem.Hour

// Writer creates, changes, and deletes cleanup rules.
type Writer struct {
	tx         gorp.Tx
	clock      xtime.Clock
	table      *gorp.Table[Key, *Rule]
	indexes    indexes
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// Create creates the rule, gives it a key when it has none, and sets it to start 24
// hours from now. It returns an error wrapping validate.ErrValidation when a rule with
// the key or the target exists, when the target does not exist or is a folder that
// holds no channels, or when two entries of KeepLonger have the same label. The commit
// carries a create action that holds the rule.
func (w Writer) Create(ctx context.Context, r *Rule) error {
	if r.Key == uuid.Nil() {
		r.Key = uuid.New()
	}
	r.Starts = startFrom(w.clock)
	if err := check(ctx, w.tx, *r); err != nil {
		return err
	}
	if err := w.table.NewCreate().Exclusive().Entry(r).Exec(ctx, w.tx); err != nil {
		return coreError(err)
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
// transaction of w, so its commit broadcasts them with the dispatch key of w. When the
// result keeps some data for less time than before, the rule starts again 24 hours from
// now. Apply returns the start change that this broadcasts, which the caller did not
// send. It returns an error wrapping validate.ErrValidation when only the Core sends an
// action or the result is not valid, and an error wrapping query.ErrNotFound when no
// rule has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	var added []Action
	if err := w.table.
		NewUpdate().
		Where(gorp.MatchKeys[Key, *Rule](key)).
		ChangeErr(func(_ gorp.Context, r *Rule) (*Rule, error) {
			added = nil
			next, err := Reduce(*r, acts...)
			if err != nil {
				return nil, err
			}
			if shortens(*r, next) {
				next.Starts = startFrom(w.clock)
				added = []Action{
					NewStartsChangedAction(StartsChangedPayload{Starts: next.Starts}),
				}
			}
			if err := check(ctx, w.tx, next); err != nil {
				return nil, err
			}
			return &next, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	w.dispatcher.Attach(w.tx, key, slices.Concat(acts, added)...)
	return added, nil
}

// Delete deletes the rules with the given keys. Delete is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Rule](keys...)).
		Exec(ctx, w.tx)
}

// DeleteGroups deletes the rules of the groups with the given keys. A group delete
// calls it first, as the Core refuses to delete a group that a record still sits in.
func (w Writer) DeleteGroups(ctx context.Context, keys ...group.Key) error {
	targets := lo.Map(keys, func(k group.Key, _ int) gorp.Target {
		return resourceTarget(group.ResourceID(k))
	})
	return w.table.NewDelete().
		Where(w.indexes.target.Filter(targets...)).
		Exec(ctx, w.tx)
}

// startFrom returns when a rule that a person saves now starts to delete.
func startFrom(clock xtime.Clock) telem.TimeStamp {
	return telem.NewTimeStamp(clock.Now()).Add(startDelay)
}

func check(ctx context.Context, snap gorp.Snapshot, r Rule) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if err := checkLabels(r.KeepLonger); err != nil {
		return err
	}
	return checkFolder(ctx, snap, r.Target)
}

// checkLabels returns a validation error when two entries have the same label, or two
// entries have none. The longest time applies, so the shorter one would do nothing.
func checkLabels(entries []Protection) error {
	seen := make(set.Set[label.Key], len(entries))
	for i, p := range entries {
		l := lo.FromPtr(p.Label)
		if seen.Contains(l) {
			return validate.PathedError(
				errors.Wrap(validate.ErrValidation, "another entry has the same label"),
				"keep_longer", strconv.Itoa(i), "label",
			)
		}
		seen.Add(l)
	}
	return nil
}

// checkFolder returns a validation error when target is a folder that holds no
// channels. The store refuses a folder that does not exist.
func checkFolder(
	ctx context.Context,
	snap gorp.Snapshot,
	target *resource.ID,
) error {
	if target == nil || target.Type != resource.TypeGroup {
		return nil
	}
	key, err := resource.ParseUUIDKey(*target)
	if err != nil {
		return validate.PathedError(err, "target")
	}
	g, err := retrieve[group.Key, group.Group](ctx, snap, key)
	if err != nil {
		return errors.Skip(err, query.ErrNotFound)
	}
	if g.Scope != resource.TypeChannel {
		return validate.PathedError(
			errors.Wrap(validate.ErrValidation, "must be a folder of channels"),
			"target",
		)
	}
	return nil
}

// coreError returns err as a validation error when it refuses a second rule for the
// whole Core. It returns err unchanged otherwise.
func coreError(err error) error {
	if !errors.Is(err, query.ErrUniqueViolation) {
		return err
	}
	return validate.PathedError(
		errors.Wrap(
			validate.ErrValidation,
			"the whole Core already has a cleanup rule",
		),
		"target",
	)
}
