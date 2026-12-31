// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bind

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// Copy is a request that reads records to make what it writes, as a copy or a replace
// does.
type Copy interface {
	// Sources returns the records that the request reads.
	Sources() []resource.ID
}

// Returns is a response that returns records.
type Returns interface {
	// Returned returns the records that the response holds.
	Returned() []resource.ID
}

// Rehearsal is a write request that can ask for its response alone.
type Rehearsal interface {
	// Rehearses returns whether the write stores nothing. Its checks and its errors
	// stay the same.
	Rehearses() bool
}

// Write returns a handler that runs apply in one write transaction, checks access on
// what the transaction changed, and commits. A denial or an error from apply rolls back
// every write and returns a zero response. The subject of the request needs:
//
//   - create on a new record, update on a changed record, and delete on a deleted
//     record, cascades and detaches included. An owned record (ServiceConfig.Owned)
//     that the subject owns before and after the change needs none of these;
//   - for a changed record with no resource type, update on the record that it is
//     placed in, its owner. A held record (ServiceConfig.Held) needs the action of the
//     change on its owner instead, unless the subject is that owner. A new credential
//     (ServiceConfig.Credentials) needs update on that owner too;
//   - update on the target of each place link added or removed, except a link to the
//     owner or to an owned record that the subject owns. For an owned record, a target
//     in ServiceConfig.OwnedPlaces needs only retrieve. A target that the record
//     joins or leaves with its carrier (ServiceConfig.Carriers) needs update on the
//     carrier instead, and so does one that it leaves to follow a new carrier;
//   - retrieve on the target of each use link added. A rack is denied a new use of a
//     record that ServiceConfig.Vouched reports, and a move onto a rack of a record
//     that uses one or holds a record that uses one;
//   - retrieve on each vouched record that the change redirects
//     (ServiceConfig.Redirects), through the changed record or one that uses it. A rack
//     needs none for a record that stays on it;
//   - retrieve on each record that a request implementing Named names, before apply
//     runs;
//   - retrieve on each source of a request that implements Copy;
//   - retrieve on each record that a response implementing Returns holds and the
//     transaction did not change.
//
// A link or an owner needs nothing when the write creates or deletes it. A record with
// no resource type must be placed in exactly one record, unless it is a mirror
// (ServiceConfig.Mirrors), whose changes need nothing. A write that changes only
// mirrors fails. Policies are read from committed state, so a policy or role that apply
// stages grants nothing. A denial wraps access.ErrDenied and names the record, unless
// the subject cannot retrieve it and either Gorp made every write to it, as a heal, a
// detach, or a cascade does, or a changed compound record (ServiceConfig.Compound)
// links it.
//
// A request that implements Rehearsal and rehearses gets the response of the write, and
// every write rolls back.
func Write[RQ, RS freighter.Payload](
	s *Service,
	apply func(context.Context, gorp.Tx, RQ) (RS, error),
) freighter.UnaryHandler[RQ, RS] {
	return write(s, apply, false)
}

// errRehearsed rolls back the transaction of a rehearsal once its checks pass.
var errRehearsed = errors.New("[bind] - a rehearsal rolls back")

// write runs apply and the checks of Write in one transaction, then commits it, or
// rolls it back when rehearse is true.
func write[RQ, RS freighter.Payload](
	s *Service,
	apply func(context.Context, gorp.Tx, RQ) (RS, error),
	rehearse bool,
) freighter.UnaryHandler[RQ, RS] {
	return func(ctx context.Context, req RQ) (RS, error) {
		var (
			res, zero RS
			sources   []resource.ID
		)
		if c, ok := any(req).(Copy); ok {
			sources = c.Sources()
		}
		if err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			if n, ok := any(req).(Named); ok {
				if err = s.enforceNamed(ctx, tx, n.Named()); err != nil {
					return err
				}
			}
			if res, err = apply(ctx, tx, req); err != nil {
				return err
			}
			if err = s.check(
				ctx,
				tx,
				append(slices.Clip(sources), unchanged(tx, res)...),
			); err != nil {
				return err
			}
			if r, ok := any(req).(Rehearsal); !rehearse && (!ok || !r.Rehearses()) {
				return nil
			}
			return errRehearsed
		}); err != nil && !errors.Is(err, errRehearsed) {
			return zero, err
		}
		return res, nil
	}
}

