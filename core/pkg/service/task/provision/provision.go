// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package provision deploys the config of a task: it makes the channels that the config
// leaves out, and stores their keys in the config in the same transaction.
package provision

import (
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for a Service.
type ServiceConfig struct {
	// Task stores the tasks.
	//
	// [REQUIRED]
	Task *task.Service
	// Channel stores the channels.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Scale stores the scales, which hold the units of the slots that use them.
	//
	// [REQUIRED]
	Scale *scale.Service
	// Configs holds the config store of each task type, which names the slots of a
	// config.
	//
	// [REQUIRED]
	Configs config.Registry
	// Status stores the statuses, which tell the tasks that run.
	//
	// [REQUIRED]
	Status *status.Service
	// AnyUnit holds the task types that take a channel in any unit.
	//
	// [OPTIONAL] - Defaults to none.
	AnyUnit []string
}

var _ xconfig.Config[ServiceConfig] = ServiceConfig{}

// Override implements xconfig.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Task = override.Nil(c.Task, other.Task)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Scale = override.Nil(c.Scale, other.Scale)
	if !other.Configs.IsZero() {
		c.Configs = other.Configs
	}
	c.Status = override.Nil(c.Status, other.Status)
	c.AnyUnit = override.Slice(c.AnyUnit, other.AnyUnit)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("task", c.Task)
	v.NotNil("channel", c.Channel)
	v.NotNil("scale", c.Scale)
	v.Ternary("configs", c.Configs.IsZero(), "must be set")
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service makes the channels of tasks.
type Service struct{ cfg ServiceConfig }

// NewService returns a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// NewWriter returns a Writer that works in tx. Nothing that it does stays when tx does
// not commit.
func (s *Service) NewWriter(tx gorp.Tx) Writer { return Writer{svc: s, tx: tx} }

// Writer deploys the configs of tasks in one transaction.
//
// The key of each new channel reaches every client as a normal edit of the task, also
// the client that asked for the deploy. So an undo there cannot take the key away.
type Writer struct {
	svc          *Service
	tx           gorp.Tx
	correctUnits bool
}

// CorrectUnits returns a copy of w that takes the unit that a task states as the right
// name of the unit that its channel has. The stored samples then have the new unit too,
// and no number changes. Without it, only new samples get the new unit.
func (w Writer) CorrectUnits() Writer {
	w.correctUnits = true
	return w
}

// Create creates t as task.Writer.Create does, then makes the channels that its config
// leaves out. It sets t to the stored task.
func (w Writer) Create(ctx context.Context, t *task.Task) error {
	if err := w.svc.cfg.Task.NewWriter(w.tx).Create(ctx, t); err != nil {
		return err
	}
	status := t.Status
	stored, err := w.Apply(ctx, t.Key)
	if err != nil {
		return err
	}
	stored.Status = status
	*t = stored
	return nil
}

// Apply applies acts to the task with key as task.Writer.Apply does, then makes the
// channels that its config leaves out. It returns the stored task, with no status.
//
// A slot keeps its channel. A channel that holds numbers of a type that the slot does
// not take changes to the number type of the slot. An enabled slot with no channel gets
// a new one in the folder that its name gives, or at the top level when the name gives
// none. Apply makes the folders of a name that do not exist. It returns an error
// wrapping validate.ErrValidation, with the path of the slot in the task, when two
// enabled slots write one channel, a slot cannot use the data type of its channel, a
// new channel or folder is not valid, or the config does not fit a record that it
// references, such as a message that its ICD no longer holds. The transaction can then
// hold a part of the deploy, so the caller discards it.
func (w Writer) Apply(
	ctx context.Context,
	key task.Key,
	acts ...task.Action,
) (task.Task, error) {
	tasks := w.svc.cfg.Task.NewWriter(w.tx)
	if len(acts) > 0 {
		if _, err := tasks.Apply(ctx, key, acts...); err != nil {
			return task.Task{}, err
		}
	}
	t, err := w.retrieve(ctx, key)
	if err != nil {
		return task.Task{}, err
	}
	steps, err := w.svc.checkedPlan(ctx, w.tx, t, w.correctUnits)
	if err != nil {
		return task.Task{}, err
	}
	sets, err := w.makeChannels(ctx, t.Project, steps)
	if err != nil {
		return task.Task{}, err
	}
	if len(sets) > 0 {
		if _, err = tasks.Apply(ctx, key, sets...); err != nil {
			return task.Task{}, err
		}
	}
	// A new data type of a channel changes the config hash of the task too.
	if t, err = w.retrieve(ctx, key); err != nil {
		return task.Task{}, err
	}
	if err = w.checkFit(ctx, t); err != nil {
		return task.Task{}, err
	}
	return t, nil
}

// checkFit refuses a config that does not fit a record that it references. Its start
// would fail after it stopped the instance that is deployed now.
func (w Writer) checkFit(ctx context.Context, t task.Task) error {
	store, ok := w.svc.cfg.Configs.Store(t.Type)
	if !ok {
		return errors.Wrapf(validate.ErrValidation, "unknown task type %q", t.Type)
	}
	err := store.CheckStart(ctx, w.tx, t.Key)
	if _, ok := errors.AsType[validate.PathError](err); ok {
		return validate.PathedError(err, "config")
	}
	return err
}

func (w Writer) retrieve(ctx context.Context, key task.Key) (task.Task, error) {
	return w.svc.retrieve(ctx, w.tx, key)
}

func (s *Service) retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	key task.Key,
) (t task.Task, err error) {
	err = s.cfg.Task.NewRetrieve().
		Where(task.MatchKeys(key)).
		Entry(&t).
		Exec(ctx, snap)
	return t, err
}

