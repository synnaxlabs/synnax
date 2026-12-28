// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package unit serves the routes that say how far each unit is behind Git, and that
// list, commit, and push what the Core changed.
package unit

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the Git unit API service.
type ServiceConfig struct {
	// DB is the database that a commit writes to.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Unit compares the units with Git, commits, and pushes.
	//
	// [REQUIRED]
	Unit *unit.Service
	// Remote names the Git remote that a push needs access to, and the branch that a
	// commit goes to.
	//
	// [REQUIRED]
	Remote *remote.Service
	// Commit tells whether a unit has a commit, which decides the access that a commit
	// needs.
	//
	// [REQUIRED]
	Commit *commit.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Unit = override.Nil(c.Unit, other.Unit)
	c.Remote = override.Nil(c.Remote, other.Remote)
	c.Commit = override.Nil(c.Commit, other.Commit)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("unit", c.Unit)
	v.NotNil("remote", c.Remote)
	v.NotNil("commit", c.Commit)
	return v.Error()
}

// Service serves the Git unit routes.
type Service struct {
	cfg ServiceConfig
}

// NewService returns a Service. It returns a validation error when the configuration
// is invalid.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

type (
	// RetrieveRequest is a request for every unit that the subject can see.
	RetrieveRequest struct{}
	// RetrieveResponse carries the units.
	RetrieveResponse struct {
		// Units holds each unit that has applied a commit.
		Units []unit.Unit `json:"units" msgpack:"units"`
	}
)

// RetrieveHandler returns the retrieve route on binder. It returns each project that
// has applied a commit and that the subject can retrieve, and the Global tier when it
// has applied one. It waits for the first compare of the units before it opens a
// snapshot, because no write commits while a snapshot is open.
func (s *Service) RetrieveHandler(
	binder *bind.Service,
) freighter.UnaryHandler[RetrieveRequest, RetrieveResponse] {
	return func(ctx context.Context, req RetrieveRequest) (RetrieveResponse, error) {
		units, err := s.cfg.Unit.Retrieve(ctx)
		if err != nil {
			return RetrieveResponse{}, err
		}
		return bind.Read(binder, func(
			_ context.Context,
			snap bind.Snapshot,
			_ RetrieveRequest,
		) (RetrieveResponse, error) {
			visible := func(u unit.Unit, _ int) bool {
				return u.Project == nil || snap.Allowed(project.ResourceID(*u.Project))
			}
			return RetrieveResponse{Units: lo.Filter(units, visible)}, nil
		})(ctx, req)
	}
}

type (
	// ChangesRequest is a request for what the Core changed in every unit.
	ChangesRequest struct{}
	// ChangesResponse carries the changes.
	ChangesResponse struct {
		// Units holds each unit with a change that the subject can see.
		Units []unit.Changes `json:"units" msgpack:"units"`
	}
)

// ChangesHandler returns the route on binder that lists what the Core changed, as
// unit.Service.Changes does with what the subject can retrieve. It returns an error
// wrapping query.ErrNotFound when the Core has no remote.
func (s *Service) ChangesHandler(
	binder *bind.Service,
) freighter.UnaryHandler[ChangesRequest, ChangesResponse] {
	rightsOf := bind.Read(binder, readRights[ChangesRequest])
	return func(ctx context.Context, req ChangesRequest) (ChangesResponse, error) {
		// The list can wait for the host, and no write commits while a snapshot is
		// open.
		rights, err := rightsOf(ctx, req)
		if err != nil {
			return ChangesResponse{}, err
		}
		units, err := s.cfg.Unit.Changes(ctx, rights.Allowed(access.ActionRetrieve))
		return ChangesResponse{Units: units}, err
	}
}

// readRights returns the rights of the subject that snap reads for.
func readRights[RQ any](
	_ context.Context,
	snap bind.Snapshot,
	_ RQ,
) (rbac.Rights, error) {
	return snap.Rights(), nil
}

type (
	// CommitRequest is a request to commit what the Core changed in a unit.
	CommitRequest struct {
		// Project is the project that is the unit. Nil for the Global tier.
		Project *project.Key `json:"project,omitzero" msgpack:"project,omitempty"`
		// Paths are the files to commit, by the paths that ChangesResponse gives. Nil
		// takes each added and changed file, and leaves out each removed one. An empty
		// list takes none.
		Paths []string `json:"paths" msgpack:"paths"`
		// Message says what changed.
		Message string `json:"message" msgpack:"message"`
	}
	// CommitResponse carries the hash of the commit.
	CommitResponse struct {
		// Commit is the hash, or the head of the branch when there was no change.
		Commit git.Hash `json:"commit" msgpack:"commit"`
	}
)

var _ bind.Named = CommitRequest{}

// Named implements bind.Named.
func (r CommitRequest) Named() []resource.ID {
	if r.Project == nil {
		return nil
	}
	return []resource.ID{project.ResourceID(*r.Project)}
}

