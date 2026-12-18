// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package history publishes the history changes of channels stored on a Core to the
// sy_history_change channel.
package history

import (
	"cmp"
	"context"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

const channelName = "sy_history_change"

// Config configures the history change publisher.
type Config struct {
	// Framer reports the history changes to publish.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Signals opens the publisher that writes to the sy_history_change channel.
	//
	// [REQUIRED]
	Signals *signals.Provider
	// FlushInterval is how long changes collect before they publish. Changes to one
	// channel within the interval merge into one change that spans them all.
	//
	// [OPTIONAL] - Defaults to 100ms.
	FlushInterval telem.TimeSpan
	// Clock times the flush interval.
	//
	// [OPTIONAL] - Defaults to xtime.Real.
	Clock xtime.Clock
}

var (
	_ config.Config[Config] = Config{}
	// DefaultConfig is the default configuration for NewPublisher.
	DefaultConfig = Config{FlushInterval: 100 * telem.Millisecond, Clock: xtime.Real}
)

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("framer", c.Framer)
	v.NotNil("signals", c.Signals)
	v.Positive("flush_interval", c.FlushInterval)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.FlushInterval = override.Numeric(c.FlushInterval, other.FlushInterval)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Publisher writes the history changes of channels stored on this Core to the
// sy_history_change channel. Each sample is a JSON list of framer.HistoryChange with at
// most one change per channel.
type Publisher struct {
	coalescer  *coalescer
	publisher  io.Closer
	disconnect observe.Disconnect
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

// NewPublisher declares the sy_history_change channel and subscribes to the history
// changes of the Framer. Run publishes them. A change before Run starts waits, and
// Run publishes it after the flush interval. The Publisher must be closed after use.
func NewPublisher(ctx context.Context, cfgs ...Config) (*Publisher, error) {
	cfg, err := config.New(DefaultConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	c := &coalescer{
		Observer: observe.New[[]framer.HistoryChange](),
		wake:     make(chan struct{}, 1),
		interval: cfg.FlushInterval.Duration(),
		clock:    cfg.Clock,
	}
	c.mu.changes = make(map[channel.Key]telem.TimeRange)
	publisher, err := cfg.Signals.PublishJSON(
		ctx,
		signals.JSONPublisherConfig[[]framer.HistoryChange]{
			Observable: c,
			SetName:    channelName,
		},
	)
	if err != nil {
		return nil, err
	}
	return &Publisher{
		coalescer:  c,
		publisher:  publisher,
		disconnect: cfg.Framer.OnHistoryChange(c.add),
	}, nil
}

// Run publishes the history changes until ctx ends or Close is called. Changes that
// wait for the flush interval when Run returns are dropped. A second Run, or a Run
// after Close, returns an error.
func (p *Publisher) Run(ctx context.Context) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if err := p.begin(stop); err != nil {
		return err
	}
	defer p.end()
	p.coalescer.run(ctx)
	return nil
}

// begin marks the Publisher running, and stores stop for Close to call. When it
// returns no error, the caller must call end.
func (p *Publisher) begin(stop context.CancelCauseFunc) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mu.closed {
		return errors.New("run called after close")
	}
	if err := p.guard.Begin(); err != nil {
		return err
	}
	p.mu.stop = stop
	p.mu.running.Add(1)
	return nil
}

func (p *Publisher) end() {
	p.guard.End()
	p.mu.running.Done()
}

// Close stops a running Run and waits for it, then stops publishing. A second Close
// does nothing. Close is safe to call concurrently with Run.
func (p *Publisher) Close() error {
	p.mu.Lock()
	p.mu.closed = true
	if p.mu.stop != nil {
		p.mu.stop(errors.New("history publisher closed"))
	}
	p.mu.Unlock()
	p.mu.running.Wait()
	if first, err := p.guard.Close(); !first || err != nil {
		return err
	}
	p.disconnect()
	return p.publisher.Close()
}

// coalescer merges history changes per channel. add records the change and wakes run,
// which publishes after the flush interval.
type coalescer struct {
	observe.Observer[[]framer.HistoryChange]
	wake     chan struct{}
	interval time.Duration
	clock    xtime.Clock
	mu       struct {
		changes map[channel.Key]telem.TimeRange
		sync.Mutex
	}
}

func (c *coalescer) add(_ context.Context, change framer.HistoryChange) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tr, ok := c.mu.changes[change.Key]
	if ok {
		tr = tr.Union(change.TimeRange)
	} else {
		tr = change.TimeRange
	}
	c.mu.changes[change.Key] = tr
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// run publishes the changes after each flush interval until ctx ends.
func (c *coalescer) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
		}
		due := make(chan struct{})
		timer := c.clock.RunAt(c.clock.Now().Add(c.interval), func() { close(due) })
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-due:
		}
		if changes := c.drain(); len(changes) > 0 {
			c.Notify(ctx, changes)
		}
	}
}

func (c *coalescer) drain() []framer.HistoryChange {
	c.mu.Lock()
	defer c.mu.Unlock()
	changes := make([]framer.HistoryChange, 0, len(c.mu.changes))
	for key, tr := range c.mu.changes {
		changes = append(changes, framer.HistoryChange{Key: key, TimeRange: tr})
	}
	clear(c.mu.changes)
	// Every pending wake came from a change drained here.
	select {
	case <-c.wake:
	default:
	}
	slices.SortFunc(changes, func(a, b framer.HistoryChange) int {
		return cmp.Compare(a.Key, b.Key)
	})
	return changes
}
