// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state

import (
	"cmp"
	"context"
	"iter"
	"maps"
	"math"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/loop"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// errClosed is the error of a call after the owner stopped.
var errClosed = errors.New("state is closed")

// Config is the configuration of a state.
type Config struct {
	// Versions are the segment format versions that this binary reads.
	//
	// [REQUIRED]
	Versions set.Set[uint16]
	// Version returns the segment format version of new segments of a data type code,
	// one of Versions.
	//
	// [REQUIRED]
	Version func(dataType uint8) uint16
	// Threshold is the share of the length of a sealed segment of Version that a
	// rewrite must free for the segment to be a candidate of it, at most 1. Zero names
	// no candidate.
	//
	// [OPTIONAL]
	Threshold float32
	// Version0Rewritable lets a Replace take a version 0 segment that has its checks,
	// when Threshold is above zero.
	//
	// [OPTIONAL]
	Version0Rewritable bool
	// Block is the stream bytes of a block of a segment. A rewrite pads its output to
	// whole blocks, and a candidate of encoding holds 2 blocks or more live. Zero pads
	// nothing and names no candidate of encoding.
	//
	// [OPTIONAL]
	Block uint32
	// Packable reports whether packed blocks take samples of a data type code. With a
	// nil Packable, only a clock is a candidate of encoding.
	//
	// [OPTIONAL]
	Packable func(dataType uint8) bool
	// MaxPacked returns the most stream bytes that n bytes of samples take in packed
	// blocks. Nil takes n, padded to whole blocks.
	//
	// [OPTIONAL]
	MaxPacked func(n int64) int64
	// EntryLimit is the most bytes of a log entry. A segment is a candidate only when
	// the entry of its Replace, with the Create of the new segment, fits in it.
	//
	// [REQUIRED] when Threshold is above zero.
	EntryLimit int64
	// Append queues an entry for the log and returns at once. The state appends a
	// Reserve with it before it gives out a value above the durable limit.
	//
	// [REQUIRED]
	Append func(e *log.Entry)
	// Executor runs each step of the owner. It must run every function it gets. When it
	// is nil, the owner runs each step on its own goroutine.
	//
	// [OPTIONAL]
	Executor func(f func())
	// OnHead gets the durable snapshot that the head of the log of generation holds, on
	// a step of the owner. It must return at once.
	//
	// [REQUIRED]
	OnHead func(generation uint64, s *Snapshot)
	// OnDead gets the Deads of the segments that a request or a replayed entry took out
	// of the state, once it ends, on a step of the owner. It must return at once. A nil
	// OnDead gets nothing.
	OnDead func(dead []Dead)
	// Preload returns the preload of each key of needs, in the order of its keys. It
	// may reuse the slices of pre. The state calls it on the goroutine of a caller, so
	// it may do I/O, and calls it again when the parts or the kills of a key change
	// during the load. The caller gets an error of Preload, and its call changes
	// nothing. With a nil Preload, the state refuses each step that needs a preload.
	//
	// [OPTIONAL]
	Preload func(pre []Preload, needs Needs) ([]Preload, error)
	// Bounds are the bounds at which an open segment seals. A zero field takes its
	// default: 1 GiB, 4,096 pointers, or 7 days.
	//
	// [OPTIONAL]
	Bounds Bounds
	// OpenPointers is the number of durable pointers of the open segments that no
	// writer holds, of keys with no live delete intent, past which a switch seals the
	// ones with the most pointers. Zero takes 16 MiB of the 36-byte pointer records of
	// a head.
	//
	// [OPTIONAL]
	OpenPointers int
	// Now returns the time of the clock of the database. Nil takes telem.Now.
	//
	// [OPTIONAL]
	Now func() telem.TimeStamp
	// After closes once the owner may stop. After the context of Run is done, the
	// owner runs the requests that come until After closes, then stops. A nil After
	// stops the owner as soon as the context is done.
	//
	// [OPTIONAL]
	After <-chan struct{}
	// Generation stamps kills with the generation of the loaded head until the first
	// switch. Zero takes 1.
	//
	// [OPTIONAL]
	Generation uint64
	// Parts are the parts of the head that Open loads, in rising order of identity,
	// which the part ranges of its Channels name. Published Channels share them, so the
	// caller must not change them.
	//
	// [OPTIONAL]
	Parts []Part
}

const (
	// segmentRecord and pointerRecord are the bytes that the records of a segment and
	// of a pointer take in a head.
	segmentRecord = 32
	pointerRecord = 36
	// openPointers is the default of Config.OpenPointers.
	openPointers = 16 << 20 / pointerRecord
)

// Bounds are the bounds of an open segment.
type Bounds struct {
	// Length is the stream length.
	Length int64
	// Pointers is the number of pointers.
	Pointers int
	// Span is the time from the first stamp.
	Span telem.TimeSpan
}

// defaultBounds are the defaults of Config.Bounds.
var defaultBounds = Bounds{Length: 1 << 30, Pointers: 4096, Span: 7 * telem.Day}

// Reached returns true when s is at a bound of b at the stamp at, which is its last
// stamp or the first one that a writer would add to it.
func (b Bounds) Reached(s Segment, at telem.TimeStamp) bool {
	n := s.Pointers.Len()
	return int64(s.Length) >= b.Length || n >= b.Pointers ||
		n > 0 && telem.TimeSpan(at-s.Pointers.At(0).First) >= b.Span
}

// OrDefault returns b with each zero field set to its default: the bounds that Open
// uses for b.
func (b Bounds) OrDefault() Bounds {
	if b.Length == 0 {
		b.Length = defaultBounds.Length
	}
	if b.Pointers == 0 {
		b.Pointers = defaultBounds.Pointers
	}
	if b.Span == 0 {
		b.Span = defaultBounds.Span
	}
	return b
}

// validate returns an error that wraps validate.ErrValidation when a field of c is not
// set.
func (c Config) validate() error {
	v := validate.New()
	if !v.NotNil("version", c.Version) {
		for t := range math.MaxUint8 + 1 {
			v.Ternaryf(
				"versions",
				!c.Versions.Contains(c.Version(uint8(t))),
				"must hold the version of data type %d",
				t,
			)
		}
	}
	v.NotNil("append", c.Append)
	v.NotNil("on_head", c.OnHead)
	v.Ternary(
		"bounds",
		c.Bounds.Length < 0 || c.Bounds.Pointers < 0 || c.Bounds.Span < 0,
		"must not be negative",
	)
	v.Ternary("open_pointers", c.OpenPointers < 0, "must not be negative")
	v.Ternary("threshold", c.Threshold < 0 || c.Threshold > 1, "must be in [0, 1]")
	v.Ternary(
		"entry_limit",
		c.Threshold > 0 && c.EntryLimit <= 0,
		"must be positive when threshold is set",
	)
	return v.Error()
}

// request is a call that the owner runs on the core, in queue order. A request that
// comes after the state failed gets the error instead.
type request interface {
	run(s *State)
	fail(err error)
}

// State is the state of a database. Its owner, one goroutine, runs each request in the
// order of its call, and readers load the visible Channel of a key with no lock. A
// State is safe for concurrent use.
type State struct {
	cfg  Config
	core *core
	// keys maps each key to its channel for readers. The owner replaces the map when it
	// adds or drops a key.
	keys atomic.Pointer[map[uint32]*keyEntry]
	// loop runs a step each time requests are queued.
	loop *loop.Loop
	exit chan struct{}
	mu   struct {
		sync.Mutex
		queue  []request
		err    error
		closed bool
	}
	// asked holds the loads that the owner runs at the end of its next request. any is
	// true while it holds one, so a request without them takes no lock.
	asked struct {
		sync.Mutex
		loads []*askedLoad
		any   atomic.Bool
	}
	// replayed is true once replay mode ends.
	replayed bool
	// whole is true when PutBack put every live part record back, so replay needs none.
	whole bool
	// pre holds the part records that the Tombstones of Replay cut.
	pre preloads
	// The fields below belong to the owner.
	// spare is the queue that the next step gives to enqueue.
	spare             []request
	nextID, nextAlign uint64
	blocks            blocks
	// refusedBlocks holds blocks from before the Reserve in flight, which a refusal of
	// it restores.
	refusedBlocks blocks
	entry         log.Entry
	// parked holds the requests that wait for a durable Reserve.
	parked []request
	// stampWaits holds the waits for durable stamps of a clock.
	stampWaits []*stampWaitRequest
	// grown holds the views that the records of the commit in check leave.
	grown []grown
	// deletes holds each delete whose entry is in the log.
	deletes []*Delete
	// chk is the Check whose entry is in the log, or nil.
	chk *checking
	// rep is the Replace whose entry is in the log, or nil.
	rep *replacing
}

// Open returns the state of the durable state head, in replay mode. Readers see the
// head at once. It returns an error that wraps ErrRefused when a value of head breaks a
// rule, or log.ErrUnknown for a segment format version that this binary does not read.
func Open(cfg Config, head *Snapshot) (*State, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	cfg.Bounds = cfg.Bounds.OrDefault()
	if cfg.OpenPointers == 0 {
		cfg.OpenPointers = openPointers
	}
	if cfg.Now == nil {
		cfg.Now = telem.Now
	}
	if cfg.Generation == 0 {
		cfg.Generation = 1
	}
	s := &State{
		cfg:  cfg,
		core: newCore(cfg),
		exit: make(chan struct{}),
	}
	s.loop = loop.New(s.run, cfg.Executor, cfg.After)
	s.core.generation = cfg.Generation
	s.core.parts.Store(new(cfg.Parts))
	if err := s.core.load(head); err != nil {
		return nil, err
	}
	s.cfg.Parts = nil
	s.storeKeys()
	s.core.count.end()
	return s, nil
}

// Bounds returns the bounds at which an open segment seals, with each default set.
func (s *State) Bounds() Bounds { return s.cfg.Bounds }

// Replay applies the records of the durable entry of sequence, in replay mode, before
// Run. For a Tombstone, it first gets the part records that the Tombstone cuts from
// Config.Preload, unless PutBack put them back. For a Check, and for a Replace whose
// old segment Gone did not mark, it does so for the record of the segment when only a
// part holds it. It returns the error of Config.Preload. It returns an error that wraps
// ErrRefused for a record that breaks a rule, or log.ErrUnknown for one this binary
// does not apply. It reads no part for a Commit, whose writer checked the parts before
// it logged it.
func (s *State) Replay(sequence uint64, records []log.Record) error {
	defer s.pushDead()
	defer s.core.count.end()
	return s.replay(sequence, records)
}

func (s *State) replay(sequence uint64, records []log.Record) error {
	if !s.whole {
		if err := s.preloaded(
			&s.pre,
			func() error { return s.restore(records) },
		); err != nil {
			return err
		}
	}
	return s.core.apply(sequence, records)
}

// FinishRestart publishes the deferred first entry after EndReplay and before Run.
// Readers see its cuts and seals in one publication. It returns the errors of Replay.
func (s *State) FinishRestart(sequence uint64, records []log.Record) error {
	defer s.pushDead()
	if err := s.replay(sequence, records); err != nil {
		s.core.count.end()
		return err
	}
	s.endReplay()
	return nil
}

// ReplaySwitch returns the head before the first entry of the new log. It stamps later
// kills with generation. Call it only before Run.
func (s *State) ReplaySwitch(generation uint64) *Snapshot {
	return s.core.switchHead(generation)
}

// restore puts back the part records that each Tombstone of records cuts, the record of
// the segment of each Check, and that of the old segment of each Replace that Gone did
// not mark, from s.pre. It returns errMissing when s.pre lacks some.
func (s *State) restore(records []log.Record) error {
	for _, r := range records {
		switch r := r.(type) {
		case *log.Check:
			s.core.putBackSegment(r.Key, r.Segment, telem.TimeStamp(r.At), &s.pre)
		case *log.Replace:
			key, ok := createdKey(records, r.New)
			if ok && !s.core.gone.Contains(r.Old) {
				s.core.putBackReplaced(key, r, &s.pre)
			}
		case *log.Tombstone:
			ch := s.core.channels[r.Key]
			if ch == nil {
				continue
			}
			pl, _ := s.pre.of(
				ch,
				telem.TimeStamp(r.Start),
				telem.TimeStamp(r.End)-1,
			)
			if pl != nil {
				s.core.putBack(ch, pl.Segments)
			}
		}
	}
	if s.pre.missing {
		return errMissing
	}
	return nil
}

// Unsealed returns the segments that Replay left created and unsealed, with the key of
// each, in rising order of segment ID. Each segment has its durable length and tail
// checksum, and no pointers. Call it only before Run.
func (s *State) Unsealed() iter.Seq2[uint32, Segment] { return s.core.unsealed() }

// EndReplay ends replay mode and publishes the visible state of every key, so readers
// see the replayed state before Run. It returns the durable state that replay built.
// Replay must not follow it.
func (s *State) EndReplay() *Snapshot {
	s.endReplay()
	return s.core.snapshot()
}

// endReplay ends replay mode and publishes the visible state of every key, in one
// publish.
func (s *State) endReplay() {
	s.core.endReplay()
	s.storeKeys()
	s.core.count.end()
	s.replayed, s.pre = true, preloads{}
}

// Run ends replay mode unless EndReplay did, publishes the visible state of every key,
// and runs one step of the owner each time requests are queued. Once
// ctx is done, it goes on until After closes, then refuses new requests, runs the
// queued ones, and returns nil. A step that fails the state stops Run at once: Run
// returns the error, and each request that it leaves queued gets it.
func (s *State) Run(ctx context.Context) error {
	defer close(s.exit)
	if !s.replayed {
		s.endReplay()
	}
	s.nextID = max(s.core.limits.Segments, 1)
	s.nextAlign = max(s.core.limits.Alignments, 1)
	s.loop.Run(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.mu.closed = true
	})
	err := s.Err()
	if err != nil {
		s.drain()
	}
	return err
}

