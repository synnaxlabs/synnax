// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package history publishes the history changes of channels stored on a Core, and of
// channels whose calculation changed, to the sy_history_change channel.
package history

import (
	"cmp"
	"context"
	"io"
	"maps"
	"slices"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

const channelName = "sy_history_change"

// Config configures the history change publisher.
type Config struct {
	// Framer reports the history changes to publish.
	//
	// [REQUIRED]
	Framer *framer.Service
	// DB holds the calculations, and reports their changes.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Calculation tells the calculations that a commit changed.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// Dependents returns the channels with keys, and the outputs of the calculations
	// that
	// depend on them. It is injectable for testing.
	//
	// [OPTIONAL] - Defaults to Calculation.Dependents.
	Dependents func(
		context.Context, gorp.Snapshot, ...channel.Key,
	) (set.Set[channel.Key], error)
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
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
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
	v.NotNil("db", c.DB)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("signals", c.Signals)
	v.Positive("flush_interval", c.FlushInterval)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.DB = override.Nil(c.DB, other.DB)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.Dependents = override.Nil(c.Dependents, other.Dependents)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.FlushInterval = override.Numeric(c.FlushInterval, other.FlushInterval)
	c.Clock = override.Nil(c.Clock, other.Clock)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Publisher writes the history changes of channels stored on this Core to the
// sy_history_change channel. A new, changed, or deleted calculation changes the whole
// history of its output, and of each calculation that depends on the output. Each
// sample
// is a JSON list of framer.HistoryChange with at most one change per channel.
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
// changes of the Framer and to the changes of calculations. Run publishes them. A
// change before Run starts waits, and Run publishes it after the flush interval. The
// Publisher must be closed after use.
func NewPublisher(ctx context.Context, cfgs ...Config) (*Publisher, error) {
	cfg, err := config.New(DefaultConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	if cfg.Dependents == nil {
		cfg.Dependents = cfg.Calculation.Dependents
	}
	c := &coalescer{
		Observer: observe.New[[]framer.HistoryChange](),
		cfg:      cfg,
		wake:     make(chan struct{}, 1),
	}
	c.mu.changes = make(map[channel.Key]telem.TimeRange)
	c.mu.calculated = make(set.Set[channel.Key])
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
	disconnectStored := cfg.Framer.OnHistoryChange(c.add)
	disconnectCalculations := cfg.DB.Observe().OnChange(c.addCalculations)
	return &Publisher{
		coalescer: c,
		publisher: publisher,
		disconnect: func() {
			disconnectStored()
			disconnectCalculations()
		},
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
	cfg  Config
	wake chan struct{}
	mu   struct {
		changes map[channel.Key]telem.TimeRange
		// calculated holds the outputs of the calculations that changed.
		calculated set.Set[channel.Key]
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
	c.signal()
}

// addCalculations records the output of each calculation that commit changes the values
// of.
func (c *coalescer) addCalculations(_ context.Context, commit gorp.Commit) {
	outputs := c.cfg.Calculation.Recomputed(commit)
	if len(outputs) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mu.calculated.Add(outputs...)
	c.signal()
}

func (c *coalescer) signal() {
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
		timer := c.cfg.Clock.RunAt(
			c.cfg.Clock.Now().Add(c.cfg.FlushInterval.Duration()),
			func() { close(due) },
		)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-due:
		}
		if changes := c.drain(ctx); len(changes) > 0 {
			c.Notify(ctx, changes)
		}
	}
}

// drain returns the changes recorded since the last drain, sorted by channel. When it
// fails to find the calculations that read a changed one, it leaves the changed ones
// for
// the next drain.
func (c *coalescer) drain(ctx context.Context) []framer.HistoryChange {
	ranges, calculated := c.take()
	if len(calculated) > 0 {
		dependents, err := c.dependents(ctx, calculated)
		if err != nil {
			if ctx.Err() == nil {
				c.cfg.L.Error(
					"failed to find the calculations that read a changed calculation",
					zap.Error(err),
				)
			}
			c.mu.Lock()
			c.mu.calculated.Add(calculated.Slice()...)
			c.signal()
			c.mu.Unlock()
		}
		for key := range dependents {
			ranges[key] = telem.TimeRangeMax
		}
	}
	changes := make([]framer.HistoryChange, 0, len(ranges))
	for key, tr := range ranges {
		changes = append(changes, framer.HistoryChange{Key: key, TimeRange: tr})
	}
	slices.SortFunc(changes, func(a, b framer.HistoryChange) int {
		return cmp.Compare(a.Key, b.Key)
	})
	return changes
}

// take returns the recorded changes and clears them.
func (c *coalescer) take() (map[channel.Key]telem.TimeRange, set.Set[channel.Key]) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ranges, calculated := maps.Clone(c.mu.changes), c.mu.calculated
	clear(c.mu.changes)
	c.mu.calculated = make(set.Set[channel.Key])
	// Every pending wake came from a change taken here.
	select {
	case <-c.wake:
	default:
	}
	return ranges, calculated
}

func (c *coalescer) dependents(
	ctx context.Context,
	outputs set.Set[channel.Key],
) (found set.Set[channel.Key], err error) {
	err = c.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		found, err = c.cfg.Dependents(ctx, snap, outputs.Slice()...)
		return err
	})
	return found, err
}
