// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package runtime copies the stored samples of channels of this Core to the Core at the
// other end of a link.
package runtime

import (
	"context"
	"slices"
	"sync"
	"time"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/remote"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// updateInterval is the shortest time between two looks at the policies.
const updateInterval = time.Second

// Config is the configuration of a Runtime.
type Config struct {
	alamos.Instrumentation
	// DB stores what this Core knows of each copy.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status shows the progress of each copy.
	//
	// [REQUIRED]
	Status *status.Service
	// Replication holds the policies and the destinations.
	//
	// [REQUIRED]
	Replication *replication.Service
	// Link logs in to the other Cores.
	//
	// [REQUIRED]
	Link *link.Service
	// ClusterKey is the cluster key of this Core.
	//
	// [REQUIRED]
	ClusterKey uuid.UUID
	// Project holds the names of projects, by which copies find theirs.
	//
	// [REQUIRED]
	Project *project.Service
	// Group tells when the folder of a channel changes.
	//
	// [REQUIRED]
	Group *group.Service
	// Channel holds the channels to copy.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Framer reads the samples to copy.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Range holds the ranges to copy.
	//
	// [REQUIRED]
	Range *ranger.Service
	// Pair holds the metadata of the ranges.
	//
	// [REQUIRED]
	Pair *metadata.Service
	// Label holds the labels of the ranges.
	//
	// [REQUIRED]
	Label *label.Service
	// Color holds the named colors of the ranges and the labels.
	//
	// [REQUIRED]
	Color *color.Service
	// SaveInterval is how often a worker that copies saves its progress.
	//
	// [OPTIONAL] - Defaults to 10 s.
	SaveInterval telem.TimeSpan
	// FollowInterval is how often a worker takes over what changed in the policies and
	// in the channels that they cover.
	//
	// [OPTIONAL] - Defaults to 5 s.
	FollowInterval telem.TimeSpan
	// Retry is the wait between two attempts to reach the other Core. Each field that
	// it leaves zero keeps the value of engine.DefaultConfig.
	//
	// [OPTIONAL]
	Retry breaker.Config
}

var (
	_ config.Config[Config] = Config{}

	defaultConfig = Config{
		SaveInterval: 10 * telem.Second, FollowInterval: 5 * telem.Second,
	}
)

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Replication = override.Nil(c.Replication, other.Replication)
	c.Link = override.Nil(c.Link, other.Link)
	c.ClusterKey = override.UUID(c.ClusterKey, other.ClusterKey)
	c.Project = override.Nil(c.Project, other.Project)
	c.Group = override.Nil(c.Group, other.Group)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Range = override.Nil(c.Range, other.Range)
	c.Pair = override.Nil(c.Pair, other.Pair)
	c.Label = override.Nil(c.Label, other.Label)
	c.Color = override.Nil(c.Color, other.Color)
	c.SaveInterval = override.Numeric(c.SaveInterval, other.SaveInterval)
	c.FollowInterval = override.Numeric(c.FollowInterval, other.FollowInterval)
	c.Retry = c.Retry.Override(other.Retry)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("replication", c.Replication)
	v.NotNil("link", c.Link)
	v.Ternary("cluster_key", c.ClusterKey == uuid.Nil(), "must be set")
	v.NotNil("project", c.Project)
	v.NotNil("group", c.Group)
	v.NotNil("channel", c.Channel)
	v.NotNil("framer", c.Framer)
	v.NotNil("range", c.Range)
	v.NotNil("pair", c.Pair)
	v.NotNil("label", c.Label)
	v.NotNil("color", c.Color)
	v.Positive("save_interval", c.SaveInterval)
	v.Positive("follow_interval", c.FollowInterval)
	return v.Error()
}

// Runtime copies the channels of this Core to its linked Cores, as the replication
// policies say. It has one worker for each link with a policy. From open to close it
// also adds the samples that storage gets late, and the deletes, to what each other
// Core still misses, also while its link is down. It is safe for concurrent use.
type Runtime struct {
	cfg      Config
	progress *registry
	ranges   *ranges.Registry
	// disconnects end the calls for changes of samples and of records.
	disconnects []observe.Disconnect
	// changed holds a value while a link or a policy changed and Run has not looked.
	changed chan struct{}
	guard   lifetime.Guard
	// workersMu makes one change of the workers at a time. A holder can take mu, never
	// the reverse.
	workersMu sync.Mutex
	mu        sync.Mutex
	// workers holds the worker of each link that copies or reads back.
	workers map[link.Key]*worker
	// stop ends the ctx of a running Run.
	stop context.CancelCauseFunc
	// running counts the Run that Close waits for.
	running sync.WaitGroup
	closed  bool
}

