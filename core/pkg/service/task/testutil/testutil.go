// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil creates tasks, and the devices and statuses their configs reference,
// for the specs of packages that store task configs.
package testutil

import (
	"context"
	"encoding/json/v2"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// TasksConfig is the configuration for opening Tasks.
type TasksConfig struct {
	// DB is the database the tasks are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores the task statuses. OpenTasks opens one on DB when it is nil.
	//
	// [OPTIONAL]
	Status *status.Service
	// Rack holds the racks the tasks deploy to. OpenTasks opens one on DB when nil.
	//
	// [OPTIONAL]
	Rack *rack.Service
	// Device stores the devices that configs reference. OpenTasks opens one on DB when
	// it is nil.
	//
	// [OPTIONAL]
	Device *device.Service
	// Stores keep the configs of the tasks.
	//
	// [REQUIRED]
	Stores []config.Store
	// Channel holds the channels that the configs use, as in task.ServiceConfig.
	//
	// [OPTIONAL]
	Channel *channel.Service
	// MatchArcs filters tasks by the Arcs they run.
	//
	// [OPTIONAL]
	MatchArcs func(arcs ...uuid.UUID) task.Filter
}

// Tasks creates tasks through a task service, and the targets their configs reference.
type Tasks struct {
	*Targets
	db     *gorp.DB
	svc    *task.Service
	closer xio.MultiCloser
}

// OpenTasks opens a task service with cfg. Close the returned Tasks to close the
// services it opens.
func OpenTasks(ctx context.Context, cfg TasksConfig) (*Tasks, error) {
	t := &Tasks{}
	if err := t.open(ctx, cfg); err != nil {
		return nil, errors.Join(err, t.closer.Close())
	}
	return t, nil
}

func (t *Tasks) open(ctx context.Context, cfg TasksConfig) (err error) {
	t.db = cfg.DB
	if cfg.Status == nil {
		if cfg.Status, err = status.OpenService(ctx, status.ServiceConfig{
			DB: cfg.DB,
		}); err != nil {
			return err
		}
		t.closer = append(t.closer, cfg.Status)
	}
	if cfg.Rack == nil {
		if err := t.openRack(ctx, &cfg); err != nil {
			return err
		}
	}
	if cfg.Device == nil {
		if err := t.openDevice(ctx, &cfg); err != nil {
			return err
		}
	}
	t.Targets = NewTargets(TargetsConfig{
		DB:     cfg.DB,
		Device: cfg.Device,
		Status: cfg.Status,
		Rack:   cfg.Rack.EmbeddedKey,
	})
	configs, err := config.NewRegistry(cfg.Stores...)
	if err != nil {
		return err
	}
	if t.svc, err = task.OpenService(ctx, task.ServiceConfig{
		DB:        cfg.DB,
		Rack:      cfg.Rack,
		Status:    cfg.Status,
		ImEx:      imex.NewService(),
		Configs:   configs,
		Channel:   cfg.Channel,
		MatchArcs: cfg.MatchArcs,
	}); err != nil {
		return err
	}
	t.closer = append(t.closer, t.svc)
	return nil
}

func (t *Tasks) openRack(ctx context.Context, cfg *TasksConfig) (err error) {
	roles, err := role.OpenService(ctx, role.ServiceConfig{
		DB: cfg.DB,
	})
	if err != nil {
		return err
	}
	t.closer = append(t.closer, roles)
	driverRole, err := racktestutil.CreateDriverRole(ctx, cfg.DB, roles)
	if err != nil {
		return err
	}
	if cfg.Rack, err = rack.OpenService(ctx, rack.ServiceConfig{
		DB:         cfg.DB,
		HostKey:    1,
		Status:     cfg.Status,
		DriverRole: driverRole,
	}); err != nil {
		return err
	}
	t.closer = append(t.closer, cfg.Rack)
	return nil
}

func (t *Tasks) openDevice(ctx context.Context, cfg *TasksConfig) (err error) {
	if cfg.Device, err = device.OpenService(ctx, device.ServiceConfig{
		DB:     cfg.DB,
		Status: cfg.Status,
	}); err != nil {
		return err
	}
	t.closer = append(t.closer, cfg.Device)
	return nil
}

// TargetsConfig is the configuration for Targets.
type TargetsConfig struct {
	// DB is the database that Targets creates devices and statuses in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Device and Status store the devices and statuses that Targets creates.
	//
	// [REQUIRED]
	Device *device.Service
	Status *status.Service
	// Rack is the rack that Targets creates devices on.
	//
	// [REQUIRED]
	Rack rack.Key
}

// Targets creates the devices and statuses that task configs reference.
type Targets struct{ cfg TargetsConfig }

// NewTargets returns Targets that create devices and statuses through the services in
// cfg.
func NewTargets(cfg TargetsConfig) *Targets { return &Targets{cfg: cfg} }

// CreateDevice stores a legacy device with key on the configured rack, as a v0.62 Core
// stored it, for configs to reference.
func (t *Targets) CreateDevice(ctx context.Context, key device.Key) error {
	return t.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &device.Device{
			Key:      key,
			Rack:     t.cfg.Rack,
			Name:     key,
			Make:     "test",
			Model:    "test",
			Location: "test",
		})
	})
}

