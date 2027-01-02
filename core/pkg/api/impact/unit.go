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
	"strings"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// FindUnit returns the project that the files of a unit belong to, as
// session.Applier.Find finds it among the projects that the subject can retrieve, and
// the commit that the unit last applied.
func (s *Service) FindUnit(
	ctx context.Context,
	snap bind.Snapshot,
	req UnitFindRequest,
) (UnitFindResponse, error) {
	found, err := s.cfg.Applier.Find(
		ctx,
		snap,
		session.UnitQuery{Path: req.Path, Projects: req.Projects, Pick: req.Pick},
		func(k project.Key) bool { return snap.Allowed(project.ResourceID(k)) },
	)
	if err != nil {
		return UnitFindResponse{}, err
	}
	res := UnitFindResponse{Project: found.Project, Candidates: found.Candidates}
	if found.Commit != nil {
		res.Commit, res.CommitPath = &found.Commit.Hash, &found.Commit.Path
	}
	return res, nil
}

// UnitFiles is the body of the plan or the apply of a unit: its files in the folder
// "files", those that it applied last in the folder "base", each at its path from the
// root of the tree, and the params in "params.json", since many picks do not fit in a
// URL. The transport decodes it from a zip archive.
type UnitFiles = zip.Files

// paramsFilename is the name of the file with the params in UnitFiles.
const paramsFilename = "params.json"

// unitRequest is the plan or apply of unit with the picks of the caller. The plan
// ignores the token.
type unitRequest struct {
	unit        session.ReadUnit
	picks       []impact.UnitPick
	holderPicks map[string]impact.Effect
	token       string
	// restore calls apply, the plan or the apply of unit, in tx, and commits what it
	// changed. It returns what apply returned. Nil for a unit that is no restore.
	restore func(
		ctx context.Context,
		tx gorp.Tx,
		allowed bind.Retrievable,
		apply func() (session.UnitResult, error),
	) (session.UnitResult, error)
}

// do calls apply in tx as r asks.
func (r unitRequest) do(
	ctx context.Context,
	tx gorp.Tx,
	allowed bind.Retrievable,
	apply func() (session.UnitResult, error),
) (session.UnitResult, error) {
	if r.restore == nil {
		return apply()
	}
	return r.restore(ctx, tx, allowed, apply)
}

// Named implements bind.Named: the subject needs retrieve on the project.
func (r unitRequest) Named() []resource.ID {
	if r.unit.Project == nil {
		return nil
	}
	return []resource.ID{project.ResourceID(*r.unit.Project)}
}

// readUnit reads files, the body of a request with params.
func (s *Service) readUnit(
	ctx context.Context,
	files UnitFiles,
	params UnitApplyParams,
) (unitRequest, error) {
	unit := session.Unit{
		Path:      params.Path,
		Project:   params.Project,
		Commit:    params.Commit,
		Base:      params.BaseCommit,
		Files:     make(map[string]string, len(files)),
		BaseFiles: make(map[string]string),
	}
	for name, content := range files {
		if name == paramsFilename {
			continue
		}
		folder, at, _ := strings.Cut(name, "/")
		switch {
		case folder == "files" && at != "":
			unit.Files[at] = string(content)
		case folder == "base" && at != "" && params.BaseCommit != nil:
			unit.BaseFiles[at] = string(content)
		default:
			return unitRequest{}, errors.Wrapf(
				validate.ErrValidation,
				`%s is not in the folder "files", or "base" with a base_commit`,
				name,
			)
		}
	}
	read, err := s.cfg.Applier.Read(ctx, unit)
	if err != nil {
		return unitRequest{}, err
	}
	return unitRequest{
		unit:        read,
		picks:       params.Picks,
		holderPicks: params.HolderPicks,
		token:       params.Token,
	}, nil
}

// optionsOf returns the options of req for the subject of ctx, whose rights are rights.
func optionsOf(
	ctx context.Context,
	rights rbac.Rights,
	req unitRequest,
) (session.UnitOptions, error) {
	allowed := rights.Allowed(access.ActionRetrieve)
	picks, err := parsePicks(ctx, req.holderPicks, allowed)
	if err != nil {
		return session.UnitOptions{}, err
	}
	opts := session.UnitOptions{
		Picks:       req.picks,
		HolderPicks: picks,
		Token:       req.token,
		Retrievable: allowed,
		Allows:      rights.Allows,
		Restore:     req.restore != nil,
	}
	if subject := auth.GetSubject(ctx); subject.Type == resource.TypeUser {
		key, err := user.KeyFromResourceID(subject)
		if err != nil {
			return session.UnitOptions{}, err
		}
		opts.User = &key
	}
	return opts, nil
}

// checkFolder returns a denial when the folder of req is the one of a project that
// rights do not allow the subject to retrieve.
func (s *Service) checkFolder(
	ctx context.Context,
	tx gorp.Tx,
	rights rbac.Rights,
	req unitRequest,
) error {
	return s.cfg.GitUnit.CheckFolder(ctx, tx, req.unit.Path, canRetrieve(rights))
}

