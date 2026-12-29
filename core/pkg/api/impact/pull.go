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

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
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
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Named implements bind.Named: the subject needs retrieve on the project.
func (r PullPlanRequest) Named() []resource.ID {
	if r.Project == nil {
		return nil
	}
	return []resource.ID{project.ResourceID(*r.Project)}
}

// PullPlanHandler returns the route that plans a pull, whose files
// unit.Service.ReadPull reads. The subject needs what the plan of an upload needs, and
// also the right to write the commit record of the unit, because the files come from
// the Core.
func (s *Service) PullPlanHandler(
	binder *bind.Service,
) freighter.UnaryHandler[PullPlanRequest, PullPlan] {
	pull := s.pull(binder, s.planUnit(binder))
	return func(ctx context.Context, req PullPlanRequest) (PullPlan, error) {
		// The plan shows a new project, and only the apply needs a yes for it.
		req.NewProject = true
		return pull(ctx, PullApplyRequest{PullPlanRequest: req})
	}
}

// PullApplyHandler returns the route that pulls a unit and returns the plan that it
// applied. It returns a validation error when the Core has no project that the files
// belong to and the request does not ask for a new one. The subject needs what the plan
// of the pull and the apply of an upload need.
func (s *Service) PullApplyHandler(
	binder *bind.Service,
) freighter.UnaryHandler[PullApplyRequest, PullPlan] {
	return s.pull(binder, s.applyUnit(binder))
}

// readRights returns the rights of the subject that snap reads for.
func readRights[RQ any](
	_ context.Context,
	snap bind.Snapshot,
	_ RQ,
) (rbac.Rights, error) {
	return snap.Rights(), nil
}

// pull returns a handler on binder that reads the unit of a pull and calls do with it.
func (s *Service) pull(
	binder *bind.Service,
	do freighter.UnaryHandler[unitRequest, impact.UnitPlan],
) freighter.UnaryHandler[PullApplyRequest, PullPlan] {
	rightsOf := bind.Read(binder, readRights[PullApplyRequest])
	return func(ctx context.Context, req PullApplyRequest) (PullPlan, error) {
		if err := req.Validate(); err != nil {
			return PullPlan{}, err
		}
		// The read can wait for the host, and no write commits while a snapshot is
		// open.
		rights, err := rightsOf(ctx, req)
		if err != nil {
			return PullPlan{}, err
		}
		pulled, err := s.cfg.GitUnit.ReadPull(ctx, unit.Pull{
			Project: req.Project,
			Path:    req.Path,
			Commit:  lo.FromPtr(req.Commit),
			NoBase:  req.NoBase,
		}, canRetrieve(rights))
		if err != nil {
			return PullPlan{}, err
		}
		if err = checkCommit(ctx, rights, pulled.Unit, pulled.Last); err != nil {
			return PullPlan{}, err
		}
		if pulled.Path != "" && pulled.Project == nil && !req.NewProject {
			return PullPlan{}, validate.PathedError(errors.Wrapf(
				validate.ErrValidation,
				"the Core has no project that %s belongs to. Pick a project, or make a "+
					"new one",
				pulled.Path,
			), "project")
		}
		read, err := s.cfg.Applier.Read(ctx, pulled.Unit)
		if err != nil {
			return PullPlan{}, err
		}
		plan, err := do(ctx, unitRequest{
			unit:        read,
			picks:       req.Picks,
			holderPicks: req.HolderPicks,
			token:       req.Token,
		})
		if err != nil {
			return PullPlan{}, err
		}
		return PullPlan{
			UnitPlan:   plan,
			Path:       pulled.Path,
			Commit:     pulled.Commit,
			BaseCommit: pulled.Base,
			Candidates: pulled.Candidates,
		}, nil
	}
}

// canRetrieve returns whether rights allow the retrieve of a project.
func canRetrieve(rights rbac.Rights) func(project.Key) bool {
	allowed := rights.Allowed(access.ActionRetrieve)
	return func(k project.Key) bool { return allowed(project.ResourceID(k)) }
}

// checkCommit returns a denial when rights do not allow the write of the commit record
// of u, whose last commit is last, or nil for none.
func checkCommit(
	ctx context.Context,
	rights rbac.Rights,
	u session.Unit,
	last *commit.Commit,
) error {
	action, p := access.ActionCreate, u.Project
	if last != nil {
		action = access.ActionUpdate
	}
	if p == nil && u.Path != "" {
		// No policy names a project that the apply makes, so only one that covers every
		// commit allows it.
		p = &project.Key{}
	}
	if id := commit.UnitResourceID(p); !rights.Allows(action, id) {
		return access.Denied(auth.GetSubject(ctx), action, id)
	}
	return nil
}
