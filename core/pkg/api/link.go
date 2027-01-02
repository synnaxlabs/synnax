// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api

import (
	"context"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/task/provision"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

const (
	crossedLinkType = "sy.validation.crossed_link"
	globalLinkType  = crossedLinkType + ".global"
)

// linkErrorProvider encodes and decodes a gorp.OwnerError as type
// sy.validation.crossed_link, or sy.validation.crossed_link.global when a global record
// holds one of its links. It must come before the validation provider, which would
// encode it as a plain validation error.
func linkErrorProvider() errors.Provider {
	return errors.Provider{
		Encode: func(_ *errors.Codec, err error) (errors.Payload, bool) {
			// The validation provider keeps the path of an error under one.
			if _, ok := errors.AsType[validate.PathError](err); ok {
				return errors.Payload{}, false
			}
			owner, ok := errors.AsType[gorp.OwnerError](err)
			if !ok {
				return errors.Payload{}, false
			}
			typ := crossedLinkType
			decoded, _ := errors.AsType[describedOwnerError](err)
			if decoded.global || lo.SomeBy(owner.Links, heldByGlobal) {
				typ = globalLinkType
			}
			return errors.Payload{
				Type: typ,
				Data: errors.MessageWithout(err, validate.ErrValidation),
			}, true
		},
		Decode: func(_ *errors.Codec, p errors.Payload) (error, bool) {
			if p.Type != crossedLinkType && p.Type != globalLinkType {
				return nil, false
			}
			return describedOwnerError{
				msg:    p.Data,
				global: p.Type == globalLinkType,
			}, true
		},
	}
}

// heldByGlobal returns whether a record in no project holds l.
func heldByGlobal(l gorp.CrossedLink) bool { return l.HolderOwner == (gorp.Target{}) }

// describedOwnerError is a gorp.OwnerError with a message that names the records of its
// links. A decoded one holds no links.
type describedOwnerError struct {
	owner gorp.OwnerError
	msg   string
	// global is true on a decoded error with a link that a global record holds.
	global bool
}

// Error implements error.
func (e describedOwnerError) Error() string { return e.msg }

// Unwrap returns the gorp.OwnerError that e describes.
func (e describedOwnerError) Unwrap() error { return e.owner }

// linkMiddleware rewrites the error of a write that a link refuses, so it names the
// records involved instead of their tables and keys: a delete that a restrict reference
// refuses, and a link between two projects. It never names a holder that the caller
// cannot retrieve.
func linkMiddleware(
	db *gorp.DB,
	res *resource.Service,
	rbacSvc *rbac.Service,
	holders *taskconfig.Holders,
) freighter.Middleware {
	d := linkDescriber{db: db, resource: res, rbac: rbacSvc, holders: holders}
	return freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		oCtx, err := next(ctx)
		if err == nil {
			return oCtx, nil
		}
		if described := d.describe(ctx, err); described != nil {
			return oCtx, described
		}
		return oCtx, err
	})
}

// linkDescriber names the records in the errors of refused links.
type linkDescriber struct {
	db       *gorp.DB
	resource *resource.Service
	rbac     *rbac.Service
	holders  *taskconfig.Holders
}

// describe rewrites the gorp.RestrictError, gorp.OwnerError, or
// provision.UnitTasksError
// in err, alone or under a validate.PathError, to name the records involved. It returns
// nil when err holds none of them.
func (d linkDescriber) describe(ctx context.Context, err error) error {
	if pathErr, ok := errors.AsType[validate.PathError](err); ok {
		described := d.describe(ctx, pathErr.Err)
		if described == nil {
			return nil
		}
		pathErr.Err = described
		return pathErr
	}
	if restrict, ok := errors.AsType[gorp.RestrictError](err); ok {
		return d.describeRestrict(ctx, restrict)
	}
	if owner, ok := errors.AsType[gorp.OwnerError](err); ok {
		return d.describeOwner(ctx, owner)
	}
	if tasks, ok := errors.AsType[provision.UnitTasksError](err); ok {
		return d.describeUnitTasks(ctx, tasks)
	}
	return nil
}

func (d linkDescriber) describeUnitTasks(
	ctx context.Context,
	err provision.UnitTasksError,
) error {
	names, nameErr := d.names(
		ctx, slices.Concat(err.Sources, err.Running, err.Outputs)...,
	)
	if nameErr != nil {
		return nameErr
	}
	return errors.Wrap(
		validate.ErrValidation,
		err.Describe(func(id resource.ID) string {
			if names.hidden.Contains(id) {
				return "a task that is not visible to you"
			}
			return names.names[id]
		}),
	)
}

