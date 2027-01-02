// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy

import (
	"context"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes policies.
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

// CreateMany creates the policies, and gives a key to each that has none. It sets when
// each was saved. It returns an error wrapping validate.ErrValidation in these cases: a
// policy has the key; the policy names no Core and not every one, names a Core twice,
// or names this Core; it names nothing to copy from a Core, a part twice, or what is no
// part; another policy copies the same part of a Core; or the rate of the samples gives
// no slot of time.
func (w Writer) CreateMany(ctx context.Context, policies *[]Policy) error {
	for i := range *policies {
		if err := w.create(ctx, &(*policies)[i]); err != nil {
			return err
		}
	}
	return nil
}

func (w Writer) create(ctx context.Context, p *Policy) error {
	if p.Key == uuid.Nil() {
		p.Key = uuid.New()
	}
	// A linked Core can know the key from a policy that was deleted.
	var gone Gone
	if err := gorp.BindValue(
		w.svc.gone.NewRetrieve().Where(gorp.MatchKeys[Key, *Gone](p.Key)), &gone,
	).Exec(ctx, w.tx); errors.Skip(err, query.ErrNotFound) != nil {
		return err
	}
	p.Saved = w.svc.after(gone.Saved)
	if err := w.svc.check(ctx, w.tx, *p); err != nil {
		return err
	}
	if err := w.svc.gone.NewDelete().
		Where(gorp.MatchKeys[Key, *Gone](p.Key)).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if err := w.svc.table.NewCreate().
		Exclusive().
		Entry(p).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, p.Key, NewCreateAction(CreatePayload{Policy: *p}))
	return nil
}

// Apply applies the actions to the policy with the given key, sets when it was saved,
// and attaches both to the transaction of w. Apply returns an error wrapping
// validate.ErrValidation when only the Core sends an action or the result is not valid,
// as for CreateMany, and an error wrapping query.ErrNotFound when no policy has the
// key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var saved telem.TimeStamp
	if err := w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Policy](key)).
		ChangeErr(func(_ gorp.Context, p *Policy) (*Policy, error) {
			next, err := Reduce(*p, acts...)
			if err != nil {
				return nil, err
			}
			saved = w.svc.after(p.Saved)
			next.Saved = saved
			return &next, w.svc.check(ctx, w.tx, next)
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(
		w.tx, key, append(
			slices.Clone(acts), NewSavedAction(SavedPayload{Saved: saved}),
		)...,
	)
	return nil
}

// Delete deletes the policies with the given keys. The linked Cores then stop copying
// for them, and the copies on this Core stay. Delete is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	var stored []Policy
	if err := w.svc.NewRetrieve().
		Where(MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&stored).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if len(stored) == 0 {
		return nil
	}
	gone := lo.Map(stored, func(p Policy, _ int) *Gone {
		return &Gone{Key: p.Key, Saved: w.svc.after(p.Saved)}
	})
	if err := w.svc.gone.NewCreate().Entries(&gone).Exec(ctx, w.tx); err != nil {
		return err
	}
	return w.svc.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Policy](keys...)).
		Exec(ctx, w.tx)
}

// after returns the time of a save that follows the one at last, also when the clock of
// this Core went back.
func (s *Service) after(last telem.TimeStamp) telem.TimeStamp {
	return max(telem.NewTimeStamp(s.cfg.Clock.Now()), last+1)
}

// check returns a validation error when p cannot be saved.
func (s *Service) check(ctx context.Context, snap gorp.Snapshot, p Policy) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if err := replication.CheckSamples(p.Samples); err != nil {
		return err
	}
	if !p.Every && len(p.Cores) == 0 {
		return refuse("must name a Core", "cores")
	}
	cores := make(set.Set[uuid.UUID], len(p.Cores))
	for i, from := range p.Cores {
		at := []string{"cores", strconv.Itoa(i)}
		switch {
		case from.Core == s.cfg.ClusterKey:
			return refuse("must be another Core", append(at, "core")...)
		case cores.Contains(from.Core):
			return refuse("must not be in the list twice", append(at, "core")...)
		case !from.Everything && len(from.Targets) == 0:
			return refuse("must name something to copy", append(at, "targets")...)
		}
		cores.Add(from.Core)
		if err := checkParts(from); err != nil {
			return validate.PathedError(err, at...)
		}
	}
	return s.checkOthers(ctx, snap, p)
}

func refuse(reason string, path ...string) error {
	return validate.PathedError(errors.Wrap(validate.ErrValidation, reason), path...)
}

// checkParts returns a validation error for the first part of s that is malformed, or
// that s names twice. Only the other Core knows which parts it has.
func checkParts(s Source) error {
	if err := replication.CheckParts(s.Targets, s.Except); err != nil {
		return err
	}
	seen := make(set.Set[resource.ID], len(s.Targets)+len(s.Except))
	for i, id := range s.Targets {
		if seen.Contains(id) {
			return refuse("must not be in the list twice", "targets", strconv.Itoa(i))
		}
		seen.Add(id)
	}
	for i, id := range s.Except {
		if seen.Contains(id) {
			return refuse("must be named only once", "except", strconv.Itoa(i))
		}
		seen.Add(id)
	}
	return nil
}

// clash returns the path in s of the first part that other copies too, or nil when
// there is none.
func clash(s, other Source) []string {
	if s.Everything && other.Everything {
		return []string{"everything"}
	}
	i := slices.IndexFunc(s.Targets, set.New(other.Targets...).Contains)
	if i < 0 {
		return nil
	}
	return []string{"targets", strconv.Itoa(i)}
}

// checkOthers returns a validation error when another policy copies a part of a Core
// that p copies.
func (s *Service) checkOthers(
	ctx context.Context,
	snap gorp.Snapshot,
	p Policy,
) error {
	var policies []Policy
	if err := s.NewRetrieve().Entries(&policies).Exec(ctx, snap); err != nil {
		return err
	}
	for _, o := range policies {
		if o.Key == p.Key {
			continue
		}
		if p.Every && o.Every {
			return refuse("another policy already copies every Core", "every")
		}
		for i, from := range p.Cores {
			other, _ := sourceOf(o, from.Core)
			if part := clash(from, other); part != nil {
				return refuse(
					"another policy already copies this part",
					append([]string{"cores", strconv.Itoa(i)}, part...)...,
				)
			}
		}
		if !p.Every {
			continue
		}
		for _, other := range o.Cores {
			if from, _ := sourceOf(p, other.Core); from.Everything && other.Everything {
				return refuse(
					"another policy already copies everything of one Core", "every",
				)
			}
		}
	}
	return nil
}
