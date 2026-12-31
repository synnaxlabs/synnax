// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package history publishes the history changes of channels stored on a Core, and of
// the calculations that depend on a changed calculation or stored channel, to the
// sy_history_change channel.
package history

import (
	"cmp"
	"context"
	"io"
	"maps"
	"slices"
	"sync"
	"time"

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

// dependentsInterval is the least time between two changes to a calculation that come
// from its stored inputs. A backfill changes them all the time, and each change to the
// calculation makes its open plots read again.
const dependentsInterval = telem.Second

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
	// Calculation tells the calculations that a commit changed and their dependents.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// Channel reports the changes of the units of channels.
	//
	// [REQUIRED]
	Channel *channel.Service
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
	v.NotNil("channel", c.Channel)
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
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.FlushInterval = override.Numeric(c.FlushInterval, other.FlushInterval)
	c.Clock = override.Nil(c.Clock, other.Clock)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Publisher writes the history changes of channels stored on this Core to the
// sy_history_change channel. A new, changed, or deleted calculation changes the whole
// history of its output, and of each calculation that depends on the output. A change
// to a stored channel also changes the calculations that depend on it. A new unit of a
// channel, or a new label of one, changes its whole history, since a reader then gets
// other numbers. Such changes to one calculation collect, and publish at most once per
// second. Each sample is a JSON list of framer.HistoryChange with at most one change
// per channel.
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
// changes of the Framer, to the changes of calculations, and to those of units. Run
// publishes them. A change before Run starts waits, and Run publishes it after the
// flush interval. The Publisher must be closed after use.
func NewPublisher(ctx context.Context, cfgs ...Config) (*Publisher, error) {
	cfg, err := config.New(DefaultConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	c := &coalescer{
		Observer: observe.New[[]framer.HistoryChange](),
		cfg:      cfg,
		wake:     make(chan struct{}, 1),
		changed:  make(map[channel.Key]telem.TimeRange),
		waiting:  make(map[channel.Key]telem.TimeRange),
		due:      make(map[channel.Key]time.Time),
	}
	c.mu.changes = make(map[channel.Key]telem.TimeRange)
	c.mu.calculated = make(set.Set[channel.Key])
	c.mu.units = make(set.Set[channel.Key])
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
	disconnectUnits := cfg.DB.Observe().OnChange(c.addUnits)
	disconnect := func() {
		disconnectStored()
		disconnectCalculations()
		disconnectUnits()
	}
	return &Publisher{
		coalescer:  c,
		publisher:  publisher,
		disconnect: disconnect,
	}, nil
}

// Run publishes the history changes until ctx ends or Close is called, and then the
// changes that still wait. A second Run, or a Run after Close, returns an error.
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
		// units holds the channels whose unit changed.
		units set.Set[channel.Key]
		sync.Mutex
	}
	// changed holds the changes to stored channels whose dependents are not found yet.
	// Only run uses it, waiting, and due.
	changed map[channel.Key]telem.TimeRange
	// waiting holds the changes to dependents that must still publish.
	waiting map[channel.Key]telem.TimeRange
	// due holds the earliest time of the next publish of each dependent that published
	// within the last dependentsInterval.
	due map[channel.Key]time.Time
}

func (c *coalescer) add(_ context.Context, change framer.HistoryChange) {
	c.mu.Lock()
	defer c.mu.Unlock()
	merge(c.mu.changes, change.Key, change.TimeRange)
	if change.UnitChanged {
		c.mu.units.Add(change.Key)
	}
	c.signal()
}

