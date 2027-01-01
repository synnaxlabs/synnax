// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rtsp

import (
	"context"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// FactoryConfig is the configuration for the RTSP task factory.
type FactoryConfig struct {
	// DB holds the records that the factory reads, and stores task statuses.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Cameras retrieves and observes the cameras that tasks connect to.
	//
	// [REQUIRED]
	Cameras *camera.Service
	// Secret reveals the passwords of cameras.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate reveals the TLS certificates of cameras.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Channel retrieves the channels that tasks write.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Framer opens the writers of tasks.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Status writes task and camera statuses.
	//
	// [REQUIRED]
	Status *status.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// Timeout bounds each request to a camera, and the time that a stream may send
	// nothing before the task connects again.
	//
	// [OPTIONAL] - Defaults to 10s.
	Timeout time.Duration
	// KeyframeTimeout is how long a stream may go with no keyframe before its task
	// warns.
	//
	// [OPTIONAL] - Defaults to 10s.
	KeyframeTimeout time.Duration
	// SkipHold is how long a task warns after it last skips a frame.
	//
	// [OPTIONAL] - Defaults to driver.SkipHold.
	SkipHold time.Duration
	// Now returns the wall clock that read tasks stamp their frames from.
	//
	// [OPTIONAL] - Defaults to telem.Now.
	Now func() telem.TimeStamp
}

var (
	_                    config.Config[FactoryConfig] = FactoryConfig{}
	defaultFactoryConfig                              = FactoryConfig{
		Timeout:         10 * time.Second,
		KeyframeTimeout: 10 * time.Second,
		SkipHold:        driver.SkipHold,
		Now:             telem.Now,
	}
)

// Override implements config.Config.
func (c FactoryConfig) Override(other FactoryConfig) FactoryConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Cameras = override.Nil(c.Cameras, other.Cameras)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Status = override.Nil(c.Status, other.Status)
	c.Timeout = override.Numeric(c.Timeout, other.Timeout)
	c.KeyframeTimeout = override.Numeric(c.KeyframeTimeout, other.KeyframeTimeout)
	c.SkipHold = override.Numeric(c.SkipHold, other.SkipHold)
	c.Now = override.Nil(c.Now, other.Now)
	return c
}

// Validate implements config.Config.
func (c FactoryConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("cameras", c.Cameras)
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	v.NotNil("channel", c.Channel)
	v.NotNil("framer", c.Framer)
	v.NotNil("status", c.Status)
	v.Positive("timeout", c.Timeout)
	v.Positive("keyframe_timeout", c.KeyframeTimeout)
	v.Positive("skip_hold", c.SkipHold)
	v.NotNil("now", c.Now)
	return v.Error()
}

type factory struct {
	cfg      FactoryConfig
	cameras  cameras
	reporter driver.ConfigReporter
}

var _ driver.Factory = (*factory)(nil)

// NewFactory creates a driver.Factory for the RTSP scan and read task types.
func NewFactory(cfgs ...FactoryConfig) (driver.Factory, error) {
	cfg, err := config.New(defaultFactoryConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	return &factory{
		cfg: cfg,
		cameras: cameras{
			db:      cfg.DB,
			cameras: cfg.Cameras,
			secrets: cfg.Secret,
			certs:   cfg.Certificate,
		},
		reporter: driver.ConfigReporter{
			DB:              cfg.DB,
			Status:          cfg.Status,
			Instrumentation: cfg.Instrumentation,
		},
	}, nil
}

// Name implements driver.Factory.
func (f *factory) Name() string { return string(rack.IntegrationRTSP) }

// InitialTasks implements driver.Factory.
func (f *factory) InitialTasks() []task.Task {
	return []task.Task{{Name: "RTSP Scanner", Type: ScanTaskType}}
}

// autoStarter is a task that the factory starts when its config asks for it.
type autoStarter interface {
	driver.Task
	Start(ctx context.Context, cmdKey string) error
}

// ConfigureTask implements driver.Factory.
func (f *factory) ConfigureTask(
	ctx context.Context,
	t task.Task,
	cmdKey string,
) (driver.Task, error) {
	var (
		configured autoStarter
		autoStart  bool
		err        error
	)
	switch t.Type {
	case ScanTaskType:
		configured, autoStart, err = f.configureScan(t)
	case readTaskType:
		configured, autoStart, err = f.configureRead(ctx, t)
	default:
		return nil, driver.ErrTaskNotHandled
	}
	if err != nil {
		f.reporter.Report(ctx, t, cmdKey, err)
		return nil, err
	}
	// A successful configure writes no status: the start that follows it answers the
	// command, and a "configured" status would answer it first with running false.
	if autoStart && cmdKey == driver.NoCommand {
		if err := configured.Start(ctx, cmdKey); err != nil {
			return nil, err
		}
	}
	return configured, nil
}

func (f *factory) configureScan(t task.Task) (autoStarter, bool, error) {
	var cfg ScanConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		return nil, false, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, false, err
	}
	st, err := driver.NewScanTask(driver.ScanTaskConfig[
		camera.Key, camera.Camera, *camera.Camera, camera.StatusDetails,
	]{
		Instrumentation: f.cfg.Child("scan"),
		Scanner: scanner{
			cameras: f.cameras,
			rack:    *t.Rack,
			timeout: f.cfg.Timeout,
		},
		DB:                 f.cfg.DB,
		Status:             f.cfg.Status,
		Channel:            f.cfg.Channel,
		Resources:          cameraResources(f.cfg.Cameras, *t.Rack),
		ReachableMessage:   "Camera connected",
		UnreachableMessage: "Failed to reach camera",
		Task:               t,
		Interval:           cfg.Rate.Period().Duration(),
	})
	if err != nil {
		return nil, false, err
	}
	return st, !cfg.Disabled, nil
}