// enforceNamed returns an error that wraps access.ErrDenied and names the first of ids
// that the subject of the request cannot retrieve in tx.
func (s *Service) enforceNamed(
	ctx context.Context,
	tx gorp.Tx,
	ids []resource.ID,
) error {
	if len(ids) == 0 {
		return nil
	}
	subject := auth.GetSubject(ctx)
	allowed, err := s.cfg.RBAC.NewEnforcer(tx).
		Allowed(ctx, subject, access.ActionRetrieve)
	if err != nil {
		return err
	}
	return deny(subject, allowed, ids)
}

// WritePrepared returns a handler that runs prepare outside any transaction, then runs
// apply with what prepare returns, as Write runs it. Put slow work that needs no
// transaction, such as a password hash, in prepare. An error from prepare returns
// before the transaction opens.
func WritePrepared[RQ, RS freighter.Payload, P any](
	s *Service,
	prepare func(context.Context, RQ) (P, error),
	apply func(context.Context, gorp.Tx, RQ, P) (RS, error),
) freighter.UnaryHandler[RQ, RS] {
	return func(ctx context.Context, req RQ) (RS, error) {
		prepared, err := prepare(ctx, req)
		if err != nil {
			var zero RS
			return zero, err
		}
		return Write(s, func(ctx context.Context, tx gorp.Tx, req RQ) (RS, error) {
			return apply(ctx, tx, req, prepared)
		})(ctx, req)
	}
}

// Retrievable reports whether the subject of a request can retrieve the record with id.
type Retrievable func(id resource.ID) bool

// WriteRetrievable returns a handler that runs apply as Write does, and passes apply
// what the subject can retrieve, by the committed policies that Write checks. Use it
// when apply reuses stored records, so that each use link it adds passes the check.
func WriteRetrievable[RQ, RS freighter.Payload](
	s *Service,
	apply func(context.Context, gorp.Tx, Retrievable, RQ) (RS, error),
) freighter.UnaryHandler[RQ, RS] {
	return write(s, withRetrievable(s, apply), false)
}

// WriteRights returns a handler that runs apply as Write does, and passes apply the
// rights of the subject, by the committed policies that Write checks. Use it when apply
// makes a record only for a subject that may.
func WriteRights[RQ, RS freighter.Payload](
	s *Service,
	apply func(context.Context, gorp.Tx, rbac.Rights, RQ) (RS, error),
) freighter.UnaryHandler[RQ, RS] {
	return write(s, withRights(s, apply), false)
}

// withRights returns apply with the rights of the subject, by the committed policies
// that Write checks.
func withRights[RQ, RS freighter.Payload](
	s *Service,
	apply func(context.Context, gorp.Tx, rbac.Rights, RQ) (RS, error),
) func(context.Context, gorp.Tx, RQ) (RS, error) {
	return func(ctx context.Context, tx gorp.Tx, req RQ) (RS, error) {
		rights, err := s.cfg.RBAC.NewEnforcer(s.cfg.DB).
			Rights(ctx, auth.GetSubject(ctx))
		if err != nil {
			var zero RS
			return zero, err
		}
		return apply(ctx, tx, rights, req)
	}
}

// DryRun returns a handler that runs apply as WriteRights does, but rolls back every
// write and returns what apply returned. It checks access only on the records that a
// Named request names, so apply must refuse a subject that cannot read what it returns.
// Use it for the plan of a write that only the write itself can work out.
func DryRun[RQ, RS freighter.Payload](
	s *Service,
	apply func(context.Context, gorp.Tx, rbac.Rights, RQ) (RS, error),
) freighter.UnaryHandler[RQ, RS] {
	run := withRights(s, apply)
	return func(ctx context.Context, req RQ) (res RS, err error) {
		if err = s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if n, ok := any(req).(Named); ok {
				if err := s.enforceNamed(ctx, tx, n.Named()); err != nil {
					return err
				}
			}
			if res, err = run(ctx, tx, req); err != nil {
				return err
			}
			return errRehearsed
		}); !errors.Is(err, errRehearsed) {
			var zero RS
			return zero, err
		}
		return res, nil
	}
}