// merge makes the range of key in ranges span tr too.
func merge(
	ranges map[channel.Key]telem.TimeRange,
	key channel.Key,
	tr telem.TimeRange,
) {
	if old, ok := ranges[key]; ok {
		tr = tr.Union(old)
	}
	ranges[key] = tr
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

// addUnits records the whole history of each channel that commit changes a unit of.
func (c *coalescer) addUnits(ctx context.Context, commit gorp.Commit) {
	for _, batch := range c.cfg.Channel.Actions().Of(commit) {
		if slices.ContainsFunc(batch.Actions, func(a channel.Action) bool {
			return a.SetUnit != nil || a.LabelUnit != nil || a.MirrorUnits != nil
		}) {
			c.add(ctx, framer.HistoryChange{
				Key:         batch.Key,
				TimeRange:   telem.TimeRangeMax,
				UnitChanged: true,
			})
		}
	}
}

func (c *coalescer) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// run publishes the changes after each flush interval until ctx ends, and then the
// changes that still wait.
func (c *coalescer) run(ctx context.Context) {
	for c.wait(ctx) {
		c.flush(ctx, false)
	}
	c.flush(context.WithoutCancel(ctx), true)
}

// wait waits for a change, or until a waiting dependent is due, and then for the flush
// interval. It returns false when ctx ends.
func (c *coalescer) wait(ctx context.Context) bool {
	stop := func() bool { return false }
	if len(c.waiting) > 0 {
		var first time.Time
		for key := range c.waiting {
			if due := c.due[key]; first.IsZero() || due.Before(first) {
				first = due
			}
		}
		stop = c.cfg.Clock.RunAt(first, c.signal).Stop
	}
	select {
	case <-ctx.Done():
		stop()
		return false
	case <-c.wake:
		stop()
	}
	due := make(chan struct{})
	timer := c.cfg.Clock.RunAt(
		c.cfg.Clock.Now().Add(c.cfg.FlushInterval.Duration()),
		func() { close(due) },
	)
	select {
	case <-ctx.Done():
		timer.Stop()
		return false
	case <-due:
		return true
	}
}

// flush publishes the changes recorded since the last flush, sorted by channel, and the
// changes to dependents that are due, or all of them when it is the last flush. When it
// fails to find dependents, it keeps the changes they come from for the next flush.
func (c *coalescer) flush(ctx context.Context, last bool) {
	ranges, calculated, units := c.take()
	for key, tr := range ranges {
		merge(c.changed, key, tr)
	}
	edited := make(map[channel.Key]telem.TimeRange, len(calculated))
	for key := range calculated {
		edited[key] = telem.TimeRangeMax
	}
	if dependents, ok := c.dependents(ctx, edited); ok {
		maps.Copy(ranges, edited)
		maps.Copy(ranges, dependents)
	} else {
		c.mu.Lock()
		c.mu.calculated.Add(calculated.Slice()...)
		c.mu.Unlock()
	}
	if dependents, ok := c.dependents(ctx, c.changed); ok {
		clear(c.changed)
		for key, tr := range dependents {
			merge(c.waiting, key, tr)
		}
	}
	now := c.cfg.Clock.Now()
	maps.DeleteFunc(c.due, func(_ channel.Key, due time.Time) bool {
		return !now.Before(due)
	})
	for key, tr := range c.waiting {
		if _, early := c.due[key]; early && !last {
			continue
		}
		merge(ranges, key, tr)
		delete(c.waiting, key)
		c.due[key] = now.Add(dependentsInterval.Duration())
	}
	if len(ranges) == 0 {
		return
	}
	changes := make([]framer.HistoryChange, 0, len(ranges))
	for key, tr := range ranges {
		changes = append(changes, framer.HistoryChange{
			Key: key, TimeRange: tr, UnitChanged: units.Contains(key),
		})
	}
	slices.SortFunc(changes, func(a, b framer.HistoryChange) int {
		return cmp.Compare(a.Key, b.Key)
	})
	c.Notify(ctx, changes)
}

// take returns the recorded changes, the outputs of the calculations that changed, and
// the channels whose unit changed, and clears them.
func (c *coalescer) take() (
	ranges map[channel.Key]telem.TimeRange,
	calculated, units set.Set[channel.Key],
) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ranges, calculated, units = maps.Clone(c.mu.changes), c.mu.calculated, c.mu.units
	clear(c.mu.changes)
	c.mu.calculated = make(set.Set[channel.Key])
	c.mu.units = make(set.Set[channel.Key])
	// Every pending wake came from a change taken here.
	select {
	case <-c.wake:
	default:
	}
	return ranges, calculated, units
}

// dependents returns the calculations that depend on the channels in changed. When it
// fails, it logs the error, wakes run to try again, and returns false.
func (c *coalescer) dependents(
	ctx context.Context,
	changed map[channel.Key]telem.TimeRange,
) (found map[channel.Key]telem.TimeRange, ok bool) {
	if len(changed) == 0 {
		return nil, true
	}
	err := c.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		found, err = c.cfg.Calculation.Dependents(ctx, snap, changed, c.stampAfter)
		return err
	})
	if err == nil {
		return found, true
	}
	if ctx.Err() == nil {
		c.cfg.L.Error(
			"failed to find the calculations that depend on a changed channel",
			zap.Error(err),
		)
	}
	c.signal()
	return nil, false
}