// Open opens a Runtime. Open it before anything writes samples, so that it misses no
// change. The caller must Close it.
func Open(ctx context.Context, cfgs ...Config) (*Runtime, error) {
	cfg, err := config.New(defaultConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	r := &Runtime{
		cfg:     cfg,
		changed: make(chan struct{}, 1),
		workers: make(map[link.Key]*worker),
	}
	if r.ranges, err = ranges.Open(ctx, ranges.Config{
		Instrumentation: cfg.Instrumentation,
		DB:              cfg.DB,
		Link:            cfg.Link,
		Range:           cfg.Range,
		Pair:            cfg.Pair,
		Label:           cfg.Label,
		Color:           cfg.Color,
		ClusterKey:      cfg.ClusterKey,
		Retry:           cfg.Retry,
	}); err != nil {
		return nil, err
	}
	if r.progress, err = openRegistry(ctx, cfg, r.ranges); err != nil {
		return nil, errors.Combine(err, r.ranges.Close())
	}
	r.disconnects = []observe.Disconnect{
		cfg.DB.Observe().OnChange(r.onCommit),
		cfg.Link.Connected().OnChange(r.onConnected),
	}
	// Commits come before deletes: onCommit then sees each commit that can follow a
	// delete, and the snapshot reads each one that it missed.
	if err = cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		r.progress.deliver(gorp.SeqOf(snap), false)
		return nil
	}); err != nil {
		return nil, errors.Combine(err, r.Close())
	}
	r.disconnects = append(
		r.disconnects, cfg.Framer.OnHistoryChange(r.progress.onHistoryChange),
	)
	return r, nil
}

// onCommit makes Run and the workers look again after a change of what they copy. It
// runs in the commit, so it only looks at what changed.
func (r *Runtime) onCommit(ctx context.Context, c gorp.Commit) {
	r.progress.onCommit(ctx, c)
	if !r.cfg.changesCopies(c) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.workers {
		w.changed.Store(true)
	}
	r.look()
}

// onConnected makes the worker of the link with key, which came up, try again now.
func (r *Runtime) onConnected(_ context.Context, key link.Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w, ok := r.workers[key]; ok {
		w.cameUp.Store(true)
		w.waker.wake()
	}
}

// changesCopies reports whether c changed a record that decides what is copied, or
// where to.
func (c Config) changesCopies(commit gorp.Commit) bool {
	if c.changesPolicies(commit) {
		return true
	}
	for range c.Link.Changes(commit) {
		return true
	}
	for range c.Channel.Changes(commit) {
		return true
	}
	for range c.Group.Changes(commit) {
		return true
	}
	for range c.Project.Changes(commit) {
		return true
	}
	return false
}

// changesCoverage reports whether commit can change which stored channels the policies
// cover: it changed a policy, or a channel or a folder that it did not create. Both can
// move, and the name of a channel decides whether it is a metric.
func (c Config) changesCoverage(commit gorp.Commit) bool {
	return c.changesPolicies(commit) ||
		slices.ContainsFunc(commit.Changes, func(ch gorp.Change) bool {
			return ch.Kind == gorp.ChangeUpdate &&
				(ch.Record.Table == string(resource.TypeChannel) ||
					ch.Record.Table == string(resource.TypeGroup))
		})
}

// changesPolicies reports whether c changed a rule or a destination.
func (c Config) changesPolicies(commit gorp.Commit) bool {
	for range c.Replication.Changes(commit) {
		return true
	}
	for range c.Replication.DestinationChanges(commit) {
		return true
	}
	return false
}

// look makes Run open and close workers.
func (r *Runtime) look() {
	select {
	case r.changed <- struct{}{}:
	default:
	}
}

// Run copies until ctx ends or Close is called. A second Run, or a Run after Close,
// returns an error.
func (r *Runtime) Run(ctx context.Context) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return errors.New("run called after close")
	}
	if err := r.guard.Begin(); err != nil {
		r.mu.Unlock()
		return err
	}
	r.stop = stop
	r.running.Add(1)
	r.mu.Unlock()
	defer r.running.Done()
	defer r.guard.End()
	sCtx, cancel := signal.WithCancel(
		ctx, signal.WithInstrumentation(r.cfg.Instrumentation),
	)
	defer cancel()
	sCtx.Go(func(ctx context.Context) error {
		r.progress.follow(ctx)
		return nil
	}, signal.RecoverWithErrOnPanic())
	r.look()
	sCtx.Go(r.keepWorkers, signal.CancelOnFail(), signal.RecoverWithErrOnPanic())
	return errors.Skip(sCtx.Wait(), context.Canceled)
}