// Done returns a channel that closes once Run returns.
func (s *State) Done() <-chan struct{} { return s.exit }

// drain fails the queued and the parked requests with the error of the failed state,
// which refuses new ones.
func (s *State) drain() {
	err := s.Err()
	s.mu.Lock()
	queue := s.mu.queue
	s.mu.queue = nil
	s.mu.Unlock()
	for _, r := range queue {
		r.fail(err)
	}
	s.failParked(err)
}

// run is one step of the owner: it runs every queued request, and ends the publish
// count after each. It ends the loop once the state failed.
func (s *State) run() {
	s.mu.Lock()
	queue, closed := s.mu.queue, s.mu.closed
	s.mu.queue = s.spare
	s.mu.Unlock()
	for _, r := range queue {
		if err := s.Err(); err != nil {
			r.fail(err)
			continue
		}
		r.run(s)
		s.core.count.end()
		s.pushDead()
		s.runLoads()
	}
	clear(queue)
	s.spare = queue[:0]
	err := s.Err()
	if err != nil {
		s.failParked(err)
	} else if closed {
		s.failParked(errClosed)
	}
	s.loop.Done(err != nil)
}

// pushDead hands the Deads of the request that just ended to OnDead. Only the owner
// calls it.
func (s *State) pushDead() {
	if len(s.core.dead) == 0 {
		return
	}
	dead := s.core.dead
	s.core.dead = nil
	if s.cfg.OnDead != nil {
		s.cfg.OnDead(dead)
	}
}