// RehearseRetrievable returns a handler that runs a write as WriteRetrievable does,
// then rolls back every write. It returns the error that the write fails with, or nil
// when the write succeeds. It does not run the check of the commit on a record that
// changes its owner (gorp.KeyReferenceConfig.Owner). Use it before work outside the
// transaction that a refused write must not do, such as stopping a running task.
func RehearseRetrievable[RQ, RS freighter.Payload](
	s *Service,
	apply func(context.Context, gorp.Tx, Retrievable, RQ) (RS, error),
) func(context.Context, RQ) error {
	return rehearse(s, withRetrievable(s, apply))
}

// RehearseRights returns a handler that runs a write as WriteRights does, and then does
// as RehearseRetrievable does.
func RehearseRights[RQ, RS freighter.Payload](
	s *Service,
	apply func(context.Context, gorp.Tx, rbac.Rights, RQ) (RS, error),
) func(context.Context, RQ) error {
	return rehearse(s, withRights(s, apply))
}

func rehearse[RQ, RS freighter.Payload](
	s *Service,
	apply func(context.Context, gorp.Tx, RQ) (RS, error),
) func(context.Context, RQ) error {
	rehearsal := write(s, apply, true)
	return func(ctx context.Context, req RQ) error {
		_, err := rehearsal(ctx, req)
		return err
	}
}

// Redact returns err, or for a denial on a record that visible hides, a denial that
// names no record.
func Redact(err error, visible Retrievable) error {
	denied, ok := errors.AsType[access.DeniedError](err)
	if !ok || visible == nil || visible(denied.Object) {
		return err
	}
	return errors.Wrapf(
		access.ErrDenied,
		"subject %s cannot %s a record that it cannot retrieve",
		denied.Subject,
		denied.Action,
	)
}

// withRetrievable returns apply with what the subject can retrieve, by the committed
// policies that Write checks.
func withRetrievable[RQ, RS freighter.Payload](
	s *Service,
	apply func(context.Context, gorp.Tx, Retrievable, RQ) (RS, error),
) func(context.Context, gorp.Tx, RQ) (RS, error) {
	return func(ctx context.Context, tx gorp.Tx, req RQ) (RS, error) {
		allowed, err := s.cfg.RBAC.NewEnforcer(s.cfg.DB).
			Allowed(ctx, auth.GetSubject(ctx), access.ActionRetrieve)
		if err != nil {
			var zero RS
			return zero, err
		}
		return apply(ctx, tx, allowed, req)
	}
}

// WriteUnchecked returns a handler that runs apply in one write transaction of db and
// commits it, with no access check. Use it only for an apply that checks its own
// access. An error from apply rolls back every write and returns a zero response.
func WriteUnchecked[RQ, RS freighter.Payload](
	db *gorp.DB,
	apply func(context.Context, gorp.Tx, RQ) (RS, error),
) freighter.UnaryHandler[RQ, RS] {
	return func(ctx context.Context, req RQ) (RS, error) {
		var res, zero RS
		if err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			res, err = apply(ctx, tx, req)
			return err
		}); err != nil {
			return zero, err
		}
		return res, nil
	}
}

// WriteUncheckedPrepared returns a handler that runs prepare outside any transaction,
// then runs apply with what prepare returns, as WriteUnchecked runs it. An error from
// prepare returns before the transaction opens. Both prepare and apply check their own
// access.
func WriteUncheckedPrepared[RQ, RS freighter.Payload, P any](
	db *gorp.DB,
	prepare func(context.Context, RQ) (P, error),
	apply func(context.Context, gorp.Tx, RQ, P) (RS, error),
) freighter.UnaryHandler[RQ, RS] {
	return func(ctx context.Context, req RQ) (RS, error) {
		prepared, err := prepare(ctx, req)
		if err != nil {
			var zero RS
			return zero, err
		}
		return WriteUnchecked(
			db,
			func(ctx context.Context, tx gorp.Tx, req RQ) (RS, error) {
				return apply(ctx, tx, req, prepared)
			},
		)(ctx, req)
	}
}

// unchanged returns the records that res returns and tx did not change.
func unchanged[RS any](tx gorp.Tx, res RS) []resource.ID {
	r, ok := any(res).(Returns)
	if !ok {
		return nil
	}
	changed := make(set.Set[resource.ID])
	for _, c := range gorp.ChangesOf(tx) {
		// A record with no resource type is never returned.
		if id, ok := resourceOf(c.Record); ok {
			changed.Add(id)
		}
	}
	return lo.Reject(r.Returned(), func(id resource.ID, _ int) bool {
		return changed.Contains(id)
	})
}