// keepWorkers keeps one worker open for each link that needs one, until ctx ends.
func (r *Runtime) keepWorkers(ctx context.Context) error {
	defer r.closeWorkers(make(set.Set[link.Key]))
	if err := r.endStatuses(ctx); err != nil && ctx.Err() == nil {
		r.cfg.L.Error("failed to delete the statuses of old copies", zap.Error(err))
	}
	retry := time.NewTicker(r.cfg.FollowInterval.Duration())
	defer retry.Stop()
	failed := false
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.changed:
		case <-retry.C:
			if !failed {
				continue
			}
		}
		err := r.updateWorkers(ctx)
		if failed = err != nil; failed && ctx.Err() == nil {
			r.cfg.L.Error("failed to read the replication policies", zap.Error(err))
		}
		// Many commits in a row, as of an import, cost one update for each interval.
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(updateInterval):
		}
	}
}

// endStatuses deletes the status of each link that has no policy and no read-back, or
// makes it say what the last read-back missed. A Core that stops right after the last
// policy went leaves one.
func (r *Runtime) endStatuses(ctx context.Context) error {
	keep, err := r.links(ctx)
	if err != nil {
		return err
	}
	var stored []link.Link
	if err = r.cfg.Link.NewRetrieve().Entries(&stored).Exec(ctx, r.cfg.DB); err != nil {
		return err
	}
	for _, l := range stored {
		if !keep.Contains(l.Key) {
			newReporter(r.cfg, l.Key, r.progress).end()
		}
	}
	return nil
}

// updateWorkers closes the workers that no link needs, and opens the missing ones.
func (r *Runtime) updateWorkers(ctx context.Context) error {
	r.workersMu.Lock()
	defer r.workersMu.Unlock()
	links, err := r.links(ctx)
	if err != nil {
		return err
	}
	for _, w := range r.closeWorkers(links) {
		w.reporter.end()
	}
	r.openWorkers(ctx, links)
	return r.cover(ctx)
}

// cover tells each progress the policies of its link, also while the link is down: they
// decide which deletes here cross.
func (r *Runtime) cover(ctx context.Context) (err error) {
	for _, p := range r.progress.all() {
		// A placement takes a snapshot, in which nothing can wait for a progress.
		from, readErr := r.cfg.newPlacement(ctx, p.linkKey())
		if errors.Is(readErr, query.ErrNotFound) {
			// The progress has no link, or the link is gone since the last save.
			continue
		}
		if readErr != nil {
			err = errors.Combine(err, readErr)
			continue
		}
		p.cover(from)
	}
	return err
}

// closeWorker closes the worker of the link with key and returns it, or false when
// there is none. r.workersMu must be held.
func (r *Runtime) closeWorker(key link.Key) (*worker, bool) {
	r.mu.Lock()
	w, ok := r.workers[key]
	delete(r.workers, key)
	r.mu.Unlock()
	if ok {
		w.close()
	}
	return w, ok
}

// links returns the links with a policy, and those that read samples back.
func (r *Runtime) links(ctx context.Context) (set.Set[link.Key], error) {
	links, err := r.ruled(ctx)
	if err != nil {
		return nil, err
	}
	var asked []link.Key
	for _, p := range r.progress.all() {
		if key, ok := p.asksBack(); ok {
			asked = append(asked, key)
		}
	}
	// A link can be gone since the last save of its progress.
	var stored []link.Link
	if err = r.cfg.Link.NewRetrieve().
		Where(link.MatchKeys(asked...)).
		SkipMissingKeys().
		Entries(&stored).
		Exec(ctx, r.cfg.DB); err != nil {
		return nil, err
	}
	for _, l := range stored {
		links.Add(l.Key)
	}
	return links, nil
}

// ruled returns the links with a policy.
func (r *Runtime) ruled(ctx context.Context) (set.Set[link.Key], error) {
	var rules []replication.Rule
	if err := r.cfg.Replication.NewRetrieve().
		Entries(&rules).
		Exec(ctx, r.cfg.DB); err != nil {
		return nil, err
	}
	return set.New(lo.Map(rules, func(rule replication.Rule, _ int) link.Key {
		return rule.Link
	})...), nil
}

