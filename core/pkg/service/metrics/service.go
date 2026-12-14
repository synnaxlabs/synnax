// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metrics

import (
	"context"
	"fmt"
	"runtime/pprof"
	"slices"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

type ServiceConfig struct {
	// DB is the database used to open a transaction for the service.
	//
	// [REQUIRED]
	DB *gorp.DB
	// HostKey is the key of the host node. The metrics channel names include it.
	//
	// [REQUIRED]
	HostKey node.Key
	// Channel is used to create and retrieve metric collection channels.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Calculation stores the calculation of each calculated metric channel.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// Framer is used to write metrics to the metric channels.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Storage is the storage layer used for disk usage metrics.
	//
	// [REQUIRED]
	Storage *storage.Layer
	// Group is used to create a metrics group for the node.
	//
	// [REQUIRED]
	Group *group.Service
	// Status reports a renamed channel and a calculated metric that does not compile.
	//
	// [REQUIRED]
	Status *status.Service
	// Instrumentation is used for logging, tracing, and metrics.
	alamos.Instrumentation
	// CollectionInterval sets the interval at which metrics will be collected from the
	// host machine.
	//
	// [OPTIONAL] - Defaults to 2s
	CollectionInterval time.Duration
	// NewTicker returns a channel that delivers a tick on each interval and a function
	// that stops it.
	//
	// [OPTIONAL] - Defaults to a wrapper of time.NewTicker
	NewTicker func(interval time.Duration) (ticks <-chan time.Time, stop func())
}

var (
	_ config.Config[ServiceConfig] = ServiceConfig{}
	// DefaultServiceConfig is the default configuration for a metrics service.
	DefaultServiceConfig = ServiceConfig{
		CollectionInterval: 2 * time.Second,
		NewTicker:          newTicker,
	}
)

func newTicker(interval time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(interval)
	return t.C, t.Stop
}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.HostKey = override.Numeric(c.HostKey, other.HostKey)
	c.DB = override.Nil(c.DB, other.DB)
	c.CollectionInterval = override.Numeric(
		c.CollectionInterval,
		other.CollectionInterval,
	)
	c.Storage = override.Nil(c.Storage, other.Storage)
	c.Group = override.Nil(c.Group, other.Group)
	c.Status = override.Nil(c.Status, other.Status)
	c.NewTicker = override.Nil(c.NewTicker, other.NewTicker)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New("service.metrics")
	v.NotNil("channel", c.Channel)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("framer", c.Framer)
	v.NonZero("host_key", c.HostKey)
	v.NotNil("storage", c.Storage)
	v.Positive("collection_interval", c.CollectionInterval)
	v.NotNil("group", c.Group)
	v.NotNil("status", c.Status)
	v.NotNil("db", c.DB)
	return v.Error()
}

// Service is used to collect metrics from the host machine (cpu, memory, disk) and
// write them to channels.
type Service struct {
	cfg      ServiceConfig
	group    group.Group
	metrics  []metric
	channels []channel.Channel
	// guard orders Run against Close.
	guard lifetime.Guard
	mu    struct {
		sync.Mutex
		closed bool
		// stop cancels the ctx of a running Run.
		stop context.CancelCauseFunc
		// running counts the Run that Close waits for.
		running sync.WaitGroup
	}
}

const (
	writerAddr        address.Address = "writer"
	collectorAddr     address.Address = "collector"
	loggerAddr        address.Address = "logger"
	channelBufferSize                 = 10
)

// folderName is the name of the top-level channel folder that holds the metrics
// channels.
const folderName = "Metrics"

// openFolder returns the top-level channel folder named folderName, and creates it when
// there is none. A top-level channel that holds the name yields first (yieldName).
func openFolder(ctx context.Context, cfg ServiceConfig) (group.Group, error) {
	g, err := cfg.Group.CreateOrRetrieve(ctx, folderName, resource.TypeChannel)
	if _, clash := errors.AsType[gorp.UniqueError](err); !clash {
		return g, err
	}
	if err = yieldName(ctx, cfg); err != nil {
		return group.Group{}, err
	}
	return cfg.Group.CreateOrRetrieve(ctx, folderName, resource.TypeChannel)
}