// enqueue queues r, or returns the error that refuses it.
func (s *State) enqueue(r request) error {
	s.mu.Lock()
	switch {
	case s.mu.err != nil:
		err := s.mu.err
		s.mu.Unlock()
		return err
	case s.mu.closed:
		s.mu.Unlock()
		return errClosed
	}
	s.mu.queue = append(s.mu.queue, r)
	s.mu.Unlock()
	s.loop.Wake()
	return nil
}

// fail fails the state with err: every later call returns it.
func (s *State) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mu.err == nil {
		s.mu.err = errors.Wrap(err, "state failed")
	}
}

// Err returns the error that failed the state, or nil.
func (s *State) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mu.err
}

// storeKeysIfChanged publishes the map of keys when a key joined or left. Only the
// owner calls it.
func (s *State) storeKeysIfChanged() {
	if s.core.keysChanged {
		s.storeKeys()
	}
}

// storeKeys publishes the map of keys for readers. Only the owner calls it.
func (s *State) storeKeys() {
	s.core.count.begin()
	s.core.keysChanged = false
	m := maps.Clone(s.core.channels)
	s.keys.Store(&m)
}

// Channel returns the visible state of key, or nil for a key that the state does not
// hold: one it has not published yet, or one that a Drop took out. The Channel of a key
// with no segment holds no segment. Until replay ends, that is the state of the head
// that Open loaded, less what the replayed Tombstones cut. It takes no lock, and the
// Channel never changes.
func (s *State) Channel(key uint32) *Channel {
	ch, ok := (*s.keys.Load())[key]
	if !ok {
		return nil
	}
	return ch.pub.Load()
}

