// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// fillSaveDelay is how long the factory collects late data before it saves it, so that
// a backlog of many commits makes few status writes.
const fillSaveDelay = time.Second

// progressRegistry holds the progress of each stream task, whether or not the task
// runs, and adds the data that arrives late to it. It is safe for concurrent use.
type progressRegistry struct {
	cfg FactoryConfig
	// dirty signals that a progress has unsaved fills.
	dirty chan struct{}
	mu    sync.RWMutex
	tasks map[task.Key]*progress
	// watchers holds, for each data channel of a task and its index, the progress of
	// each task that sends it.
	watchers map[channel.Key][]*progress
}

// openProgressRegistry returns a registry with the progress of each stored stream task.
// It logs each task whose progress it cannot read, and leaves it to the next start of
// the task.
func openProgressRegistry(
	ctx context.Context,
	cfg FactoryConfig,
) (*progressRegistry, error) {
	r := &progressRegistry{
		cfg:      cfg,
		dirty:    make(chan struct{}, 1),
		tasks:    make(map[task.Key]*progress),
		watchers: make(map[channel.Key][]*progress),
	}
	var tasks []task.Task
	if err := cfg.Task.NewRetrieve().
		Where(task.MatchTypes(StreamTaskType)).
		Entries(&tasks).
		Exec(ctx, cfg.DB); err != nil {
		return nil, err
	}
	for _, t := range tasks {
		if err := r.load(ctx, t); err != nil {
			cfg.L.Warn(
				"failed to read stream progress",
				zap.Stringer("task", t),
				zap.Error(err),
			)
		}
	}
	return r, nil
}

