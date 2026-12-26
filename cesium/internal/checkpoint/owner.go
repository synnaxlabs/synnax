// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// ErrDiskFull is the error that Prepare reports when the root holds 16 logs below the
// next log.
var ErrDiskFull = errors.New("disk full")

// ErrWriteFailed marks the error that OnFailed gets when a switch fails to write its
// head, so the last head stays and the next switch tries again.
var ErrWriteFailed = errors.New("failed to write a head")

// ErrCleanFailed marks the error that OnFailed gets when the clean after a head fails,
// so heads, logs, and parts that no head needs can stay.
var ErrCleanFailed = errors.New("failed to clean the files that no data needs")

// ErrPartReadFailed marks the error of a failed read of a part. When a switch cannot
// read a part, OnFailed gets the error, the head keeps the kills that the switch could
// not fold into the part, and the next switch tries the fold again.
var ErrPartReadFailed = errors.New("failed to read the records of a part")

// PartError is the error of a failed read of a part. It wraps ErrPartReadFailed and the
// error of the read.
type PartError struct {
	// Err is the error of the read.
	Err error
	// ID is the identity of the part.
	ID uint64
	// TimeRange is the time range of the samples in the records of the part.
	TimeRange telem.TimeRange
}

// partError returns the PartError of err, the error of a read of p.
func partError(p part, err error) PartError {
	return PartError{Err: err, ID: p.ID, TimeRange: p.First.Range(p.Last + 1)}
}

// Error implements error.
func (e PartError) Error() string {
	return fmt.Sprintf("%s: %v: %v", PartName(e.ID), ErrPartReadFailed, e.Err)
}

// Unwrap returns ErrPartReadFailed and the error of the read.
func (e PartError) Unwrap() []error { return []error{ErrPartReadFailed, e.Err} }

// maxLogs is the most logs that the root keeps while heads fail.
const maxLogs = 16

// Config is the configuration of an owner.
type Config struct {
	// FS is the root of the database.
	//
	// [REQUIRED]
	FS xfs.FS
	// DB is the identity of the database.
	//
	// [OPTIONAL]
	DB uint64
	// LogSize is the size of each new log file.
	//
	// [REQUIRED]
	LogSize int64
	// OnPrepared reports that the file of a log is ready, or why it is not.
	//
	// [REQUIRED]
	OnPrepared func(next uint64, err error)
	// OnFailed gets the generation of each head that fails, and an error that names the
	// failed step: the write of the head and its parts, or the removal of the heads and
	// logs that the head no longer needs and of the parts that no head named at the
	// start, which ErrCleanFailed marks. After a failed removal the head stands, and
	// the next switch tries the removal again. The clean against Live reports here too.
	// A head that stands also reports a PartError for each part whose records its
	// switch could not read, and an error when the state named a part that the last
	// head does not. It runs on the step of the owner, and must return at once.
	//
	// [REQUIRED]
	OnFailed func(generation uint64, err error)
	// Executor runs each step of the owner. It must run every function it gets. When it
	// is nil, the owner runs each step on its own goroutine.
	//
	// [OPTIONAL]
	Executor func(f func())
	// SwitchInterval is how old the last head may get before the owner calls Switch, so
	// that a log that fills slowly still switches. Zero turns it off.
	//
	// [OPTIONAL]
	SwitchInterval time.Duration
	// Clock times SwitchInterval. It is required when SwitchInterval is set.
	//
	// [OPTIONAL]
	Clock xtime.Clock
	// Switch asks the log to switch. It must return at once. It is required when
	// SwitchInterval is set.
	//
	// [OPTIONAL]
	Switch func()
	// Parts are the parts that the head of recovery names. Nil means none.
	//
	// [OPTIONAL]
	Parts *Index
	// PartSize is the size of the sealed segment records in a head at which a switch
	// moves them to a part. Zero means 8 MiB.
	//
	// [OPTIONAL]
	PartSize int
	// Live is the generation of the head that recovery opened. Before the first switch,
	// the owner removes unused parts and reserves the IDs that retained heads may name.
	// Zero skips this step.
	//
	// [OPTIONAL]
	Live uint64
	// After closes once the owner may stop. After the context of Run is done, the
	// owner runs the work that comes until After closes, then stops. A nil After stops
	// the owner as soon as the context is done.
	//
	// [OPTIONAL]
	After <-chan struct{}
	// CacheSize is the budget in bytes of the part cache. Zero means 64 MiB.
	//
	// [OPTIONAL]
	CacheSize int
	// OnParted gets what the head of each switch holds, on the step of the owner, once
	// the head commits and the cache names its parts. It gets the generation of the
	// head, the tags of the records in the parts that the switch wrote, the part range
	// of each key, the parts of the head, the kills that the switch could not fold,
	// which the head keeps, and the parts that the switch dropped from both of the last
	// two heads. The owner leaves the files of those parts in the root, and the cache
	// names them, for the receiver to remove and Forget once no read may use them. It
	// must return at once.
	//
	// [OPTIONAL]
	OnParted func(
		generation uint64,
		tags []state.Tag,
		ranges []state.PartRange,
		parts []state.Part,
		carried []state.Kill,
		dropped []uint64,
	)
	// CleanDisabled keeps the heads, logs, and parts that a new head no longer needs.
	//
	// [OPTIONAL]
	CleanDisabled bool
}

