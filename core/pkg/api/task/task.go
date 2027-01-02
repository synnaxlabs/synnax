// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package task exposes tasks to clients of the Core API.
package task

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/synnax/pkg/service/task/provision"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the task API service.
type ServiceConfig struct {
	// DB runs the reads of a delete and of a dispatch response.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Task stores and retrieves tasks.
	//
	// [REQUIRED]
	Task *task.Service
	// Status stores and retrieves statuses.
	//
	// [REQUIRED]
	Status *status.Service
	// RBAC checks the access of delete requests, and the read access that a dispatch
	// response needs.
	//
	// [REQUIRED]
	RBAC *rbac.Service
	// Stopper stops the running tasks of a delete.
	//
	// [REQUIRED]
	Stopper *task.Stopper
	// Provision makes the channels that the config of a task leaves out.
	//
	// [REQUIRED]
	Provision *provision.Service
	// Move puts channels at other addresses.
	//
	// [REQUIRED]
	Move *move.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Task = override.Nil(c.Task, other.Task)
	c.Status = override.Nil(c.Status, other.Status)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	c.Stopper = override.Nil(c.Stopper, other.Stopper)
	c.Provision = override.Nil(c.Provision, other.Provision)
	c.Move = override.Nil(c.Move, other.Move)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("task", c.Task)
	v.NotNil("status", c.Status)
	v.NotNil("rbac", c.RBAC)
	v.NotNil("stopper", c.Stopper)
	v.NotNil("provision", c.Provision)
	v.NotNil("move", c.Move)
	return v.Error()
}

type Service struct {
	db        *gorp.DB
	access    *rbac.Service
	task      *task.Service
	status    *status.Service
	stopper   *task.Stopper
	provision *provision.Service
	move      *move.Service
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		db:        cfg.DB,
		task:      cfg.Task,
		status:    cfg.Status,
		access:    cfg.RBAC,
		stopper:   cfg.Stopper,
		provision: cfg.Provision,
		move:      cfg.Move,
	}, nil
}

type (
	Key  = task.Key
	Task = task.Task
)

