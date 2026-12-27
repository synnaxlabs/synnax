// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package icd exposes interface control documents (ICDs) to clients of the Core API.
// Clients also check and import ICDs through it.
package icd

import (
	"context"
	"maps"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the ICD API service.
type ServiceConfig struct {
	// ICD stores, checks, and retrieves interface control documents.
	//
	// [REQUIRED]
	ICD *icd.Service
	// Errors encodes the problems that a check finds.
	//
	// [REQUIRED]
	Errors *errors.Codec
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.ICD = override.Nil(c.ICD, other.ICD)
	c.Errors = override.Nil(c.Errors, other.Errors)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("icd", c.ICD)
	v.NotNil("errors", c.Errors)
	return v.Error()
}

// Service is the API for interface control documents.
type Service struct {
	internal *icd.Service
	errors   *errors.Codec
}

// NewService creates the ICD API service.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{internal: cfg.ICD, errors: cfg.Errors}, nil
}

type (
	Key = icd.Key
	ICD = icd.ICD
)

type CreateRequest struct {
	ICDs []ICD `json:"icds"`
	// DispatchKey is stamped onto the create broadcasts so the sender skips its echo.
	DispatchKey string `json:"dispatch_key"`
	// RenameIfTaken gives an ICD whose name is taken the first free number, such as
	// "Overview (1)". Without it, a taken name fails the create.
	RenameIfTaken bool `json:"rename_if_taken"`
}

type CreateResponse struct {
	ICDs []ICD `json:"icds"`
}

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.ICDs, func(e icd.ICD, _ int) resource.ID {
		return icd.ResourceID(e.Key)
	})
}

// Replay reads back the ICDs of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, icd.Key] {
	return bind.Replay[CreateResponse, icd.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []icd.Key {
			return lo.Map(res.ICDs, func(e icd.ICD, _ int) icd.Key { return e.Key })
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[icd.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.NewRetrieve().
				Where(icd.MatchKeys(rec.Keys...)).
				Entries(&res.ICDs).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create creates the given ICDs in tx. It refuses an ICD whose key exists.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken).
		CreateMany(ctx, &req.ICDs); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{ICDs: req.ICDs}, nil
}

// DispatchRequest carries an action sequence to apply to a single ICD.
type DispatchRequest = actions.DispatchRequest[icd.Key, icd.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as
// the Core adds none.
type DispatchResponse = actions.DispatchResponse[icd.Action]

// Dispatch applies the action sequence to the target ICD in tx. Subscribers to the ICD
// action channel receive the sequence after tx commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[icd.Action](
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the ICDs that the top level of Where selects
// by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, icd.ResourceID)
}

// Retrieve returns the ICDs that req selects and that the subject can retrieve, with
// their uses when the request asks for them.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.ICDs))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, icd.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if req.IncludeUses {
		if err = s.fillUses(ctx, snap, res.ICDs); err != nil {
			return RetrieveResponse{}, err
		}
	}
	return res, nil
}

// fillUses sets the uses of each ICD to the tasks that use it, leaving out the tasks
// that the subject cannot retrieve. An ICD with no readable uses gets empty uses.
func (s *Service) fillUses(
	ctx context.Context,
	snap bind.Snapshot,
	icds []icd.ICD,
) error {
	for i := range icds {
		uses, err := s.internal.Uses(ctx, snap, icds[i].Key)
		if err != nil {
			return err
		}
		icds[i].Uses = snap.Visible(uses)
	}
	return nil
}

type CheckRequest struct {
	ICD ICD `json:"icd"`
}

type CheckResponse struct {
	// Problems holds each problem as an encoded validate.PathError.
	Problems []errors.Payload `json:"problems"`
}

// Check returns every problem in an ICD without storing it, against the enumerations
// that its fields link and that the subject can retrieve. The subject needs retrieve on
// that ICD.
func (s *Service) Check(
	ctx context.Context,
	snap bind.Snapshot,
	req CheckRequest,
) (CheckResponse, error) {
	if err := snap.Enforce(req.ICD.ResourceID()); err != nil {
		return CheckResponse{}, err
	}
	enumerations, err := s.internal.Enumerations(ctx, snap, req.ICD)
	if err != nil {
		return CheckResponse{}, err
	}
	maps.DeleteFunc(
		enumerations,
		func(k enumeration.Key, _ enumeration.Enumeration) bool {
			return !snap.Allowed(enumeration.ResourceID(k))
		},
	)
	problems := icd.Check(req.ICD, enumerations)
	res := CheckResponse{Problems: make([]errors.Payload, len(problems))}
	for i, p := range problems {
		res.Problems[i] = s.errors.Encode(p, false)
	}
	return res, nil
}

// Shapes returns each document of the request as a person reads it, and the shapes of
// its JSON documents. It reads no resource, so any signed-in subject can call it.
func (s *Service) Shapes(_ context.Context, req ShapesRequest) (ShapesResponse, error) {
	docs := make([]json.Document, len(req.Documents))
	for i, d := range req.Documents {
		docs[i] = json.Document{Data: d}
	}
	shapes, samples := driver.Infer(docs, driver.FormatOf)
	res := ShapesResponse{Samples: make([]Sample, len(samples)), Shapes: shapes}
	for i, s := range samples {
		res.Samples[i] = Sample(s)
	}
	return res, nil
}

type ImportRequest struct {
	// Key is the ICD to import into. With Name, it is the key of the new ICD.
	Key Key `json:"key"`
	// Name, when not empty, creates an ICD with this name and imports into it in the
	// same transaction, so a bad file leaves no ICD.
	Name   string           `json:"name"`
	Format icd.ImportFormat `json:"format"`
	Data   []byte           `json:"data"`
	// DispatchKey is stamped onto the create broadcast so the sender skips its echo.
	DispatchKey string `json:"dispatch_key"`
	// RenameIfTaken gives a new ICD whose name is taken the first free number, such as
	// "Overview (1)". Without it, a taken name fails the import.
	RenameIfTaken bool `json:"rename_if_taken"`
}

type ImportResponse struct {
	ICD ICD `json:"icd"`
}

// Import replaces the messages of an ICD in tx with those parsed from a DBC file, a
// field table, or an XTCE file. With a name, it creates the ICD that holds them.
func (s *Service) Import(
	ctx context.Context,
	tx gorp.Tx,
	req ImportRequest,
) (ImportResponse, error) {
	var (
		w = s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			WithRenameIfTaken(req.RenameIfTaken)
		ic  ICD
		err error
	)
	if req.Name == "" {
		ic, err = w.Import(ctx, req.Key, req.Format, req.Data)
	} else {
		ic, err = w.ImportNew(ctx, req.Key, req.Name, req.Format, req.Data)
	}
	if err != nil {
		return ImportResponse{}, err
	}
	return ImportResponse{ICD: ic}, nil
}

type DeleteRequest struct {
	Keys []Key `json:"keys"`
}

// Delete deletes the ICDs with the given keys in tx. A key that matches no ICD is
// ignored.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}