// validate returns an error that wraps validate.ErrValidation when a field of c is not
// set.
func (c Config) validate() error {
	v := validate.New()
	v.NotNil("fs", c.FS)
	v.Positive("log_size", c.LogSize)
	v.NotNil("on_prepared", c.OnPrepared)
	v.NotNil("on_failed", c.OnFailed)
	v.Ternary("switch_interval", c.SwitchInterval < 0, "must not be negative")
	v.GreaterThanEq("cache_size", c.CacheSize, 0)
	if c.SwitchInterval > 0 {
		v.NotNil("clock", c.Clock)
		v.NotNil("switch", c.Switch)
	}
	return v.Error()
}

// Owner owns the heads and log files. It makes the file of the next log when the log
// asks, and writes the head of a log when the state hands it the snapshot of the
// switch, then removes what the switch no longer needs. Each step runs on its executor,
// or on the goroutine of Run without one, and its calls return at once. An Owner is
// safe for concurrent use.
type Owner struct {
	cfg  Config
	wake chan struct{}
	mu   struct {
		sync.Mutex
		prepare []uint64
		heads   []head
		closed  bool
		// timer calls Switch once the last head is SwitchInterval old.
		timer xtime.Timer
	}
	stepped chan bool
	// index holds the parts that the last head names, and older the identities of the
	// parts of the head before it and of the head that the last clean kept. Only a step
	// touches them.
	index *Index
	older set.Set[uint64]
	cache *Cache
	// written holds the parts that the switches after the last Parted of the state
	// wrote, for the next plan to find the segments that they hold. Only a step touches
	// it.
	written []switchWrites
	// listed is true once the first switch can allocate part IDs.
	listed bool
	// Only startup can identify orphans. A reader may hold a part that a later listing
	// finds outside both heads.
	orphans []uint64
}

// New returns an owner of cfg.
func New(cfg Config) (*Owner, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	o := &Owner{
		cfg:     cfg,
		wake:    make(chan struct{}, 1),
		stepped: make(chan bool, 1),
		index:   cfg.Parts,
		listed:  cfg.Live == 0,
	}
	if o.index == nil {
		o.index = &Index{}
	}
	o.older = set.New[uint64]()
	if o.cfg.PartSize == 0 {
		o.cfg.PartSize = defaultPartSize
	}
	if o.cfg.After == nil {
		after := make(chan struct{})
		close(after)
		o.cfg.After = after
	}
	if o.cfg.CacheSize == 0 {
		o.cfg.CacheSize = defaultCacheSize
	}
	o.cache = newCache(cfg.FS, cfg.DB, o.cfg.CacheSize)
	o.cache.name(o.index.refs(), o.index.Parts())
	if o.cfg.Live != 0 {
		// The first step cleans the root against the head of recovery.
		o.signal()
	}
	return o, nil
}

// Cache returns the part cache, which reads the parts of each head until its Forget.
func (o *Owner) Cache() *Cache { return o.cache }

func (o *Owner) signal() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// Prepare queues the file of the log of generation next and the removal of a leftover
// head of that generation. It reports the result to OnPrepared: an error that wraps
// ErrDiskFull when the root holds maxLogs logs below next.
func (o *Owner) Prepare(next uint64) {
	o.mu.Lock()
	o.mu.prepare = append(o.mu.prepare, next)
	o.mu.Unlock()
	o.signal()
}

type head struct {
	generation uint64
	snapshot   *state.Snapshot
}

