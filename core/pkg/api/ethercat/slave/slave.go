// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package slave serves the EtherCAT slave routes.
package slave

import (
	"context"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the EtherCAT slave API service.
type ServiceConfig struct {
	// EtherCAT stores, retrieves, and replaces slaves.
	//
	// [REQUIRED]
	EtherCAT *ethercat.Service
	// Task finds the tasks on the bus of a slave before a replace.
	//
	// [REQUIRED]
	Task *task.Service
	// Stopper stops the tasks on the bus of a slave before a replace.
	//
	// [REQUIRED]
	Stopper *task.Stopper
	// Status retrieves slave statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.EtherCAT = override.Nil(c.EtherCAT, other.EtherCAT)
	c.Task = override.Nil(c.Task, other.Task)
	c.Stopper = override.Nil(c.Stopper, other.Stopper)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("ethercat", c.EtherCAT)
	v.NotNil("task", c.Task)
	v.NotNil("stopper", c.Stopper)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the EtherCAT slave routes.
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
	// CreateRequest carries the slaves to create.
	CreateRequest struct {
		// Slaves are the slaves to store. A nil key mints a new one.
		Slaves []slave.Slave `json:"slaves" msgpack:"slaves"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key" msgpack:"dispatch_key"`
		// RenameIfTaken gives a slave whose name is taken the first free number, such
		// as "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken" msgpack:"rename_if_taken"`
	}
	// CreateResponse carries the created slaves with their keys.
	CreateResponse struct {
		// Slaves are the stored slaves, without their statuses.
		Slaves []slave.Slave `json:"slaves" msgpack:"slaves"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Slaves, func(e slave.Slave, _ int) resource.ID {
		return slave.ResourceID(e.Key)
	})
}

// Replay reads back the EtherCAT slaves of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, slave.Key] {
	return bind.Replay[CreateResponse, slave.Key]{
		Index: s.cfg.EtherCAT.Slaves.Idempotency(),
		Keys: func(res CreateResponse) []slave.Key {
			return lo.Map(
				res.Slaves,
				func(e slave.Slave, _ int) slave.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[slave.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.EtherCAT.Slaves.NewRetrieve().
				Where(slave.MatchKeys(rec.Keys...)).
				Entries(&res.Slaves).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Slaves {
				res.Slaves[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given slaves.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.EtherCAT.Slaves.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Slaves {
		req.Slaves[i].Status = nil
		if err := w.Create(ctx, &req.Slaves[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Slaves: req.Slaves}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the slaves that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, slave.ResourceID)
}

// Retrieve returns the slaves that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(
		req,
		s.cfg.EtherCAT.Slaves.NewRetrieve().Entries(&res.Slaves),
	)
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, slave.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(res.Slaves, func(sl slave.Slave, _ int) resource.ID {
		return sl.ResourceID()
	})
	statuses, err := s.cfg.Status.Join[slave.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Slaves[i].Status = st
	}
	return res, nil
}

// DispatchRequest carries an action sequence to apply to one slave.
type DispatchRequest = actions.DispatchRequest[slave.Key, slave.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty: the
// Core broadcasts each action that it adds, such as the project of a new master, and
// does not return it.
type DispatchResponse = actions.DispatchResponse[slave.Action]

// Dispatch applies the action sequence to the slave atomically. Subscribers to
// sy_ethercat_slave_action_set receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[slave.Action](
		s.cfg.EtherCAT.Slaves.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

// DeleteRequest carries the keys of the slaves to delete.
type DeleteRequest struct {
	// Keys selects the slaves to delete.
	Keys []slave.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given slaves with their statuses. Each master keeps the keys in
// its bus order until the next scan rewrites it.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.EtherCAT.Slaves.NewWriter(tx).Delete(ctx, req.Keys...)
}

// ReplaceRequest carries a slave and the slave that takes over its module.
type ReplaceRequest struct {
	// Key selects the slave that keeps its name, tasks, and channels.
	Key slave.Key `json:"key" msgpack:"key"`
	// Replacement selects the slave whose module moves to the first one. The Core
	// deletes it.
	Replacement slave.Key `json:"replacement" msgpack:"replacement"`
}

// Named returns both slaves, since a refusal gives their names.
func (r ReplaceRequest) Named() []resource.ID {
	return []resource.ID{slave.ResourceID(r.Key), slave.ResourceID(r.Replacement)}
}

// ReplaceHandler returns on binder a handler that gives a slave the module of another
// slave of the same product on its bus, then deletes the other one. It first stops the
// tasks that run on the bus, and they stay stopped. It changes nothing and stops
// nothing when the replace is refused, or when the subject cannot update a task that it
// has to stop. It returns a validation error when a task does not stop in time.
func (s *Service) ReplaceHandler(
	binder *bind.Service,
) freighter.UnaryHandler[ReplaceRequest, struct{}] {
	replace := func(
		ctx context.Context,
		tx gorp.Tx,
		_ bind.Retrievable,
		req ReplaceRequest,
	) (struct{}, error) {
		return struct{}{}, s.cfg.EtherCAT.Replace(ctx, tx, req.Key, req.Replacement)
	}
	var (
		rehearse = bind.RehearseRetrievable(binder, replace)
		write    = bind.WriteRetrievable(binder, replace)
		onBus    = bind.Read(binder, func(
			ctx context.Context,
			snap bind.Snapshot,
			req ReplaceRequest,
		) (busTasks, error) {
			slaves, err := s.cfg.EtherCAT.SlavesOnBus(ctx, snap, req.Key)
			if err != nil {
				return busTasks{}, err
			}
			var tasks []task.Task
			if err = s.cfg.Task.NewRetrieve().
				Where(task.MatchDevices(slaves...)).
				Entries(&tasks).
				Exec(ctx, snap); err != nil {
				return busTasks{}, err
			}
			return busTasks{
				names: lo.SliceToMap(tasks, func(t task.Task) (task.Key, string) {
					return t.Key, t.Name
				}),
				rights: snap.Rights(),
			}, nil
		})
	)
	return func(ctx context.Context, req ReplaceRequest) (struct{}, error) {
		if err := rehearse(ctx, req); err != nil {
			return struct{}{}, err
		}
		tasks, err := onBus(ctx, req)
		if err != nil {
			return struct{}{}, err
		}
		if err = s.stop(ctx, tasks); err != nil {
			return struct{}{}, err
		}
		return write(ctx, req)
	}
}

// busTasks are the tasks that use a bus.
type busTasks struct {
	// names holds the name of each task.
	names map[task.Key]string
	// rights are what the subject of the request can do to the tasks.
	rights rbac.Rights
}

// stop stops the tasks that run on a bus. It stops none when the subject cannot update
// one of them.
func (s *Service) stop(ctx context.Context, tasks busTasks) error {
	running, err := s.cfg.Stopper.Running(ctx, lo.Keys(tasks.names))
	if err != nil || len(running) == 0 {
		return err
	}
	canUpdate := tasks.rights.Allowed(access.ActionUpdate)
	visible := tasks.rights.Allowed(access.ActionRetrieve)
	for _, id := range task.ResourceIDs(running) {
		if !canUpdate(id) {
			return bind.Redact(
				access.Denied(auth.GetSubject(ctx), access.ActionUpdate, id),
				visible,
			)
		}
	}
	if err = s.cfg.Stopper.Stop(ctx, running); err != nil {
		return err
	}
	if running, err = s.cfg.Stopper.Running(ctx, running); err != nil {
		return err
	}
	if len(running) == 0 {
		return nil
	}
	name := "a task on the bus"
	if visible(task.ResourceID(running[0])) {
		name = strconv.Quote(tasks.names[running[0]])
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"%s did not stop in time: stop it, then replace the module", name,
	)
}
