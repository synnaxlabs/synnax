// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package core lets an administrator name a Core.
package core

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the API service of the name of the Core.
type ServiceConfig struct {
	// Core stores the name.
	//
	// [REQUIRED]
	Core *core.Service
	// RBAC checks the access of each request.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Core = override.Nil(c.Core, other.Core)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("core", c.Core)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service serves the endpoint that names the Core.
type Service struct {
	internal *core.Service
	access   *rbac.Service
}

// NewService returns the Service for the given configurations.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{internal: cfg.Core, access: cfg.RBAC}, nil
}

// objectID names the Core as an access control object.
var objectID = resource.ID{Type: resource.TypeBuiltin, Key: "core"}

// RenameRequest is a request to name the Core.
type RenameRequest struct {
	// Name is the new name of the Core. The connectivity check shows it before a login,
	// so it must hold no secret.
	Name string `json:"name"`
}

// Rename gives the Core a name, in place of any that it holds. It needs update on the
// Core, and returns a validation error for a name that is empty or too long.
func (s *Service) Rename(
	ctx context.Context,
	tx gorp.Tx,
	req RenameRequest,
) (struct{}, error) {
	if err := s.access.NewEnforcer(tx).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  access.ActionUpdate,
		Objects: []resource.ID{objectID},
	}); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.internal.NewWriter(tx).Rename(ctx, req.Name)
}