// CreateStatus creates a status with key for configs to reference.
func (t *Targets) CreateStatus(ctx context.Context, key status.Key) error {
	return t.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return t.cfg.Status.NewWriter(tx).Set(ctx, &status.Status[any]{
			Key:     key,
			Name:    key,
			Variant: status.VariantInfo,
			Time:    telem.Now(),
		})
	})
}

// Create creates a task with a name of its own and the config data in store. It returns
// the key of the task, which is the key of its config record.
func (t *Tasks) Create(
	ctx context.Context,
	store config.Store,
	data msgpack.EncodedJSON,
) (task.Key, error) {
	tsk := task.Task{Name: uuid.New().String(), Type: store.Type(), Config: data}
	if err := t.db.WithTx(ctx, func(tx gorp.Tx) error {
		return t.svc.NewWriter(tx).Create(ctx, &tsk)
	}); err != nil {
		return uuid.Nil(), err
	}
	return tsk.Key, nil
}

// Name returns the name of the task with key.
func (t *Tasks) Name(ctx context.Context, key task.Key) (string, error) {
	var tsk task.Task
	err := t.svc.NewRetrieve().Where(task.MatchKeys(key)).Entry(&tsk).Exec(ctx, t.db)
	return tsk.Name, err
}

// NewRetrieve opens a query for the tasks.
func (t *Tasks) NewRetrieve() task.Retrieve { return t.svc.NewRetrieve() }

// Close closes the services that OpenTasks opened.
func (t *Tasks) Close() error { return t.closer.Close() }

// importer prepares the configs that a save gives it and decodes the configs of an
// import.
type importer interface {
	Prepare(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
		name string,
		data msgpack.EncodedJSON,
	) (config.Record, error)
	Decode(
		ctx context.Context,
		version imex.Version,
		data msgpack.EncodedJSON,
		opts ...json.Options,
	) (config.Decoded, error)
	Format() imex.Format
}

// ExpectRateBounded expects store to refuse a config whose rate is above 1 GHz, also
// when an import at the current version gives it, and to lower the rate of an import
// at the version before it to 1 GHz.
func ExpectRateBounded(ctx context.Context, db *gorp.DB, store importer) {
	ginkgo.GinkgoHelper()
	in := msgpack.EncodedJSON{"rate": 1e10}
	ginkgo.By("Refusing an import at the current version as a save refuses it")
	_, saveErr := store.Prepare(ctx, db, uuid.New(), "", in)
	gomega.Expect(saveErr).To(gomega.MatchError(gomega.ContainSubstring(
		"rate: must be less than or equal to 1e+09",
	)))
	current := xtestutil.MustSucceed(xtestutil.MustSucceed(store.Decode(
		ctx, store.Format().Version, in,
	)).Normalize(ctx, db))
	gomega.Expect(store.Prepare(ctx, db, uuid.New(), "", current)).
		Error().To(gomega.MatchError(saveErr.Error()))
	ginkgo.By("Lowering the rate of an older import to 1 GHz")
	older := xtestutil.MustSucceed(xtestutil.MustSucceed(store.Decode(
		ctx, store.Format().Version-1, in,
	)).Normalize(ctx, db))
	gomega.Expect(older["rate"]).To(gomega.BeNumerically("==", 1e9))
}