// HasSegments reports whether key has a segment in the state, or a live record in a
// part. A key that the state holds can have neither.
func (s *State) HasSegments(key uint32) bool {
	ch := s.Channel(key)
	return ch != nil && (ch.Oldest != 0 || ch.Len() > 0)
}

// Keys returns the keys that the state holds, in no order, as Channel sees them.
func (s *State) Keys() iter.Seq[uint32] { return maps.Keys(*s.keys.Load()) }

// maxPasses is the number of passes over its keys that a Load makes before it asks the
// owner for the load.
const maxPasses = 8

// Load sets each of chs to the visible state of the key of keys at its index, from one
// request of the owner, or to nil for a key that the state does not hold. A publish of
// other keys does not make it load keys again and again: only a publish of one of keys
// does, or a Create or a Drop while the state lacks one of them. After maxPasses such
// passes, the owner loads keys at the end of its next request, so writers cannot hold
// the call up. It never waits for a step of the owner to start. It returns the publish
// count of the loads, which is at or past a Count read before the call. chs must be as
// long as keys.
func (s *State) Load(keys []uint32, chs []*Channel) uint64 {
	var asked *askedLoad
	count := s.Count()
	held, _ := s.loadAll(keys, chs)
	for passes := 1; ; passes++ {
		now := s.Count()
		if now == count && now%2 == 0 {
			s.withdraw(asked)
			return now
		}
		if passes == maxPasses {
			asked = s.askLoad(keys)
		}
		if asked != nil && asked.done.Load() {
			copy(chs, asked.chs)
			return asked.count
		}
		for now%2 == 1 {
			runtime.Gosched()
			now = s.Count()
		}
		// No request publishes at now. Each publish stores a new Channel, so a key with
		// the same Channel before and after now had it at now. A key with none had none
		// at now when the map of keys, which a Create and a Drop replace, is the same.
		count = now
		m, same := s.loadAll(keys, chs)
		if same && (m == held || !slices.Contains(chs[:len(keys)], nil)) {
			s.withdraw(asked)
			return now
		}
		held = m
	}
}