// Head queues the head of the log of generation and then the removal of the heads and
// logs that the switch no longer needs. OnParted gets the parts that the switch drops.
// The head holds s, the durable state at the switch. A failed head leaves the older
// head and its logs in place, and goes to OnFailed.
func (o *Owner) Head(generation uint64, s *state.Snapshot) {
	o.mu.Lock()
	o.mu.heads = append(o.mu.heads, head{generation: generation, snapshot: s})
	o.armLocked()
	o.mu.Unlock()
	o.signal()
}

// armLocked sets the timer to call Switch once SwitchInterval passes from now. The
// caller holds o.mu.
func (o *Owner) armLocked() {
	if o.cfg.SwitchInterval <= 0 || o.mu.closed {
		return
	}
	if o.mu.timer != nil {
		o.mu.timer.Stop()
	}
	at := o.cfg.Clock.Now().Add(o.cfg.SwitchInterval)
	o.mu.timer = o.cfg.Clock.RunAt(at, o.cfg.Switch)
}

// disarm stops the timer.
func (o *Owner) disarm() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.mu.timer != nil {
		o.mu.timer.Stop()
		o.mu.timer = nil
	}
}

// Run runs one step of the owner each time work is queued. Once ctx is done, it goes on
// until After closes, then runs the queued work and returns. While it runs, it calls
// Switch once SwitchInterval passes from its start or from the last Head.
func (o *Owner) Run(ctx context.Context) {
	o.mu.Lock()
	o.armLocked()
	o.mu.Unlock()
	defer o.disarm()
	var after <-chan struct{}
	done := ctx.Done()
	for {
		select {
		case <-done:
			done, after = nil, o.cfg.After
			continue
		case <-after:
			o.mu.Lock()
			o.mu.closed = true
			o.mu.Unlock()
		case <-o.wake:
		}
		if o.cfg.Executor == nil {
			o.run()
		} else {
			o.cfg.Executor(o.run)
		}
		if <-o.stepped {
			return
		}
	}
}

// run is one step: it prepares each queued log, then writes each queued head.
func (o *Owner) run() {
	o.mu.Lock()
	prepare, heads, closed := o.mu.prepare, o.mu.heads, o.mu.closed
	o.mu.prepare, o.mu.heads = nil, nil
	o.mu.Unlock()
	if !o.listed {
		if err := o.cleanLive(); err != nil {
			o.cfg.OnFailed(o.cfg.Live, cleanFailed(err, o.cfg.Live))
		}
	}
	for _, next := range prepare {
		o.cfg.OnPrepared(next, o.prepare(next))
	}
	for _, h := range heads {
		if err := o.write(h); err != nil {
			o.cfg.OnFailed(h.generation, err)
		}
	}
	o.stepped <- closed
}

const writeFailed = "failed to write the head of log %d"

// writeError marks err, the error of the switch that writes the head of generation,
// with ErrWriteFailed.
func writeError(err error, generation uint64) error {
	return errors.Mark(errors.Wrapf(err, writeFailed, generation), ErrWriteFailed)
}

// cleanFailed marks err, the error of the clean after the head of generation, with
// ErrCleanFailed.
func cleanFailed(err error, generation uint64) error {
	return errors.Mark(errors.Wrapf(
		err,
		"failed to remove the heads, logs, and parts that log %d no longer needs",
		generation,
	), ErrCleanFailed)
}

func (o *Owner) cleanLive() error {
	parts, kept, err := cleanHeads(o.cfg.FS, o.cfg.Live)
	if parts == nil {
		return err
	}
	if kept == nil {
		o.older = parts
	} else {
		o.older = kept
		live := kept.Copy().Add(o.index.ids().Slice()...)
		ids := slices.DeleteFunc(parts.Slice(), live.Contains)
		slices.Sort(ids)
		o.orphans, err = removeParts(o.cfg.FS, ids)
		if err == nil {
			parts = live
		}
	}
	o.listed = true
	// A skipped head or a failed clean can leave IDs above the recovered limit.
	for id := range parts {
		if id == math.MaxUint64 {
			o.index.limit = id
			break
		}
		o.index.limit = max(o.index.limit, id+1)
	}
	return err
}

