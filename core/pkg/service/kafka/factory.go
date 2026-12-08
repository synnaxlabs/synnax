// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// scanTaskName is the name of the internal scan task the factory creates on its rack.
const scanTaskName = "Kafka Scanner"

// FactoryConfig is the configuration for the Kafka task factory.
type FactoryConfig struct {
	// DB holds the records that the factory reads, and stores task statuses.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Device resolves the cluster devices tasks connect to.
	//
	// [REQUIRED]
	Device *device.Service
	// Clusters holds the typed Kafka clusters that a typed scan task checks.
	//
	// [REQUIRED]
	Clusters *cluster.Service
	// Secret reveals the passwords of typed clusters.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate reveals the TLS certificates of typed clusters.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Channel resolves the channels tasks read and write.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Framer opens the streamers and writers tasks move samples through.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Status receives task and device statuses.
	//
	// [REQUIRED]
	Status *status.Service
	// ICD holds the ICDs whose messages read tasks decode and write tasks send.
	//
	// [REQUIRED]
	ICD *icd.Service
	// PingTimeout bounds a connection test or health check ping.
	//
	// [OPTIONAL] - Defaults to 10 seconds.
	PingTimeout telem.TimeSpan
	// FetchMaxWait is the longest a broker holds a read task's fetch when the topic
	// has no new records.
	//
	// [OPTIONAL] - Defaults to 5 seconds.
	FetchMaxWait telem.TimeSpan
	// MetadataMinAge is the least time between two metadata reads of the client of a
	// read or write task, from 10 milliseconds to 5 minutes. A write task fails a
	// record that the cluster does not take only at its next try, which waits for a
	// metadata read.
	//
	// [OPTIONAL] - Defaults to 5 seconds.
	MetadataMinAge telem.TimeSpan
	// SkipHold is how long a read task warns after it last skips a record.
	//
	// [OPTIONAL] - Defaults to driver.SkipHold.
	SkipHold telem.TimeSpan
	// StageTimeout bounds one stage of a connection test, and the reach and metadata
	// read of a browse or a sample.
	//
	// [OPTIONAL] - Defaults to 5 seconds.
	StageTimeout telem.TimeSpan
	// FetchTimeout bounds each fetch of the records of a browse or a sample.
	//
	// [OPTIONAL] - Defaults to 3 seconds.
	FetchTimeout telem.TimeSpan
	alamos.Instrumentation
	// Typed is true when the scan task checks the typed Kafka clusters of its rack in
	// place of the cluster devices, and read and write tasks take the key of a typed
	// cluster in their device field.
	//
	// [OPTIONAL] - Defaults to false.
	Typed bool
}

var (
	_                    config.Config[FactoryConfig] = FactoryConfig{}
	DefaultFactoryConfig                              = FactoryConfig{
		PingTimeout:    10 * telem.Second,
		FetchMaxWait:   5 * telem.Second,
		MetadataMinAge: 5 * telem.Second,
		SkipHold:       telem.TimeSpan(driver.SkipHold),
		StageTimeout:   5 * telem.Second,
		FetchTimeout:   3 * telem.Second,
	}
)

// Override implements config.Config.
func (c FactoryConfig) Override(other FactoryConfig) FactoryConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Device = override.Nil(c.Device, other.Device)
	c.Clusters = override.Nil(c.Clusters, other.Clusters)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
	c.Typed = c.Typed || other.Typed
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Status = override.Nil(c.Status, other.Status)
	c.ICD = override.Nil(c.ICD, other.ICD)
	c.PingTimeout = override.Numeric(c.PingTimeout, other.PingTimeout)
	c.FetchMaxWait = override.Numeric(c.FetchMaxWait, other.FetchMaxWait)
	c.MetadataMinAge = override.Numeric(c.MetadataMinAge, other.MetadataMinAge)
	c.SkipHold = override.Numeric(c.SkipHold, other.SkipHold)
	c.StageTimeout = override.Numeric(c.StageTimeout, other.StageTimeout)
	c.FetchTimeout = override.Numeric(c.FetchTimeout, other.FetchTimeout)
	return c
}