// askedLoad is a Load that the owner runs between two requests.
type askedLoad struct {
	keys  []uint32
	chs   []*Channel
	count uint64
	// done is true once the owner set chs and count.
	done atomic.Bool
}

// askLoad asks the owner to load keys. The caller must not change keys until the load
// is done or withdrawn.
func (s *State) askLoad(keys []uint32) *askedLoad {
	a := &askedLoad{keys: keys, chs: make([]*Channel, len(keys))}
	s.asked.Lock()
	defer s.asked.Unlock()
	s.asked.loads = append(s.asked.loads, a)
	s.asked.any.Store(true)
	return a
}

// withdraw takes back a, unless it is nil or done. The owner does not use a after it.
func (s *State) withdraw(a *askedLoad) {
	if a == nil {
		return
	}
	s.asked.Lock()
	defer s.asked.Unlock()
	s.asked.loads = slices.DeleteFunc(s.asked.loads, func(l *askedLoad) bool {
		return l == a
	})
	s.asked.any.Store(len(s.asked.loads) > 0)
}

// runLoads runs each asked load. Only the owner calls it, between two requests, when no
// publish is open.
func (s *State) runLoads() {
	if !s.asked.any.Load() {
		return
	}
	s.asked.Lock()
	defer s.asked.Unlock()
	for _, a := range s.asked.loads {
		s.loadAll(a.keys, a.chs)
		a.count = s.Count()
		a.done.Store(true)
	}
	clear(s.asked.loads)
	s.asked.loads = s.asked.loads[:0]
	s.asked.any.Store(false)
}