// write writes the parts that the switch of h needs, then the head, then cleans the
// heads and logs of the root. It hands the parts that the head drops from both of the
// last two heads to OnParted, since a read may still use them, and keeps the parts of
// the older head that clean keeps, or of every older head when clean fails, since
// recovery may open them. Its error names the step that failed. When a failed write
// leaves no head of the attempt, write removes the parts of the attempt and syncs the
// root. A failed write keeps the index of the last head.
func (o *Owner) write(h head) error {
	if !o.listed {
		if err := o.cleanLive(); err != nil {
			if !o.listed {
				return writeError(err, h.generation)
			}
			o.cfg.OnFailed(o.cfg.Live, cleanFailed(err, o.cfg.Live))
		}
	}
	pl, err := o.plan(h.generation, h.snapshot)
	if err != nil {
		return writeError(err, h.generation)
	}
	// The identities of a failed attempt stay used: its parts may stay on disk.
	defer func() { o.index.limit = max(o.index.limit, pl.index.limit) }()
	written, err := o.writeParts(&pl, h.generation)
	if err != nil {
		return writeError(err, h.generation)
	}
	refs, ranges := pl.index.refs(), pl.index.rangesAfter(o.index, pl.grown)
	pl.index.ranges = ranges
	s := *h.snapshot
	s.Limits.Parts = pl.index.limit
	b := encodeHead(
		o.cfg.DB,
		h.generation,
		&s,
		withRanges(pl.head, ranges, s.Channels, pl.lasts),
		refs,
		pl.carried,
	)
	if gone, err := writeFile(o.cfg.FS, Name(h.generation), b); err != nil {
		// A head that may stay names the parts.
		if gone {
			err = o.undo(written, err)
		}
		return writeError(err, h.generation)
	}
	kept, cleanErr := o.clean(h.generation)
	live := o.index.ids()
	dropped := o.older.Difference(live).Difference(pl.index.ids()).Difference(kept).
		Slice()
	slices.Sort(dropped)
	o.older, o.index = live.Add(kept.Slice()...), pl.index
	if len(pl.writes) > 0 {
		o.written = append(
			o.written,
			switchWrites{generation: h.generation, writes: pl.writes},
		)
	}
	named := pl.index.Parts()
	o.cache.name(refs, named)
	if o.cfg.OnParted != nil {
		o.cfg.OnParted(h.generation, pl.tags(), ranges, named, pl.carried, dropped)
	}
	for _, err := range pl.faults {
		o.cfg.OnFailed(h.generation, err)
	}
	if cleanErr != nil {
		return cleanFailed(cleanErr, h.generation)
	}
	return nil
}

// clean cleans the heads and logs of the root after the switch to generation, and
// removes the orphan parts that it lists. It returns the parts that recovery may still
// open, which are those of every older head when the clean cannot tell.
func (o *Owner) clean(generation uint64) (kept set.Set[uint64], err error) {
	var parts set.Set[uint64]
	if !o.cfg.CleanDisabled {
		parts, kept, err = cleanHeads(o.cfg.FS, generation)
	}
	if kept == nil {
		return o.older, err
	}
	if len(o.orphans) > 0 {
		ids := slices.DeleteFunc(o.orphans, func(id uint64) bool {
			return !parts.Contains(id)
		})
		o.orphans, err = removeParts(o.cfg.FS, ids)
	}
	return kept, err
}

// writeParts writes the parts of pl for the switch of generation, adds them to the
// index of pl, and returns their identities. On a failed write, it removes them.
func (o *Owner) writeParts(pl *plan, generation uint64) ([]uint64, error) {
	var written []uint64
	for _, w := range pl.writes {
		p, err := writePart(o.cfg.FS, o.cfg.DB, w.id, generation, w.channels)
		if err != nil {
			return nil, o.undo(written, err)
		}
		written = append(written, w.id)
		pl.index.parts = append(pl.index.parts, index(p, w.channels))
	}
	return written, nil
}

// undo removes the parts of a failed switch, then syncs the root.
func (o *Owner) undo(written []uint64, err error) error {
	for _, id := range written {
		err = errors.Join(err, o.cfg.FS.Remove(PartName(id)))
	}
	return errors.Join(err, o.cfg.FS.SyncDir(""))
}

// prepare makes the file of the log of generation next, unless the root holds maxLogs
// logs below next. Only a head removes logs.
func (o *Owner) prepare(next uint64) error {
	n, err := countLogs(o.cfg.FS, next)
	if err != nil {
		return err
	}
	if n >= maxLogs {
		return errors.Wrapf(ErrDiskFull, "%d logs since the oldest head", n)
	}
	return prepareLog(o.cfg.FS, next, o.cfg.LogSize)
}

// countLogs returns the number of logs in fs below generation below.
func countLogs(fs xfs.FS, below uint64) (int, error) {
	entries, err := fs.List("")
	if err != nil {
		return 0, err
	}
	var n int
	for _, e := range entries {
		if g, ok := generationOf(e.Name(), ".log"); ok && g < below {
			n++
		}
	}
	return n, nil
}
