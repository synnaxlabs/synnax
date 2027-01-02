// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package ranger exposes ranges to clients of the Core API. Clients create, change,
// retrieve, and delete ranges through it.
package ranger

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/configuration"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

type (
	// Range is a user-defined region of time.
	Range = ranger.Range
)

// ServiceConfig is the configuration for the range API service.
type ServiceConfig struct {
	// DB holds the policies that PrepareAttachConfiguration checks.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Ranger stores and retrieves ranges.
	//
	// [REQUIRED]
	Ranger *ranger.Service
	// Configuration attaches the configuration of the Core to ranges.
	//
	// [REQUIRED]
	Configuration *configuration.Service
	// RBAC checks the access of an attach.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Ranger = override.Nil(c.Ranger, other.Ranger)
	c.Configuration = override.Nil(c.Configuration, other.Configuration)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("ranger", c.Ranger)
	v.NotNil("configuration", c.Configuration)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

type Service struct {
	db            *gorp.DB
	internal      *ranger.Service
	configuration *configuration.Service
	rbac          *rbac.Service
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		db:            cfg.DB,
		internal:      cfg.Ranger,
		configuration: cfg.Configuration,
		rbac:          cfg.RBAC,
	}, nil
}

type (
	CreateRequest struct {
		Ranges []Range `json:"ranges"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key"`
	}
	CreateResponse struct {
		Ranges []Range `json:"ranges"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Ranges, func(e ranger.Range, _ int) resource.ID {
		return ranger.ResourceID(e.Key)
	})
}

// Replay reads back the ranges of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, ranger.Key] {
	return bind.Replay[CreateResponse, ranger.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []ranger.Key {
			return lo.Map(
				res.Ranges,
				func(e ranger.Range, _ int) ranger.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[ranger.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.NewRetrieve().
				Where(ranger.MatchKeys(rec.Keys...)).
				Entries(&res.Ranges).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			made := set.New(rec.Keys...)
			if err := s.internal.Derive(
				ctx,
				tx,
				res.Ranges,
				made.Contains,
			); err != nil {
				return CreateResponse{}, err
			}
			// A create returns no configuration.
			for i := range res.Ranges {
				res.Ranges[i].Configuration = nil
			}
			return res, nil
		},
	}
}

// Create creates the ranges. It returns a validation error when a range with one of
// their keys exists.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		CreateMany(ctx, &req.Ranges); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Ranges: req.Ranges}, nil
}

// DispatchRequest carries an action sequence to apply to a single range.
type DispatchRequest = actions.DispatchRequest[ranger.Key, ranger.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as
// the Core adds none.
type DispatchResponse = actions.DispatchResponse[ranger.Action]

// Dispatch applies the action sequence to the target range atomically. Subscribers to
// the range action signals receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[ranger.Action](
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the ranges that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, ranger.ResourceID)
}

// Retrieve returns the ranges that req selects and that the subject can retrieve. A
// child range passes only when the subject can also retrieve its parent, and a named
// child with a denied parent fails the request with an access error. HasChildren counts
// only the children that the subject can retrieve, and Configuration holds only the
// commits of projects that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.Ranges))
	if err != nil {
		return RetrieveResponse{}, err
	}
	named := req.Named()
	if err = q.Where(ranger.Match(func(
		_ gorp.Context,
		_ ranger.Retrieve,
		r *ranger.Range,
	) (bool, error) {
		if !snap.Allowed(r.ResourceID()) {
			return false, nil
		}
		if r.Parent == nil {
			return true, nil
		}
		parent := ranger.ResourceID(*r.Parent)
		if snap.Allowed(parent) {
			return true, nil
		}
		if slices.Contains(named, r.ResourceID()) {
			return false, snap.Enforce(parent)
		}
		return false, nil
	})).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if err = s.internal.Derive(ctx, snap, res.Ranges, func(k ranger.Key) bool {
		return snap.Allowed(ranger.ResourceID(k))
	}); err != nil {
		return RetrieveResponse{}, err
	}
	for i := range res.Ranges {
		hideCommits(&res.Ranges[i], snap.Allowed)
	}
	return res, nil
}

// visibleUnit reports whether a subject may know of the unit p, given whether the
// subject can retrieve each resource. Every subject may know of the Global tier.
func visibleUnit(p *project.Key, allowed func(resource.ID) bool) bool {
	return p == nil || allowed(project.ResourceID(*p))
}

// hideCommits removes from the configuration of r the commits of the units that a
// subject may not know of.
func hideCommits(r *Range, allowed func(resource.ID) bool) {
	if r.Configuration == nil {
		return
	}
	c := *r.Configuration
	c.Commits = lo.Filter(c.Commits, func(u ranger.UnitCommit, _ int) bool {
		return visibleUnit(u.Project, allowed)
	})
	r.Configuration = &c
}

type (
	// AttachConfigurationRequest names the range that gets the configuration.
	AttachConfigurationRequest struct {
		Key ranger.Key `json:"key"`
	}
	// AttachConfigurationResponse carries the range with its new configuration.
	AttachConfigurationResponse struct {
		// Warnings say how the commits of the range are not the whole configuration.
		Warnings []ranger.AttachWarning `json:"warnings"`
		Range    Range                  `json:"range"`
	}
)

// enforceUpdate returns access.ErrDenied when the subject of ctx cannot update the
// range with key.
func (s *Service) enforceUpdate(
	ctx context.Context,
	snap gorp.Snapshot,
	key ranger.Key,
) error {
	return s.rbac.NewEnforcer(snap).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  access.ActionUpdate,
		Objects: []resource.ID{ranger.ResourceID(key)},
	})
}

// PrepareAttachConfiguration does the slow work of an attach. See
// configuration.Service.Prepare. It returns access.ErrDenied, and does no work, when
// the subject cannot update the range.
func (s *Service) PrepareAttachConfiguration(
	ctx context.Context,
	req AttachConfigurationRequest,
) (configuration.Prepared, error) {
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.enforceUpdate(ctx, snap, req.Key)
	}); err != nil {
		return configuration.Prepared{}, err
	}
	return s.configuration.Prepare(ctx)
}

// AttachConfiguration stores the commit that each unit of the Core last applied on a
// range. Run PrepareAttachConfiguration first. It checks its own access: the subject
// needs update on the range, and no access to the units, so that a range records every
// unit whoever attaches. The response leaves out the units and tasks that the subject
// cannot retrieve.
func (s *Service) AttachConfiguration(
	ctx context.Context,
	tx gorp.Tx,
	req AttachConfigurationRequest,
	prepared configuration.Prepared,
) (AttachConfigurationResponse, error) {
	if err := s.enforceUpdate(ctx, tx, req.Key); err != nil {
		return AttachConfigurationResponse{}, err
	}
	warnings, err := s.configuration.Attach(ctx, tx, req.Key, prepared)
	if err != nil {
		return AttachConfigurationResponse{}, err
	}
	allowed, err := s.rbac.NewEnforcer(tx).
		Allowed(ctx, auth.GetSubject(ctx), access.ActionRetrieve)
	if err != nil {
		return AttachConfigurationResponse{}, err
	}
	ranges := make([]Range, 1)
	if err = s.internal.NewRetrieve().
		Where(ranger.MatchKeys(req.Key)).
		Entry(&ranges[0]).
		Exec(ctx, tx); err != nil {
		return AttachConfigurationResponse{}, err
	}
	if err = s.internal.Derive(ctx, tx, ranges, func(k ranger.Key) bool {
		return allowed(ranger.ResourceID(k))
	}); err != nil {
		return AttachConfigurationResponse{}, err
	}
	hideCommits(&ranges[0], allowed)
	return AttachConfigurationResponse{
		Range:    ranges[0],
		Warnings: visibleWarnings(warnings, allowed),
	}, nil
}

// visibleWarnings returns warnings without the units and the tasks that allowed
// refuses.
func visibleWarnings(
	warnings []ranger.AttachWarning,
	allowed func(resource.ID) bool,
) []ranger.AttachWarning {
	return lo.FilterMap(warnings, func(
		w ranger.AttachWarning,
		_ int,
	) (ranger.AttachWarning, bool) {
		if changed, ok := w.Variant.(ranger.ChangedSinceDeployAttachWarning); ok {
			changed.Tasks = lo.Filter(changed.Tasks, func(k task.Key, _ int) bool {
				return allowed(task.ResourceID(k))
			})
			if len(changed.Tasks) == 0 {
				return w, false
			}
			w.Variant = changed
		}
		return w, visibleUnit(unitOf(w), allowed)
	})
}

// unitOf returns the project of the unit that w is about, or nil for the Global tier.
func unitOf(w ranger.AttachWarning) *project.Key {
	switch v := w.Variant.(type) {
	case ranger.NoCommitAttachWarning:
		return v.Project
	case ranger.CommitMissingAttachWarning:
		return v.Project
	case ranger.ModifiedAttachWarning:
		return v.Project
	case ranger.NotComparedAttachWarning:
		return v.Project
	case ranger.ChangedSinceDeployAttachWarning:
		return v.Project
	default:
		panic(errors.Newf("unknown attach warning %T", v))
	}
}

type DeleteRequest struct {
	Keys []ranger.Key `json:"keys"`
}

// Delete deletes the ranges with the given keys, the ranges nested in them, and the
// records they own. A key that matches no range is ignored.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}