type (
	CreateRequest struct {
		Tasks []task.Task `json:"tasks"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key"`
		// RenameIfTaken gives a task whose name is taken the first free number, such as
		// "Read pressures (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken"`
	}
	CreateResponse struct {
		Tasks []task.Task `json:"tasks"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Tasks, func(t task.Task, _ int) resource.ID {
		return task.ResourceID(t.Key)
	})
}

// Replay reads back the tasks of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, task.Key] {
	return bind.Replay[CreateResponse, task.Key]{
		Index: s.task.Idempotency(),
		Keys: func(res CreateResponse) []task.Key {
			return lo.Map(res.Tasks, func(t task.Task, _ int) task.Key { return t.Key })
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[task.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.task.NewRetrieve().
				Where(task.MatchKeys(rec.Keys...)).
				Entries(&res.Tasks).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			statuses, err := s.status.Join[task.StatusDetails](
				ctx,
				tx,
				task.ResourceIDsFromTasks(res.Tasks),
			)
			if err != nil {
				return CreateResponse{}, err
			}
			for i, st := range statuses {
				res.Tasks[i].Status = st
			}
			return res, nil
		},
	}
}

// Create creates the tasks, each on the rack of the devices that its config uses. It
// returns an error wrapping validate.ErrValidation when a task with the key of one
// exists or when the devices of one are on more than one rack.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.task.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken).
		CreateMany(ctx, &req.Tasks); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Tasks: req.Tasks}, nil
}

// DispatchRequest carries an action sequence to apply to a single task.
type DispatchRequest = actions.DispatchRequest[task.Key, task.Action]

// DispatchResponse carries the actions the Core added to a dispatch: a set of the
// stored config when storing changed it, then a set of the new config hash, then a set
// of the rack when the edited config moves the task to the rack of its devices.
// Dispatch returns a validation error when those devices are on more than one rack.
type DispatchResponse = actions.DispatchResponse[task.Action]

// Dispatch applies the action sequence to the target task in tx. Subscribers to the
// task action signals receive the sequence after the transaction commits. The response
// holds no actions for a subject that cannot read the task, because they can carry its
// stored config.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	computed, err := s.task.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
	if err != nil {
		return DispatchResponse{}, err
	}
	// Committed policies decide, as in bind.Write.
	if err = s.access.NewEnforcer(s.db).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  access.ActionRetrieve,
		Objects: []resource.ID{task.ResourceID(req.Key)},
	}); err != nil {
		return DispatchResponse{}, errors.Skip(err, access.ErrDenied)
	}
	return DispatchResponse{Actions: computed}, nil
}

// ProvisionRequest deploys the config of one task. It holds either Task or Key.
type ProvisionRequest struct {
	// Task is a task to create.
	Task *task.Task `json:"task"`
	// Key is the key of a stored task.
	Key task.Key `json:"key"`
	// Actions are edits to apply to the stored task first.
	Actions []task.Action `json:"actions"`
	// CorrectUnits is as in provision.Writer.CorrectUnits.
	CorrectUnits bool `json:"correct_units"`
	// TakeFrom are the tasks that lose their entries for the channels that the task
	// writes, as in move.Writer.Take.
	TakeFrom []task.Key `json:"take_from"`
}

var _ bind.Named = ProvisionRequest{}

// Named implements bind.Named. It returns the tasks of TakeFrom.
func (r ProvisionRequest) Named() []resource.ID {
	return lo.Map(r.TakeFrom, func(k task.Key, _ int) resource.ID {
		return task.ResourceID(k)
	})
}

// ProvisionResponse holds the task as it is stored, and the running tasks that lost
// channels to it. They write those channels until the caller stops or deploys them, so
// do that before a start of the task.
type ProvisionResponse struct {
	// Task is the task.
	Task task.Task `json:"task"`
	// Stop are the tasks to stop, which keep no enabled entry.
	Stop []task.Key `json:"stop"`
	// Deploy are the tasks to deploy again, which keep one.
	Deploy []task.Key `json:"deploy"`
}

var _ bind.Returns = ProvisionResponse{}

// Returned implements bind.Returns.
func (r ProvisionResponse) Returned() []resource.ID {
	return []resource.ID{task.ResourceID(r.Task.Key)}
}

// Provision creates or edits a task, takes its channels from the tasks in TakeFrom, and
// makes the channels that its config leaves out, all in tx.
func (s *Service) Provision(
	ctx context.Context,
	tx gorp.Tx,
	visible bind.Retrievable,
	req ProvisionRequest,
) (res ProvisionResponse, err error) {
	w := s.provision.NewWriter(tx)
	if req.CorrectUnits {
		w = w.CorrectUnits()
	}
	hasKey := req.Key != (task.Key{})
	switch {
	case hasKey == (req.Task != nil):
		return res, errors.Wrap(
			validate.ErrValidation, "a provision needs either a task or a key",
		)
	case !hasKey && len(req.Actions) > 0:
		return res, validate.PathedError(errors.Wrap(
			validate.ErrValidation, "a new task takes no actions",
		), "actions")
	case len(req.TakeFrom) > 0:
		return s.takeAndProvision(ctx, tx, visible, w, req)
	case hasKey:
		res.Task, err = w.Apply(ctx, req.Key, req.Actions...)
	default:
		res.Task = *req.Task
		err = w.Create(ctx, &res.Task)
	}
	return res, err
}

// takeAndProvision stores the task of req, then takes its channels, then makes its new
// ones with w. The deploy refuses a new unit for a channel that an old task still
// writes, so the take comes before it.
func (s *Service) takeAndProvision(
	ctx context.Context,
	tx gorp.Tx,
	visible bind.Retrievable,
	w provision.Writer,
	req ProvisionRequest,
) (ProvisionResponse, error) {
	stored := task.Task{Key: req.Key}
	if req.Task != nil {
		stored = *req.Task
		if err := s.task.NewWriter(tx).Create(ctx, &stored); err != nil {
			return ProvisionResponse{}, err
		}
	} else if _, err := s.task.NewWriter(tx).
		Apply(ctx, req.Key, req.Actions...); err != nil {
		return ProvisionResponse{}, err
	}
	stop, deploy, err := s.move.NewWriter(tx, visible).Take(
		ctx, stored.Key, req.TakeFrom,
	)
	if err != nil {
		return ProvisionResponse{}, err
	}
	status := stored.Status
	if stored, err = w.Apply(ctx, stored.Key); err != nil {
		return ProvisionResponse{}, err
	}
	stored.Status = status
	return ProvisionResponse{Task: stored, Stop: stop, Deploy: deploy}, nil
}

// TareRequest changes the tares of a single task.
type TareRequest struct {
	// Key is the key of the task.
	Key task.Key `json:"key"`
	// Tares are the tares to store, each in place of the one that its channel had.
	Tares []task.Tare `json:"tares"`
	// Clear holds the channels whose tares to remove.
	Clear channel.Keys `json:"clear"`
}

// Tare stores and removes tares of a task in tx. The Driver that runs the task calls
// it, so that the Core holds each tare before the task applies it.
func (s *Service) Tare(
	ctx context.Context,
	tx gorp.Tx,
	req TareRequest,
) (struct{}, error) {
	return struct{}{}, s.task.NewWriter(tx).Tare(ctx, req.Key, req.Tares, req.Clear)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the tasks that the top level of Where selects
// by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, task.ResourceID)
}

// Retrieve returns the tasks that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.task.NewRetrieve().Entries(&res.Tasks))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, task.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if req.IncludeStatus {
		statuses, err := s.status.Join[task.StatusDetails](
			ctx,
			snap,
			task.ResourceIDsFromTasks(res.Tasks),
		)
		if err != nil {
			return RetrieveResponse{}, err
		}
		for i, st := range statuses {
			res.Tasks[i].Status = st
		}
	}
	if req.IncludeChannelSlots {
		for i, t := range res.Tasks {
			slots, err := s.provision.Slots(ctx, snap, t)
			if err != nil {
				return RetrieveResponse{}, err
			}
			res.Tasks[i].ChannelSlots = slots
		}
	}
	return res, nil
}

type DeleteRequest struct {
	Keys []task.Key `json:"keys"`
}

// PrepareDelete stops the running tasks in req and waits for them to stop, for at most
// the timeout of the Stopper in total. A task that does not stop in time can hold its
// channels open until its Driver removes it. PrepareDelete returns access.ErrDenied,
// and stops nothing, when the subject cannot delete a task in req.
func (s *Service) PrepareDelete(
	ctx context.Context,
	req DeleteRequest,
) (struct{}, error) {
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.access.NewEnforcer(snap).Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  access.ActionDelete,
			Objects: task.ResourceIDs(req.Keys),
		})
	}); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.stopper.Stop(ctx, req.Keys)
}

// Delete deletes the tasks in req. Run PrepareDelete first to stop them.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
	_ struct{},
) (struct{}, error) {
	w := s.task.NewWriter(tx)
	for _, k := range req.Keys {
		if err := w.Delete(ctx, k, false); err != nil {
			return struct{}{}, err
		}
	}
	return struct{}{}, nil
}