// Validate implements config.Config.
func (c FactoryConfig) Validate() error {
	v := validate.New("kafka.factory")
	v.NotNil("db", c.DB)
	v.NotNil("device", c.Device)
	v.NotNil("clusters", c.Clusters)
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	v.NotNil("channel", c.Channel)
	v.NotNil("framer", c.Framer)
	v.NotNil("status", c.Status)
	v.NotNil("icd", c.ICD)
	v.Positive("ping_timeout", c.PingTimeout)
	v.Positive("fetch_max_wait", c.FetchMaxWait)
	v.InBounds(
		"metadata_min_age",
		c.MetadataMinAge,
		10*telem.Millisecond,
		5*telem.Minute+1,
	)
	v.Positive("skip_hold", c.SkipHold)
	v.Positive("stage_timeout", c.StageTimeout)
	v.Positive("fetch_timeout", c.FetchTimeout)
	return v.Error()
}

// probing returns conn with the stage and fetch timeouts of c, for a connection test, a
// browse, or a sample.
func (c FactoryConfig) probing(conn connection) probeConnection {
	return probeConnection{
		connection:   conn,
		stageTimeout: c.StageTimeout.Duration(),
		fetchTimeout: c.FetchTimeout.Duration(),
	}
}

type factory struct {
	cfg      FactoryConfig
	reads    read.Resolver
	writes   write.Resolver
	reporter driver.ConfigReporter
}

var _ driver.Factory = (*factory)(nil)

// NewFactory creates a driver.Factory for the Kafka scan, read, and write task types.
func NewFactory(cfgs ...FactoryConfig) (driver.Factory, error) {
	cfg, err := config.New(DefaultFactoryConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	channels := icd.ReadChannels(cfg.Channel)
	return &factory{
		cfg:    cfg,
		reads:  read.NewResolver(cfg.ICD, channels),
		writes: write.NewResolver(cfg.ICD, channels),
		reporter: driver.ConfigReporter{
			DB:              cfg.DB,
			Status:          cfg.Status,
			Instrumentation: cfg.Instrumentation,
		},
	}, nil
}

// Name implements driver.Factory.
func (f *factory) Name() string { return cluster.Integration }

// InitialTasks implements driver.Factory, returning the rack's scan task.
func (f *factory) InitialTasks() []task.Task {
	return []task.Task{{
		Name:   scanTaskName,
		Type:   ScanTaskType,
		Config: msgpack.EncodedJSON{},
	}}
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
	case ReadTaskType:
		configured, autoStart, err = f.configureRead(ctx, t)
	case WriteTaskType:
		configured, autoStart, err = f.configureWrite(ctx, t)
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
		if err = configured.Start(ctx, cmdKey); err != nil {
			return nil, err
		}
	}
	return configured, nil
}

// taskConnection returns the connection of the cluster that a read or write task with
// device key uses. When cfg.Typed, key is the key of a typed cluster, as the Kafka task
// config migration rewrites it.
func taskConnection(
	ctx context.Context,
	cfg FactoryConfig,
	key device.Key,
) (connection, error) {
	if !cfg.Typed {
		return resolveConnection(ctx, cfg.DB, cfg.Device, key)
	}
	clusterKey, err := uuid.Parse(key)
	if err != nil {
		return connection{}, validate.PathedError(
			validate.Errorf("%q is not a cluster key", key), "device",
		)
	}
	var conn connection
	err = cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var c cluster.Cluster
		if err := cfg.Clusters.NewRetrieve().
			Where(cluster.MatchKeys(clusterKey)).
			Entry(&c).
			Exec(ctx, snap); err != nil {
			return errors.Wrapf(err, "retrieving cluster %s", clusterKey)
		}
		var err error
		conn, err = clusterConnection(
			ctx, snap, cfg.Certificate, revealed(ctx, snap, cfg.Secret), c,
		)
		return err
	})
	return conn, err
}

// resolveConnection retrieves the Kafka cluster device key and returns its connection.
func resolveConnection(
	ctx context.Context,
	db *gorp.DB,
	svc *device.Service,
	key device.Key,
) (connection, error) {
	var dev device.Device
	if err := db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return svc.NewRetrieve().
			Where(device.MatchKeys(key)).
			Entry(&dev).
			Exec(ctx, snap)
	}); err != nil {
		return connection{}, errors.Wrapf(err, "retrieving device %s", key)
	}
	props, err := decodeProperties(dev)
	if err != nil {
		return connection{}, err
	}
	return connectionOf(props)
}