// CommitHandler returns the commit route on binder. It commits as unit.Service.Commit
// does, with the subject as the author. The subject must be a user that can retrieve
// each record of the commit and each record that one links to. It must also be able to
// update the commit record of the unit, or to create it when the unit has none, as an
// apply of the unit needs.
func (s *Service) CommitHandler(
	binder *bind.Service,
) freighter.UnaryHandler[CommitRequest, CommitResponse] {
	rightsOf := bind.Read(binder, readRights[CommitRequest])
	return func(ctx context.Context, req CommitRequest) (CommitResponse, error) {
		by, err := authorOf(ctx)
		if err != nil {
			return CommitResponse{}, err
		}
		rights, err := rightsOf(ctx, req)
		if err != nil {
			return CommitResponse{}, err
		}
		// This can wait for the host, which no transaction may do.
		followed, err := s.cfg.Remote.Followed(ctx)
		if err != nil {
			return CommitResponse{}, err
		}
		// The objects of Git have no resource type that a checked write could enforce.
		return bind.WriteUnchecked(s.cfg.DB, func(
			ctx context.Context,
			tx gorp.Tx,
			req CommitRequest,
		) (CommitResponse, error) {
			if err := s.checkCommit(ctx, tx, rights, req.Project); err != nil {
				return CommitResponse{}, err
			}
			allowed := rights.Allowed(access.ActionRetrieve)
			hash, err := s.cfg.Unit.Commit(ctx, tx, followed, unit.Commit{
				Project: req.Project, User: by, Paths: req.Paths, Message: req.Message,
			}, allowed)
			return CommitResponse{Commit: hash}, deny(ctx, err, allowed)
		})(ctx, req)
	}
}

// checkCommit returns a denial when rights do not allow a commit of the project p, or
// of the Global tier when p is nil.
func (s *Service) checkCommit(
	ctx context.Context,
	tx gorp.Tx,
	rights rbac.Rights,
	p *project.Key,
) error {
	exists, err := s.cfg.Commit.NewRetrieve().
		Where(commit.MatchUnit(p)).
		Exists(ctx, tx)
	if err != nil {
		return err
	}
	action, id := access.ActionCreate, commit.UnitResourceID(p)
	if exists {
		action = access.ActionUpdate
	}
	if !rights.Allows(action, id) {
		return access.Denied(auth.GetSubject(ctx), action, id)
	}
	return nil
}

// deny returns err, or the denial of the subject for a record that allowed refuses. For
// a record that a readable one links to, the denial names only the readable one.
func deny(ctx context.Context, err error, allowed bind.Retrievable) error {
	denied, ok := errors.AsType[resource.DeniedError](err)
	if !ok {
		return err
	}
	err = access.Denied(auth.GetSubject(ctx), access.ActionRetrieve, denied.Refused)
	if denied.Refused == denied.ID {
		return err
	}
	return errors.Wrapf(bind.Redact(err, allowed), "cannot read %s", denied.ID)
}

// authorOf returns the subject of ctx, which must be a user, as each commit names one.
func authorOf(ctx context.Context) (user.Key, error) {
	subject := auth.GetSubject(ctx)
	if subject.Type != resource.TypeUser {
		return user.Key{}, errors.Wrapf(
			validate.ErrValidation, "a %s cannot commit or push to Git", subject.Type,
		)
	}
	return user.KeyFromResourceID(subject)
}

type (
	// PushRequest is a request to push the commits of the Core.
	PushRequest struct{}
	// PushResponse says what became of the push.
	PushResponse struct {
		// Push is the result.
		Push remote.Push `json:"push" msgpack:"push"`
	}
)

// PushHandler returns the push route on binder. It pushes as unit.Service.Push does,
// with the subject as the author. The subject must be a user that can update the Git
// remote. It returns an error wrapping query.ErrNotFound when the Core has no remote.
func (s *Service) PushHandler(
	binder *bind.Service,
) freighter.UnaryHandler[PushRequest, PushResponse] {
	// A push waits for the host, and no write commits while a snapshot is open.
	check := bind.Read(binder, func(
		ctx context.Context,
		snap bind.Snapshot,
		_ PushRequest,
	) (struct{}, error) {
		var r remote.Remote
		if err := s.cfg.Remote.NewRetrieve().Entry(&r).Exec(ctx, snap); err != nil {
			return struct{}{}, err
		}
		if !snap.Rights().Allows(access.ActionUpdate, r.ResourceID()) {
			return struct{}{}, access.Denied(
				auth.GetSubject(ctx), access.ActionUpdate, r.ResourceID(),
			)
		}
		return struct{}{}, nil
	})
	return func(ctx context.Context, req PushRequest) (PushResponse, error) {
		by, err := authorOf(ctx)
		if err != nil {
			return PushResponse{}, err
		}
		if _, err = check(ctx, req); err != nil {
			return PushResponse{}, err
		}
		p, err := s.cfg.Unit.Push(ctx, by)
		return PushResponse{Push: p}, err
	}
}
