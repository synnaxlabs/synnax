// Copyright 2026 Synnax Labs, Inc.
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

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// restrictMiddleware rewrites the error of a delete that a restrict reference refuses,
// so it names the records involved instead of their tables and keys. It never names a
// holder that the caller cannot retrieve.
func restrictMiddleware(
	db *gorp.DB,
	res *resource.Service,
	rbacSvc *rbac.Service,
	holders *taskconfig.Holders,
) freighter.Middleware {
	return freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		oCtx, err := next(ctx)
		if err == nil {
			return oCtx, nil
		}
		described := describeRestrict(ctx, db, res, rbacSvc, holders, err)
		if described != nil {
			return oCtx, described
		}
		return oCtx, err
	})
}

// describeRestrict rewrites the gorp.RestrictError in err, alone or under a
// validate.PathError, to name the records involved. It returns nil when err holds no
// gorp.RestrictError.
func describeRestrict(
	ctx context.Context,
	db *gorp.DB,
	res *resource.Service,
	rbacSvc *rbac.Service,
	holders *taskconfig.Holders,
	err error,
) error {
	if pathErr, ok := errors.AsType[validate.PathError](err); ok {
		described := describeRestrict(ctx, db, res, rbacSvc, holders, pathErr.Err)
		if described == nil {
			return nil
		}
		pathErr.Err = described
		return pathErr
	}
	restrict, ok := errors.AsType[gorp.RestrictError](err)
	if !ok {
		return nil
	}
	target := resource.ID{
		Type: resource.Type(restrict.Target.Table),
		Key:  restrict.Target.Key,
	}
	holder, ofTask := holders.TaskOf(restrict.Holder)
	if !ofTask {
		holder = resource.ID{
			Type: resource.Type(restrict.Holder.Table),
			Key:  restrict.Holder.Key,
		}
	}
	names, denied, rErr := visibleNames(ctx, db, res, rbacSvc, target, holder)
	if rErr != nil {
		return rErr
	}
	// A target that the caller cannot retrieve shows its key, and so does a record
	// that a concurrent delete removes between the refusal and the lookup.
	name := func(id resource.ID) string {
		if n, ok := names[id]; ok {
			return n
		}
		return id.Key
	}
	uses := "uses it"
	if !ofTask {
		uses += " as its " + restrict.Reference
	}
	msg := "cannot delete " + string(target.Type) + " " + name(target) + " because "
	if denied.Contains(holder) {
		msg += "the " + string(holder.Type) + " that " + uses + " is not visible to " +
			"you; ask someone who can see it to remove the use"
	} else {
		msg += string(holder.Type) + " " + name(holder) + " " + uses
	}
	return errors.Wrap(validate.ErrValidation, msg)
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
