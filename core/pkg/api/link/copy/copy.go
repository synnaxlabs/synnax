// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package copy serves the plan of the tasks that copy channels to linked Cores.
package copy

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	linkcopy "github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the API service of the copies.
type ServiceConfig struct {
	// DB holds the policies that the access checks read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Copy plans the copies.
	//
	// [REQUIRED]
	Copy *linkcopy.Factory
	// RBAC checks the access of each request.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Copy = override.Nil(c.Copy, other.Copy)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("copy", c.Copy)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service serves the endpoints of the copies to linked Cores.
type Service struct{ cfg ServiceConfig }

// NewService returns the Service for the given configurations.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// PlanRequest is a request for the plan of a task.
type PlanRequest struct {
	// Config is that of the task, saved or not.
	Config linkcopy.Config `json:"config"`
}

// PlanResponse is the plan of a task.
type PlanResponse = linkcopy.Plan

// Plan returns what the start of a task with the config does on the other Core, and
// changes nothing. It shows names of the other Core, so it needs create on tasks and
// retrieve on the link. It returns the errors of linkcopy.Factory.Plan.
func (s *Service) Plan(ctx context.Context, req PlanRequest) (PlanResponse, error) {
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		enforcer := s.cfg.RBAC.NewEnforcer(snap)
		if err := enforcer.Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  access.ActionCreate,
			Objects: []resource.ID{{Type: resource.TypeTask}},
		}); err != nil {
			return err
		}
		return enforcer.Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  access.ActionRetrieve,
			Objects: []resource.ID{link.ResourceID(req.Config.Link)},
		})
	}); err != nil {
		return PlanResponse{}, err
	}
	return s.cfg.Copy.Plan(ctx, req.Config)
}