func (f *factory) configureRead(
	ctx context.Context,
	t task.Task,
) (autoStarter, bool, error) {
	var cfg ReadConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		return nil, false, err
	}
	if err := f.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return f.checkRead(ctx, snap, t, cfg)
	}); err != nil {
		return nil, false, err
	}
	mode := framer.WriterModePersistStream
	if cfg.DataSavingDisabled {
		mode = framer.WriterModeStreamOnly
	}
	rt, err := driver.NewReadTask(driver.ReadTaskConfig{
		Instrumentation: f.cfg.Child(t.Key.String()),
		Source: &readSource{
			cameras:         f.cameras,
			camera:          *cfg.Device,
			path:            cfg.Path,
			channel:         cfg.Channel,
			timeout:         f.cfg.Timeout,
			keyframeTimeout: f.cfg.KeyframeTimeout,
			skipHold:        f.cfg.SkipHold,
			framer:          f.cfg.Framer,
			saves:           !cfg.DataSavingDisabled,
			clock:           telem.MonoClock{Source: f.cfg.Now},
		},
		DB:         f.cfg.DB,
		Status:     f.cfg.Status,
		Framer:     f.cfg.Framer,
		Channel:    f.cfg.Channel,
		Channels:   channel.Keys{cfg.Channel},
		TimeGroups: []channel.Keys{{cfg.Channel}},
		Task:       t,
		Mode:       mode,
	})
	if err != nil {
		return nil, false, err
	}
	return rt, cfg.AutoStart, nil
}

// checkCamera returns a validation error when the camera with key, which t reads, is
// missing or on another rack than t.
func (f *factory) checkCamera(
	ctx context.Context,
	snap gorp.Snapshot,
	t task.Task,
	key *camera.Key,
) error {
	if key == nil {
		return validate.Errorf("the task names no camera")
	}
	var cam camera.Camera
	err := f.cfg.Cameras.NewRetrieve().
		Where(camera.MatchKeys(*key)).
		Entry(&cam).
		Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return validate.Errorf("camera %s does not exist", *key)
	}
	if err != nil {
		return err
	}
	if cam.Rack != *t.Rack {
		return validate.Errorf("camera %s is on another rack", cam.Name)
	}
	return nil
}

// checkRead returns a validation error when the camera of cfg is missing or on another
// rack than t, when cfg names no stream or no channel, or when checkVideo refuses the
// channel.
func (f *factory) checkRead(
	ctx context.Context,
	snap gorp.Snapshot,
	t task.Task,
	cfg ReadConfig,
) error {
	if err := f.checkCamera(ctx, snap, t, cfg.Device); err != nil {
		return validate.PathedError(err, "device")
	}
	if cfg.Path == "" {
		return validate.PathedError(validate.Errorf("the task names no stream"), "path")
	}
	if cfg.Channel == 0 {
		return validate.PathedError(
			validate.Errorf("the task names no channel"), "channel",
		)
	}
	return checkChannel(ctx, snap, f.cfg.Channel, cfg.Channel)
}