// loadAll sets each of chs to the visible state of the key of keys at its index. It
// returns the map of keys that it read, and true when each of chs held that state
// before.
func (s *State) loadAll(
	keys []uint32,
	chs []*Channel,
) (held *map[uint32]*keyEntry, same bool) {
	held, same = s.keys.Load(), true
	for i, key := range keys {
		var ch *Channel
		if k, ok := (*held)[key]; ok {
			ch = k.pub.Load()
		}
		if chs[i] != ch {
			chs[i], same = ch, false
		}
	}
	return held, same
}

// Count returns the publish count of the owner, which is odd while a request publishes
// and grows by two with each request that publishes. It takes no lock.
func (s *State) Count() uint64 { return s.core.count.n.Load() }

type durableRequest struct {
	sequence uint64
	records  []log.Record
}

func (*durableRequest) fail(error) {}

func (r *durableRequest) run(s *State) {
	if err := s.core.apply(r.sequence, r.records); err != nil {
		s.fail(err)
		return
	}
	s.sealDeleted(r.records)
	s.endDeletes(r.records, nil)
	s.endCheck(r.records, nil)
	s.endReplace(r.records, nil)
	if invariants.Enabled {
		s.checkCommits(r.records)
	}
	if len(s.parked) > 0 {
		s.unpark()
	}
	if len(s.stampWaits) > 0 {
		s.checkStampWaits()
	}
	s.storeKeysIfChanged()
}

// sealDeleted logs the Seal of each segment that a Tombstone of records left with no
// live pointer, or with enough dead bytes for a rewrite, since only a sealed segment
// gives space back: each open segment that no writer holds, and each segment whose Seal
// the log refused. The entry may use the delete reserve, since on a full disk no switch
// comes to seal the segment. It calls OnReclaimable of the writer of each such segment
// that a writer holds.
func (s *State) sealDeleted(records []log.Record) {
	var (
		e  log.Entry
		ch *keyEntry
	)
	for _, rec := range records {
		r, ok := rec.(*log.Tombstone)
		if !ok || (ch != nil && ch.next.Key == r.Key) {
			continue
		}
		if ch = s.core.channels[r.Key]; ch == nil {
			continue
		}
		sealed := false
		for _, seg := range ch.segs {
			if seg.holder != nil {
				if call := seg.holder.cfg.OnReclaimable; call != nil &&
					s.core.shrinks(seg) {
					call()
				}
				continue
			}
			if (seg.vis.Sealed && seg.seal != sealHeld) || !seg.atDurable() ||
				(!seg.unused() && !s.core.shrinks(seg)) {
				continue
			}
			if !seg.vis.Sealed {
				ch.seal(seg)
				sealed = true
			}
			seal := seg.logSeal()
			e.AddDeleteSeal(&seal)
		}
		if sealed {
			ch.publish()
		}
	}
	if e.Len() > 0 {
		s.cfg.Append(&e)
	}
}

// Settle returns once the owner ran every request queued before the call, or with the
// error of a failed or closed state.
func (s *State) Settle() error {
	return s.ask(func() error { return nil })
}

// Drops returns the count of the Drop records that the state applied.
func (s *State) Drops() uint64 { return s.core.drops.Load() }

// Tag names the part that holds a segment record, as the part holds it.
type Tag struct {
	// Part is the identity of the part.
	Part uint64
	// Segment is the record that the part holds.
	Segment Segment
}

