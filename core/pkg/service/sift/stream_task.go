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
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

// StreamTaskType is the type of a task that streams live data to Sift.
const StreamTaskType = "sift_stream"

// streamKeyPrefix starts the key of the progress status of every stream task.
const streamKeyPrefix = "sift_stream:"

// ProgressStatus is the status that holds how far a stream task has sent data to
// Sift.
type ProgressStatus = status.Status[StreamDetails]

// ProgressKey returns the key of the progress status of the stream task with key.
// Deleting the status while the task is stopped makes it start again from the current
// time.
func ProgressKey(key task.Key) status.Key { return streamKeyPrefix + key.String() }

func validateStreamConfig(c StreamConfig) error {
	v := validate.New()
	v.Ternary("device", c.Device == nil, "the task has no Sift environment")
	v.Ternary("asset", c.Asset == "", "the task has no asset")
	v.Ternary("channels", len(c.Channels) == 0, "the task sends no channels")
	return v.Error()
}

// streamTask sends the live data of its channels to a Sift asset. It catches up on
// the data written while it was stopped, and makes each range with one of its labels
// a Sift run once Sift has the data of the range.
type streamTask struct {
	*driver.Runner
	factoryCfg FactoryConfig
	task       task.Task
	cfg        StreamConfig
	// engine sends the data of the current run. Open sets it, and the Runner never ends
	// a run during Open.
	engine *ingest.Engine
	// progress is the progress of the task, which outlives each run and instance of it.
	progress *progress
}

func newStreamTask(
	factoryCfg FactoryConfig,
	t task.Task,
	cfg StreamConfig,
	p *progress,
) (*streamTask, error) {
	st := &streamTask{factoryCfg: factoryCfg, task: t, cfg: cfg, progress: p}
	var err error
	st.Runner, err = driver.NewRunner(driver.RunnerConfig{
		DB:              factoryCfg.DB,
		Status:          factoryCfg.Status,
		Channel:         factoryCfg.Channel,
		Instrumentation: factoryCfg.Instrumentation,
		Task:            t,
		Open:            st.open,
		EndRun:          func() { st.engine.Stop() },
	})
	if err != nil {
		return nil, err
	}
	return st, nil
}

func (t *streamTask) open(
	ctx context.Context,
) (run func(context.Context) error, err error) {
	// Data written once the task reports that it started must reach Sift.
	start := telem.Now()
	env, err := retrieveEnvironment(ctx, t.factoryCfg, *t.cfg.Device, t.task.Rack)
	if err != nil {
		return nil, err
	}
	p, err := t.progress.open(ctx, t.task, t.cfg.Asset, start)
	if err != nil {
		return nil, err
	}
	conn, err := connect(ctx, t.factoryCfg, env)
	if err != nil {
		return nil, err
	}
	closeConn := func() {
		if err := conn.Close(); err != nil {
			t.factoryCfg.L.Warn("failed to close connection", zap.Error(err))
		}
	}
	h := &health{task: t}
	runs := &runSync{
		task:     t,
		uri:      address(env),
		progress: p,
		health:   h,
		wake:     make(chan struct{}, 1),
		changed:  make(set.Set[ranger.Key]),
		labels:   make(set.Set[label.Key]),
		rejected: make(map[ranger.Key]string),
	}
	saved, behind := p.from()
	e, err := t.newEngine(ctx, conn, runs, start, since(saved, behind, p.fills.All()))
	if err != nil {
		closeConn()
		return nil, err
	}
	runs.engine, t.engine = e, e
	from := make(ingest.Positions)
	for _, key := range e.PositionKeys() {
		from[key] = start
		if pos, ok := saved[key]; ok {
			from[key] = pos
		}
	}
	p.begin(ctx, from)
	return func(ctx context.Context) error {
		defer closeConn()
		if dropped := e.Dropped(); len(dropped) > 0 {
			h.setDropped(ctx, leftOut(dropped))
		}
		return t.stream(ctx, runs, from, behind)
	}, nil
}

// since returns the earliest time that each key has in saved, behind, and fills.
func since(
	saved ingest.Positions,
	behind ingest.ChannelPositions,
	fills []ingest.Fill,
) map[channel.Key]telem.TimeStamp {
	starts := make(map[channel.Key]telem.TimeStamp, len(saved)+len(behind))
	add := func(key channel.Key, t telem.TimeStamp) {
		if s, ok := starts[key]; ok {
			t = min(t, s)
		}
		starts[key] = t
	}
	for key, pos := range saved {
		add(key, pos)
	}
	for key, pos := range behind {
		add(key, pos)
	}
	for _, f := range fills {
		add(f.Channel, f.TimeRange.Start)
	}
	return starts
}

