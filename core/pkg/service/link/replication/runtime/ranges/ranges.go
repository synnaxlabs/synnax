// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package ranges sends the ranges of this Core to the Core at the other end of a link.
package ranges

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/remote"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// memoryTableName names the table that holds what this Core knows of its ranges on each
// other Core. It has no reference to the task, as the store refuses to delete any task
// while it cannot read a record with one.
const memoryTableName = "link_copy_ranges_memory"

// saveInterval is the shortest time between two saves. A crash loses the changes since
// the last save.
const saveInterval = time.Second

// statusKey returns the key of the status that says how far the ranges to the Core with
// cluster key there are.
func statusKey(there uuid.UUID) status.Key {
	return "link_copy_ranges:" + there.String()
}

// Config is the configuration of a Registry.
type Config struct {
	alamos.Instrumentation
	// DB stores the progress to each other Core.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status shows the progress to each other Core.
	//
	// [REQUIRED]
	Status *status.Service
	// Task tells which tasks still exist.
	//
	// [REQUIRED]
	Task *task.Service
	// Link holds the names of the other Cores.
	//
	// [REQUIRED]
	Link *link.Service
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
	// ClusterKey is the cluster key of this Core.
	//
	// [REQUIRED]
	ClusterKey uuid.UUID
	// Retry is the wait after a call that failed.
	//
	// [OPTIONAL] - Defaults to 500 ms, doubled up to 10 s.
	Retry breaker.Config
}

var (
	_             config.Config[Config] = Config{}
	defaultConfig                       = Config{Retry: breaker.Config{
		BaseInterval: 500 * time.Millisecond,
		MaxInterval:  10 * time.Second,
		Scale:        2,
		MaxRetries:   breaker.InfiniteRetries,
		Clock:        xtime.Real,
	}}
)

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Task = override.Nil(c.Task, other.Task)
	c.Link = override.Nil(c.Link, other.Link)
	c.Range = override.Nil(c.Range, other.Range)
	c.Pair = override.Nil(c.Pair, other.Pair)
	c.Label = override.Nil(c.Label, other.Label)
	c.Color = override.Nil(c.Color, other.Color)
	c.ClusterKey = override.UUID(c.ClusterKey, other.ClusterKey)
	c.Retry = c.Retry.Override(other.Retry)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("task", c.Task)
	v.NotNil("link", c.Link)
	v.NotNil("range", c.Range)
	v.NotNil("pair", c.Pair)
	v.NotNil("label", c.Label)
	v.NotNil("color", c.Color)
	v.Ternary("cluster_key", c.ClusterKey == uuid.Nil(), "must be set")
	v.Exec(c.Retry.Validate)
	return v.Error()
}

// Registry holds the progress of the ranges to each other Core, whether or not its task
// works, and adds each change of a range to it. It is safe for concurrent use.
type Registry struct {
	cfg      Config
	memories *gorp.Table[uuid.UUID, *Memory]
	// unread is why Open could not read the saved progress.
	unread error
	mu     sync.RWMutex
	// byCore holds the progress of each other Core by its cluster key.
	byCore      map[uuid.UUID]*progress
	disconnects []observe.Disconnect
	// unsaved holds a value while a progress waits for a save.
	unsaved chan struct{}
	saves   signal.Context
	stop    context.CancelFunc
}

// Open returns a Registry with each saved progress. When it cannot read them, Unread
// returns why. The caller must close the Registry.
func Open(ctx context.Context, cfgs ...Config) (*Registry, error) {
	cfg, err := config.New(defaultConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	memories, err := gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *Memory]{
		DB:              cfg.DB,
		Name:            memoryTableName,
		Instrumentation: cfg.Instrumentation,
	})
	if err != nil {
		return nil, err
	}
	r := &Registry{
		cfg:      cfg,
		memories: memories,
		byCore:   make(map[uuid.UUID]*progress),
		unsaved:  make(chan struct{}, 1),
	}
	var saved []*Memory
	r.unread = memories.NewRetrieve().Entries(&saved).Exec(ctx, cfg.DB)
	if r.unread == nil {
		for _, m := range saved {
			r.at(m.Core).load(*m)
		}
	}
	r.disconnects = []observe.Disconnect{
		cfg.Range.OnAction(r.onRange),
		cfg.DB.Observe().OnChange(r.onCommit),
		cfg.Pair.Actions().OnChange(r.onPair),
		cfg.Task.Observe().OnChange(r.onTask),
	}
	r.saves, r.stop = signal.Isolated(signal.WithInstrumentation(cfg.Instrumentation))
	r.saves.Go(r.follow, signal.RecoverWithErrOnPanic())
	return r, nil
}

// Unread returns why Open could not read the saved progress, or nil. Start nothing then
// until an Erase of each of Cores, as each range would be sent again, also those that a
// person deleted there.
func (r *Registry) Unread() error { return r.unread }

// Cores returns the cluster key of each Core with a saved progress, also of one that
// cannot be read.
func (r *Registry) Cores(snap gorp.Snapshot) ([]uuid.UUID, error) {
	return r.memories.Keys(snap)
}