// check returns an error wrapping access.ErrDenied when the subject of ctx cannot make
// the changes of tx or read sources.
func (s *Service) check(ctx context.Context, tx gorp.Tx, sources []resource.ID) error {
	needs := make(accessNeeds, len(access.AllActions))
	needs[access.ActionRetrieve] = slices.Clone(sources)
	subject := auth.GetSubject(ctx)
	changes := gorp.ChangesOf(tx)
	createdOrDeleted := make(set.Set[gorp.Target], len(changes))
	carriers := make(map[gorp.Target]gorp.Change)
	hidden := make(set.Set[resource.ID])
	for _, c := range changes {
		if c.Kind != gorp.ChangeUpdate {
			createdOrDeleted.Add(c.Record)
		}
		if _, ok := s.cfg.Carriers[c.Record.Table]; ok {
			carriers[c.Record] = c
		}
		if id, ok := resourceOf(c.Record); ok && c.Derived {
			hidden.Add(id)
		}
		if slices.Contains(s.cfg.Compound, c.Record.Table) {
			for _, l := range slices.Concat(c.Links, c.Removed) {
				if id, ok := resourceOf(l.Target); ok {
					hidden.Add(id)
				}
			}
		}
	}
	mirrored, checked := false, false
	for _, c := range changes {
		if slices.Contains(s.cfg.Mirrors, c.Record.Table) {
			mirrored = true
			continue
		}
		checked = true
		if err := s.changeNeeds(
			ctx, tx, subject, c, createdOrDeleted, carriers, needs,
		); err != nil {
			return err
		}
	}
	if mirrored && !checked {
		return errors.New(
			"[bind] - a write changed mirror records and no record they mirror",
		)
	}
	// The write lock holds commits off, and committed policies decide, so a write
	// cannot grant itself access.
	enforcer := s.cfg.RBAC.NewEnforcer(s.cfg.DB)
	for _, action := range access.AllActions {
		objects := needs[action]
		if len(objects) == 0 {
			continue
		}
		if err := enforcer.Enforce(ctx, access.Request{
			Subject: subject,
			Action:  action,
			Objects: lo.Uniq(objects),
		}); err != nil {
			return hide(ctx, enforcer, subject, hidden, err)
		}
	}
	if err := s.checkRedirects(
		ctx, tx, enforcer, subject, changes, createdOrDeleted,
	); err != nil {
		return hide(ctx, enforcer, subject, hidden, err)
	}
	return nil
}

// checkRedirects returns an error wrapping access.ErrDenied when changes redirect a
// vouched record that subject cannot retrieve by enforcer (ServiceConfig.Redirects). A
// vouched record that the write creates or deletes needs nothing, and neither does one
// that a record on subject, a rack, uses before and after, as the rack reads it.
func (s *Service) checkRedirects(
	ctx context.Context,
	tx gorp.Tx,
	enforcer *rbac.Enforcer,
	subject resource.ID,
	changes gorp.Changes,
	createdOrDeleted set.Set[gorp.Target],
) error {
	if s.cfg.Redirects == nil || s.cfg.Vouched == nil {
		return nil
	}
	for _, c := range changes {
		if c.Kind != gorp.ChangeUpdate {
			continue
		}
		holders, err := s.cfg.Redirects(ctx, tx, c.Record)
		if err != nil {
			return err
		}
		if len(holders) == 0 {
			continue
		}
		allowed, err := enforcer.Allowed(ctx, subject, access.ActionRetrieve)
		if err != nil {
			return err
		}
		for _, holder := range holders {
			links, err := gorp.LinksOf(ctx, tx, holder)
			if err != nil {
				return err
			}
			if placedIn(links, subject) &&
				(holder != c.Record || placedIn(linksBefore(c), subject)) {
				continue
			}
			target, found, err := s.deniedUse(ctx, tx, links, func(t gorp.Target) bool {
				return t == c.Record || createdOrDeleted.Contains(t)
			}, allowed)
			if err != nil {
				return err
			}
			if found {
				return errRedirect(subject, c.Record, holder, target, allowed)
			}
		}
	}
	return nil
}