// load adds the saved progress of t. A task without one never started, and owes
// nothing.
func (r *progressRegistry) load(ctx context.Context, t task.Task) error {
	var (
		cfg StreamConfig
		s   ProgressStatus
	)
	err := retrieveProgress(ctx, r.cfg, r.cfg.DB, t.Key, &s)
	if errors.Is(err, query.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := t.Config.Unmarshal(&cfg); err != nil {
		return err
	}
	p, err := r.track(ctx, t.Key, cfg.Channels)
	if err != nil {
		return err
	}
	p.fills.Start(s.Details.Start, fromFills(s.Details.Fills)...)
	return nil
}

// track returns the progress of the task with key, which sends channels from now on. It
// drops the late data of every other channel.
func (r *progressRegistry) track(
	ctx context.Context,
	key task.Key,
	keys channel.Keys,
) (*progress, error) {
	var channels []channel.Channel
	if err := r.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(ctx, r.cfg.DB); err != nil {
		return nil, err
	}
	indexes := make(map[channel.Key]channel.Key, len(channels))
	for _, ch := range channels {
		// An index in the config sends nothing itself.
		if !ch.IsIndex {
			indexes[ch.Key()] = ch.Index()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.tasks[key]
	if !ok {
		p = &progress{cfg: r.cfg, key: key, fills: ingest.NewFills()}
		r.tasks[key] = p
	}
	p.fills.Track(indexes)
	r.unwatchLocked(p)
	for ch, index := range indexes {
		r.watchLocked(ch, p)
		if index != 0 {
			r.watchLocked(index, p)
		}
	}
	return p, nil
}

// watchLocked adds the late data of the channel with key to p. r.mu must be held.
func (r *progressRegistry) watchLocked(key channel.Key, p *progress) {
	if !slices.Contains(r.watchers[key], p) {
		r.watchers[key] = append(r.watchers[key], p)
	}
}

// unwatchLocked stops adding late data to p. r.mu must be held.
func (r *progressRegistry) unwatchLocked(p *progress) {
	for key, watchers := range r.watchers {
		if !slices.Contains(watchers, p) {
			continue
		}
		// A handler can still read the old slice, so this makes a new one.
		rest := slices.DeleteFunc(slices.Clone(watchers), func(w *progress) bool {
			return w == p
		})
		if len(rest) == 0 {
			delete(r.watchers, key)
		} else {
			r.watchers[key] = rest
		}
	}
}

// drop forgets the progress of the task with key.
func (r *progressRegistry) drop(key task.Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.tasks[key]; ok {
		r.unwatchLocked(p)
		delete(r.tasks, key)
	}
}

// onHistoryChange adds a change of stored data to the progress of each task that sends
// the channel. A writer waits for it, so it does no I/O. It does not compare the change
// with the position of a task, which can move past the change at any time: the reader
// of the task leaves out what its position still covers.
func (r *progressRegistry) onHistoryChange(
	_ context.Context,
	c framer.HistoryChange,
) {
	r.mu.RLock()
	watchers := r.watchers[c.Key]
	r.mu.RUnlock()
	for _, p := range watchers {
		if !p.fills.Add(ingest.Fill{Channel: c.Key, TimeRange: c.TimeRange}) {
			continue
		}
		p.unsaved.Store(true)
		select {
		case r.dirty <- struct{}{}:
		default:
		}
	}
}

// follow saves late data within fillSaveDelay of its arrival until ctx ends.
func (r *progressRegistry) follow(ctx context.Context) {
	timer := time.NewTimer(fillSaveDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.dirty:
		}
		timer.Reset(fillSaveDelay)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		r.save(ctx)
	}
}

// save saves the late data of each task that has unsaved late data.
func (r *progressRegistry) save(ctx context.Context) {
	r.mu.RLock()
	tasks := slices.Collect(maps.Values(r.tasks))
	r.mu.RUnlock()
	for _, p := range tasks {
		p.saveFills(ctx)
	}
}

// progress is the progress status of a stream task, which each start of the task and
// the listener for late data share. It is safe for concurrent use.
type progress struct {
	cfg FactoryConfig
	key task.Key
	// fills holds the late data that Sift has not confirmed.
	fills *ingest.Fills
	// unsaved is set while fills can differ from the saved status.
	unsaved atomic.Bool
	mu      sync.Mutex
	// status is the status that the running task saves. It is guarded by mu.
	status ProgressStatus
}

// open reads the progress status of t for a start that sends to asset. A task without
// one starts at start.
func (p *progress) open(
	ctx context.Context,
	t task.Task,
	asset string,
	start telem.TimeStamp,
) (*taskProgress, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var s ProgressStatus
	err := retrieveProgress(ctx, p.cfg, p.cfg.DB, p.key, &s)
	switch {
	case errors.Is(err, query.ErrNotFound):
		s = ProgressStatus{
			Key:     ProgressKey(p.key),
			Name:    t.Name,
			Variant: status.VariantInfo,
			Details: StreamDetails{Start: start, RunsThrough: start},
		}
		p.fills.Start(start)
	case err != nil:
		return nil, err
	case !p.fills.Started():
		p.fills.Start(s.Details.Start, fromFills(s.Details.Fills)...)
	}
	p.status = s
	return &taskProgress{progress: p, task: t, asset: asset}, nil
}

// saveFills saves the late data into the stored status, if it is unsaved. It never
// creates the status, as a user can delete it to start again from the current time.
func (p *progress) saveFills(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.unsaved.Swap(false) {
		return
	}
	if err := p.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var s ProgressStatus
		err := retrieveProgress(ctx, p.cfg, tx, p.key, &s)
		if errors.Is(err, query.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		s.Details.Fills = toFills(p.fills.All())
		return p.cfg.Status.NewWriter(tx).Set(ctx, &s)
	}); err != nil {
		p.unsaved.Store(true)
		p.cfg.L.Error(
			"failed to save the late data of a stream",
			zap.Stringer("task", p.key),
			zap.Error(err),
		)
	}
}

// taskProgress is the progress of one start of a stream task. It is safe for concurrent
// use.
type taskProgress struct {
	*progress
	task  task.Task
	asset string
	// sent is the time before which Sift has every sample of the task, except its late
	// data. It is guarded by mu.
	sent telem.TimeStamp
	// samples counts the values Sift confirmed since the task started. It is guarded by
	// mu.
	samples uint64
}

// from returns the saved positions of the task, and the channels that are behind them.
func (p *taskProgress) from() (ingest.Positions, ingest.ChannelPositions) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := p.status.Details
	return fromPositions(d.Positions), fromChannelPositions(d.Behind)
}

