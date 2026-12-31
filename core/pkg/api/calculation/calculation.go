// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package calculation exposes calculations to clients of the Core API. A calculation
// computes the samples of a virtual channel from an Arc expression over other channels.
package calculation

import (
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// CompoundTables returns the tables of the records that a subject reads only with each
// channel that they link: the calculations. The write binder hides such a channel in a
// denial.
func CompoundTables() []string { return []string{string(resource.TypeCalculation)} }

// ServiceConfig is the configuration for the calculation API service.
type ServiceConfig struct {
	// Calculation stores and retrieves calculations.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// Status joins the status of each calculation on retrieve.
	//
	// [REQUIRED]
	Status *status.Service
	// RBAC checks that the subject of a save can read the channels it reads.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.Status = override.Nil(c.Status, other.Status)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("calculation", c.Calculation)
	v.NotNil("status", c.Status)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service is the API for calculations.
type Service struct {
	internal *calculation.Service
	status   *status.Service
	access   *rbac.Service
}

// NewService opens a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		internal: cfg.Calculation,
		status:   cfg.Status,
		access:   cfg.RBAC,
	}, nil
}

// Input is a calculation to create, with the output to make for it.
type Input struct {
	// Calculation is the calculation to create. When its output is 0, the create makes
	// a virtual output for it, typed by its expression.
	Calculation calculation.Calculation `json:"calculation" msgpack:"calculation"`
	// Handle is the handle of the output to make, or empty to make it from Name. Set
	// one of the two when, and only when, the output of Calculation is 0.
	Handle channel.Handle `json:"handle" msgpack:"handle"`
	// Name is the name of the output to make.
	Name string `json:"name" msgpack:"name"`
	// Group is the group to place the made output in, or nil for the root. Set it only
	// when the output of Calculation is 0.
	Group *group.Key `json:"group" msgpack:"group"`
	// Description is the description of the output to make. Set it only when the output
	// of Calculation is 0.
	Description string `json:"description" msgpack:"description"`
	// Project is the project to place the made output in, or nil for the project of
	// Group. Set it only when the output of Calculation is 0.
	Project *project.Key `json:"project" msgpack:"project"`
}

// CreateRequest holds the calculations to create.
type CreateRequest struct {
	// Calculations are the calculations to create.
	Calculations []Input `json:"calculations" msgpack:"calculations"`
	// DispatchKey is stamped onto the create broadcasts so the sender skips its echo.
	DispatchKey string `json:"dispatch_key" msgpack:"dispatch_key"`
}

// CreateResponse holds the created calculations.
type CreateResponse struct {
	// Calculations are the created calculations, each with its key.
	Calculations []calculation.Calculation `json:"calculations" msgpack:"calculations"`
}

var _ bind.Named = CreateRequest{}

// Named implements bind.Named. It returns the outputs that the calculations name, so a
// subject that cannot retrieve one gets a denial before any error that holds its name.
func (r CreateRequest) Named() []resource.ID {
	var ids []resource.ID
	for _, in := range r.Calculations {
		if in.Calculation.Output != 0 {
			ids = append(ids, channel.ResourceID(in.Calculation.Output))
		}
	}
	return ids
}

// Create creates the calculations, stopping at the first error. It returns a validation
// error when a calculation is not valid, when its output is not a virtual channel that
// no other record writes, or when an input both names an output and sets the fields of
// one to make. It returns an error wrapping query.ErrNotFound when an output that a
// calculation names does not exist, and an error wrapping access.ErrDenied when the
// subject cannot retrieve an output that a calculation names, or the data of a channel
// that a calculation reads, directly or through another calculation. An error names a
// channel that allowed refuses only when the request names that channel.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	allowed bind.Retrievable,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithAllowed(allowed)
	created := make([]calculation.Calculation, len(req.Calculations))
	outputs := make(channel.Keys, len(req.Calculations))
	for i, in := range req.Calculations {
		c := in.Calculation
		// Only the Core writes the status of a calculation.
		c.Status = nil
		var err error
		switch {
		case c.Output == 0:
			_, err = w.CreateOutput(
				ctx,
				&c,
				channel.Channel{
					Handle:      in.Handle,
					Name:        in.Name,
					Group:       in.Group,
					Description: in.Description,
					Project:     in.Project,
				},
			)
		case in.Handle != "":
			err = madeOutputError("handle")
		case in.Name != "":
			err = madeOutputError("name")
		case in.Group != nil:
			err = madeOutputError("group")
		case in.Description != "":
			err = madeOutputError("description")
		case in.Project != nil:
			err = madeOutputError("project")
		default:
			err = w.Create(ctx, &c)
		}
		if err != nil {
			return CreateResponse{}, validate.PathedError(
				err,
				"calculations",
				strconv.Itoa(i),
			)
		}
		created[i], outputs[i] = c, c.Output
	}
	if err := s.enforceInputs(ctx, tx, outputs...); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Calculations: created}, nil
}