// yieldName renames the top-level channel named folderName to the first free name of
// the form Metrics_2, and writes a warning status that names the new name.
func yieldName(ctx context.Context, cfg ServiceConfig) error {
	return cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var ch channel.Channel
		if err := cfg.Channel.NewRetrieve().
			Where(channel.MatchPaths(folderName)).
			Entry(&ch).
			Exec(ctx, tx); err != nil {
			return err
		}
		w := cfg.Channel.NewWriter(tx)
		for n := 2; ; n++ {
			name := fmt.Sprintf("%s_%d", folderName, n)
			err := w.Rename(ctx, ch.Key(), name, false)
			if _, clash := errors.AsType[gorp.UniqueError](err); clash {
				continue
			}
			if err != nil {
				return err
			}
			s := status.Status[any]{
				Name:    name,
				Variant: status.VariantWarning,
				Message: "Renamed channel",
				Description: fmt.Sprintf(
					"The Core renamed channel %q to %q, because its metrics folder "+
						"keeps the top-level name %q. Update each reference to the "+
						"old name.",
					folderName,
					name,
					folderName,
				),
				Time: telem.Now(),
			}
			return cfg.Status.NewWriter(tx).Set(ctx, &s)
		}
	})
}

// OpenService opens a new metric.Service using the provided configuration. See the
// ServiceConfig struct for details on the required configuration values. If OpenService
// returns an error, the service is not safe to use. If OpenService succeeds, it must be
// shut down by calling Close after use. When the channel limit refuses the metrics
// channels, OpenService raises a warning status and opens a service that records
// nothing.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(DefaultServiceConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg}
	if s.group, err = openFolder(ctx, cfg); err != nil {
		return nil, err
	}
	namePrefix := fmt.Sprintf("sy_node_%s_metrics_", cfg.HostKey)
	s.metrics, s.channels, err = s.createChannels(ctx, namePrefix)
	if errors.Is(err, license.ErrTooMany) {
		if err = s.reportLimit(ctx, err); err != nil {
			return nil, err
		}
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err = s.reportLimit(ctx, nil); err != nil {
		return nil, err
	}
	// Do this in a separate transaction otherwise the Arc analyzer won't parse the
	// calculated channel expressions.
	if err = s.createCalculatedChannels(ctx, namePrefix); err != nil {
		return nil, err
	}
	return s, nil
}

// reportLimit raises a warning status when limitErr, the error of a create that the
// channel limit refused, stops the service from recording metrics, and deletes the
// status when limitErr is nil.
func (s *Service) reportLimit(ctx context.Context, limitErr error) error {
	key := node.ResourceID(s.cfg.HostKey).String() + ":metrics:limit"
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		w := s.cfg.Status.NewWriter(tx)
		if limitErr == nil {
			return w.Delete(ctx, key)
		}
		return w.Set(ctx, &status.Status[any]{
			Key:     key,
			Name:    "Metrics",
			Variant: status.VariantWarning,
			Message: "Metrics not recorded",
			Description: "The Core could not create its metrics channels, because it " +
				"holds as many channels as its license allows. Delete channels, or " +
				"activate a license that allows more, then restart the Core. " +
				limitErr.Error(),
			Time: telem.Now(),
		})
	})
}

// createChannels finds or creates the index and metric channels. It returns the metrics
// bound to their stored channels.
func (s *Service) createChannels(
	ctx context.Context,
	namePrefix string,
) ([]metric, []channel.Channel, error) {
	idx := channel.Channel{
		Name:     namePrefix + "time",
		DataType: telem.TimestampT,
		IsIndex:  true,
		Group:    &s.group.Key,
	}
	var (
		metrics         []metric
		metricsChannels []channel.Channel
	)
	if err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		chWriter := s.cfg.Channel.NewWriter(tx)
		if err := chWriter.Create(
			ctx,
			&idx,
			channel.RetrieveIfNameExists(),
		); err != nil {
			return err
		}
		metrics = s.createMetrics(namePrefix, idx.LocalKey)
		metricsChannels = lo.Map(metrics, func(m metric, _ int) channel.Channel {
			return m.ch
		})
		if err := s.findOrCreate(ctx, tx, metricsChannels); err != nil {
			return err
		}
		for i, ch := range metricsChannels {
			metrics[i].ch = ch
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	return metrics, metricsChannels, nil
}

// createCalculatedChannels finds or creates the calculated metrics. A calculated metric
// that does not compile, such as one that reads a channel of another data type, is an
// error status of the host and never stops the service. A create that compiles deletes
// that status.
func (s *Service) createCalculatedChannels(
	ctx context.Context,
	namePrefix string,
) error {
	err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return createCalculatedMetrics(ctx, tx, s.cfg, namePrefix, &s.group.Key)
	})
	key := node.ResourceID(s.cfg.HostKey).String() + ":metrics:calculated"
	if err == nil {
		return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return s.cfg.Status.NewWriter(tx).Delete(ctx, key)
		})
	}
	diags, ok := errors.AsType[*diagnostics.Diagnostics](err)
	if !ok {
		return err
	}
	st := status.Status[any]{
		Key:         key,
		Name:        "Calculated metrics",
		Variant:     status.VariantError,
		Message:     "Failed to create calculated metrics",
		Description: diags.Error(),
		Time:        telem.Now(),
	}
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.cfg.Status.NewWriter(tx).Set(ctx, &st)
	})
}