// leftOut returns the description of a status that names each channel an engine left
// out, from the errors of Engine.Dropped.
func leftOut(dropped []error) string {
	reasons := make([]string, len(dropped))
	for i, err := range dropped {
		reasons[i] = err.Error()
	}
	return "Sift did not get these channels: " + strings.Join(reasons, "; ") + "."
}

// newEngine returns the engine that streams the channels of the task to Sift over
// conn from start, and each key of since from its time. Its checkpoints advance the
// progress of runs.
func (t *streamTask) newEngine(
	ctx context.Context,
	conn *grpc.ClientConn,
	runs *runSync,
	start telem.TimeStamp,
	since map[channel.Key]telem.TimeStamp,
) (*ingest.Engine, error) {
	return ingest.New(ctx, ingest.Config{
		DB:                 t.factoryCfg.DB,
		Instrumentation:    t.factoryCfg.Child("stream"),
		Framer:             t.factoryCfg.Framer,
		Channel:            t.factoryCfg.Channel,
		Conn:               conn,
		Asset:              t.cfg.Asset,
		Keys:               t.cfg.Channels,
		Flow:               t.task.Name,
		TimeRange:          telem.TimeRange{Start: start, End: telem.TimeStampMax},
		Since:              since,
		Fills:              t.progress.fills,
		CheckpointInterval: t.factoryCfg.CheckpointInterval,
		Retry:              t.factoryCfg.Retry,
		OnCheckpoint: func(ctx context.Context, cp ingest.Checkpoint) error {
			if runs.progress.advance(ctx, cp) {
				runs.health.setSend(ctx, nil)
			}
			runs.signal()
			return nil
		},
		OnRetry: func(ctx context.Context, err error) { runs.health.setSend(ctx, err) },
		OnRunRetry: func(ctx context.Context, err error) {
			runs.health.setRun(ctx, err.Error())
		},
	})
}

// stream sends the channels of the task to Sift from the positions in from, and syncs
// runs when the task has labels, until the engine stops, ctx ends, or either fails.
func (t *streamTask) stream(
	ctx context.Context,
	runs *runSync,
	from ingest.Positions,
	behind ingest.ChannelPositions,
) error {
	runsCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(t.factoryCfg.Instrumentation),
	)
	defer cancel()
	if len(t.cfg.Labels) > 0 {
		disconnectRanges := t.factoryCfg.Ranger.OnAction(runs.observe)
		defer disconnectRanges()
		disconnectLabels := t.factoryCfg.Label.Actions().OnChange(runs.observeLabel)
		defer disconnectLabels()
		runs.signal()
		runsCtx.Go(func(ctx context.Context) error {
			// The stream cannot go on without its runs, and still confirms what it
			// sent.
			defer runs.engine.Stop()
			return runs.run(ctx)
		}, signal.RecoverWithErrOnPanic())
	}
	err := runs.engine.Stream(ctx, from, behind)
	cancel()
	return errors.Combine(
		errors.Skip(runsCtx.Wait(), context.Canceled),
		errors.Skip(err, context.Canceled),
	)
}

// runSync makes each range with one of the labels of a stream task a Sift run once
// Sift has every sample before the end of the range, and updates the run when the
// range or one of its labels changes.
type runSync struct {
	task     *streamTask
	uri      string
	engine   *ingest.Engine
	progress *taskProgress
	health   *health
	wake     chan struct{}
	// synced is set once a sync succeeds. Until then, every sync checks the run of each
	// ended range, since a range can change while the task is stopped.
	synced bool
	// rejected holds why Sift rejected the run of each range that waits until it
	// changes.
	rejected map[ranger.Key]string
	// labeled holds the ranges that had a task label at the last sync. A range in it
	// that has none now lost its last task label.
	labeled set.Set[ranger.Key]
	mu      sync.Mutex
	// changed holds the ranges that changed since the last sync, and labels holds the
	// labels that changed since then. They are guarded by mu.
	changed set.Set[ranger.Key]
	labels  set.Set[label.Key]
}

func (r *runSync) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *runSync) observe(
	_ context.Context,
	a actions.Scoped[ranger.Key, ranger.Action],
) {
	r.mu.Lock()
	r.changed.Add(a.Key)
	r.mu.Unlock()
	r.signal()
}

func (r *runSync) observeLabel(
	_ context.Context,
	a actions.Scoped[label.Key, label.Action],
) {
	r.mu.Lock()
	r.labels.Add(a.Key)
	r.mu.Unlock()
	r.signal()
}

func (r *runSync) run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.wake:
		}
		err := r.sync(ctx)
		if err == nil || ctx.Err() != nil {
			continue
		}
		// The API key fails every run and every send, so the task stops.
		if st, ok := statusOf(err); ok && denied(st) {
			return failure(r.uri, st.Err())
		}
		r.health.setRun(ctx, err.Error())
	}
}