// deniedUse returns the first vouched record that links use and allowed reports false
// for, and whether there is one. It passes over each target that skip reports.
func (s *Service) deniedUse(
	ctx context.Context,
	tx gorp.Tx,
	links []gorp.Link,
	skip func(gorp.Target) bool,
	allowed Retrievable,
) (resource.ID, bool, error) {
	for _, l := range links {
		if skip(l.Target) {
			continue
		}
		target, vouched, err := s.vouchedUse(ctx, tx, l)
		if err != nil {
			return resource.ID{}, false, err
		}
		if vouched && !allowed(target) {
			return target, true, nil
		}
	}
	return resource.ID{}, false, nil
}

// errRedirect returns the denial of a change by subject to changed, which redirects
// target, a record that holder uses. It names holder and target only when holder is
// changed or subject can retrieve it.
func errRedirect(
	subject resource.ID,
	changed, holder gorp.Target,
	target resource.ID,
	visible Retrievable,
) error {
	id, ok := resourceOf(holder)
	if holder != changed && (!ok || !visible(id)) {
		return errors.Wrapf(
			access.ErrDenied,
			"%s cannot change where a record that uses %s sends its secrets",
			subject,
			resource.ID{Type: resource.Type(changed.Table), Key: changed.Key},
		)
	}
	return errors.Wrapf(
		access.Denied(subject, access.ActionRetrieve, target),
		"cannot change where %s sends its secrets",
		id,
	)
}

// hide returns err, or for a denial on a record of hidden that subject cannot
// retrieve by enforcer, a denial that names no record.
func hide(
	ctx context.Context,
	enforcer *rbac.Enforcer,
	subject resource.ID,
	hidden set.Set[resource.ID],
	err error,
) error {
	denied, ok := errors.AsType[access.DeniedError](err)
	if !ok || !hidden.Contains(denied.Object) {
		return err
	}
	allowed, aErr := enforcer.Allowed(ctx, subject, access.ActionRetrieve)
	if aErr != nil {
		return aErr
	}
	return Redact(err, allowed)
}

// accessNeeds maps each action to the resources that a write needs it on.
type accessNeeds map[access.Action][]resource.ID

// add records that a write needs action on the resource of target. It returns an error
// when the table of target has no resource type.
func (n accessNeeds) add(action access.Action, target gorp.Target) error {
	id, ok := resourceOf(target)
	if !ok {
		return errors.Newf("[bind] - table %s has no resource type", target.Table)
	}
	n[action] = append(n[action], id)
	return nil
}

// changeNeeds adds the access that subject needs to make c to needs. carriers holds the
// changes of the write to records of the tables in ServiceConfig.Carriers.
func (s *Service) changeNeeds(
	ctx context.Context,
	tx gorp.Tx,
	subject resource.ID,
	c gorp.Change,
	createdOrDeleted set.Set[gorp.Target],
	carriers map[gorp.Target]gorp.Change,
	needs accessNeeds,
) error {
	owned := s.owned(c, subject)
	owner, err := s.recordNeeds(c, owned, subject, createdOrDeleted, needs)
	if err != nil {
		return err
	}
	if err := s.checkVouched(ctx, tx, subject, c); err != nil {
		return err
	}
	added, removed := linkChanges(c)
	joined, err := s.carry(added, c.Links, func(t gorp.Target) ([]gorp.Link, error) {
		return gorp.LinksOf(ctx, tx, t)
	})
	if err != nil {
		return err
	}
	if to, ok := s.cfg.Carriers[joined.Table]; ok {
		for i, l := range removed {
			if l.Kind == gorp.Place && l.Target.Table == to {
				removed[i].Target = joined
			}
		}
	}
	if slices.ContainsFunc(removed, func(l link) bool { return l.Kind == gorp.Place }) {
		if _, err := s.carry(removed, linksBefore(c), func(
			t gorp.Target,
		) ([]gorp.Link, error) {
			if carrier, ok := carriers[t]; ok {
				return linksBefore(carrier), nil
			}
			return gorp.LinksOf(ctx, tx, t)
		}); err != nil {
			return err
		}
	}
	return s.linkNeeds(
		ctx, tx, subject, added, removed, owner, owned, createdOrDeleted, needs,
	)
}