// findOrCreate sets each of chs to the stored channel of its name
// (channel.RetrieveIfNameExists), and creates each other one in the folder of the
// metrics.
func (s *Service) findOrCreate(
	ctx context.Context,
	tx gorp.Tx,
	chs []channel.Channel,
) error {
	created := slices.Clone(chs)
	for i := range created {
		created[i].Group = &s.group.Key
	}
	if err := s.cfg.Channel.NewWriter(tx).CreateMany(
		ctx,
		&created,
		channel.RetrieveIfNameExists(),
	); err != nil {
		return err
	}
	copy(chs, created)
	return nil
}

// Run writes the host metrics on each CollectionInterval until Close or until ctx ends.
// On Close, Run flushes the metrics it collected and returns nil. When ctx ends first,
// Run drops them. A second Run, or a Run after Close, returns an error.
func (s *Service) Run(ctx context.Context) (err error) {
	runCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	s.mu.Lock()
	if s.mu.closed {
		s.mu.Unlock()
		return errors.New("run called after close")
	}
	if err = s.guard.Begin(); err != nil {
		s.mu.Unlock()
		return err
	}
	s.mu.stop = stop
	s.mu.running.Add(1)
	s.mu.Unlock()
	defer s.mu.running.Done()
	defer s.guard.End()
	pprof.Do(ctx, pprof.Labels("routine", "metrics"), func(ctx context.Context) {
		err = s.run(ctx, runCtx)
	})
	return err
}

// run collects metrics until runCtx ends. The writer runs on ctx, so that it writes the
// last metrics while ctx is live.
func (s *Service) run(ctx, runCtx context.Context) error {
	// The channel limit refused the metrics channels, so there is nothing to record.
	if len(s.channels) == 0 {
		<-runCtx.Done()
		return nil
	}
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(s.cfg.Instrumentation),
	)
	defer cancel()
	w, err := s.cfg.Framer.NewStreamWriter(
		sCtx,
		framer.WriterConfig{
			ControlSubject: control.Subject{
				Name: fmt.Sprintf("Node %v Metrics Writer", s.cfg.HostKey),
			},
			Keys:                     channel.KeysFromChannels(s.channels),
			AutoIndex:                new(true),
			AutoIndexPersistInterval: telem.Second * 30,
		},
	)
	if err != nil {
		return err
	}
	c := &collector{
		ins:       s.cfg.Child("collector"),
		interval:  s.cfg.CollectionInterval,
		newTicker: s.cfg.NewTicker,
		metrics:   s.metrics,
		stop:      runCtx.Done(),
	}
	p := plumber.New()
	p.SetSegment[framer.WriterRequest, framer.WriterResponse](writerAddr, w)
	p.SetSource[framer.WriterRequest](collectorAddr, c)
	o := confluence.NewObservableSubscriber[framer.WriterResponse]()
	o.OnChange(func(_ context.Context, response framer.WriterResponse) {
		if response.Err != nil {
			s.cfg.L.Error("failed to write metrics to node", zap.Error(response.Err))
		}
	})
	p.SetSink[framer.WriterResponse](loggerAddr, o)
	p.MustConnect[framer.WriterRequest](collectorAddr, writerAddr, channelBufferSize)
	p.MustConnect[framer.WriterResponse](writerAddr, loggerAddr, channelBufferSize)
	p.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	err = sCtx.Wait()
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// Close makes a running Run flush the metrics it collected and return, and waits for
// it. Close is safe to call concurrently with Run.
func (s *Service) Close() error {
	s.mu.Lock()
	s.mu.closed = true
	if s.mu.stop != nil {
		s.mu.stop(errors.New("metrics service closed"))
	}
	s.mu.Unlock()
	s.mu.running.Wait()
	_, err := s.guard.Close()
	return err
}