// Parted queues what the head of generation holds once it commits: the tags of the
// records in its parts, the part range of each key that its parts hold, in rising order
// of key, its parts, in rising order of identity, and carried, the kills that the head
// keeps because its switch could not fold them. The owner first calls onCount with the
// publish count at the end of the request, from which a read may load the parts of the
// head. onCount runs on a step of the owner, so it must return at once. The owner then
// tags each sealed segment whose record is still the one that its part holds and clears
// the tag of each other segment that a tag names, gives each key its range or none, and
// drops the kills from before generation that carried does not hold, which the head
// holds as dead marks. Last, it forgets each segment that one of parts holds: the state
// no longer holds the segment, and a step or a reader that needs it takes its record
// from the part. A segment that a delete in progress reads stays until the next Parted
// after the delete. Published Channels share parts, so the caller must not change them.
// It does not wait for the owner.
func (s *State) Parted(
	generation uint64,
	tags []Tag,
	ranges []PartRange,
	parts []Part,
	carried []Kill,
	onCount func(count uint64),
) error {
	return s.enqueue(&partedRequest{
		generation: generation,
		tags:       tags,
		ranges:     ranges,
		parts:      parts,
		carried:    carried,
		onCount:    onCount,
	})
}

// Parts returns the parts of the last head that Open or Parted gave, in rising order of
// identity. The caller must not change them.
func (s *State) Parts() []Part { return s.core.headParts() }

type partedRequest struct {
	generation uint64
	tags       []Tag
	ranges     []PartRange
	parts      []Part
	carried    []Kill
	onCount    func(count uint64)
}

func (*partedRequest) fail(error) {}

func (r *partedRequest) run(s *State) {
	c := s.core
	r.onCount(c.endCount())
	c.parted = r.generation
	c.parts.Store(new(r.parts))
	changed := c.retag(r.tags)
	carried := set.New(r.carried...)
	folded := func(k Kill) bool {
		return k.Generation < r.generation && !carried.Contains(k)
	}
	// A key that a Drop took out after the snapshot of the head is a new key, which the
	// records of the parts of the head do not belong to. A carried kill is older: the
	// range of the head leaves out the records that it ended.
	c.dropKills = slices.DeleteFunc(c.dropKills, folded)
	recreated := set.New[uint32]()
	for _, k := range c.dropKills {
		if k.Generation >= r.generation {
			recreated.Add(k.Key)
		}
	}
	for key, ch := range c.channels {
		var rg PartRange
		if i, ok := slices.BinarySearchFunc(r.ranges, key, byKey); ok &&
			!recreated.Contains(key) {
			rg = r.ranges[i]
		}
		// A range names the parts of the new head even when its bounds stay.
		if ch.next.Oldest != 0 || rg.Oldest != 0 {
			ch.next.Oldest, ch.next.Newest, ch.next.Parts = rg.Oldest, rg.Newest, r.parts
			if rg.Oldest == 0 {
				ch.next.PartedLast = telem.TimeStampMin
			}
			changed.Add(key)
		}
		if slices.ContainsFunc(ch.next.Kills, folded) {
			ch.next.Kills = slices.DeleteFunc(slices.Clone(ch.next.Kills), folded)
			changed.Add(key)
		}
		if len(ch.next.Kills) == 0 {
			// The head counts each live record, and no cut came after its snapshot.
			ch.next.PartedSize = rg.Size
		}
	}
	held := set.New[uint64]()
	if s.chk != nil {
		held.Add(s.chk.segment)
	}
	if s.rep != nil {
		held.Add(s.rep.old)
	}
	for key, ch := range c.channels {
		if c.forget(ch, held) {
			ch.split()
			ch.respan()
		} else if !changed.Contains(key) {
			continue
		}
		ch.publish()
	}
}

// retag gives each segment that tags name the part of its tag, or none when the record
// of the tag is not that of the segment, and returns the keys whose tags changed.
func (c *core) retag(tags []Tag) set.Set[uint32] {
	changed := set.New[uint32]()
	for _, t := range tags {
		seg, ok := c.segments[t.Segment.ID]
		if !ok {
			continue
		}
		part := uint64(0)
		if seg.vis.Sealed && sameRecord(seg.vis, t.Segment) {
			part = t.Part
		}
		if seg.vis.Part != part {
			c.channels[seg.key].tag(seg, part)
			c.testCandidate(seg)
			changed.Add(seg.key)
		}
	}
	for key := range changed {
		c.channels[key].refreshTags(c.segments)
	}
	return changed
}