func (r *runSync) sync(ctx context.Context) (err error) {
	start, sent, since := r.progress.through()
	r.mu.Lock()
	changed, labels := r.changed, r.labels
	r.changed, r.labels = make(set.Set[ranger.Key]), make(set.Set[label.Key])
	r.mu.Unlock()
	defer func() {
		if err != nil {
			r.mu.Lock()
			r.changed.Add(changed.Slice()...)
			r.labels.Add(labels.Slice()...)
			r.mu.Unlock()
		}
	}()
	ranges, labeled, err := r.retrieveLabeled(ctx, changed, labels)
	if err != nil {
		return err
	}
	unlabeled, err := r.retrieveUnlabeled(ctx, labeled)
	if err != nil {
		return err
	}
	r.forgetDeleted(labeled, unlabeled)
	if err := r.putLabeled(ctx, ranges, changed, start, sent, since); err != nil {
		return err
	}
	waiting, err := r.putUnlabeled(ctx, unlabeled, start, sent, since)
	if err != nil {
		return err
	}
	if sent > since {
		r.progress.setRunsThrough(ctx, sent)
	}
	r.synced = true
	labeled.Add(waiting...)
	r.labeled = labeled
	r.health.setRun(ctx, r.firstRejection())
	return nil
}

// retrieveLabeled returns the ranges with a task label and their keys. It adds each
// range with a label in labels to changed, and clears the rejection of each range in
// changed.
func (r *runSync) retrieveLabeled(
	ctx context.Context,
	changed set.Set[ranger.Key],
	labels set.Set[label.Key],
) ([]ranger.Range, set.Set[ranger.Key], error) {
	var ranges []ranger.Range
	if err := r.task.factoryCfg.Ranger.NewRetrieve().
		Where(ranger.MatchLabels(r.task.cfg.Labels...)).
		Entries(&ranges).
		Exec(ctx, r.task.factoryCfg.DB); err != nil {
		return nil, nil, err
	}
	labeled := make(set.Set[ranger.Key], len(ranges))
	for _, rng := range ranges {
		labeled.Add(rng.Key)
		// The names of the labels of a range are the tags of its run.
		if slices.ContainsFunc(rng.Labels, labels.Contains) {
			changed.Add(rng.Key)
		}
	}
	for key := range changed {
		delete(r.rejected, key)
	}
	return ranges, labeled, nil
}

// retrieveUnlabeled returns the ranges that lost their last task label since the last
// sync. Such a range keeps its run, whose tags still change.
func (r *runSync) retrieveUnlabeled(
	ctx context.Context,
	labeled set.Set[ranger.Key],
) ([]ranger.Range, error) {
	var lost []ranger.Key
	for key := range r.labeled {
		if !labeled.Contains(key) {
			lost = append(lost, key)
		}
	}
	if len(lost) == 0 {
		return nil, nil
	}
	var unlabeled []ranger.Range
	if err := r.task.factoryCfg.Ranger.NewRetrieve().
		Where(ranger.MatchKeys(lost...)).
		SkipMissingKeys().
		Entries(&unlabeled).
		Exec(ctx, r.task.factoryCfg.DB); err != nil {
		return nil, err
	}
	return unlabeled, nil
}

// forgetDeleted drops the rejection of each range that is neither labeled nor
// unlabeled, as it was deleted. A range delete dispatches no action, so no change
// clears the rejection.
func (r *runSync) forgetDeleted(
	labeled set.Set[ranger.Key],
	unlabeled []ranger.Range,
) {
	for key := range r.rejected {
		if !labeled.Contains(key) && !slices.ContainsFunc(
			unlabeled,
			func(rng ranger.Range) bool { return rng.Key == key },
		) {
			delete(r.rejected, key)
		}
	}
}

// putLabeled sets the run of each labeled range whose data Sift has.
func (r *runSync) putLabeled(
	ctx context.Context,
	ranges []ranger.Range,
	changed set.Set[ranger.Key],
	start, sent, since telem.TimeStamp,
) error {
	ready := func(rng ranger.Range) bool {
		end := rng.TimeRange.End
		// Sift has every sample before since, also when sent falls behind it after a
		// restart or a catch-up. So a range that ends by since does not wait for sent.
		if end <= since {
			return !r.synced || changed.Contains(rng.Key)
		}
		return end <= sent
	}
	for _, rng := range ranges {
		if _, ok := r.rejected[rng.Key]; ok {
			continue
		}
		// Sift has no data of a range that ends by start, but an edit can move a range
		// with a run there.
		if rng.TimeRange.End <= start {
			if changed.Contains(rng.Key) {
				if err := r.put(ctx, rng, false); err != nil {
					return err
				}
			}
			continue
		}
		if !ready(rng) {
			continue
		}
		if err := r.put(ctx, rng, true); err != nil {
			return err
		}
	}
	return nil
}