// madeOutputError returns the error for an input that names its output and also sets
// field, a field of an output to make.
func madeOutputError(field string) error {
	return validate.PathedError(errors.Wrap(
		validate.ErrValidation,
		"only a calculation that names no output makes one",
	), field)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the calculations that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, calculation.ResourceID)
}

// Retrieve returns the calculations that req selects and that the subject can retrieve.
// The subject can retrieve a calculation only when it can retrieve the calculation, its
// output, and every channel that it reads. When req names by key a calculation that the
// subject cannot retrieve, Retrieve returns an error wrapping access.ErrDenied that
// names no channel the subject cannot retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.Calculations))
	if err != nil {
		return RetrieveResponse{}, err
	}
	named := req.Named()
	allowed := snap.Allowed
	if err = q.Where(calculation.Match(func(
		_ gorp.Context,
		_ calculation.Retrieve,
		c *calculation.Calculation,
	) (bool, error) {
		id, denied := s.internal.Denied(*c, allowed)
		if !denied {
			return true, nil
		}
		key := calculation.ResourceID(c.Key)
		if !slices.Contains(named, key) {
			return false, nil
		}
		denial := snap.Enforce(id)
		if id != key {
			// The subject did not name the channel, so the denial hides it.
			denial = bind.Redact(denial, snap.Allowed)
		}
		return false, denial
	})).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if req.IncludeStatus {
		if err = s.attachStatuses(ctx, snap, res.Calculations); err != nil {
			return RetrieveResponse{}, err
		}
	}
	return res, nil
}

func (s *Service) attachStatuses(
	ctx context.Context,
	snap gorp.Snapshot,
	calculations []calculation.Calculation,
) error {
	ids := lo.Map(calculations, func(c calculation.Calculation, _ int) resource.ID {
		return calculation.ResourceID(c.Key)
	})
	statuses, err := s.status.Join[struct{}](ctx, snap, ids)
	if err != nil {
		return err
	}
	for i, st := range statuses {
		calculations[i].Status = st
	}
	return nil
}

// DispatchRequest carries an action sequence to apply to one calculation.
type DispatchRequest = actions.DispatchRequest[calculation.Key, calculation.Action]

// DispatchResponse holds the actions that the Core adds to a dispatch, such as a set of
// the reads that a new expression changed.
type DispatchResponse = actions.DispatchResponse[calculation.Action]

// Dispatch applies the actions to the calculation atomically. After the transaction
// commits, subscribers to the calculation action signals receive one batch with an
// action for each field that the actions changed, with its new value, or an empty batch
// when no field changed. It returns an error wrapping access.ErrDenied when the subject
// cannot retrieve the data of a channel that the calculation reads after the actions,
// directly or through another calculation. An error names a channel that allowed
// refuses only when the request names that channel.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	allowed bind.Retrievable,
	req DispatchRequest,
) (DispatchResponse, error) {
	computed, err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithAllowed(allowed).
		Apply(ctx, req.Key, req.Actions...)
	if err != nil {
		return DispatchResponse{}, err
	}
	var c calculation.Calculation
	if err = s.internal.NewRetrieve().
		Where(calculation.MatchKeys(req.Key)).
		Entry(&c).
		Exec(ctx, tx); err != nil {
		return DispatchResponse{}, err
	}
	if err = s.enforceInputs(ctx, tx, c.Output); err != nil {
		return DispatchResponse{}, err
	}
	return DispatchResponse{Actions: computed}, nil
}

// enforceInputs fails when the subject of ctx cannot read a channel that the
// calculations of outputs read, as tx sees them.
func (s *Service) enforceInputs(
	ctx context.Context,
	tx gorp.Tx,
	outputs ...channel.Key,
) error {
	inputs, err := s.internal.Inputs(ctx, tx, outputs)
	if err != nil {
		return err
	}
	return apichannel.EnforceData(ctx, tx, s.access, auth.GetSubject(ctx), inputs)
}

// DeleteRequest selects the calculations to delete.
type DeleteRequest struct {
	// Keys are the keys of the calculations to delete.
	Keys []calculation.Key `json:"keys" msgpack:"keys"`
}

// Delete deletes the calculations. A key that matches no calculation is ignored. The
// output of each one stays as a channel with no producer.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}