// forget takes each segment whose record a part of the last head holds out of ch, and
// reports whether it took one. It leaves a segment that a delete in progress reads,
// each one of held, which a Check or a Replace in flight names, and one whose part the
// head does not name, which the next switch writes to a new part.
func (c *core) forget(ch *keyEntry, held set.Set[uint64]) bool {
	parts := c.headParts()
	kept := ch.segs[:0]
	for _, s := range ch.segs {
		_, named := slices.BinarySearchFunc(
			parts,
			s.vis.Part,
			func(p Part, id uint64) int { return cmp.Compare(p.ID, id) },
		)
		// The check of the Tombstones of a delete reads the segments that it reaches.
		first, last := s.visSpan.first, s.visSpan.last
		if !named || held.Contains(s.vis.ID) || c.deleting(s.key, first, last) != nil ||
			c.deleting(s.vis.Clock, first, last) != nil {
			kept = append(kept, s)
			continue
		}
		c.removeSegment(s)
	}
	if len(kept) == len(ch.segs) {
		return false
	}
	clear(ch.segs[len(kept):])
	ch.segs = kept
	return true
}

func byKey(r PartRange, key uint32) int { return cmp.Compare(r.Key, key) }

// Durable queues the records of the durable entry of sequence, which the log owner
// hands over in log order after the entry's frame is synced. The owner applies them to
// the durable view with the rules of Replay. A refusal is a defect of the database: it
// fails the state. The database hands over the Drop of a key only after no writer
// claims or pins the key.
func (s *State) Durable(sequence uint64, records []log.Record) error {
	return s.enqueue(&durableRequest{sequence: sequence, records: records})
}

// Dead is a segment that left the state, whose file the database unlinks.
type Dead struct {
	// Segment is the identity of the segment.
	Segment uint64
	// Key is the key whose samples the segment held.
	Key uint32
	// File is the old file number of a version 0 segment, and zero for every other
	// version.
	File uint16
	// Checked is true when the segment has a check file to unlink with it.
	Checked bool
	// Sequence is the entry whose record took the segment out of the state, or 0 when
	// no durable record named the segment.
	Sequence uint64
	// Count is the publish count from which no Load sees the segment: the count at the
	// end of the request of the owner that took it out of what readers see.
	Count uint64
}

func (s *State) checkCommits(records []log.Record) {
	keys := make(set.Set[uint32])
	for _, r := range records {
		if c, ok := r.(*log.Commit); ok {
			for _, slot := range c.Slots {
				keys.Add(s.core.segments[slot.Segment].key)
			}
		}
	}
	for key := range keys {
		s.core.channels[key].checkViews()
	}
}

// waited is a request that its caller waits for with a context. Once the caller gives
// up before the owner takes it, the owner neither runs nor fails it, so it leaves no
// claim with no owner and sends no error that a later call would receive.
type waited struct {
	request
	// phase is waiting while the request waits, then taken once the owner takes it, or
	// abandoned once its caller gives up.
	phase atomic.Int32
}

const (
	waiting int32 = iota
	taken
	abandoned
)

func (r *waited) run(s *State) {
	if r.phase.CompareAndSwap(waiting, taken) {
		r.request.run(s)
	}
}

func (r *waited) fail(err error) {
	if r.phase.CompareAndSwap(waiting, taken) {
		r.request.fail(err)
	}
}

// waitFor queues r for the owner and returns the error that done receives. When ctx
// ends before the owner takes r, it returns the error of ctx. Once the owner takes r,
// it waits for r to end.
func waitFor(ctx context.Context, s *State, r request, done chan error) error {
	w := &waited{request: r}
	if err := s.enqueue(w); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-s.exit:
		return wait(s, done)
	case <-ctx.Done():
		if w.phase.CompareAndSwap(waiting, abandoned) {
			return ctx.Err()
		}
		return wait(s, done)
	}
}

// wait returns the error that done receives, or errClosed when the owner stops first.
func wait(s *State, done chan error) error {
	select {
	case err := <-done:
		return err
	case <-s.exit:
		select {
		case err := <-done:
			return err
		default:
			return errors.Join(errClosed, s.Err())
		}
	}
}

// Snapshot returns the durable state after every entry that Durable queued before the
// call.
func (s *State) Snapshot() (*Snapshot, error) {
	var snap *Snapshot
	err := s.ask(func() error {
		snap = s.core.snapshot()
		return nil
	})
	return snap, err
}