// through returns the time the task started to send from, the time before which Sift
// has every sample of the task, and the time before which every labeled range that
// ended has a run.
func (p *taskProgress) through() (start, sent, runs telem.TimeStamp) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status.Details.Start, p.sent, p.status.Details.RunsThrough
}

// begin saves the positions the task starts from, so that a restart before the first
// checkpoint starts there too.
func (p *taskProgress) begin(ctx context.Context, from ingest.Positions) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status.Details.Positions = toPositions(from)
	p.sent = slices.Min(slices.Collect(maps.Values(from)))
	p.write(ctx)
}

// advance saves cp, and reports whether Sift confirmed more of the task than the saved
// progress showed.
func (p *taskProgress) advance(ctx context.Context, cp ingest.Checkpoint) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	positions := toPositions(cp.Positions)
	confirmed := cp.Samples > 0 || cp.Through > p.sent ||
		!slices.Equal(positions, p.status.Details.Positions)
	p.status.Details.Positions = positions
	p.status.Details.Behind = toChannelPositions(cp.Behind)
	p.sent = cp.Through
	p.samples += cp.Samples
	p.write(ctx)
	return confirmed
}

func (p *taskProgress) setRunsThrough(ctx context.Context, ts telem.TimeStamp) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status.Details.RunsThrough = ts
	p.write(ctx)
}

func toChannelPositions(p ingest.ChannelPositions) []ChannelPosition {
	positions := make([]ChannelPosition, 0, len(p))
	for ch, t := range p {
		positions = append(positions, ChannelPosition{Channel: ch, Time: t})
	}
	slices.SortFunc(positions, func(a, b ChannelPosition) int {
		return cmp.Compare(a.Channel, b.Channel)
	})
	return positions
}

func fromChannelPositions(positions []ChannelPosition) ingest.ChannelPositions {
	p := make(ingest.ChannelPositions, len(positions))
	for _, pos := range positions {
		p[pos.Channel] = pos.Time
	}
	return p
}

// write saves the status under the name of the task, unless the task was deleted. p.mu
// must be held.
func (p *taskProgress) write(ctx context.Context) {
	// A notice during the write sets unsaved again.
	p.unsaved.Store(false)
	p.status.Details.Fills = toFills(p.fills.All())
	p.status.Message = "Sent to Sift"
	p.status.Description = fmt.Sprintf(
		"Sent %s to asset %s since the task started.",
		sampleCount(p.samples),
		p.asset,
	)
	p.status.Time = telem.Now()
	if err := p.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		// Transactions run one at a time, so no delete of the task lands between the
		// check and the set. The factory deletes a status saved before the delete.
		var t task.Task
		err := p.cfg.Task.NewRetrieve().
			Where(task.MatchKeys(p.task.Key)).
			Entry(&t).
			Exec(ctx, tx)
		if errors.Is(err, query.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		p.status.Name = t.Name
		return p.cfg.Status.NewWriter(tx).Set(ctx, &p.status)
	}); err != nil {
		p.unsaved.Store(true)
		p.cfg.L.Error(
			"failed to save stream progress",
			zap.Stringer("task", p.task),
			zap.Error(err),
		)
	}
}

// retrieveProgress reads the progress status of the stream task with key into s. It
// returns query.ErrNotFound when the task has none.
func retrieveProgress(
	ctx context.Context,
	cfg FactoryConfig,
	tx gorp.Tx,
	key task.Key,
	s *ProgressStatus,
) error {
	return cfg.Status.NewRetrieve[StreamDetails]().
		Where(status.MatchKeys[StreamDetails](ProgressKey(key))).
		Entry(s).
		Exec(ctx, tx)
}

func toFills(fills []ingest.Fill) []Fill {
	stored := make([]Fill, len(fills))
	for i, f := range fills {
		stored[i] = Fill{Channel: f.Channel, TimeRange: f.TimeRange}
	}
	return stored
}

func fromFills(stored []Fill) []ingest.Fill {
	fills := make([]ingest.Fill, len(stored))
	for i, f := range stored {
		fills[i] = ingest.Fill{Channel: f.Channel, TimeRange: f.TimeRange}
	}
	return fills
}