// carry sets the target of each place link of changed that the record holds along with
// its carrier (ServiceConfig.Carriers) to the carrier. links holds every link of the
// record, and linksOf returns every link of a carrier, both on the side of the write
// that changed is from. It returns the carrier when changed also holds the link to it,
// and a zero target when only the carrier moved.
func (s *Service) carry(
	changed []link,
	links []gorp.Link,
	linksOf func(carrier gorp.Target) ([]gorp.Link, error),
) (gorp.Target, error) {
	var own gorp.Target
	for _, carrier := range links {
		if carrier.Kind != gorp.Place {
			continue
		}
		to, ok := s.cfg.Carriers[carrier.Target.Table]
		if !ok {
			continue
		}
		i := slices.IndexFunc(changed, func(l link) bool {
			return l.Kind == gorp.Place && l.Target.Table == to
		})
		if i == -1 {
			continue
		}
		held, err := linksOf(carrier.Target)
		if err != nil {
			return gorp.Target{}, err
		}
		if !slices.ContainsFunc(held, func(l gorp.Link) bool {
			return l.Kind == gorp.Place && l.Target == changed[i].Target
		}) {
			continue
		}
		if slices.Contains(changed, link{Target: carrier.Target, Kind: gorp.Place}) {
			own = carrier.Target
		}
		changed[i].Target = carrier.Target
	}
	return own, nil
}

// recordNeeds adds the access that subject needs on the record of c, or on its owner
// for a record with no resource type, to needs. It returns the owner, which is zero for
// a record with a resource type.
func (s *Service) recordNeeds(
	c gorp.Change,
	owned bool,
	subject resource.ID,
	createdOrDeleted set.Set[gorp.Target],
	needs accessNeeds,
) (gorp.Target, error) {
	if _, ok := resourceOf(c.Record); ok {
		if owned {
			return gorp.Target{}, nil
		}
		return gorp.Target{}, needs.add(actionOf(c.Kind), c.Record)
	}
	owner, err := ownerOf(c)
	if err != nil {
		return gorp.Target{}, err
	}
	for _, action := range s.ownerActions(c, owner, subject, createdOrDeleted) {
		if err = needs.add(action, owner); err != nil {
			return gorp.Target{}, err
		}
	}
	return owner, nil
}

// linkNeeds adds the access that the links added and removed need to needs. A link to
// owner, a link to a record that the write creates or deletes, a use of a record of
// ServiceConfig.Shipped, and a place link into a record that subject owns need none.
func (s *Service) linkNeeds(
	ctx context.Context,
	tx gorp.Tx,
	subject resource.ID,
	added, removed []link,
	owner gorp.Target,
	owned bool,
	createdOrDeleted set.Set[gorp.Target],
	needs accessNeeds,
) error {
	need := func(l link, action access.Action) error {
		if l.Target == owner || createdOrDeleted.Contains(l.Target) {
			return nil
		}
		if l.Kind == gorp.Place {
			// The target reads as the write leaves it. A write that makes subject its
			// owner changes the target, which needs update on its own.
			if own, err := s.owns(ctx, tx, subject, l.Target); err != nil || own {
				return err
			}
			if owned && s.ownedPlace(l) {
				action = access.ActionRetrieve
			}
		} else if id, ok := resourceOf(l.Target); ok && s.shipped(id) {
			return nil
		}
		return needs.add(action, l.Target)
	}
	for _, l := range added {
		if err := need(l, addedLinkAction(l.Kind)); err != nil {
			return err
		}
	}
	for _, l := range removed {
		if l.Kind != gorp.Place {
			continue
		}
		if err := need(l, access.ActionUpdate); err != nil {
			return err
		}
	}
	return nil
}

// shipped reports whether id is a record of ServiceConfig.Shipped.
func (s *Service) shipped(id resource.ID) bool {
	return slices.Contains(s.cfg.Shipped, id)
}

// owned reports whether the change is to a record of an owned table that the subject
// owns both before and after the change.
func (s *Service) owned(c gorp.Change, subject resource.ID) bool {
	if !slices.Contains(s.cfg.Owned, c.Record.Table) {
		return false
	}
	// Links holds the links after a create or an update, and before a delete.
	if c.Kind != gorp.ChangeUpdate {
		return uses(c.Links, subject)
	}
	return uses(c.Links, subject) && uses(linksBefore(c), subject)
}

