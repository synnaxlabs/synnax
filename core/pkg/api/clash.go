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
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"go.uber.org/zap"
)

// clashMiddleware puts the name of the project in the error of a write that gives a
// global record, an Arc, or an Arc folder a name that the project holds, when the
// caller
// can retrieve the project. When it cannot read the name, it logs why and leaves the
// error as it is.
func clashMiddleware(
	db *gorp.DB,
	res *resource.Service,
	rbacSvc *rbac.Service,
	ins alamos.Instrumentation,
) freighter.Middleware {
	return freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		oCtx, err := next(ctx)
		name := func(key uuid.UUID) (string, bool) {
			id := project.ResourceID(key)
			names, _, nErr := visibleNames(ctx, db, res, rbacSvc, id)
			if nErr != nil {
				ins.L.Warn(
					"failed to read the name of the project of a name clash",
					zap.Stringer("project", id),
					zap.Error(nErr),
				)
				return "", false
			}
			name, ok := names[id]
			return name, ok
		}
		return oCtx, arc.NameProject(group.NameProject(err, name), name)
	})
}