// redactUnit returns err, or for a record that the subject cannot read, a denial that
// names no record when the subject cannot retrieve it.
func redactUnit(ctx context.Context, err error, allowed bind.Retrievable) error {
	if denied, ok := errors.AsType[resource.DeniedError](err); ok {
		return deny(ctx, denied.Refused, allowed)
	}
	return bind.Redact(err, allowed)
}

// planUnit returns the handler of UnitPlanHandler for files that are read already.
func (s *Service) planUnit(
	binder *bind.Service,
) freighter.UnaryHandler[unitRequest, impact.UnitPlan] {
	return bind.DryRun(binder, func(
		ctx context.Context,
		tx gorp.Tx,
		rights rbac.Rights,
		req unitRequest,
	) (impact.UnitPlan, error) {
		opts, err := optionsOf(ctx, rights, req)
		if err != nil {
			return impact.UnitPlan{}, err
		}
		if err = s.checkFolder(ctx, tx, rights, req); err != nil {
			return impact.UnitPlan{}, err
		}
		res, err := req.do(
			ctx,
			tx,
			opts.Retrievable,
			func() (session.UnitResult, error) {
				return s.cfg.Applier.Plan(ctx, tx, req.unit, opts)
			},
		)
		return res.UnitPlan, redactUnit(ctx, err, opts.Retrievable)
	})
}

// UnitPlanHandler returns the route that plans the apply of the files of its body, as
// session.Applier.Plan plans it. The subject needs retrieve on the project and on each
// record that the plan shows, but no right to write. The folder of a project that the
// subject cannot retrieve is a denial, as unit.Service.CheckFolder decides it. A denial
// on a record that the subject cannot retrieve names no record.
func (s *Service) UnitPlanHandler(
	binder *bind.Service,
) freighter.UnaryHandler[UnitFiles, impact.UnitPlan] {
	plan := s.planUnit(binder)
	return func(ctx context.Context, files UnitFiles) (impact.UnitPlan, error) {
		params, err := decodeParams[UnitPlanParams](files[paramsFilename])
		if err != nil {
			return impact.UnitPlan{}, err
		}
		req, err := s.readUnit(ctx, files, UnitApplyParams{UnitPlanParams: params})
		if err != nil {
			return impact.UnitPlan{}, err
		}
		return plan(ctx, req)
	}
}

// errStopFirst rolls back an apply that deletes records that must stop first.
var errStopFirst = errors.New("[impact] - the apply must stop records first")

// applyUnit returns the handler of UnitApplyHandler for files that are read already.
func (s *Service) applyUnit(
	binder *bind.Service,
) freighter.UnaryHandler[unitRequest, impact.UnitPlan] {
	return func(ctx context.Context, req unitRequest) (impact.UnitPlan, error) {
		var (
			visible bind.Retrievable
			stops   []resource.ID
			stopped bool
		)
		apply := func(
			ctx context.Context,
			tx gorp.Tx,
			rights rbac.Rights,
			req unitRequest,
		) (impact.UnitPlan, error) {
			opts, err := optionsOf(ctx, rights, req)
			if err != nil {
				return impact.UnitPlan{}, err
			}
			visible = opts.Retrievable
			if stopped {
				opts.Stopped = stops
			}
			if err = s.checkFolder(ctx, tx, rights, req); err != nil {
				return impact.UnitPlan{}, err
			}
			res, err := req.do(ctx, tx, visible, func() (session.UnitResult, error) {
				res, err := s.cfg.Applier.Apply(ctx, tx, req.unit, opts)
				if err != nil {
					return session.UnitResult{}, err
				}
				if stops = res.Stops; len(stops) > 0 && !stopped {
					return session.UnitResult{}, errStopFirst
				}
				return res, nil
			})
			return res.UnitPlan, err
		}
		write := bind.WriteRights(binder, apply)
		plan, err := write(ctx, req)
		if errors.Is(err, errStopFirst) {
			stopped = true
			if err = bind.RehearseRights(binder, apply)(ctx, req); err != nil {
				return impact.UnitPlan{}, redactUnit(ctx, err, visible)
			}
			if err = s.cfg.Impact.Stop(ctx, stops); err != nil {
				return impact.UnitPlan{}, err
			}
			plan, err = write(ctx, req)
		}
		if err != nil {
			return impact.UnitPlan{}, redactUnit(ctx, err, visible)
		}
		return plan, nil
	}
}

// UnitApplyHandler returns the route that applies the files of its body, as
// session.Applier.Apply applies them, and returns the plan that it applied. The subject
// needs what bind.Write checks, and what the plan route checks. When the apply deletes
// a running task, it stops the task outside any transaction, but only once a rehearsal
// shows that the apply would commit.
func (s *Service) UnitApplyHandler(
	binder *bind.Service,
) freighter.UnaryHandler[UnitFiles, impact.UnitPlan] {
	apply := s.applyUnit(binder)
	return func(ctx context.Context, files UnitFiles) (impact.UnitPlan, error) {
		params, err := decodeParams[UnitApplyParams](files[paramsFilename])
		if err != nil {
			return impact.UnitPlan{}, err
		}
		req, err := s.readUnit(ctx, files, params)
		if err != nil {
			return impact.UnitPlan{}, err
		}
		return apply(ctx, req)
	}
}