// putUnlabeled updates the run of each unlabeled range whose data Sift has. It returns
// the unlabeled ranges whose data Sift does not have yet, or whose update Sift
// rejected. They stay labeled until their run is updated.
func (r *runSync) putUnlabeled(
	ctx context.Context,
	unlabeled []ranger.Range,
	start, sent, since telem.TimeStamp,
) ([]ranger.Key, error) {
	var waiting []ranger.Key
	for _, rng := range unlabeled {
		end := rng.TimeRange.End
		_, rejected := r.rejected[rng.Key]
		if rejected || (end > start && end > since && end > sent) {
			waiting = append(waiting, rng.Key)
			continue
		}
		if err := r.put(ctx, rng, false); err != nil {
			return nil, err
		}
		if _, ok := r.rejected[rng.Key]; ok {
			waiting = append(waiting, rng.Key)
		}
	}
	return waiting, nil
}

// firstRejection returns why Sift rejected the run of the range with the lowest key,
// or an empty string when Sift rejected none.
func (r *runSync) firstRejection() string {
	if len(r.rejected) == 0 {
		return ""
	}
	first := slices.MinFunc(slices.Collect(maps.Keys(r.rejected)), ranger.Key.Compare)
	return r.rejected[first]
}

// put sets the run of rng, or only updates an existing run when create is false. It
// returns nil when Sift rejects the run, which waits in rejected until rng changes.
func (r *runSync) put(ctx context.Context, rng ranger.Range, create bool) error {
	tags, err := rangeTags(ctx, r.task.factoryCfg, rng)
	if err != nil {
		return err
	}
	run := ingest.Run{
		Key:       rng.Key.String(),
		Name:      rng.Name,
		TimeRange: rng.TimeRange,
		Tags:      tags,
	}
	if create {
		_, err = r.engine.SetRun(ctx, run)
	} else {
		_, err = r.engine.UpdateRun(ctx, run)
	}
	if err == nil {
		return nil
	}
	st, ok := statusOf(err)
	if !ok || denied(st) {
		return err
	}
	r.rejected[rng.Key] = fmt.Sprintf(
		"Sift rejected the run of %s: %s. Change the range to try again.",
		rng.Name,
		st.Message(),
	)
	return nil
}

// health reports the problems of a running stream task as its one warning. A failed
// send shows before a failed run, since Sift then gets no data at all.
type health struct {
	task *streamTask
	mu   sync.Mutex
	// send is the error of the last attempt to send data, and is nil once Sift confirms
	// data. It is guarded by mu.
	send error
	// run says why the last sync left a run unset, and is empty when it set each run.
	// It is guarded by mu.
	run string
	// dropped names the channels that the engine left out, and is empty when it left
	// out none. It is guarded by mu.
	dropped string
}

func (h *health) setSend(ctx context.Context, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.send = err
	h.report(ctx)
}

func (h *health) setDropped(ctx context.Context, description string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dropped = description
	h.report(ctx)
}

func (h *health) setRun(ctx context.Context, why string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.run = why
	h.report(ctx)
}

// report writes the warning of the first problem, or clears the warning when there is
// none. h.mu must be held.
func (h *health) report(ctx context.Context) {
	switch {
	case h.send != nil:
		h.task.Report(ctx, "Failed to send data to Sift", h.send)
	case h.dropped != "":
		h.task.Report(ctx, "", driver.Warning{
			Message:     "Left channels out of the Sift stream",
			Description: h.dropped,
		}.Degraded())
	case h.run != "":
		h.task.Report(ctx, "", driver.Warning{
			Message:     "Failed to set Sift run",
			Description: h.run,
		}.Degraded())
	default:
		h.task.Report(ctx, "", nil)
	}
}

// statusOf returns the gRPC status that err wraps.
func statusOf(err error) (*grpcstatus.Status, bool) {
	var gs interface{ GRPCStatus() *grpcstatus.Status }
	if !errors.As(err, &gs) {
		return nil, false
	}
	return gs.GRPCStatus(), true
}

// denied reports whether st rejects the API key rather than one request.
func denied(st *grpcstatus.Status) bool {
	return st.Code() == codes.Unauthenticated || st.Code() == codes.PermissionDenied
}

// rangeTags returns the names of the labels of rng, which become the tags of its Sift
// run.
func rangeTags(
	ctx context.Context,
	cfg FactoryConfig,
	rng ranger.Range,
) ([]string, error) {
	var ls []label.Label
	if len(rng.Labels) > 0 {
		if err := cfg.Label.NewRetrieve().
			Where(label.MatchKeys(rng.Labels...)).
			Entries(&ls).
			Exec(ctx, cfg.DB); err != nil {
			return nil, err
		}
	}
	tags := make([]string, len(ls))
	for i, l := range ls {
		tags[i] = l.Name
	}
	return tags, nil
}
