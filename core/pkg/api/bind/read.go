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

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/filter"
)

// Named is a request that names records by key. Read and Write need retrieve on each.
type Named interface {
	// Named returns the records that the request names.
	Named() []resource.ID
}

// Held is a retrieve request that reads credentials or sessions.
type Held interface {
	// Holders returns the users and racks whose credentials or sessions the request
	// reads.
	Holders() []resource.ID
}

// Keys returns the resource ID, made by id, of each key that set selects. A nil set
// selects none.
func Keys[K any](set *filter.Set[K], id func(K) resource.ID) []resource.ID {
	if set == nil {
		return nil
	}
	ids := make([]resource.ID, 0, len(set.In)+1)
	if set.Eq != nil {
		ids = append(ids, id(*set.Eq))
	}
	for _, k := range set.In {
		ids = append(ids, id(k))
	}
	return ids
}

// Snapshot is the committed state that a retrieve reads, with the read access of the
// subject of the request.
type Snapshot struct {
	gorp.Snapshot
	service *Service
	// granted reports whether the subject can retrieve a record.
	granted func(resource.ID) bool
	rights  rbac.Rights
}

// Rights returns the rights of the subject of the request.
func (s Snapshot) Rights() rbac.Rights { return s.rights }

// Allowed reports whether the subject of the request can retrieve the record with id.
func (s Snapshot) Allowed(id resource.ID) bool {
	return s.granted(id)
}

// Seq returns the number of the last commit that the snapshot reads. Each action batch
// with a Seq at or below it is in what the snapshot reads, and no later one is.
func (s Snapshot) Seq() uint64 { return gorp.SeqOf(s.Snapshot) }

// Visible returns the records of ids that the subject of the request can retrieve. A
// config record of a task appears as its task.
func (s Snapshot) Visible(ids []resource.ID) []resource.ID {
	return lo.FilterMap(ids, func(id resource.ID, _ int) (resource.ID, bool) {
		if task, ok := s.service.cfg.Holders.TaskOf(
			gorp.Target{Table: string(id.Type), Key: id.Key},
		); ok {
			id = task
		}
		return id, s.Allowed(id)
	})
}

// FillUses gives each of entries, through set, the records that use it and that the
// subject of the request can retrieve, as Visible returns them. usesOf returns the
// records that use the entry with a key. An entry with no readable uses gets empty
// uses, not nil, so a response tells it apart from one whose uses were not asked for.
func FillUses[K gorp.Key, E gorp.Entry[K]](
	ctx context.Context,
	snap Snapshot,
	entries []E,
	usesOf func(context.Context, gorp.Snapshot, K) ([]resource.ID, error),
	set func(*E, []resource.ID),
) error {
	for i := range entries {
		uses, err := usesOf(ctx, snap, entries[i].GorpKey())
		if err != nil {
			return err
		}
		set(&entries[i], snap.Visible(uses))
	}
	return nil
}

// Enforce returns an error that wraps access.ErrDenied and names the first of ids that
// the subject of the request cannot retrieve.
func (s Snapshot) Enforce(ids ...resource.ID) error {
	return deny(s.rights.Subject(), s.Allowed, ids)
}

// deny returns an error that wraps access.ErrDenied and names the first of ids that
// allowed refuses subject.
func deny(
	subject access.Subject,
	allowed func(resource.ID) bool,
	ids []resource.ID,
) error {
	for _, id := range ids {
		if !allowed(id) {
			return access.Denied(subject, access.ActionRetrieve, id)
		}
	}
	return nil
}

// Filter returns a query filter that keeps the records that the subject of snap can
// retrieve. match is the Match function of the service that stores the records.
func Filter[R any, E interface{ ResourceID() resource.ID }, F any](
	snap Snapshot,
	match func(func(gorp.Context, R, *E) (bool, error)) F,
) F {
	return match(func(_ gorp.Context, _ R, e *E) (bool, error) {
		return snap.Allowed((*e).ResourceID()), nil
	})
}

// Read returns a handler that runs retrieve against one snapshot of committed state. No
// write commits while retrieve runs, so retrieve must not write or open a transaction.
// The subject needs retrieve on each record that a Named request names, and on each
// holder of a Held request other than itself: as with Write, a subject needs no policy
// for the records it holds. Else the handler returns an error that wraps
// access.ErrDenied and names the record. A subject that a scope narrows is denied each
// Held request. retrieve leaves out the other records that the subject cannot retrieve,
// through Filter or Snapshot.Allowed. Policies are read once, from the snapshot. An
// error returns a zero response.
func Read[RQ, RS freighter.Payload](
	s *Service,
	retrieve func(context.Context, Snapshot, RQ) (RS, error),
) freighter.UnaryHandler[RQ, RS] {
	return func(ctx context.Context, req RQ) (RS, error) {
		var res, zero RS
		if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			subject := auth.GetSubject(ctx)
			rights, err := s.cfg.RBAC.NewEnforcer(snap).Rights(ctx, subject)
			if err != nil {
				return err
			}
			rs := Snapshot{
				Snapshot: snap,
				service:  s,
				granted:  rights.Allowed(access.ActionRetrieve),
				rights:   rights,
			}
			if n, ok := any(req).(Named); ok {
				if err = rs.Enforce(n.Named()...); err != nil {
					return err
				}
			}
			if h, ok := any(req).(Held); ok {
				if err = checkHeld(
					subject,
					"read credentials or sessions",
				); err != nil {
					return err
				}
				if err = rs.Enforce(lo.Reject(
					h.Holders(),
					func(id resource.ID, _ int) bool { return subject.Is(id) },
				)...); err != nil {
					return err
				}
			}
			res, err = retrieve(ctx, rs, req)
			return err
		}); err != nil {
			return zero, err
		}
		return res, nil
	}
}

// Retrieve binds Read(s, retrieve) to server and lists the route of server in
// Replayable.
func Retrieve[RQ, RS freighter.Payload](
	s *Service,
	server freighter.UnaryServer[RQ, RS],
	retrieve func(context.Context, Snapshot, RQ) (RS, error),
) {
	RetrieveHandler(s, server, Read(s, retrieve))
}

// RetrieveHandler binds handler to server and lists the route of server in Replayable,
// so a client may send a request to it again. handler must change no stored data: it is
// a handler that Read returns, with work before or after it that changes none.
func RetrieveHandler[RQ, RS freighter.Payload](
	s *Service,
	server freighter.UnaryServer[RQ, RS],
	handler freighter.UnaryHandler[RQ, RS],
) {
	s.mark(s.reads, server)
	server.BindHandler(handler)
}