// closeWorkers closes each worker whose link is not in keep, and returns them.
func (r *Runtime) closeWorkers(keep set.Set[link.Key]) map[link.Key]*worker {
	r.mu.Lock()
	ended := lo.PickBy(r.workers, func(key link.Key, _ *worker) bool {
		return !keep.Contains(key)
	})
	for key := range ended {
		delete(r.workers, key)
	}
	r.mu.Unlock()
	for _, w := range ended {
		w.close()
		r.cfg.L.Debug("closed the worker of a link", zap.Stringer("link", w.link))
	}
	return ended
}

// openWorkers opens a worker for each of links without one.
func (r *Runtime) openWorkers(ctx context.Context, links set.Set[link.Key]) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key := range links {
		if _, ok := r.workers[key]; !ok {
			r.cfg.L.Debug("opens the worker of a link", zap.Stringer("link", key))
			r.workers[key] = openWorker(ctx, r.cfg, key, r.progress, r.ranges, r.look)
		}
	}
}

// ReadBack brings back the samples in tr that the Core at the other end of the link
// with key holds and this Core does not, also without a policy. It takes each copy
// there of a channel of this Core, and goes on after a restart. A nil tr is all time.
// Without incomplete it leaves out each copy that a policy ever gave less than every
// sample, also when it holds all of them now. It takes the place of a read-back that
// still works. It returns an error that wraps link.ErrDown when this Core has copied
// nothing over the link yet and the link is down, and validate.ErrValidation when tr is
// empty, when the link leads back to this Core, or when another link copies to the same
// Core.
func (r *Runtime) ReadBack(
	ctx context.Context,
	key link.Key,
	tr *telem.TimeRange,
	incomplete bool,
) error {
	if tr == nil {
		tr = new(telem.TimeRangeMax)
	}
	if tr.Start >= tr.End {
		return validate.PathedError(
			errors.Wrap(validate.ErrValidation, "must end after its start"),
			"time_range",
		)
	}
	p, ok := r.progress.of(key)
	if !ok {
		var err error
		if p, err = r.meet(ctx, key); err != nil {
			return refusal(err)
		}
	}
	p.askBack(&ReadBack{TimeRange: *tr, Incomplete: incomplete})
	p.save(ctx)
	r.wakeWorker(key)
	return nil
}

// StopReadBack ends the read-back over the link with key, if any, and forgets what the
// last one missed. The samples that came back stay.
func (r *Runtime) StopReadBack(ctx context.Context, key link.Key) {
	p, ok := r.progress.of(key)
	if !ok {
		return
	}
	p.askBack(nil)
	p.save(ctx)
	r.wakeWorker(key)
	r.workersMu.Lock()
	defer r.workersMu.Unlock()
	if !r.works(key) {
		newReporter(r.cfg, key, r.progress).end()
	}
}

// wakeWorker makes Run look which links need a worker, and the worker of the link with
// key, if any, try again now.
func (r *Runtime) wakeWorker(key link.Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w, ok := r.workers[key]; ok {
		w.waker.wake()
	}
	r.look()
}

// works reports whether the link with key has a worker, which keeps its status.
func (r *Runtime) works(key link.Key) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return lo.HasKey(r.workers, key)
}

// refusal returns err as a validation error when its text is for a person, so that the
// text reaches the person behind a call.
func refusal(err error) error {
	if f, ok := errors.AsType[failure](err); ok {
		return errors.Wrap(validate.ErrValidation, f.Error())
	}
	return err
}

// meet returns a new progress for the link with key, which has none.
func (r *Runtime) meet(ctx context.Context, key link.Key) (*progress, error) {
	there, err := r.identify(ctx, key)
	if err != nil {
		return nil, err
	}
	if there == r.cfg.ClusterKey {
		return nil, errSelf
	}
	if err = r.progress.readable(there); err != nil {
		return nil, err
	}
	d, err := r.cfg.Replication.Destination(ctx, r.cfg.DB, key)
	if err != nil {
		return nil, err
	}
	return r.progress.claim(ctx, there, key, d)
}

// identify returns the cluster key of the Core at the other end of the link with key.
func (r *Runtime) identify(ctx context.Context, key link.Key) (uuid.UUID, error) {
	core := remote.NewCore(r.cfg.Link, key)
	defer core.Close()
	id, err := core.Identity(ctx)
	return id.ClusterKey, err
}

