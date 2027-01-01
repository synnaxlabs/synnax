// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package signals writes changes to the data of the Core to free channels, which
// clients stream through the standard channel streaming pipeline. Each service
// publishes the set, delete, and action channels of its tables with PublishTable and
// PublishActions, and the service layer calls Run once every service is open. While Run
// runs, the Provider writes each commit of the DB as one frame across every channel
// that the commit changed.
package signals

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/streamer"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Provider publishes changes to the data of the Core on free channels. Pass it to each
// service that publishes a change channel. Call PublishTable and PublishActions on one
// goroutine, before Run. PublishFromObservable is safe to call until Run returns.
type Provider struct {
	cfg Config
	// feeds write the samples of the channels in keys.
	feeds   []feed
	keys    channel.Keys
	records map[channel.Key]Record
	// checkCommits is how many commits of checks each change channel holds: the most
	// frames that a stream buffers after the relay, plus the frames of a feed's request
	// pipe as a margin. A stream that lags within its buffers finds each check, and a
	// stream that lags more misses the samples whose checks are gone.
	checkCommits int
	// started is true once Run starts.
	started atomic.Bool
	// ready closes when Run has opened its writer, or has returned.
	ready     chan struct{}
	readyOnce sync.Once
	// guard orders Run against Close.
	guard lifetime.Guard
	// wake tells a running Run that PublishFromObservable added a pipeline.
	wake chan struct{}
	mu   struct {
		sync.Mutex
		closed bool
		// observed holds the pipelines of PublishFromObservable that Run has not
		// started.
		observed []*observed
		// observedKeys holds the channels of every pipeline of PublishFromObservable,
		// also a closed one.
		observedKeys set.Set[channel.Key]
		// observedEnded is true once Run returns or Close is called, so that
		// PublishFromObservable fails.
		observedEnded bool
		// stop cancels the ctx of a running Run.
		stop context.CancelCauseFunc
		// running counts the Run that Close waits for.
		running sync.WaitGroup
	}
}

// Config is the configuration for opening the core Signals Provider.
type Config struct {
	// DB is the database whose commits the Provider writes. Channel creates run in its
	// transactions.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Channel is the service used for retrieving and creating free channels.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Framer is the service used for writing frames containing changes to the Synnax
	// telemetry pipeline.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[Config] = Config{}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("channel", c.Channel)
	v.NotNil("framer", c.Framer)
	return v.Error()
}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.DB = override.Nil(c.DB, other.DB)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// New creates a new Signals Provider using the given configuration. The Provider writes
// nothing until Run.
func New(cfgs ...Config) (*Provider, error) {
	cfg, err := config.New(Config{}, cfgs...)
	if err != nil {
		return nil, err
	}
	p := &Provider{
		cfg:     cfg,
		records: make(map[channel.Key]Record),
		ready:   make(chan struct{}),
		wake:    make(chan struct{}, 1),
		checkCommits: cfg.Framer.StreamerBufferSize() +
			streamer.BufferSize +
			requestBufferSize,
	}
	p.mu.observedKeys = set.New[channel.Key]()
	return p, nil
}