// makeChannels creates and changes the channels that steps, the plan of a task, name.
// It returns the actions that put the key of each new channel in its slot. The folders
// that a new channel needs go in the project unit, or in the Core-wide part for nil.
func (w Writer) makeChannels(
	ctx context.Context,
	unit *project.Key,
	steps []step,
) ([]task.Action, error) {
	writer := w.svc.cfg.Channel.NewWriter(w.tx).ForDeploy()
	var (
		created []channel.Channel
		slots   []config.Slot
	)
	// Each edit of a channel updates the config hash of the task.
	if err := gorp.HoldTargetHooks(ctx, w.tx, func() error {
		for _, s := range steps {
			switch s.change {
			case changeNone:
			case changeCreate:
				if len(s.folder.missing) > 0 {
					var err error
					if s.channel.Group, err = writer.MakeFolders(
						ctx, lo.FromPtr(unit), s.folder.prefix,
					); err != nil {
						return nameError(err, s.slot)
					}
				}
				created, slots = append(created, s.channel), append(slots, s.slot)
			case changeEdit:
				if _, err := writer.Apply(
					ctx, s.channel.Key(), s.edits...,
				); err != nil {
					return slotError(err, s.slot)
				}
			default:
				return errors.Newf("unknown change %d of a slot", s.change)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if len(created) == 0 {
		return nil, nil
	}
	if err := writer.CreateMany(ctx, &created); err != nil {
		return nil, createError(err, slots)
	}
	return setActions(slots, created), nil
}

// setActions returns the actions that put the key of each of created in its slot.
func setActions(slots []config.Slot, created []channel.Channel) []task.Action {
	sets := make([]task.SetPayload, 0, len(created))
	for i, ch := range created {
		path, value := slots[i].Path, any(ch.Key())
		if slots[i].Set != nil {
			path, value = slots[i].Set(ch.Key())
		}
		set := task.SetPayload{
			Path:  slices.Concat([]string{"config"}, path),
			Value: value,
		}
		if last := len(sets) - 1; last >= 0 && slices.Equal(sets[last].Path, set.Path) {
			sets[last] = set
			continue
		}
		sets = append(sets, set)
	}
	return lo.Map(sets, func(set task.SetPayload, _ int) task.Action {
		return task.NewSetAction(set)
	})
}

// createError puts the path of a slot on err, the error of a create of one channel for
// each of slots. An error about a name gets the path of the field that stores it.
func createError(err error, slots []config.Slot) error {
	pathed, ok := errors.AsType[validate.PathError](err)
	if !ok || len(pathed.Path) == 0 {
		return err
	}
	i, atoiErr := strconv.Atoi(pathed.Path[0])
	if atoiErr != nil || i < 0 || i >= len(slots) {
		return err
	}
	s := slots[i]
	if slices.Equal(pathed.Path[1:], []string{"name"}) {
		return nameError(pathed.Err, s)
	}
	return slotError(pathed.Err, s)
}

// nameError puts err on the name of s, or on its channel when nothing holds a name.
func nameError(err error, s config.Slot) error {
	if len(s.NamePosition) > 0 {
		s.Position = s.NamePosition
	}
	return slotError(err, s)
}

func slotError(err error, s config.Slot) error {
	if pathed, ok := errors.AsType[validate.PathError](err); ok {
		err = pathed.Err
	}
	return validate.PathedError(err, slices.Concat([]string{"config"}, s.Position)...)
}