// CopyAgain makes the old data on the other Core of the link with key what the policies
// say now, for all that this Core still has, also what a person deleted there. What
// only the other Core has stays. A read-back goes on, and a delete here still crosses.
// It returns an error that wraps link.ErrDown when this Core cannot tell without the
// link which Core that is, and the link is down.
func (r *Runtime) CopyAgain(ctx context.Context, key link.Key) error {
	defer r.look()
	// The other Core can be slow to answer, and every link waits for workersMu.
	there, err := r.copiesTo(ctx, key)
	if err != nil {
		return err
	}
	r.workersMu.Lock()
	defer r.workersMu.Unlock()
	if err = r.checkFree(ctx, there, key); err != nil {
		return err
	}
	p, err := r.cfg.newPlacement(ctx, key)
	if err != nil {
		return err
	}
	if w, ok := r.closeWorker(key); ok {
		// The next worker starts later, and a warning can ask for what was just done.
		w.reporter.stop(ctx, status.VariantSuccess, comparing)
	}
	return r.progress.forget(ctx, there, key, lo.Map(
		p.here, func(c copied, _ int) channel.Key { return c.Key() },
	))
}

// copiesTo returns the cluster key of the Core that the link with key copies to. It
// asks that Core when no progress of the link names it, and refuses a link back to this
// Core.
func (r *Runtime) copiesTo(ctx context.Context, key link.Key) (uuid.UUID, error) {
	if p, ok := r.progress.of(key); ok {
		return p.core(), nil
	}
	there, err := r.identify(ctx, key)
	if err != nil {
		return uuid.Nil(), err
	}
	if there == r.cfg.ClusterKey {
		return uuid.Nil(), refusal(errSelf)
	}
	return there, nil
}

// checkFree returns a validation error when another link than the one with key copies
// to the Core with cluster key there.
func (r *Runtime) checkFree(
	ctx context.Context,
	there uuid.UUID,
	key link.Key,
) error {
	p, ok := r.progress.find(there)
	if !ok || p.isOf(key) {
		return nil
	}
	// The link of the progress can be gone since the last save.
	p.save(ctx)
	if p.isOf(key) || p.isFree() {
		return nil
	}
	return errors.Wrap(
		validate.ErrValidation, "another link copies to the same Core",
	)
}

// Owed is samples of a channel that another Core does not have yet.
type Owed struct {
	// Link is the name of the link to the other Core.
	Link string
	// Channel is the channel of the samples on this Core.
	Channel channel.Key
	// TimeRange holds the samples.
	TimeRange telem.TimeRange
}

// Owed returns what the policies copy and what the other Cores do not have yet. It
// starts from the policies, so a channel that never reached the other Core owes every
// sample.
func (r *Runtime) Owed(ctx context.Context) ([]Owed, error) {
	links, err := r.ruled(ctx)
	if err != nil {
		return nil, err
	}
	var owed []Owed
	for key := range links {
		p, err := r.cfg.newPlacement(ctx, key)
		if errors.Is(err, query.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		here := lo.Map(p.here, func(c copied, _ int) channel.Key { return c.Key() })
		times := make(map[channel.Key][]telem.TimeRange, len(here))
		if known, ok := r.progress.of(key); ok {
			times = known.owed(here, p.destination.From)
		} else {
			for _, ch := range here {
				times[ch] = []telem.TimeRange{
					p.destination.From.Range(telem.TimeStampMax),
				}
			}
		}
		for ch, trs := range times {
			for _, tr := range trs {
				owed = append(owed, Owed{Link: p.there, Channel: ch, TimeRange: tr})
			}
		}
	}
	return owed, nil
}

// Close ends a running Run, waits for it, and saves the changes that no save holds yet.
// It is safe to call concurrently with Run.
func (r *Runtime) Close() error {
	r.mu.Lock()
	r.closed = true
	if r.stop != nil {
		r.stop(errors.New("replication closed"))
	}
	r.mu.Unlock()
	r.running.Wait()
	first, err := r.guard.Close()
	if first {
		for _, disconnect := range r.disconnects {
			disconnect()
		}
		// The ctx of Run has ended, and the changes must still be saved.
		r.progress.save(context.Background())
		err = errors.Combine(err, errors.Combine(r.ranges.Close(), r.progress.close()))
	}
	return err
}