// owns reports whether target is a record of an owned table that uses subject.
func (s *Service) owns(
	ctx context.Context,
	tx gorp.Tx,
	subject resource.ID,
	target gorp.Target,
) (bool, error) {
	if !slices.Contains(s.cfg.Owned, target.Table) {
		return false, nil
	}
	links, err := gorp.LinksOf(ctx, tx, target)
	if err != nil {
		return false, err
	}
	return uses(links, subject), nil
}

// uses reports whether links hold a use link to subject.
func uses(links []gorp.Link, subject resource.ID) bool {
	return slices.ContainsFunc(links, func(l gorp.Link) bool {
		id, ok := resourceOf(l.Target)
		return l.Kind == gorp.Use && ok && id == subject
	})
}

// checkVouched returns an error wrapping access.ErrDenied when subject is a rack and c
// gives a record on a rack a use of a record that ServiceConfig.Vouched reports:
// through a new use link, or through a new place link onto a rack of a record that uses
// one, or that holds a record placed in it that uses one.
func (s *Service) checkVouched(
	ctx context.Context,
	tx gorp.Tx,
	subject resource.ID,
	c gorp.Change,
) error {
	if s.cfg.Vouched == nil ||
		subject.Type != resource.TypeRack ||
		c.Kind == gorp.ChangeDelete {
		return nil
	}
	moved := slices.ContainsFunc(c.Added, func(l gorp.Link) bool {
		target, ok := resourceOf(l.Target)
		return l.Kind == gorp.Place && ok && target.Type == resource.TypeRack
	})
	for _, l := range c.Links {
		added := slices.Contains(c.Added, l)
		if !added && !moved {
			continue
		}
		target, vouched, err := s.vouchedUse(ctx, tx, l)
		if err != nil {
			return err
		}
		if !vouched {
			continue
		}
		if added {
			return errors.Wrapf(
				access.ErrDenied,
				"subject %s cannot make a record use %s",
				subject,
				target,
			)
		}
		return errMove(subject, target)
	}
	if !moved {
		return nil
	}
	placed, err := gorp.PlacedIn(ctx, tx, c.Record)
	if err != nil {
		return err
	}
	for _, p := range placed {
		links, err := gorp.LinksOf(ctx, tx, p)
		if err != nil {
			return err
		}
		for _, l := range links {
			target, vouched, err := s.vouchedUse(ctx, tx, l)
			if err != nil {
				return err
			}
			if vouched {
				return errMove(subject, target)
			}
		}
	}
	return nil
}

// placedIn reports whether links hold a place link to target.
func placedIn(links []gorp.Link, target resource.ID) bool {
	return slices.ContainsFunc(links, func(l gorp.Link) bool {
		id, ok := resourceOf(l.Target)
		return l.Kind == gorp.Place && ok && id == target
	})
}

// vouchedUse returns the target of l, and whether l is a use of a record that
// ServiceConfig.Vouched reports.
func (s *Service) vouchedUse(
	ctx context.Context,
	tx gorp.Tx,
	l gorp.Link,
) (resource.ID, bool, error) {
	target, ok := resourceOf(l.Target)
	if l.Kind != gorp.Use || !ok {
		return target, false, nil
	}
	vouched, err := s.cfg.Vouched(ctx, tx, target)
	return target, vouched, err
}

// errMove returns the denial of subject moving a record that uses target onto a rack.
func errMove(subject, target resource.ID) error {
	return errors.Wrapf(
		access.ErrDenied,
		"subject %s cannot move a record that uses %s onto a rack",
		subject,
		target,
	)
}

// ownedPlace reports whether l places an owned record in a table of OwnedPlaces.
func (s *Service) ownedPlace(l link) bool {
	return l.Kind == gorp.Place && slices.Contains(s.cfg.OwnedPlaces, l.Target.Table)
}

// link is a gorp.Link without its tag. Access maps by kind, so a change to the tag of a
// link alone needs no check.
type link struct {
	Target gorp.Target
	Kind   gorp.LinkKind
}

// linearLimit is the most comparisons for which a walk of the links of a record scans
// instead of building a set. A scan of a small record allocates no set.
const linearLimit = 1024