func (d linkDescriber) describeRestrict(
	ctx context.Context,
	restrict gorp.RestrictError,
) error {
	target := recordID(restrict.Target)
	holder := d.holders.RecordOf(restrict.Holder)
	names, err := d.names(ctx, target, holder)
	if err != nil {
		return err
	}
	uses := "uses it"
	if _, ofTask := d.holders.TaskOf(restrict.Holder); !ofTask {
		uses += " as its " + restrict.Reference
	}
	msg := "cannot delete " + names.of(target) + " because "
	if names.hidden.Contains(holder) {
		msg += "the " + string(holder.Type) + " that " + uses + " is not visible to " +
			"you; ask someone who can see it to remove the use"
	} else {
		msg += names.of(holder) + " " + uses
	}
	return errors.Wrap(validate.ErrValidation, msg)
}

// describeOwner names the holder, the target, and the projects of each link in owner.
func (d linkDescriber) describeOwner(
	ctx context.Context,
	owner gorp.OwnerError,
) error {
	ids := make([]resource.ID, 0, 4*len(owner.Links))
	for _, l := range owner.Links {
		holder := d.holders.RecordOf(l.Holder)
		ids = append(ids, holder, recordID(l.Target), recordID(l.TargetOwner))
		if !heldByGlobal(l) {
			ids = append(ids, recordID(l.HolderOwner))
		}
	}
	names, err := d.names(ctx, lo.Uniq(ids)...)
	if err != nil {
		return err
	}
	links := make([]string, len(owner.Links))
	for i, l := range owner.Links {
		holder := d.holders.RecordOf(l.Holder)
		// A refused create stores no holder, so it has no name to show.
		name := "the " + string(holder.Type)
		if names.hidden.Contains(holder) {
			name = "a " + string(holder.Type) + " that is not visible to you"
		} else if _, stored := names.names[holder]; stored {
			name = names.of(holder)
		}
		place := "is in Global"
		if !heldByGlobal(l) {
			place = "is in " + names.of(recordID(l.HolderOwner))
		}
		links[i] = name + " " + place + ", so it cannot use " +
			names.of(recordID(l.Target)) + " of " + names.of(recordID(l.TargetOwner))
	}
	return describedOwnerError{owner: owner, msg: strings.Join(links, "; ")}
}

// recordID returns the ID of the record that target names.
func recordID(target gorp.Target) resource.ID {
	return resource.ID{Type: resource.Type(target.Table), Key: target.Key}
}

// recordNames holds the names of the records that a subject can retrieve.
type recordNames struct {
	names map[resource.ID]string
	// hidden holds the records that the subject cannot retrieve.
	hidden set.Set[resource.ID]
}

// of returns the type of the record with id and its name. A record that the subject
// cannot retrieve shows its key, and so does one that a concurrent delete removes
// between the refusal and the lookup.
func (n recordNames) of(id resource.ID) string {
	name, ok := n.names[id]
	if !ok {
		name = id.Key
	}
	return string(id.Type) + " " + name
}

func (d linkDescriber) names(
	ctx context.Context,
	ids ...resource.ID,
) (recordNames, error) {
	names, hidden, err := visibleNames(ctx, d.db, d.resource, d.rbac, ids...)
	return recordNames{names: names, hidden: hidden}, err
}

// visibleNames returns the names of the records of ids that the subject of ctx can
// read, and the IDs of those that it cannot (resource.Service.Retrieve).
func visibleNames(
	ctx context.Context,
	db *gorp.DB,
	res *resource.Service,
	rbacSvc *rbac.Service,
	ids ...resource.ID,
) (map[resource.ID]string, set.Set[resource.ID], error) {
	var (
		found  []resource.Resource
		denied = make(set.Set[resource.ID])
	)
	if err := db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		allowed, err := rbacSvc.NewEnforcer(snap).Allowed(
			ctx,
			auth.GetSubject(ctx),
			access.ActionRetrieve,
		)
		if err != nil {
			return err
		}
		for _, id := range ids {
			named, err := res.Retrieve(ctx, snap, allowed, id)
			if _, ok := errors.AsType[resource.DeniedError](err); ok {
				denied.Add(id)
				continue
			}
			if err != nil {
				return err
			}
			found = append(found, named...)
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	names := make(map[resource.ID]string, len(found))
	for _, r := range found {
		names[r.ID] = r.Name
	}
	return names, denied, nil
}
