// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact

import (
	"context"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Named implements bind.Named: the subject needs retrieve on the project.
func (r RestorePlanRequest) Named() []resource.ID {
	if r.Project == nil {
		return nil
	}
	return []resource.ID{project.ResourceID(*r.Project)}
}

// RestorePlanHandler returns the route that plans a restore, whose files
// unit.Service.ReadRestore reads. It fails as the apply would when the restore could
// not commit its files. The subject must be a user. It needs what the plan of a pull
// needs, and also retrieve on each record that a file of the commit holds or links to.
func (s *Service) RestorePlanHandler(
	binder *bind.Service,
) freighter.UnaryHandler[RestorePlanRequest, RestorePlan] {
	restore := s.restore(binder, s.planUnit(binder))
	return func(ctx context.Context, req RestorePlanRequest) (RestorePlan, error) {
		// The plan shows a new project, and only the apply needs a yes for it.
		req.NewProject = true
		plan, err := restore(ctx, RestoreApplyRequest{RestorePlanRequest: req})
		// The plan rolled its commit back.
		plan.Restored = nil
		return plan, err
	}
}

// RestoreApplyHandler returns the route that restores a unit, and commits its files as
// unit.Service.Restore does. It returns the plan that it applied. It returns a
// validation error for the folder of a project when the request names no project and
// does not ask for a new one. The subject needs what the plan of the restore and the
// apply of an upload need.
func (s *Service) RestoreApplyHandler(
	binder *bind.Service,
) freighter.UnaryHandler[RestoreApplyRequest, RestorePlan] {
	return s.restore(binder, s.applyUnit(binder))
}

// restore returns a handler on binder that reads the unit of a restore and calls do
// with it.
func (s *Service) restore(
	binder *bind.Service,
	do freighter.UnaryHandler[unitRequest, impact.UnitPlan],
) freighter.UnaryHandler[RestoreApplyRequest, RestorePlan] {
	rightsOf := bind.Read(binder, readRights[RestoreApplyRequest])
	return func(ctx context.Context, req RestoreApplyRequest) (RestorePlan, error) {
		by, err := restorer(ctx)
		if err != nil {
			return RestorePlan{}, err
		}
		// The read can wait for the host, and no write commits while a snapshot is
		// open.
		rights, err := rightsOf(ctx, req)
		if err != nil {
			return RestorePlan{}, err
		}
		found, err := s.readRestore(ctx, rights, req.RestorePlanRequest)
		if err != nil {
			return RestorePlan{}, err
		}
		read, err := s.cfg.Applier.Read(ctx, found.Unit)
		if err != nil {
			return RestorePlan{}, err
		}
		var restored unit.Restored
		plan, err := do(ctx, unitRequest{
			unit:        read,
			picks:       req.Picks,
			holderPicks: req.HolderPicks,
			token:       req.Token,
			restore: func(
				ctx context.Context,
				tx gorp.Tx,
				allowed bind.Retrievable,
				apply func() (session.UnitResult, error),
			) (_ session.UnitResult, err error) {
				restored, err = s.cfg.GitUnit.Restore(
					ctx,
					tx,
					found,
					by,
					allowed,
					apply,
				)
				return restored.UnitResult, err
			},
		})
		if err != nil {
			return RestorePlan{}, err
		}
		res := RestorePlan{
			UnitPlan:   plan,
			Folder:     found.Folder,
			Commit:     found.Commit,
			BaseCommit: found.Base,
			LostEdits:  restored.LostEdits,
		}
		if restored.Commit != "" {
			res.Restored = &restored.Commit
		}
		return res, nil
	}
}

// restorer returns the key of the user that ctx acts for, or a validation error for a
// subject of another type.
func restorer(ctx context.Context) (user.Key, error) {
	subject := auth.GetSubject(ctx)
	if subject.Type != resource.TypeUser {
		return user.Key{}, errors.Wrapf(
			validate.ErrValidation,
			"a %s cannot restore a unit, because each commit names a user",
			subject.Type,
		)
	}
	return user.KeyFromResourceID(subject)
}

// readRestore reads the unit that req restores and checks that rights allow it.
func (s *Service) readRestore(
	ctx context.Context,
	rights rbac.Rights,
	req RestorePlanRequest,
) (unit.Restorable, error) {
	if err := req.Validate(); err != nil {
		return unit.Restorable{}, err
	}
	// The read fetches a commit that the Core lacks, and the Core keeps it.
	if err := checkFetch(ctx, rights, req); err != nil {
		return unit.Restorable{}, err
	}
	found, err := s.cfg.GitUnit.ReadRestore(ctx, unit.Restore{
		Project: req.Project,
		Folder:  req.Folder,
		Commit:  req.Commit,
	}, canRetrieve(rights))
	if err != nil {
		return unit.Restorable{}, err
	}
	if err = checkCommit(ctx, rights, found.Unit, found.Last); err != nil {
		return unit.Restorable{}, err
	}
	if found.Path != "" && found.Project == nil && !req.NewProject {
		return unit.Restorable{}, validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"%s is the folder of a project. Pick the project to restore, or make a new "+
				"one",
			found.Folder,
		), "project")
	}
	return found, nil
}

// checkFetch returns a denial when rights allow no write of the commit record of the
// unit that req names.
func checkFetch(
	ctx context.Context,
	rights rbac.Rights,
	req RestorePlanRequest,
) error {
	ids := []resource.ID{commit.UnitResourceID(req.Project)}
	if req.Project == nil && req.Folder != nil {
		// Only the files tell whether the folder is the one of a new project.
		ids = append(ids, commit.UnitResourceID(&project.Key{}))
	}
	for _, id := range ids {
		if rights.Allows(access.ActionCreate, id) ||
			rights.Allows(access.ActionUpdate, id) {
			return nil
		}
	}
	return access.Denied(
		auth.GetSubject(ctx), access.ActionCreate, ids[len(ids)-1],
	)
}
