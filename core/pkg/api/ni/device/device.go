// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package device serves the NI device routes.
package device

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the NI device API service.
type ServiceConfig struct {
	// Device stores and retrieves devices.
	//
	// [REQUIRED]
	Device *device.Service
	// Status retrieves device statuses.
	//
	// [REQUIRED]
	Status *status.Service
	// Move fits the tasks of a device to another model.
	//
	// [REQUIRED]
	Move *move.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Device = override.Nil(c.Device, other.Device)
	c.Status = override.Nil(c.Status, other.Status)
	c.Move = override.Nil(c.Move, other.Move)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("device", c.Device)
	v.NotNil("status", c.Status)
	v.NotNil("move", c.Move)
	return v.Error()
}

// Service serves the NI device routes.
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
	// CreateRequest carries the devices to create.
	CreateRequest struct {
		// Devices are the devices to store. A nil key mints a new one.
		Devices []device.Device `json:"devices"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key"`
		// RenameIfTaken gives a device whose name is taken the first free number, such
		// as "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken"`
	}
	// CreateResponse carries the created devices with their keys.
	CreateResponse struct {
		// Devices are the stored devices, without their statuses.
		Devices []device.Device `json:"devices"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Devices, func(e device.Device, _ int) resource.ID {
		return device.ResourceID(e.Key)
	})
}

// Replay reads back the NI devices of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, device.Key] {
	return bind.Replay[CreateResponse, device.Key]{
		Index: s.cfg.Device.Idempotency(),
		Keys: func(res CreateResponse) []device.Key {
			return lo.Map(
				res.Devices,
				func(e device.Device, _ int) device.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[device.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Device.NewRetrieve().
				Where(device.MatchKeys(rec.Keys...)).
				Entries(&res.Devices).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Devices {
				res.Devices[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given devices.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Device.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Devices {
		req.Devices[i].Status = nil
		if err := w.Create(ctx, &req.Devices[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Devices: req.Devices}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the devices that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, device.ResourceID)
}

// Retrieve returns the devices that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Device.NewRetrieve().Entries(&res.Devices))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, device.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(res.Devices, func(d device.Device, _ int) resource.ID {
		return d.ResourceID()
	})
	statuses, err := s.cfg.Status.Join[device.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Devices[i].Status = st
	}
	return res, nil
}

// DispatchRequest carries an action sequence to apply to one device.
type DispatchRequest = actions.DispatchRequest[device.Key, device.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty: the
// Core broadcasts each action that it adds, such as the project of a new chassis, and
// does not return it.
type DispatchResponse = actions.DispatchResponse[device.Action]

// Dispatch applies the action sequence to the device atomically. Subscribers to
// sy_ni_device_action_set receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[device.Action](
		s.cfg.Device.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

// DeleteRequest carries the keys of the devices to delete.
type DeleteRequest struct {
	// Keys selects the devices to delete.
	Keys []device.Key `json:"keys"`
}

// Delete removes the given devices with their statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Device.NewWriter(tx).Delete(ctx, req.Keys...)
}

// ReplaceRequest carries a device and the device that takes over its hardware.
type ReplaceRequest struct {
	// Key selects the device that keeps its name, tasks, and channels.
	Key device.Key `json:"key"`
	// Replacement selects the device whose hardware moves to the first one. The Core
	// deletes it.
	Replacement device.Key `json:"replacement"`
	// Changes give channels another address. The Core reads it only when the models
	// differ.
	Changes []move.Change `json:"changes"`
	// Disable are the channels to switch off when they do not fit the other model.
	Disable channel.Keys `json:"disable"`
	// DryRun returns what the request would change, and changes nothing.
	DryRun bool `json:"dry_run"`
}

var (
	_ bind.Named     = ReplaceRequest{}
	_ bind.Rehearsal = ReplaceRequest{}
)

// Named returns both devices, since a refusal gives their names, and the channels of
// Changes. An error or a result gives nothing about a channel that only Disable names.
func (r ReplaceRequest) Named() []resource.ID {
	return append(
		lo.Map(r.Changes, func(c move.Change, _ int) resource.ID {
			return channel.ResourceID(c.Channel)
		}),
		device.ResourceID(r.Key), device.ResourceID(r.Replacement),
	)
}

// Rehearses implements bind.Rehearsal.
func (r ReplaceRequest) Rehearses() bool { return r.DryRun }

// ReplaceResponse is what a request changed in the tasks of the device. It is empty
// when the two devices have the same model.
type ReplaceResponse = move.Refitted

// Replace gives a device the hardware of another device, then deletes the other one.
// When the models differ, it first fits the tasks of the device to the new one, as
// move.Writer.Refit does.
func (s *Service) Replace(
	ctx context.Context,
	tx gorp.Tx,
	visible bind.Retrievable,
	req ReplaceRequest,
) (ReplaceResponse, error) {
	var devices []device.Device
	if err := s.cfg.Device.NewRetrieve().
		Where(device.MatchKeys(req.Key, req.Replacement)).
		Entries(&devices).
		Exec(ctx, tx); err != nil {
		return ReplaceResponse{}, err
	}
	var res ReplaceResponse
	if len(devices) == 2 && devices[0].Model != devices[1].Model {
		var err error
		if res, err = s.cfg.Move.NewWriter(tx, visible).Refit(ctx, move.Refit{
			Device:      device.ResourceID(req.Key),
			Replacement: device.ResourceID(req.Replacement),
			Changes:     req.Changes,
			Disable:     req.Disable,
			DryRun:      req.DryRun,
		}); err != nil {
			return ReplaceResponse{}, err
		}
	}
	if err := s.cfg.Device.NewWriter(tx).
		Replace(ctx, req.Key, req.Replacement); err != nil {
		return ReplaceResponse{}, err
	}
	return res, nil
}
