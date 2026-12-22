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
	"strings"
	"sync"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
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
}

func newStreamTask(
	factoryCfg FactoryConfig,
	t task.Task,
	cfg StreamConfig,
) (*streamTask, error) {
	st := &streamTask{factoryCfg: factoryCfg, task: t, cfg: cfg}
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
	p, err := t.loadProgress(ctx, start)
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
	e, err := t.newEngine(ctx, conn, runs, earliest(start, saved, behind))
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

// earliest returns the time range from the earliest of start and each position in
// saved and behind, to the end of time.
func earliest(
	start telem.TimeStamp,
	saved ingest.Positions,
	behind ingest.ChannelPositions,
) telem.TimeRange {
	tr := telem.TimeRange{Start: start, End: telem.TimeStampMax}
	for _, pos := range saved {
		tr.Start = min(tr.Start, pos)
	}
	for _, pos := range behind {
		tr.Start = min(tr.Start, pos)
	}
	return tr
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
// conn. Its checkpoints advance the progress of runs.
func (t *streamTask) newEngine(
	ctx context.Context,
	conn *grpc.ClientConn,
	runs *runSync,
	tr telem.TimeRange,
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
		TimeRange:          tr,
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

// loadProgress reads the progress status of the task. A task without one starts at
// start.
func (t *streamTask) loadProgress(
	ctx context.Context,
	start telem.TimeStamp,
) (*progress, error) {
	p := &progress{cfg: t.factoryCfg, task: t.task, asset: t.cfg.Asset}
	err := t.factoryCfg.Status.NewRetrieve[StreamDetails]().
		Where(status.MatchKeys[StreamDetails](ProgressKey(t.task.Key))).
		Entry(&p.status).
		Exec(ctx, t.factoryCfg.DB)
	switch {
	case errors.Is(err, query.ErrNotFound):
		p.status = ProgressStatus{
			Key:     ProgressKey(t.task.Key),
			Name:    t.task.Name,
			Variant: status.VariantInfo,
			Details: StreamDetails{Start: start, RunsThrough: start},
		}
	case err != nil:
		return nil, err
	}
	return p, nil
}

// progress is the progress status of a stream task. It is safe for concurrent use.
type progress struct {
	cfg   FactoryConfig
	task  task.Task
	asset string
	mu    sync.Mutex
	// status, sent, and samples are guarded by mu.
	status ProgressStatus
	// sent is the time before which Sift has every sample of the task.
	sent telem.TimeStamp
	// samples counts the values Sift confirmed since the task started.
	samples uint64
}

// from returns the saved positions of the task, and the channels that are behind them.
func (p *progress) from() (ingest.Positions, ingest.ChannelPositions) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := p.status.Details
	return fromPositions(d.Positions), fromChannelPositions(d.Behind)
}

// through returns the time the task started to send from, the time before which Sift
// has every sample of the task, and the time before which every labeled range that
// ended has a run.
func (p *progress) through() (start, sent, runs telem.TimeStamp) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status.Details.Start, p.sent, p.status.Details.RunsThrough
}

// begin saves the positions the task starts from, so that a restart before the first
// checkpoint starts there too.
func (p *progress) begin(ctx context.Context, from ingest.Positions) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status.Details.Positions = toPositions(from)
	p.sent = slices.Min(slices.Collect(maps.Values(from)))
	p.write(ctx)
}

// advance saves cp, and reports whether Sift confirmed more of the task than the saved
// progress showed.
func (p *progress) advance(ctx context.Context, cp ingest.Checkpoint) bool {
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

func (p *progress) setRunsThrough(ctx context.Context, ts telem.TimeStamp) {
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
func (p *progress) write(ctx context.Context) {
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
		p.cfg.L.Error(
			"failed to save stream progress",
			zap.Stringer("task", p.task),
			zap.Error(err),
		)
	}
}

// runSync makes each range with one of the labels of a stream task a Sift run once
// Sift has every sample before the end of the range, and updates the run when the
// range or one of its labels changes.
type runSync struct {
	task     *streamTask
	uri      string
	engine   *ingest.Engine
	progress *progress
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