// linksOf returns links without their tags, once each, in their order.
func linksOf(links []gorp.Link) []link {
	out := make([]link, 0, len(links))
	if len(links)*len(links) <= linearLimit {
		for _, l := range links {
			p := link{Target: l.Target, Kind: l.Kind}
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
		return out
	}
	seen := make(set.Set[link], len(links))
	for _, l := range links {
		p := link{Target: l.Target, Kind: l.Kind}
		if !seen.Contains(p) {
			seen.Add(p)
			out = append(out, p)
		}
	}
	return out
}

// subtract returns the values of from that are not in minus.
func subtract[T comparable](from, minus []T) []T {
	if len(from)*len(minus) <= linearLimit {
		return lo.Reject(from, func(v T, _ int) bool {
			return slices.Contains(minus, v)
		})
	}
	in := make(set.Set[T], len(minus))
	in.Add(minus...)
	return lo.Reject(from, func(v T, _ int) bool { return in.Contains(v) })
}

// linksBefore returns the links that the record of c held before the transaction.
func linksBefore(c gorp.Change) []gorp.Link {
	switch c.Kind {
	case gorp.ChangeCreate:
		return nil
	case gorp.ChangeDelete:
		return c.Links
	case gorp.ChangeUpdate:
		return append(subtract(c.Links, c.Added), c.Removed...)
	default:
		panic(errors.Newf("[bind] - unknown change kind %d", c.Kind))
	}
}

// linkChanges returns the links that c adds and the ones it removes, without tags.
func linkChanges(c gorp.Change) (added, removed []link) {
	before := linksOf(linksBefore(c))
	var after []link
	if c.Kind != gorp.ChangeDelete {
		after = linksOf(c.Links)
	}
	return subtract(after, before), subtract(before, after)
}

// ownerOf returns the record that the record of c is placed in. It returns an error
// unless the record holds exactly one place link.
func ownerOf(c gorp.Change) (gorp.Target, error) {
	places := lo.Filter(linksOf(c.Links), func(l link, _ int) bool {
		return l.Kind == gorp.Place
	})
	if len(places) != 1 {
		return gorp.Target{}, errors.Newf(
			"[bind] - table %s has no resource type, and %s is placed in %d records",
			c.Record.Table,
			c.Record.Key,
			len(places),
		)
	}
	return places[0].Target, nil
}

// ownerActions returns the actions that c needs on owner.
func (s *Service) ownerActions(
	c gorp.Change,
	owner gorp.Target,
	subject resource.ID,
	createdOrDeleted set.Set[gorp.Target],
) []access.Action {
	if createdOrDeleted.Contains(owner) {
		return nil
	}
	if !slices.Contains(s.cfg.Held, c.Record.Table) {
		return []access.Action{access.ActionUpdate}
	}
	if id, ok := resourceOf(owner); ok && id == subject {
		return nil
	}
	if c.Kind == gorp.ChangeCreate {
		return s.holderCreateActions(c.Record.Table)
	}
	return []access.Action{actionOf(c.Kind)}
}

// holderCreateActions returns the actions that a new held record of table needs on a
// holder other than the subject.
func (s *Service) holderCreateActions(table string) []access.Action {
	if slices.Contains(s.cfg.Credentials, table) {
		return []access.Action{access.ActionCreate, access.ActionUpdate}
	}
	return []access.Action{access.ActionCreate}
}

// resourceOf returns the resource of a record, and false when the table of the record
// has no resource type.
func resourceOf(t gorp.Target) (resource.ID, bool) {
	id := resource.ID{Type: resource.Type(t.Table), Key: t.Key}
	return id, id.Type.IsValid()
}

func actionOf(kind gorp.ChangeKind) access.Action {
	switch kind {
	case gorp.ChangeCreate:
		return access.ActionCreate
	case gorp.ChangeUpdate:
		return access.ActionUpdate
	case gorp.ChangeDelete:
		return access.ActionDelete
	default:
		panic(errors.Newf("[bind] - unknown change kind %d", kind))
	}
}

func addedLinkAction(kind gorp.LinkKind) access.Action {
	switch kind {
	case gorp.Place:
		return access.ActionUpdate
	case gorp.Use:
		return access.ActionRetrieve
	default:
		panic(errors.Newf("[bind] - unknown link kind %d", kind))
	}
}