// Erase deletes the saved progress of the ranges to each of cores, and its status. It
// does not read the progress, so it also deletes one that is damaged. No task may copy
// to these Cores.
func (r *Registry) Erase(ctx context.Context, tx gorp.Tx, cores ...uuid.UUID) error {
	if err := gorp.WrapWriter[uuid.UUID, *Memory](tx).
		Delete(ctx, cores...); err != nil {
		return err
	}
	return r.cfg.Status.NewWriter(tx).Delete(ctx, lo.Map(
		cores, func(there uuid.UUID, _ int) status.Key { return statusKey(there) },
	)...)
}

// Target is another Core that a task copies to.
type Target struct {
	// Core calls the other Core. The caller of Start closes it.
	Core *remote.Core
	// Identity is that of the other Core.
	Identity remote.Identity
	// Task is the task that copies.
	Task task.Task
	// Link is the link to the other Core.
	Link link.Key
	// From is the time before which a range must have ended to stay here.
	From telem.TimeStamp
	// OnChange is called when the Core that answers does not have Identity any more.
	// The copy then waits for the caller to stop it.
	OnChange func()
}

// Start copies ranges to t until the caller calls stop, which returns when no call is
// left. A Core must have one Start at a time. What fails goes in the status of the
// progress, and Start tries again by itself.
func (r *Registry) Start(ctx context.Context, t Target) (stop func()) {
	p := r.at(t.Identity.ClusterKey)
	for _, other := range r.all() {
		if other != p {
			other.end(t.Task.Key)
		}
	}
	sCtx, cancel := signal.WithCancel(
		ctx, signal.WithInstrumentation(r.cfg.Instrumentation),
	)
	sCtx.Go(func(ctx context.Context) error {
		return p.work(ctx, t)
	}, signal.RecoverWithErrOnPanic())
	return func() {
		cancel()
		if err := sCtx.Wait(); err != nil && !errors.Is(err, context.Canceled) {
			r.cfg.L.Error("the copy of ranges failed", zap.Error(err))
		}
	}
}

// Refused returns how many ranges the Core with cluster key there refuses. The status
// of the ranges names them.
func (r *Registry) Refused(there uuid.UUID) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byCore[there]
	if !ok {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.refused)
}

// Message returns the message by which a person finds the status with the progress of
// the ranges to the Core with the name there.
func Message(there string) string { return messagePrefix + there }

// at returns the progress of the ranges to the Core with cluster key there.
func (r *Registry) at(there uuid.UUID) *progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.byCore[there]
	if !ok {
		p = newProgress(r.cfg, r.memories, there, r.unsaved)
		r.byCore[there] = p
	}
	return p
}

func (r *Registry) all() []*progress {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Collect(maps.Values(r.byCore))
}

// onRange adds a new or changed range to each progress. It runs in the commit of the
// change, as onPair and onTask do, so none of them does I/O.
func (r *Registry) onRange(
	_ context.Context,
	batch actions.Scoped[ranger.Key, ranger.Action],
) {
	// A delete of a label or a named color sends each range that held it as a create
	// with further actions. Such a range is not new.
	if len(batch.Actions) != 1 || batch.Actions[0].Create == nil {
		for _, p := range r.all() {
			p.change(batch.Key)
		}
		return
	}
	made := batch.Actions[0].Create.Range
	if made.Origin != nil {
		return
	}
	for _, p := range r.all() {
		p.add(made)
	}
}

// onPair adds the range of a new or changed pair to each progress.
func (r *Registry) onPair(
	_ context.Context,
	batch actions.Scoped[string, metadata.Action],
) {
	key, err := uuid.Parse(metadata.Pair{}.GorpKeyRange(batch.Key))
	if err != nil {
		r.cfg.L.Error("a metadata pair names no range", zap.Error(err))
		return
	}
	for _, p := range r.all() {
		p.change(key)
	}
}

// onCommit drops the ranges that c deleted here. They stay on the other Core.
func (r *Registry) onCommit(_ context.Context, c gorp.Commit) {
	for ch := range r.cfg.Range.Changes(c) {
		if ch.Kind == gorp.ChangeDelete {
			for _, p := range r.all() {
				p.drop(ch.Key)
			}
		}
	}
}

// onTask ends the progress of each deleted task.
func (r *Registry) onTask(
	_ context.Context,
	changes gorp.TxReader[task.Key, *task.Task],
) {
	for c := range changes {
		if c.Kind == gorp.ChangeDelete {
			for _, p := range r.all() {
				p.end(c.Key)
			}
		}
	}
}

// follow saves the first change at once, and those that follow it once per
// saveInterval.
func (r *Registry) follow(ctx context.Context) error {
	wait := time.NewTimer(0)
	defer wait.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-wait.C:
		}
		select {
		case <-ctx.Done():
			return nil
		case <-r.unsaved:
		}
		r.save(ctx)
		wait.Reset(saveInterval)
	}
}

func (r *Registry) save(ctx context.Context) {
	for _, p := range r.all() {
		p.save(ctx)
	}
}

// Close saves each progress and releases the resources of the Registry. The caller must
// stop each Start first.
func (r *Registry) Close() error {
	for _, disconnect := range r.disconnects {
		disconnect()
	}
	r.stop()
	err := r.saves.Wait()
	r.save(context.Background())
	return errors.Combine(errors.Skip(err, context.Canceled), r.memories.Close())
}
