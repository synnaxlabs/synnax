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
	"fmt"
	"maps"
	"math"
	"slices"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/channel"
	claims "github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var (
	// ErrWriteConflict is returned when a write overlaps existing data.
	ErrWriteConflict = errors.Wrap(
		validate.ErrValidation,
		"write overlaps with existing data in database",
	)
	// errConflict is the error of a writer open or a commit that reaches stored data.
	errConflict = errors.Wrap(ErrWriteConflict, "write conflict")
	// ErrExhausted is returned by NewAlignment when every stored alignment number is
	// given out.
	ErrExhausted = errors.New("alignment numbers are exhausted")
)

const (
	// firstBlock and laterBlock are how many values a Reserve gives out: the first of
	// an open, then each after it.
	firstBlock = 16
	laterBlock = 1024
)

// WriterKey is a key that a writer writes, with the data type code of its samples.
type WriterKey struct {
	Key      uint32
	DataType uint8
}

// WriterConfig is the configuration of a writer.
type WriterConfig struct {
	// Keys are the keys that the writer writes. Each is timed by Clock.
	//
	// [OPTIONAL]
	Keys []WriterKey
	// Clock is the clock key of every key. A writer that writes data against stored
	// stamps does not list its clock in Keys, and pins the clock over its commits.
	//
	// [OPTIONAL]
	Clock uint32
	// Continuing rechecks a clock from PickClocks, with the rule of an idle pick when
	// Idle is set. Include Clock in Keys.
	//
	// [OPTIONAL]
	Continuing bool
	// Offers are the offers that PickClocks took when it picked Clock.
	//
	// [OPTIONAL]
	Offers []Offer
	// Start is the first stamp that the writer may write.
	//
	// [OPTIONAL]
	Start telem.TimeStamp
	// Idle opens the writer with claims that hold no time until ClaimFrom gives them a
	// start. Start then selects the clock and open segments. A second writer that is
	// not bounded still fails to open on a key of an idle one.
	//
	// [OPTIONAL]
	Idle bool
	// Bounded makes each claim cover one nanosecond at Start and grow to the end of
	// each commit. A claim that is not bounded runs from Start to the end of time.
	//
	// [OPTIONAL]
	Bounded bool
	// Inheriting opens the writer with no claim on a key that another writer that is
	// not bounded holds, so that a handoff can give it the key. Without Inheriting, the
	// open fails on such a key.
	//
	// [OPTIONAL]
	Inheriting bool
	// Drops is the value of State.Drops when the caller read the channels of Keys and
	// Clock. The open fails with a not-found error when a later Drop dropped one of
	// them.
	Drops uint64
	// Holder names the writer in the HeldError of a refusal that reaches its claim. The
	// state copies it into the refusal and never reads it.
	//
	// [OPTIONAL]
	Holder any
}

// claim is the time range that a writer may write on one key, or that a delete holds. A
// pin keeps stamps that a writer writes against from a delete, and conflicts with no
// writer.
type claim struct {
	w          *Writer
	start, end telem.TimeStamp
	bounded    bool
	pinned     bool
	// idle is true until ClaimFrom of its writer. An idle claim holds no time.
	idle bool
	// withheld is true only inside a call that keeps the claim over samples that its
	// writer has not committed.
	withheld bool
	// cuts is true for a claim of BeginCuts, which deletes and writers wait for.
	cuts bool
	// stored is the entry of the key in the stored of the writer, or nil before the
	// first commit of the key under the claim.
	stored *storedRecord
	// carried is true when the writer holds the key only after a move of its whole
	// clock, and does not list it.
	carried bool
	// released closes when the delete of a claim with no writer releases it.
	released chan struct{}
}

func (c *claim) reaches(first, last telem.TimeStamp) bool {
	return !c.idle && first <= c.end && last >= c.start
}

// store adds r, a commit of samples of key by the writer of c, to what it stored.
func (c *claim) store(key uint32, r storedRecord) {
	if c.stored == nil {
		c.stored = c.w.storedOf(key)
	}
	r.own = r.own && !c.carried
	*c.stored = c.stored.merge(r)
}

// blocks reports whether c blocks d, the claim of a delete of the key of c. The end of
// a pin moves over the stamps that its writer commits against, so a pin that starts
// before the end of d blocks it when d is a claim of BeginCuts.
func (c *claim) blocks(d *claim) bool {
	return c.reaches(d.start, d.end) || d.cuts && c.pinned && c.start <= d.end
}

// claimed returns the time range from start to the stamp end, which runs to the end of
// time when end is math.MaxInt64.
func claimed(start, end telem.TimeStamp) telem.TimeRange {
	if end == math.MaxInt64 {
		return telem.TimeRange{Start: start, End: telem.TimeStampMax}
	}
	return telem.TimeRange{Start: start, End: end + 1}
}

// held returns the refusal of refused, a time range of key that c reaches, which names
// the holder of the writer of c, or none for a delete. The refusal of a commit also
// matches validate.ErrValidation.
func (c *claim) held(key uint32, refused telem.TimeRange, commit bool) error {
	return heldBy(c.w, key, claimed(c.start, c.end), refused, commit)
}

// heldBy returns the refusal of refused, a time range of key that the time range held
// of w reaches. It names the holder of w, or none when w is nil.
func heldBy(w *Writer, key uint32, held, refused telem.TimeRange, commit bool) error {
	var holders []any
	if w != nil {
		holders = []any{w.cfg.Holder}
	}
	return channel.Wrap(key, claims.NewHeldError(held, refused, holders, commit))
}

// owner names what holds c in an error: a writer, or a delete, which has none.
func (c *claim) owner() string {
	if c.w == nil {
		return "a delete"
	}
	return "another writer"
}

// Writer is the state of one Cesium writer: its claims and the open segment that it
// holds for each key. Its calls block until the owner runs them. A Writer is not safe
// for concurrent use.
type Writer struct {
	s    *State
	cfg  WriterConfig
	done chan error
	// commit is the request of each Commit. The owner's answer is its last use of it.
	commit commitRequest
	// ended is the request of each Ended, as commit is of each Commit.
	ended endedRequest
	// next is the alignment that Publish set last. It is atomic because the owner reads
	// it for the Cursor of another writer while the writer writes.
	next atomic.Uint64
	// pre holds the preloads of the call in progress.
	pre preloads
	// The fields below belong to the owner.
	claims map[uint32]*claim
	held   map[uint32]*segEntry
	types  map[uint32]uint8
	// listed holds each key of cfg.Keys. types also holds the keys that w only carries
	// after a move of a whole clock.
	listed set.Set[uint32]
	// last holds the last pointer of the segment of each key that w claims and sealed
	// last. A commit in the next segment of the key can go on with it.
	last map[uint32]Pointer
	// sealing holds each segment that w sealed in view and whose Seal may not be
	// durable yet, in the order of the seals. A take back takes them back too.
	sealing []*segEntry
	// unclaimed holds the refusal of a write of each key of w that another writer
	// claims. The caller reads it between the calls of w.
	unclaimed map[uint32]error
	// stored holds what w itself committed of each key. It stays with w when the key
	// moves to another writer.
	stored map[uint32]*storedRecord
	// left holds the stored of each key of w of the writers that closed since w opened.
	left map[uint32]storedRecord
	// gained holds the gain of each key that w claims since a move or a ClaimFree. The
	// caller reads it between the calls of w.
	gained map[uint32]Gain
	// pin is the pin of the clock of a writer that took its clock, which keeps the
	// stamps of its earlier commits until Unpin or Close.
	pin *claim
	// stretch is the alignment number of the last stretch that the commits of the
	// writer entered, or zero before its first commit. from is the first stamp that
	// they stored in it.
	stretch uint32
	from    telem.TimeStamp
	// number is the alignment number of the stretch that the writer took last, from
	// NewAlignment or a Continue that goes on, or zero before its first.
	number uint32
	// uncommitted is the alignment of the first stamp of the clock that w has not
	// committed in that stretch, or zero before its first stretch.
	uncommitted telem.Alignment
}

// call queues r for the owner and waits for its error.
func (w *Writer) call(r request) error {
	if err := w.s.enqueue(r); err != nil {
		return err
	}
	return wait(w.s, w.done)
}

type openRequest struct {
	checkOnly bool
	w         *Writer
	// released is that of the delete claim that the open waits for, or nil when the
	// open ran. The owner sets it before it answers.
	released <-chan struct{}
}

func (r *openRequest) fail(err error) { r.w.done <- err }

func (r *openRequest) run(s *State) {
	var err error
	r.released, err = s.openWriter(r.w, r.checkOnly)
	r.w.done <- err
}

// CheckOpen checks admission without taking claims or segments. Set Clock to zero to
// check the data keys before a lease.
func (s *State) CheckOpen(ctx context.Context, cfg WriterConfig) error {
	_, err := s.requestOpen(ctx, cfg, true)
	return err
}

// OpenWriter opens a writer of cfg. It returns ErrClockTaken when a clock selected by
// PickClocks can no longer continue. It returns an error that wraps channel.ErrNotFound
// when one of its keys or its clock has a live delete intent, or when a Drop after
// cfg.Drops dropped one of its keys. When its claim of a key it writes or of its clock
// reaches the claim of a delete, it waits until the delete releases it and tries again.
// It returns an error that wraps validate.ErrValidation when the start lies in stored
// data of one of its keys, and a claim.HeldError of the key when a bounded claim starts
// inside the claim of another writer, or when the writer is not bounded and another
// writer that is not bounded holds the key. An idle writer skips delete waits and
// stored range checks. An inheriting writer gets no claim on such a key instead, and
// Unclaimed returns the refusal of its writes of that key. The writer takes over each
// open segment of its claimed keys that no writer holds, when it has the same clock,
// type, and version, and every commit of it is durable. The open queues until Run runs
// it: when ctx ends first, or during a wait, OpenWriter returns the error of ctx, and
// the writer never opens.
func (s *State) OpenWriter(ctx context.Context, cfg WriterConfig) (*Writer, error) {
	return s.requestOpen(ctx, cfg, false)
}

func (s *State) requestOpen(
	ctx context.Context,
	cfg WriterConfig,
	checkOnly bool,
) (*Writer, error) {
	w := &Writer{
		pre:       preloads{ordered: true},
		s:         s,
		cfg:       cfg,
		done:      make(chan error, 1),
		types:     make(map[uint32]uint8, len(cfg.Keys)),
		listed:    make(set.Set[uint32], len(cfg.Keys)),
		unclaimed: map[uint32]error{},
	}
	if !checkOnly {
		w.claims = map[uint32]*claim{}
		w.held = map[uint32]*segEntry{}
		w.last = map[uint32]Pointer{}
	}
	for _, k := range cfg.Keys {
		w.types[k.Key] = k.DataType
		w.listed.Add(k.Key)
	}
	for {
		r := &openRequest{w: w, checkOnly: checkOnly}
		if err := s.preloaded(&w.pre, func() error {
			return waitFor(ctx, s, r, w.done)
		}); err != nil {
			return nil, err
		}
		if r.released == nil {
			return w, nil
		}
		select {
		case <-r.released:
		case <-s.exit:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// openWriter opens w, or returns the released channel of a delete claim that the claim
// of w reaches, before it checks the stored data that the delete changes.
func (s *State) openWriter(w *Writer, checkOnly bool) (<-chan struct{}, error) {
	clear(w.unclaimed)
	start, end := w.claimFrom(w.cfg.Start)
	keys := slices.Collect(maps.Keys(w.types))
	if !checkOnly || w.cfg.Clock != 0 {
		keys = append(keys, w.cfg.Clock)
	}
	released, err := s.admit(w, keys, start, end)
	if err != nil || released != nil || checkOnly {
		return released, err
	}
	for _, key := range keys {
		if _, ok := w.claims[key]; ok {
			continue
		}
		if _, ok := w.unclaimed[key]; ok {
			continue
		}
		_, written := w.types[key]
		c := &claim{
			w:       w,
			start:   start,
			end:     end,
			bounded: w.cfg.Bounded,
			pinned:  !written,
			idle:    w.cfg.Idle && written,
		}
		w.claims[key] = c
		ch := s.core.channel(key)
		ch.claims = append(ch.claims, c)
	}
	s.writers = append(s.writers, w)
	s.takeOver(w)
	s.storeKeysIfChanged()
	s.reserveForOpen(len(w.types))
	return nil, nil
}

// claimFrom returns the start and end of a claim of w from start.
func (w *Writer) claimFrom(start telem.TimeStamp) (telem.TimeStamp, telem.TimeStamp) {
	if w.cfg.Bounded {
		return start, start
	}
	return start, math.MaxInt64
}

// admit checks a claim of w from start to end as an open of w does. It returns the
// released channel of a delete claim that the claim reaches, before it checks the
// stored data that the delete changes.
func (s *State) admit(
	w *Writer,
	keys []uint32,
	start, end telem.TimeStamp,
) (<-chan struct{}, error) {
	if w.cfg.Continuing && (s.core.dropped[w.cfg.Clock] > w.cfg.Drops ||
		!s.core.canContinue(w.cfg.Clock, start) ||
		w.cfg.Idle && !s.core.endsWithKeys(w.cfg.Clock, keys, w.cfg.Offers)) {
		return nil, ErrClockTaken
	}
	if err := s.core.checkDropped(keys, w.cfg.Drops); err != nil {
		return nil, err
	}
	if err := s.core.liveIntent(keys); err != nil {
		return nil, err
	}
	if !w.cfg.Idle {
		for _, key := range keys {
			if released := s.core.deleting(key, start, end); released != nil {
				return released, nil
			}
		}
	}
	if _, written := w.types[w.cfg.Clock]; !written {
		if released := s.cutting(w.cfg.Clock, start); released != nil {
			return released, nil
		}
	}
	return nil, s.checkReach(w, start, end)
}

// deleting returns the released channel of a delete claim on key that reaches start to
// end, or nil.
func (c *core) deleting(key uint32, start, end telem.TimeStamp) <-chan struct{} {
	if ch := c.channels[key]; ch != nil {
		for _, o := range ch.claims {
			if o.w == nil && o.reaches(start, end) {
				return o.released
			}
		}
	}
	return nil
}

// cutting returns the released channel of a claim of BeginCuts on clock that can take
// out stamps against which a writer from start, with a pin on clock, commits, or nil.
func (s *State) cutting(clock uint32, start telem.TimeStamp) <-chan struct{} {
	if ch := s.core.channels[clock]; ch != nil {
		for _, o := range ch.claims {
			if o.cuts && start <= o.end {
				return o.released
			}
		}
	}
	return nil
}

// checkReach returns an error when w, which claims from start to end, starts inside the
// stored data of one of its keys, or when its claim reaches the claim of another
// writer. For an inheriting w, each key that another writer that is not bounded holds
// goes to w.unclaimed with its refusal instead.
func (s *State) checkReach(w *Writer, start, end telem.TimeStamp) error {
	for _, k := range w.cfg.Keys {
		held, err := s.checkKeyReach(w, k.Key, start, end)
		if err == nil && held != nil && !w.cfg.Inheriting {
			err = held
		}
		if err != nil {
			return s.missingFirst(w, err)
		}
		if held != nil {
			w.unclaimed[k.Key] = held
		}
	}
	if w.pre.missing {
		return errMissing
	}
	return nil
}

// missingFirst returns errMissing in place of err, the refusal of a step of w, when the
// preload of w lacks records that the step needs, since those records can change the
// refusal.
func (s *State) missingFirst(w *Writer, err error) error {
	if w.pre.missing {
		return errMissing
	}
	return err
}

// checkKeyReach returns an error when w, which claims key from start to end, starts
// inside the stored data of key, or when w is bounded and its claim reaches the claim
// of another writer on it. When w is not bounded and another writer that is not bounded
// holds key, it returns that writer's refusal of w as held, and an inheriting w then
// skips the check of the stored data.
func (s *State) checkKeyReach(
	w *Writer,
	key uint32,
	start, end telem.TimeStamp,
) (held, err error) {
	if !w.cfg.Bounded {
		if o := s.holder(w, key); o != nil {
			held = reachError(o, key, start, end)
		}
	}
	// An inheriting w gets the key after its stored data.
	if !w.cfg.Idle && (held == nil || !w.cfg.Inheriting) {
		if err = s.checkStored(w, key, start); err != nil {
			return nil, err
		}
	}
	ch := s.core.channels[key]
	if ch == nil || !w.cfg.Bounded || w.cfg.Idle {
		return held, nil
	}
	for _, o := range ch.claims {
		if !o.pinned && o.w != nil && o.w != w && o.reaches(start, start) {
			return nil, reachError(o, key, start, end)
		}
	}
	return nil, nil
}

// holder returns the claim on key of a writer other than w that is not bounded, or nil.
func (s *State) holder(w *Writer, key uint32) *claim {
	ch := s.core.channels[key]
	if ch == nil {
		return nil
	}
	for _, o := range ch.claims {
		if !o.pinned && !o.bounded && o.w != nil && o.w != w {
			return o
		}
	}
	return nil
}

// startAfter returns the start of the claim on key that w takes from another writer, or
// after one closed: the start of w, or the end of the newest stored sample of the key
// when that is later.
func (w *Writer) startAfter(key uint32) telem.TimeStamp {
	return max(w.cfg.Start, w.s.core.channel(key).last()+1)
}

// checkStored returns an error that wraps validate.ErrValidation when start lies inside
// the stored data of key. It leaves out the part records that w.pre lacks.
func (s *State) checkStored(w *Writer, key uint32, start telem.TimeStamp) error {
	ch := s.core.channels[key]
	if ch == nil {
		return nil
	}
	if p, ok := w.pre.overlaps(ch, start, start); ok {
		return errors.Wrapf(
			errConflict,
			"writer of key %d starts at %d, inside its stored data from %d to %d",
			key,
			start,
			p.First,
			p.Last,
		)
	}
	return nil
}

// reachError returns the refusal of a writer of key that claims from start to end by o.
func reachError(o *claim, key uint32, start, end telem.TimeStamp) error {
	return errors.Wrapf(
		o.held(key, claimed(start, end), false),
		"writer of key %d starting at %d reaches the claim of %s from %d",
		key,
		start,
		o.owner(),
		o.start,
	)
}

// checkDropped returns an error that wraps channel.ErrNotFound for the first of keys
// that a Drop after drops took, where drops is the value of Drops when the caller read
// the channels of keys.
func (c *core) checkDropped(keys []uint32, drops uint64) error {
	for _, key := range keys {
		if c.dropped[key] > drops {
			return channel.Wrap(key, channel.ErrNotFound)
		}
	}
	return nil
}

// liveIntent returns an error that wraps channel.ErrNotFound for the first of keys with
// a live delete intent.
func (c *core) liveIntent(keys []uint32) error {
	for _, key := range keys {
		if c.intents.Contains(key) {
			return errors.Wrapf(channel.ErrNotFound, "key %d has a delete intent", key)
		}
	}
	return nil
}

// takeOver gives w, for each key it writes, an open segment that no writer holds, whose
// commits are all durable, and whose last stamp is before the start of w, with the
// clock, data type, and version of w. It takes the segment whose last pointer ends the
// stretch that the clock keeps, so w can go on with that stretch, or else the first.
func (s *State) takeOver(w *Writer) {
	for key, t := range w.types {
		if _, ok := w.unclaimed[key]; !ok {
			s.takeOverKey(w, key, t, w.cfg.Start)
		}
	}
}

// takeOverKey gives w the open segment of key, of data type t, that takeOver would give
// it, for a first stamp at start.
func (s *State) takeOverKey(w *Writer, key uint32, t uint8, start telem.TimeStamp) {
	kept := s.core.stretches[w.cfg.Clock]
	end := telem.NewAlignment(kept.Number, kept.Next)
	var taken *segEntry
	for _, seg := range s.core.channels[key].segs {
		if seg.holder != nil || seg.vis.Sealed || seg.vis.Clock != w.cfg.Clock ||
			seg.vis.DataType != t || seg.vis.Version != s.cfg.Version ||
			!seg.dur.created || seg.dur.length != seg.vis.Length ||
			!endsBefore(seg.vis, start) {
			continue
		}
		if taken == nil {
			taken = seg
		}
		if kept.Number != 0 && endsAt(seg.vis, end) {
			taken = seg
			break
		}
	}
	if taken != nil {
		taken.holder = w
		w.held[key] = taken
	}
}

// endsAt returns true when the last pointer of seg ends right before the alignment a.
func endsAt(seg Segment, a telem.Alignment) bool {
	p, ok := seg.Pointers.Last()
	return ok && p.next() == a
}

// endsBefore returns true when the last stamp of seg is before at, or seg has none.
func endsBefore(seg Segment, at telem.TimeStamp) bool {
	p, ok := seg.Pointers.Last()
	return !ok || p.Last < at
}

// Held returns the open segment that w holds for key, and false when it holds none. It
// returns the error of a failed or closed state.
func (w *Writer) Held(key uint32) (Segment, bool, error) {
	r := &heldRequest{w: w, key: key}
	if err := w.call(r); err != nil {
		return Segment{}, false, err
	}
	return r.seg, r.ok, nil
}

type heldRequest struct {
	w   *Writer
	key uint32
	seg Segment
	ok  bool
}

func (r *heldRequest) fail(err error) { r.w.done <- err }

func (r *heldRequest) run(*State) {
	if seg, ok := r.w.held[r.key]; ok {
		r.seg, r.ok = seg.vis, true
	}
	r.w.done <- nil
}

type segmentRequest struct {
	w        *Writer
	key      uint32
	dataType uint8
	id       uint64
}

func (r *segmentRequest) fail(err error) { r.w.done <- err }

func (r *segmentRequest) run(s *State) {
	if err := s.checkNewSegment(r); err != nil {
		r.w.done <- err
		return
	}
	if s.nextID >= s.core.limits.Segments {
		s.park(r)
		return
	}
	s.newSegment(r)
	s.reserveAhead()
	r.w.done <- nil
}

type alignmentRequest struct {
	w      *Writer
	number uint64
}

func (r *alignmentRequest) fail(err error) { r.w.done <- err }

func (r *alignmentRequest) run(s *State) {
	switch {
	case s.nextAlign < s.core.limits.Alignments:
		r.number = s.nextAlign
		r.w.number = uint32(r.number)
		r.w.uncommitted = telem.NewAlignment(r.w.number, 0)
		s.nextAlign++
		s.reserveAhead()
		r.w.done <- nil
	case s.core.limits.Alignments >= uint64(telem.LeadingDomain):
		r.w.done <- ErrExhausted
	default:
		s.park(r)
	}
}

// NewSegment gives out a segment identity, registers a new open segment of key that w
// holds, and returns its identity. The caller logs its Create. It returns an error that
// wraps validate.ErrValidation when w does not write key, or already holds one.
func (w *Writer) NewSegment(key uint32) (uint64, error) {
	r := &segmentRequest{w: w, key: key}
	if err := w.call(r); err != nil {
		return 0, err
	}
	return r.id, nil
}

func (s *State) checkNewSegment(r *segmentRequest) error {
	t, ok := r.w.types[r.key]
	switch {
	case !ok:
		return errors.Wrapf(
			validate.ErrValidation,
			"writer does not write key %d",
			r.key,
		)
	case r.w.held[r.key] != nil:
		return errors.Wrapf(
			validate.ErrValidation,
			"writer holds open segment %d of key %d",
			r.w.held[r.key].vis.ID,
			r.key,
		)
	}
	r.dataType = t
	return nil
}

func (s *State) newSegment(r *segmentRequest) {
	id := s.nextID
	s.nextID++
	seg := &segEntry{key: r.key, holder: r.w, vis: Segment{
		ID:       id,
		Clock:    r.w.cfg.Clock,
		Version:  s.cfg.Version,
		DataType: r.dataType,
	}, visSpan: noSpan(), dur: durable{span: noSpan()}}
	s.core.addSegment(seg)
	ch := s.core.channel(r.key)
	ch.insert(seg)
	ch.publish()
	s.storeKeysIfChanged()
	r.w.held[r.key] = seg
	r.id = id
}

// blocks counts the blocks of each kind of value that the owner reserved.
type blocks struct{ segments, alignments int }

func block(n int) uint64 {
	if n == 1 {
		return firstBlock
	}
	return laterBlock
}

// room returns how many values from next are below limit.
func room(next, limit uint64) uint64 {
	if next >= limit {
		return 0
	}
	return limit - next
}

// reserveAhead appends a Reserve when none is in flight and a kind of value has at most
// half a block left below its durable limit.
func (s *State) reserveAhead() {
	l := s.core.limits
	if s.core.reserved != l {
		return
	}
	next, before := l, s.blocks
	if room(s.nextID, l.Segments) <= block(s.blocks.segments)/2 {
		s.blocks.segments++
		next.Segments = max(l.Segments, s.nextID) + block(s.blocks.segments)
	}
	leading := uint64(telem.LeadingDomain)
	if l.Alignments < leading &&
		room(s.nextAlign, l.Alignments) <= block(s.blocks.alignments)/2 {
		s.blocks.alignments++
		next.Alignments = min(
			max(l.Alignments, s.nextAlign)+block(s.blocks.alignments),
			leading,
		)
	}
	s.appendReserve(next, before)
}

// reserveForOpen appends a Reserve at the open of a writer of keys when none is in
// flight and the room below the durable limits is less than a segment of each key,
// one more, and an alignment number. The Reserve gives out at most laterBlock values,
// so the first write of a writer of more than 1,023 keys can still wait for a second
// one. The open does not wait for the Reserve.
func (s *State) reserveForOpen(keys int) {
	l := s.core.limits
	if s.core.reserved != l {
		return
	}
	next, before := l, s.blocks
	if room(s.nextID, l.Segments) < uint64(keys)+1 {
		s.blocks.segments++
		next.Segments = max(l.Segments, s.nextID) +
			min(max(firstBlock, uint64(keys)+1), laterBlock)
	}
	leading := uint64(telem.LeadingDomain)
	if l.Alignments < leading && room(s.nextAlign, l.Alignments) == 0 {
		s.blocks.alignments++
		next.Alignments = min(
			max(l.Alignments, s.nextAlign)+block(s.blocks.alignments),
			leading,
		)
	}
	s.appendReserve(next, before)
}

// appendReserve appends a Reserve that raises the limits to next, unless next equals
// the durable limits. A refusal of it restores the blocks to before.
func (s *State) appendReserve(next Limits, before blocks) {
	if next == s.core.limits {
		return
	}
	s.core.reserved, s.refusedBlocks = next, before
	s.entry.Reset()
	s.entry.Add(&log.Reserve{Segments: next.Segments, Alignments: next.Alignments})
	s.cfg.Append(&s.entry)
}

// park holds r until a durable Reserve raises the limit that it needs, or the log
// refuses the Reserve.
func (s *State) park(r request) {
	s.parked = append(s.parked, r)
	s.reserveAhead()
}

func (s *State) unpark() {
	parked := s.parked
	s.parked = nil
	for _, r := range parked {
		r.run(s)
	}
}

func (s *State) failParked(err error) {
	for _, r := range s.parked {
		r.fail(err)
	}
	s.parked = nil
}

type refusedRequest struct {
	records []log.Record
	err     error
}

func (*refusedRequest) fail(error) {}

func (r *refusedRequest) run(s *State) {
	s.endDeletes(r.records, r.err)
	s.endCheck(r.records, r.err)
	s.endReplace(r.records, r.err)
	reserve := false
	var e log.Entry
	for _, rec := range r.records {
		switch rec := rec.(type) {
		case *log.Reserve:
			reserve = true
		case *log.Seal:
			seg := s.core.segments[rec.Segment]
			switch {
			case seg == nil:
			case seg.unused() && !seg.sealRetried && !s.core.intents.Contains(seg.key):
				seg.sealRetried = true
				seal := *rec
				e.AddDeleteSeal(&seal)
			default:
				seg.sealDue = true
			}
		}
	}
	if e.Len() > 0 {
		s.cfg.Append(&e)
	}
	if reserve {
		s.core.reserved = s.core.limits
		s.blocks = s.refusedBlocks
		s.failParked(r.err)
	}
}

// Refused queues the refusal of an entry of records by the log, with the error err that
// refused it. A refused Reserve fails every request that waits for its values, and a
// refused delete ends, with err. The first refused Seal of a segment that no writer
// holds and no pointer uses goes back to the log at once, in an entry that may use the
// delete reserve, since it frees a file. The state logs any other refused Seal again
// with the delete that empties its segment, or else in the first entry of the next log.
// A refused Seal of a key with a live delete intent waits for the Drop of the key.
// Refused returns at once.
func (s *State) Refused(records []log.Record, err error) error {
	return s.enqueue(&refusedRequest{records: records, err: err})
}

// NewAlignment gives out the alignment number of a new stretch. It returns ErrExhausted
// when every number below the numbers of unstored data is given out.
func (w *Writer) NewAlignment() (uint32, error) {
	r := &alignmentRequest{w: w}
	if err := w.call(r); err != nil {
		return 0, err
	}
	return uint32(r.number), nil
}

// Backfill names a record of a Commit and a channel that may hold a later sample.
type Backfill struct {
	// Commit is the index of the record in the commits of the call.
	Commit int
	// Key is the key of the channel.
	Key uint32
	// Uncertain means that only the upper bound in parts is later. Check the parts
	// for a later sample before reporting a history change.
	Uncertain bool
}

type commitRequest struct {
	w        *Writer
	withheld []uint32
	commits  []*log.Commit
	// backfills is the answer to the caller. The owner fills it before it answers.
	backfills []Backfill
}

func (r *commitRequest) fail(err error) { r.w.done <- err }

func (r *commitRequest) run(s *State) {
	r.w.done <- s.commitVisible(r)
}

// Commit checks the records of one commit against the claims and the stored data of
// their keys, each against the view that the records before it leave, and makes the
// samples of all of them visible, or of none. The caller logs them at its next sync.
// withheld holds the keys of w with uncommitted samples that can lie before those of
// the commit. The claim of each still covers them, so no other writer stores in their
// time. After the first commit of w, commit each stretch that w took before w takes the
// next. Commit returns an error that wraps validate.ErrValidation when a record
// overlaps stored data of a key, a claim.HeldError of the key, which also wraps
// validate.ErrValidation, when a record reaches the claim of another writer or a
// delete, or when the stamps that it needs of the clock reach the claim of a delete,
// and another error when a record breaks a value rule. When a record reaches the claim
// of a BeginCuts, it waits until that delete ends and tries again.
//
// Commit returns the channels that may already hold a sample after each record, in
// commit and slot order. Later samples of this call do not count. The result is valid
// until the next Commit.
func (w *Writer) Commit(
	withheld []uint32,
	commits ...*log.Commit,
) ([]Backfill, error) {
	for {
		w.commit = commitRequest{
			w:         w,
			withheld:  withheld,
			commits:   commits,
			backfills: w.commit.backfills,
		}
		err := w.s.preloaded(&w.pre, func() error { return w.call(&w.commit) })
		w.commit.withheld, w.commit.commits = nil, nil
		if err == nil {
			return w.commit.backfills, nil
		}
		cut, ok := errors.AsType[cutError](err)
		if !ok {
			return nil, err
		}
		select {
		case <-cut.released:
		case <-w.s.exit:
		}
	}
}

// withhold marks the claims of keys as withheld, for the walk over the claims of w that
// clears the marks.
func (w *Writer) withhold(keys []uint32) {
	for _, key := range keys {
		w.claims[key].withheld = true
	}
}

// enters returns true when a record that starts at first in stretch number is of a
// later stretch than the commits of w before it. A key that w withheld can store
// samples of an earlier one.
func (w *Writer) enters(number uint32, first telem.TimeStamp) bool {
	switch {
	case w.stretch == 0:
		return true
	case number == w.stretch:
		return false
	case w.number != 0:
		return number == w.number
	default:
		// A writer that does not write its clock takes no number, and stores its
		// samples in the order of their stamps.
		return first > w.from
	}
}

// cutError is the answer to a commit that reaches a claim of BeginCuts, which closes
// released when it ends.
type cutError struct{ released <-chan struct{} }

// Error implements error.
func (cutError) Error() string { return "commit reaches a cut in flight" }

// grown is the visible view of a segment that the records of a commit in check leave.
// changed is true once a record grows it.
type grown struct {
	seg             *segEntry
	ptrs            Pointers
	span            span
	length, tailCRC uint32
	changed         bool
}

// grownView returns the view of seg that the records of the commit in check leave.
func (s *State) grownView(seg *segEntry) *grown {
	for i := range s.grown {
		if s.grown[i].seg == seg {
			return &s.grown[i]
		}
	}
	s.grown = append(s.grown, grown{
		seg:     seg,
		ptrs:    seg.vis.Pointers,
		span:    seg.visSpan,
		length:  seg.vis.Length,
		tailCRC: seg.vis.TailCRC,
	})
	return &s.grown[len(s.grown)-1]
}

// checkVisible checks c against the views that the records before it leave, and grows
// those views by c. It leaves out the stored data whose part records w.pre lacks.
func (s *State) checkVisible(w *Writer, c *log.Commit) error {
	if err := s.core.checkCommit(c); err != nil {
		return err
	}
	last := telem.TimeStamp(c.Last)
	for i, slot := range c.Slots {
		if err := checkOrder(c, i); err != nil {
			return err
		}
		seg := s.core.segments[slot.Segment]
		if seg == nil || seg.holder != w {
			return refuse("commit names segment %d, which the writer does not hold",
				slot.Segment)
		}
		g := s.grownView(seg)
		first, err := checkGrow(c, slot, seg.key, g.ptrs, g.length)
		if err != nil {
			return err
		}
		// Reads join the record to the pointer that it goes on with in a sealed
		// segment, so it holds the time between them, as an extended pointer does.
		if p, ok := w.last[seg.key]; ok && p.next() == telem.Alignment(c.Alignment) {
			first = min(first, p.Last+1)
		}
		ch := s.core.channels[seg.key]
		// The claim of an open writer names its holder, so it comes before the stored
		// data that the writer committed.
		for _, o := range ch.claims {
			if o.w != w && !o.pinned && o.reaches(first, last) {
				if o.cuts {
					return cutError{released: o.released}
				}
				return errors.Wrapf(
					o.held(seg.key, claimed(first, last), true),
					"commit of key %d from %d to %d reaches the claim of %s from %d",
					seg.key,
					first,
					last,
					o.owner(),
					o.start,
				)
			}
		}
		if p, ok := w.pre.overlaps(ch, first, last); ok {
			return errors.Wrapf(errConflict, "commit of key %d from %d to %d overlaps "+
				"its stored data from %d to %d", seg.key, first, last, p.First,
				p.Last)
		}
		if g.changed {
			if p, ok := overlapping(g.ptrs, g.span, first, last); ok {
				return errors.Wrapf(errConflict, "commit of key %d from %d to %d "+
					"overlaps an earlier record of its commit from %d to %d", seg.key,
					first, last, p.First, p.Last)
			}
		}
		g.ptrs, g.span, _ = growView(g.ptrs, g.span, g.length, c, slot)
		g.length, g.tailCRC, g.changed = slot.Length, slot.TailCRC, true
	}
	clock := w.cfg.Clock
	if _, written := w.types[clock]; written {
		return nil
	}
	// The pin of the clock keeps a delete from the stamps of the commit only when it
	// reaches them before the delete claims them.
	for _, o := range s.core.channels[clock].claims {
		if o.w == nil && o.reaches(telem.TimeStamp(c.First), last) {
			if o.cuts {
				return cutError{released: o.released}
			}
			return errors.Wrapf(
				o.held(clock, claimed(telem.TimeStamp(c.First), last), true),
				"commit against the stamps of clock %d from %d to %d reaches the "+
					"claim of a delete from %d",
				clock,
				c.First,
				last,
				o.start,
			)
		}
	}
	return s.checkStamps(w, c)
}

// checkStamps refuses c, a commit of w against the stored stamps of its clock, unless
// the visible pointers of the clock hold a stamp for each of its samples, with its
// first and last stamps at its ends. It passes c when w.pre lacks the part records of
// the clock.
func (s *State) checkStamps(w *Writer, c *log.Commit) error {
	clock := w.cfg.Clock
	a, first, last := telem.Alignment(c.Alignment), telem.TimeStamp(c.First),
		telem.TimeStamp(c.Last)
	if ch := s.core.channels[clock]; ch != nil {
		pl, loaded := w.pre.of(ch, first, last)
		if !loaded {
			return nil
		}
		ok, old := ch.holds(s.core.segments, a, c.Samples, first, last, false, pl)
		if ok {
			return s.checkShared(w, c, old)
		}
	}
	return errors.Wrapf(
		index.ErrDiscontinuous,
		"commit of %d samples at alignment %d from %d to %d finds no stored stamps "+
			"of clock %d",
		c.Samples,
		uint64(a),
		first,
		last,
		clock,
	)
}

// checkShared refuses c, a commit of w, when a key of c holds a sample at one of the
// alignments of c in a pointer that reaches old, the span of the pointers of unchecked
// clock segments that hold the stamps of c. Such a pointer of the key can end below the
// stamp of one of its samples, so the time test of checkVisible misses it. It skips
// each key whose part records w.pre lacks, so that one load brings them all.
func (s *State) checkShared(w *Writer, c *log.Commit, old span) error {
	if old.first > old.last {
		return nil
	}
	a := telem.Alignment(c.Alignment)
	for _, slot := range c.Slots {
		ch := s.core.channels[s.core.segments[slot.Segment].key]
		pl, loaded := w.pre.of(ch, old.first, old.last)
		if !loaded {
			continue
		}
		if p, ok := ch.sharing(a, c.Samples, old, pl); ok {
			return errors.Wrapf(
				errConflict,
				"commit of %d samples at alignment %d: key %d holds the sample at "+
					"alignment %d in its pointer from %d to %d, on clock stamps with no "+
					"check yet",
				c.Samples,
				uint64(a),
				ch.key,
				uint64(max(a, p.Alignment)),
				p.First,
				p.Last,
			)
		}
	}
	return nil
}

// commitVisible makes the records of r visible when each passes its check, and fills
// the backfills of r. It changes nothing when one fails.
func (s *State) commitVisible(r *commitRequest) error {
	w, commits := r.w, r.commits
	s.grown, r.backfills = s.grown[:0], r.backfills[:0]
	last := telem.TimeStampMin
	for _, c := range commits {
		if err := s.checkVisible(w, c); err != nil {
			return s.missingFirst(w, err)
		}
		last = max(last, telem.TimeStamp(c.Last))
	}
	if w.pre.missing {
		return errMissing
	}
	// entered is the start of the earliest stretch that the commits go into.
	entered := telem.TimeStampMax
	// The first commit of each stretch frees the time before it for another writer, as
	// a new domain of the old layout does, except for the withheld keys.
	for _, c := range commits {
		number := telem.Alignment(c.Alignment).DomainIndex()
		if start := telem.TimeStamp(c.First); w.enters(number, start) {
			w.stretch, w.from, entered = number, start, min(entered, start)
		}
	}
	w.withhold(r.withheld)
	for _, cl := range w.claims {
		switch {
		case cl.pinned || cl.withheld:
			cl.start, cl.withheld = min(cl.start, entered), false
		case entered < telem.TimeStampMax:
			cl.start = w.from
		default:
			cl.start = max(cl.start, w.from)
		}
		if cl.bounded || cl.pinned {
			cl.end = max(cl.end, last)
		}
	}
	own := w.lists(w.cfg.Clock)
	// The spans of the channels do not cover the samples of the call yet.
	for i, c := range commits {
		start := commitStart{
			alignment: telem.Alignment(c.Alignment),
			first:     telem.TimeStamp(c.First),
		}
		for _, slot := range c.Slots {
			seg := s.core.segments[slot.Segment]
			seg.commits = append(seg.commits, start)
			if seg.key == w.cfg.Clock && w.held[seg.key] == seg {
				w.uncommitted = start.alignment.AddSamples(c.Samples)
			}
			ch, last := s.core.channels[seg.key], telem.TimeStamp(c.Last)
			for _, cl := range ch.claims {
				if cl.w == w && !cl.pinned && !cl.bounded {
					cl.store(seg.key, storedRecord{
						first: start.first,
						end:   last + 1,
						own:   own,
					})
				}
			}
			if ch.last() > last {
				r.backfills = append(r.backfills, Backfill{
					Commit:    i,
					Key:       seg.key,
					Uncertain: ch.visSpan.last <= last,
				})
			}
		}
	}
	s.publishGrown()
	return nil
}

// publishGrown makes the grown views of the call visible, and publishes the Channel of
// each.
func (s *State) publishGrown() {
	for _, g := range s.grown {
		seg := g.seg
		n := seg.vis.Pointers.Len()
		seg.vis.Pointers, seg.visSpan = g.ptrs, g.span
		seg.vis.Length, seg.vis.TailCRC = g.length, g.tailCRC
		ch := s.core.channels[seg.key]
		ch.place(seg, n)
		ch.visSpan = ch.visSpan.join(g.span)
		ch.checkViews()
		ch.publish()
	}
}

type sealRequest struct {
	w    *Writer
	key  uint32
	seal log.Seal
}

func (r *sealRequest) fail(err error) { r.w.done <- err }

func (r *sealRequest) run(s *State) {
	seg, ok := r.w.held[r.key]
	if !ok {
		r.w.done <- errors.Wrapf(
			validate.ErrValidation,
			"writer holds no open segment of key %d",
			r.key,
		)
		return
	}
	r.seal = s.sealVisible(r.w, seg)
	s.core.channels[r.key].publish()
	r.w.done <- nil
}

// sealVisible seals seg in the visible view, takes it from w, and returns its Seal,
// which w logs.
func (s *State) sealVisible(w *Writer, seg *segEntry) log.Seal {
	s.core.channels[seg.key].seal(seg)
	seg.holder = nil
	delete(w.held, seg.key)
	w.keepLast(seg)
	w.sealing = slices.DeleteFunc(w.sealing, func(o *segEntry) bool {
		return !s.sealPending(o)
	})
	w.sealing = append(w.sealing, seg)
	return log.Seal{
		Segment: seg.vis.ID,
		Length:  seg.vis.Length,
		TailCRC: seg.vis.TailCRC,
	}
}

// Seal seals the open segment that w holds for key at its committed length, and returns
// the Seal that the caller logs. It returns an error that wraps validate.ErrValidation
// when w holds no open segment of key.
func (w *Writer) Seal(key uint32) (log.Seal, error) {
	r := &sealRequest{w: w, key: key}
	if err := w.call(r); err != nil {
		return log.Seal{}, err
	}
	return r.seal, nil
}

type sealEmptyRequest struct {
	w     *Writer
	seals []log.Seal
}

func (r *sealEmptyRequest) fail(err error) { r.w.done <- err }

func (r *sealEmptyRequest) run(s *State) {
	for _, seg := range r.w.held {
		if seg.vis.Length > 0 && seg.vis.Pointers.Len() == 0 {
			r.seals = append(r.seals, s.sealVisible(r.w, seg))
			s.core.channels[seg.key].publish()
		}
	}
	sortSeals(r.seals)
	r.w.done <- nil
}

// SealEmpty seals each open segment that w holds with committed bytes but no visible
// pointer, as a delete that empties the segment leaves it, and returns their Seals,
// which the caller logs.
func (w *Writer) SealEmpty() ([]log.Seal, error) {
	r := &sealEmptyRequest{w: w}
	if err := w.call(r); err != nil {
		return nil, err
	}
	return r.seals, nil
}

// Taken is the time range of the samples of a key that a take back took out of the
// visible view.
type Taken struct {
	// Key is the key whose samples the take back took.
	Key uint32
	// TimeRange holds every sample that the take back took.
	TimeRange telem.TimeRange
}

type takeBackRequest struct {
	w *Writer
	// unknown is true when the log may hold the entry that the take back covers.
	unknown bool
	seals   []log.Seal
	taken   []Taken
}

func (r *takeBackRequest) fail(err error) { r.w.done <- err }

func (r *takeBackRequest) run(s *State) {
	r.seals, r.taken = s.takeBack(r.w, r.unknown)
	r.w.done <- nil
}

// TakeBack takes the samples that no durable record covers out of the visible view of
// every segment that w holds, and of every segment that w sealed with a Seal that is
// not durable yet, seals each at its durable length, and returns their Seals, which
// the caller logs, and the samples it took, in key order. It returns no Seal that the
// state holds after a refusal. It also takes such samples out of each segment of a
// writer that pins the clock of w and needs the stamps that w took back, and returns
// them with its own. A segment with no durable Create leaves the state for OnDead
// instead. A writer calls it after a failed segment sync or a refused entry, with no
// entry of its own in the log queue.
func (w *Writer) TakeBack() ([]log.Seal, []Taken, error) {
	r := &takeBackRequest{w: w}
	if err := w.call(r); err != nil {
		return nil, nil, err
	}
	return r.seals, r.taken, nil
}

// TakeBackUnknown takes back as TakeBack does after a failed log sync, which leaves
// unknown until the next start whether the log holds the entry, and returns the samples
// it took. A segment with no durable Create keeps its file, sealed with no samples, so
// the replay at the next start names it or the orphan pass removes it. No Seal goes to
// the log.
func (w *Writer) TakeBackUnknown() ([]Taken, error) {
	r := &takeBackRequest{w: w, unknown: true}
	if err := w.call(r); err != nil {
		return nil, err
	}
	return r.taken, nil
}

func (s *State) takeBack(w *Writer, unknown bool) ([]log.Seal, []Taken) {
	var (
		seals   = make([]log.Seal, 0, len(w.held)+len(w.sealing))
		taken   []Taken
		sealing = w.sealing
	)
	// The sealed segments come first, in the order of their seals, so the last pointer
	// of each key ends at its newest segment.
	w.sealing = nil
	for _, seg := range sealing {
		if !s.sealPending(seg) {
			continue
		}
		if tr, ok := undurable(seg); ok {
			taken = append(taken, Taken{Key: seg.key, TimeRange: tr})
		}
		seals = s.takeBackSealed(w, seg, unknown, seals)
	}
	for _, seg := range w.held {
		if tr, ok := undurable(seg); ok {
			taken = append(taken, Taken{Key: seg.key, TimeRange: tr})
		}
		seals = s.takeBackSegment(w, seg, unknown, seals)
	}
	if unknown {
		// No Seal goes to the log, so none is pending.
		w.sealing = nil
	}
	taken = append(taken, s.pullBack(w, taken)...)
	sortSeals(seals)
	slices.SortFunc(taken, func(a, b Taken) int {
		return cmp.Or(
			cmp.Compare(a.Key, b.Key),
			cmp.Compare(a.TimeRange.Start, b.TimeRange.Start),
		)
	})
	return seals, taken
}

// undurable returns the time range of the visible samples of seg that no durable record
// covers, and false when there are none. Only a commit can extend the last durable
// pointer, with later stamps.
func undurable(seg *segEntry) (telem.TimeRange, bool) {
	sp, n := noSpan(), seg.dur.pointers.Len()
	for i, p := range seg.vis.Pointers.All() {
		if i >= n {
			sp = sp.cover(p)
		} else if d := seg.dur.pointers.At(i); p.Last != d.Last {
			sp = sp.cover(Pointer{First: d.Last + 1, Last: p.Last})
		}
	}
	if sp.first > sp.last {
		return telem.TimeRange{}, false
	}
	return sp.first.Range(sp.last + 1), true
}

// takeBackSegment takes seg, which w holds, back to its durable view, seals it there in
// view, and appends its Seal to seals. A segment with no durable Create leaves the
// state instead, unless unknown is true, and gets no Seal.
func (s *State) takeBackSegment(
	w *Writer,
	seg *segEntry,
	unknown bool,
	seals []log.Seal,
) []log.Seal {
	ch := s.core.channels[seg.key]
	// Visible data that is not durable is a suffix of vis, so samples leave when vis
	// runs past the durable length.
	gone := seg.vis.Length > seg.dur.length
	if !seg.dur.created && !unknown {
		delete(w.held, seg.key)
		s.discard(seg)
	} else {
		ch.toDurable(seg)
		seals = append(seals, s.sealVisible(w, seg))
	}
	ch.checkViews()
	if gone {
		ch.publishCut()
	} else {
		ch.publish()
	}
	return seals
}

// sealPending reports whether seg, which a writer sealed in view, is still in the state
// with no durable Seal.
func (s *State) sealPending(seg *segEntry) bool {
	return !seg.dur.sealed && s.core.segments[seg.vis.ID] == seg
}

// takeBackSealed takes seg, which w sealed in view with a Seal that is not durable,
// back to its durable view, keeps it sealed there, and appends its Seal at the durable
// length to seals. It appends none when unknown is true or the state holds a refused
// Seal of seg, which the state then logs at the new length. A segment with no durable
// Create leaves the state instead, unless unknown is true.
func (s *State) takeBackSealed(
	w *Writer,
	seg *segEntry,
	unknown bool,
	seals []log.Seal,
) []log.Seal {
	ch := s.core.channels[seg.key]
	gone := seg.vis.Length > seg.dur.length
	if !seg.dur.created && !unknown {
		s.discard(seg)
	} else {
		ch.toDurable(seg)
		resealDurable(w, ch, seg)
		if !unknown && !seg.sealDue {
			seals = append(seals, log.Seal{
				Segment: seg.vis.ID,
				Length:  seg.vis.Length,
				TailCRC: seg.vis.TailCRC,
			})
			w.sealing = append(w.sealing, seg)
		}
	}
	ch.checkViews()
	if gone {
		ch.publishCut()
	} else {
		ch.publish()
	}
	return seals
}

// resealDurable puts seg, a segment of ch that w sealed in view and that is back at its
// durable view, back in the sealed views, and keeps its last pointer for the next
// segment of w.
func resealDurable(w *Writer, ch *keyEntry, seg *segEntry) {
	ch.reseal(seg)
	w.keepLast(seg)
}

// keepLast keeps the last pointer of seg, which w sealed, for the next segment of its
// key. It keeps none for a key that w gave to another writer, which can store samples
// after that pointer before w claims the key again.
func (w *Writer) keepLast(seg *segEntry) {
	if _, claims := w.claims[seg.key]; !claims {
		return
	}
	if p, ok := seg.vis.Pointers.Last(); ok {
		w.last[seg.key] = p
	}
}

func sortSeals(seals []log.Seal) {
	slices.SortFunc(
		seals,
		func(a, b log.Seal) int { return cmp.Compare(a.Segment, b.Segment) },
	)
}

type switchRequest struct{ generation uint64 }

// run takes the durable snapshot that the head of the new log holds. It then seals each
// unheld open segment that is at a bound, then, while the durable pointers of the rest
// pass the OpenPointers of s, the ones with the most pointers. It appends the Seals
// with each Seal that the log refused, and hands the snapshot over. An unheld open
// segment that no durable Create made has no durable byte, so it leaves the state for
// the database to unlink. It logs no Seal of a key with a live delete intent, not even
// a refused one: the new log can hold the Drop of the key first, and the Drop takes the
// segments out.
func (r *switchRequest) run(s *State) {
	snap := s.core.switchHead(r.generation)
	var (
		seals []log.Seal
		kept  []*segEntry
		total int
	)
	now := s.cfg.Now()
	for _, seg := range s.core.segments {
		switch {
		case seg.dur.created && s.core.intents.Contains(seg.key):
		case seg.sealDue:
			seg.sealDue = false
			seals = append(seals, log.Seal{
				Segment: seg.vis.ID,
				Length:  seg.vis.Length,
				TailCRC: seg.vis.TailCRC,
			})
		case seg.holder != nil || seg.vis.Sealed:
		case !seg.dur.created:
			s.discard(seg)
			s.core.channels[seg.key].publish()
		case s.atBound(seg.vis, now):
			seals = append(seals, s.sealUnheld(seg))
		default:
			kept = append(kept, seg)
			total += seg.dur.pointers.Len()
		}
	}
	slices.SortFunc(kept, func(a, b *segEntry) int {
		return cmp.Or(
			cmp.Compare(b.dur.pointers.Len(), a.dur.pointers.Len()),
			cmp.Compare(a.vis.ID, b.vis.ID),
		)
	})
	for _, seg := range kept {
		if total <= s.cfg.OpenPointers {
			break
		}
		seals = append(seals, s.sealUnheld(seg))
		total -= seg.dur.pointers.Len()
	}
	sortSeals(seals)
	if len(seals) > 0 {
		var e log.Entry
		for i := range seals {
			e.Add(&seals[i])
		}
		s.cfg.Append(&e)
	}
	s.cfg.OnHead(r.generation, snap)
}

func (*switchRequest) fail(error) {}

// atBound returns true when seg, which no writer holds, is at a bound of s, or when its
// first stamp is more than the span bound from now, before or after it. A segment with
// no pointer is at a bound: it holds no sample for a later writer to go on from.
func (s *State) atBound(seg Segment, now telem.TimeStamp) bool {
	last, ok := seg.Pointers.Last()
	if !ok {
		return true
	}
	away := telem.TimeSpan(now - seg.Pointers.At(0).First)
	return s.cfg.Bounds.Reached(seg, last.Last) || max(away, -away) > s.cfg.Bounds.Span
}

// sealUnheld seals seg, which no writer holds, in the visible view, and returns its
// Seal.
func (s *State) sealUnheld(seg *segEntry) log.Seal {
	ch := s.core.channels[seg.key]
	ch.seal(seg)
	ch.publish()
	return log.Seal{
		Segment: seg.vis.ID,
		Length:  seg.vis.Length,
		TailCRC: seg.vis.TailCRC,
	}
}

// discard takes seg, which has no durable byte, out of the state, for the database to
// unlink its file. The caller publishes the channel of seg.
func (s *State) discard(seg *segEntry) {
	s.core.channels[seg.key].remove(seg)
	s.core.removeSegment(seg)
	s.core.addDead(Dead{Segment: seg.vis.ID, Key: seg.key, File: seg.vis.File})
}

// Switch queues the switch of the state to the log of generation, which the log owner
// asks for right after the last entry of the log before it went to Durable. The owner
// takes the durable snapshot there, so it covers exactly the entries before the switch,
// and hands it to the OnHead hook. It seals the open segments that no writer holds and
// that are at a bound, or past the OpenPointers of s, and appends their Seals to the
// new log with each Seal that the log refused. It logs no Seal of a key with a live
// delete intent, whose Drop takes its segments out. Every other open segment stays open
// for a later writer to take over. Switch returns at once.
func (s *State) Switch(generation uint64) error {
	return s.enqueue(&switchRequest{generation: generation})
}

// keepLeft adds r, what a writer that closes stored of key, to the left of w. It adds
// nothing when a Drop took key out since the closing writer gave it away.
func (w *Writer) keepLeft(key uint32, r storedRecord) {
	ch, ok := w.s.core.channels[key]
	if !ok {
		return
	}
	if w.left == nil {
		w.left = make(map[uint32]storedRecord)
	}
	end := ch.last() + 1
	w.left[key] = w.left[key].cut(end).merge(r.cut(end))
}

type closeRequest struct {
	w    *Writer
	kept Stretch
}

func (r *closeRequest) fail(err error) { r.w.done <- err }

func (r *closeRequest) run(s *State) {
	for key, c := range r.w.claims {
		ch := s.core.channels[key]
		ch.claims = slices.DeleteFunc(ch.claims, func(o *claim) bool { return o == c })
	}
	s.unpin(r.w)
	s.writers = slices.DeleteFunc(s.writers, func(o *Writer) bool { return o == r.w })
	for key, stored := range r.w.stored {
		for _, o := range s.writers {
			if o.lists(key) {
				o.keepLeft(key, *stored)
			}
		}
	}
	for _, seg := range r.w.held {
		seg.holder = nil
	}
	if o, ok := s.core.stretches[r.w.cfg.Clock]; r.kept.Number != 0 &&
		(!ok || r.kept.Last > o.Last) {
		s.core.stretches[r.w.cfg.Clock] = r.kept
	}
	clear(r.w.held)
	clear(r.w.claims)
	r.w.done <- nil
}

// Stretch is the stretch of a clock that a later writer session may go on with.
type Stretch struct {
	// Number is the alignment number of the stretch, and Next the index of its next
	// sample.
	Number, Next uint32
	// Last is the last stamp of the clock, and Step the smallest time between two
	// stamps that follow each other in the stretch, or zero when that is unknown.
	Last telem.TimeStamp
	Step telem.TimeSpan
}

// continues returns true when first comes after the last stamp of s by less than 1.5
// steps.
func (s Stretch) continues(first telem.TimeStamp) bool {
	gap := telem.TimeSpan(first - s.Last)
	// 2*gap < 3*step, in a form that cannot overflow.
	return first > s.Last && gap-s.Step < (s.Step+1)/2
}

// extends returns true when w holds the open segment of its clock and the last pointer
// of that segment ends at the end of s. The first commit of w then extends the pointer
// over the gap after s, so the gap stays stored after the commit moves the claims of w.
func (w *Writer) extends(s Stretch) bool {
	seg, ok := w.held[w.cfg.Clock]
	return ok && endsAt(seg.vis, telem.NewAlignment(s.Number, s.Next))
}

type continueRequest struct {
	w         *Writer
	first     telem.TimeStamp
	samples   int64
	stretch   Stretch
	continues bool
}

func (r *continueRequest) fail(err error) { r.w.done <- err }

func (r *continueRequest) run(s *State) {
	r.stretch = Stretch{}
	kept := s.core.stretches[r.w.cfg.Clock]
	if uint64(kept.Next)+uint64(r.samples) <= math.MaxUint32 {
		r.stretch = kept
	}
	gap := r.stretch.Last + 1
	r.continues = r.stretch.continues(r.first) && r.w.extends(r.stretch) &&
		s.free(r.w, gap, r.first-1)
	if r.continues && r.w.pre.missing {
		r.w.done <- errMissing
		return
	}
	delete(s.core.stretches, r.w.cfg.Clock)
	if r.continues {
		r.w.number = r.stretch.Number
		r.w.uncommitted = telem.NewAlignment(r.stretch.Number, r.stretch.Next)
		for _, c := range r.w.claims {
			c.start = min(c.start, gap)
		}
	}
	r.w.done <- nil
}

// free returns true when no stored pointer of a key of w, and no claim of another
// writer or of a delete on it, reaches [first, last]. It skips pins and part records
// that w.pre lacks.
func (s *State) free(w *Writer, first, last telem.TimeStamp) bool {
	if first > last {
		return true
	}
	for key := range w.claims {
		ch := s.core.channels[key]
		if ch == nil {
			continue
		}
		if _, ok := w.pre.overlaps(ch, first, last); ok {
			return false
		}
		for _, o := range ch.claims {
			if o.w != w && !o.pinned && o.reaches(first, last) {
				return false
			}
		}
	}
	return true
}

// Continue returns the stretch the clock of w kept, or a zero Stretch if it kept none
// or the first write of n samples does not fit. It returns true when first comes less
// than 1.5 steps after its last stamp, w holds the open segment of its clock whose last
// pointer ends the stretch, and no stored pointer of a key of w or claim of another
// writer or of a delete lies between them. The claims of w then start right after that
// last stamp. The clock keeps no stretch until the next CloseKeeping.
func (w *Writer) Continue(first telem.TimeStamp, n int64) (Stretch, bool, error) {
	r := &continueRequest{w: w, first: first, samples: n}
	if err := w.s.preloaded(&w.pre, func() error { return w.call(r) }); err != nil {
		return Stretch{}, false, err
	}
	return r.stretch, r.continues, nil
}

// Publish records a as the alignment of the next stamp of the clock that w writes, for
// the Cursor of another writer. A zero a records none. It does not wait for the owner.
func (w *Writer) Publish(a telem.Alignment) { w.next.Store(uint64(a)) }

// Cursor tells where the writer of a clock stamps next, for another writer that places
// its samples on those stamps.
type Cursor struct {
	// Next is the alignment of the next stamp, as the writer of the clock published it.
	Next telem.Alignment
	// Uncommitted is the alignment of the first stamp that the writer has not
	// committed. When it lies in the stretch of Next, the stamps from Uncommitted to
	// Next lie in Segment from its committed Length on, and their bytes are written.
	Uncommitted telem.Alignment
	// Segment is the open segment of the clock that the writer holds, with no pointers.
	// Its ID is zero when the writer holds none.
	Segment Segment
	writer  *Writer
}

// Same reports whether c and o come from the same writer, with the same first
// uncommitted stamp, open segment, and committed length. Stamps between Uncommitted and
// Next that a read found under c are then still there under o.
func (c Cursor) Same(o Cursor) bool {
	return c.writer == o.writer && c.Uncommitted == o.Uncommitted &&
		c.Segment.ID == o.Segment.ID && c.Segment.Length == o.Segment.Length
}

type cursorRequest struct {
	w      *Writer
	at     telem.TimeStamp
	cursor Cursor
	ok     bool
}

func (r *cursorRequest) fail(err error) { r.w.done <- err }

func (r *cursorRequest) run(s *State) {
	if ch := s.core.channels[r.w.cfg.Clock]; ch != nil {
		for _, c := range ch.claims {
			if c.w != nil && c.w != r.w && !c.pinned && c.reaches(r.at, r.at) {
				r.cursor = Cursor{
					Next:        telem.Alignment(c.w.next.Load()),
					Uncommitted: c.w.uncommitted,
					writer:      c.w,
				}
				if seg := c.w.held[r.w.cfg.Clock]; seg != nil {
					r.cursor.Segment = seg.vis
					r.cursor.Segment.Pointers = Pointers{}
				}
				r.ok = r.cursor.Next != 0
				break
			}
		}
	}
	r.w.done <- nil
}

// Cursor returns the Cursor of the other writer whose claim on the clock of w reaches
// at, and true. It returns false when no such writer published its next stamp.
func (w *Writer) Cursor(at telem.TimeStamp) (Cursor, bool, error) {
	r := &cursorRequest{w: w, at: at}
	if err := w.call(r); err != nil {
		return Cursor{}, false, err
	}
	return r.cursor, r.ok, nil
}

type endedRequest struct {
	w *Writer
	// on is the clock of the stretch, or zero for the clock of w.
	on     uint32
	number uint32
	gap    telem.TimeRange
	ended  bool
}

func (r *endedRequest) fail(err error) { r.w.done <- err }

// clock returns the clock whose stretch r asks about.
func (r *endedRequest) clock() uint32 {
	if r.on != 0 {
		return r.on
	}
	return r.w.cfg.Clock
}

func (r *endedRequest) run(s *State) {
	clock := r.clock()
	r.ended = s.core.stretches[clock].Number != r.number
	if ch := s.core.channels[clock]; r.ended && ch != nil {
		for _, c := range ch.claims {
			if c.w == nil || c.pinned {
				continue
			}
			if c.w.number == r.number ||
				(!r.gap.IsZero() && c.reaches(r.gap.Start, r.gap.End-1)) {
				r.ended = false
				break
			}
		}
	}
	r.w.done <- nil
}

// Ended returns true when no writer of the clock of w can stamp the stretch with
// alignment number n again, and none claims a time in gap: no open writer of the clock
// took n last, and the clock keeps no stretch n for its next session. A later open or
// handoff can still claim a time in gap. A zero gap holds no time. A writer that ends
// its stretch counts as a writer of n until it takes another number, so Ended can
// return false for a stretch that has ended, but never true for one that has not.
func (w *Writer) Ended(n uint32, gap telem.TimeRange) (bool, error) {
	return w.endedOn(0, n, gap)
}

// EndedOn returns what Ended does, for the stretch n of clock, which can be another
// clock than that of w.
func (w *Writer) EndedOn(clock, n uint32, gap telem.TimeRange) (bool, error) {
	return w.endedOn(clock, n, gap)
}

// endedOn asks Ended of the stretch n of clock, or of the clock of w when clock is
// zero.
func (w *Writer) endedOn(clock, n uint32, gap telem.TimeRange) (bool, error) {
	w.ended = endedRequest{w: w, on: clock, number: n, gap: gap}
	if err := w.call(&w.ended); err != nil {
		return false, err
	}
	return w.ended.ended, nil
}

type moveRequest struct {
	w, to *Writer
	keys  []uint32
	// across is true for a move to a writer of another clock, which leaves w the open
	// segments of keys.
	across bool
	// released is that of the delete claim that the move waits for, and moved is true
	// once the claims of w moved. The owner sets both before it answers.
	released <-chan struct{}
	moved    bool
}

func (r *moveRequest) fail(err error) { r.w.done <- err }

func (r *moveRequest) run(s *State) {
	var err error
	if r.across {
		r.released, r.moved, err = s.moveTo(r.w, r.to, r.keys)
	} else {
		r.released, r.moved, err = s.handTo(r.w, r.to, r.keys)
	}
	r.w.done <- err
}

// move moves the claims of w on keys to to, with moveTo when across is true and with
// handTo otherwise, and waits for each delete claim that the move reaches.
func (w *Writer) move(
	ctx context.Context,
	to *Writer,
	keys []uint32,
	across bool,
) (bool, error) {
	for {
		r := &moveRequest{w: w, to: to, keys: keys, across: across}
		if err := waitFor(ctx, w.s, r, w.done); err != nil {
			return false, err
		}
		if r.released == nil {
			return r.moved, nil
		}
		select {
		case <-r.released:
		case <-w.s.exit:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

// handTo moves the claim of w on each of keys, and the open segment that w holds for
// it, to to, after it waits as an open of to does. Each claim starts at the start of
// to, or after the newest stored sample of the key when that is later, or at the
// ClaimFrom of to while it is idle. It moves nothing when w or to is bounded, when w
// does not claim one of keys, or when to claims one.
func (s *State) handTo(w, to *Writer, keys []uint32) (<-chan struct{}, bool, error) {
	// Another writer that is not bounded can claim the keys of a bounded w, and the
	// move would then give each key two claims that are not bounded.
	if w.cfg.Bounded || to.cfg.Bounded {
		return nil, false, nil
	}
	if err := s.core.liveIntent(keys); err != nil {
		return nil, false, err
	}
	for _, key := range keys {
		c, ok := w.claims[key]
		if !ok || c.pinned {
			return nil, false, nil
		}
		if o, ok := to.claims[key]; ok && !o.pinned {
			return nil, false, nil
		}
		if to.cfg.Idle {
			continue
		}
		start, end := to.claimFrom(to.startAfter(key))
		if released := s.core.deleting(key, start, end); released != nil {
			return released, false, nil
		}
	}
	for _, key := range keys {
		moveClaim(w, to, key)
	}
	return nil, true, nil
}

// moveClaim moves the claim of w on key, the segment that w holds for it, and its last
// pointer to to. A to that lists key keeps its own data type for it, and w keeps an
// open segment of another data type.
func moveClaim(w, to *Writer, key uint32) {
	passClaim(w, to, key)
	// w keeps an open segment of another data type than to writes for the key.
	if seg, ok := w.held[key]; ok && seg.vis.DataType == to.types[key] {
		seg.holder = to
		to.held[key] = seg
		delete(w.held, key)
	}
	// to logs the pending Seals of the key from now on.
	w.sealing = slices.DeleteFunc(w.sealing, func(seg *segEntry) bool {
		if seg.key != key {
			return false
		}
		to.sealing = append(to.sealing, seg)
		return true
	})
	// The next commit of the key can go on with the last pointer of w.
	if p, ok := w.last[key]; ok {
		to.last[key] = p
		delete(w.last, key)
	}
}

// passClaim moves the claim of w on key to to.
func passClaim(w, to *Writer, key uint32) {
	c := w.claims[key]
	start, end := to.claimFrom(to.startAfter(key))
	refusal := heldBy(
		to,
		key,
		claimed(start, end),
		claimed(c.start, c.end),
		false,
	)
	if !to.lists(key) {
		to.types[key] = w.types[key]
	}
	if w.lists(key) {
		w.unclaimed[key] = refusal
	} else {
		delete(w.types, key)
	}
	if pin, ok := to.claims[key]; ok {
		to.pin = pin
	}
	if key == to.cfg.Clock && !to.lists(key) {
		to.cfg.Keys = append(to.cfg.Keys, WriterKey{
			Key:      key,
			DataType: to.types[key],
		})
		to.listed.Add(key)
	}
	c.w, c.start, c.end, c.idle = to, start, end, to.cfg.Idle
	c.stored, c.carried = nil, !to.lists(key)
	to.claims[key] = c
	to.gain(key)
	if to.gained[key].Stored == 0 && w.lists(key) {
		to.gained[key] = Gain{Own: true}
	}
	delete(w.gained, key)
	delete(w.claims, key)
	delete(to.unclaimed, key)
}

// Gain is what w gains with a claim of a key: what the writers that were open at the
// same time as w stored of it, w included. No start of a claim depends on it.
type Gain struct {
	// Stored is the end of the stored samples of the key, or zero with none.
	Stored telem.TimeStamp
	// Own is true when one of those writers stored the latest of their samples at a
	// stamp of its own, and listed the key. It is also true for a key with no stored
	// sample that a writer which lists it gave to w.
	Own bool
	// End is the end of that sample. It is zero when Own is false, and when a delete
	// removed the samples of those writers.
	End telem.TimeStamp
}

// storedRecord is the latest sample that some writers stored of a key, or zero for
// none.
type storedRecord struct {
	// end is the end of the sample, and first the earliest stamp of the writers. Both
	// are zero when a delete removed their samples.
	first, end telem.TimeStamp
	// own is true when the writer stored the sample at a stamp of its own.
	own bool
}

// merge returns the later of r and o.
func (r storedRecord) merge(o storedRecord) storedRecord {
	if o.end < r.end || o.end == r.end && r.own {
		r, o = o, r
	}
	if r.own && o.own && r.end != 0 {
		o.first = min(r.first, o.first)
	}
	return o
}

// cut returns r after a delete, when the key ends at end now.
func (r storedRecord) cut(end telem.TimeStamp) storedRecord {
	if end <= r.first {
		return storedRecord{own: r.own}
	}
	r.end = min(r.end, end)
	return r
}

// gain sets what w gains with its new claim of key.
func (w *Writer) gain(key uint32) {
	end := w.s.core.channel(key).last() + 1
	r := w.left[key].cut(end)
	for _, o := range w.s.writers {
		if stored := o.stored[key]; stored != nil {
			r = r.merge(stored.cut(end))
		}
	}
	g := Gain{Stored: max(end, 0), Own: r.own}
	if r.own {
		g.End = r.end
	}
	if w.gained == nil {
		w.gained = make(map[uint32]Gain)
	}
	w.gained[key] = g
}

// Gained returns the Gain of key, which a HandTo, a MoveTo, or a ClaimFree gave to w,
// or zero for a key that w claims since its open or does not claim. It must not run
// during a call of w, or a move to or from w.
func (w *Writer) Gained(key uint32) Gain { return w.gained[key] }

// storedOf returns the entry of key in the stored of w, which it adds when w has none.
func (w *Writer) storedOf(key uint32) *storedRecord {
	r := w.stored[key]
	if r == nil {
		if w.stored == nil {
			w.stored = make(map[uint32]*storedRecord)
		}
		r = &storedRecord{}
		w.stored[key] = r
	}
	return r
}

// lists returns true when the config of w holds key. A writer also claims a key that it
// does not list after a move of a whole clock.
func (w *Writer) lists(key uint32) bool {
	return w.listed.Contains(key)
}

// HandTo moves the claim of w on each of keys, and the open segment that w holds for
// it, to to, which need not list the key. The claim starts at the start of to, or after
// the newest stored sample of the key when that is later, or at the ClaimFrom of to
// while it is idle. A to that pins a moved key keeps the pin until Unpin or Close.
// HandTo waits for deletes, and fails on a live delete intent, as an open of to does.
// It never fails for stored data: each commit of to checks it. It returns false, and
// moves nothing, when w or to is bounded, when w does not claim one of keys, or when to
// claims one. After a move, Unclaimed returns the refusal of a write of each moved key
// on w that w lists. Neither writer may be in use during HandTo.
func (w *Writer) HandTo(
	ctx context.Context,
	to *Writer,
	keys []uint32,
) (bool, error) {
	return w.move(ctx, to, keys, false)
}

// moveTo moves the claim of w on each of keys to to, a writer of another clock, as
// handTo does. w keeps the open segment of each key until it seals it or closes. When
// to holds no open segment of a key, it then takes one over as an open does.
func (s *State) moveTo(w, to *Writer, keys []uint32) (<-chan struct{}, bool, error) {
	if w.cfg.Bounded || to.cfg.Bounded {
		return nil, false, nil
	}
	if err := s.core.liveIntent(keys); err != nil {
		return nil, false, err
	}
	for _, key := range keys {
		c, ok := w.claims[key]
		if !ok || c.pinned {
			return nil, false, nil
		}
		if _, ok = to.claims[key]; ok {
			return nil, false, nil
		}
		if to.cfg.Idle {
			continue
		}
		start, end := to.claimFrom(to.startAfter(key))
		if released := s.core.deleting(key, start, end); released != nil {
			return released, false, nil
		}
	}
	for _, key := range keys {
		start := to.startAfter(key)
		passClaim(w, to, key)
		delete(w.last, key)
		if _, held := to.held[key]; !held {
			s.takeOverKey(to, key, to.types[key], start)
		}
	}
	return nil, true, nil
}

// MoveTo moves the claim of w on each of keys to to, a writer of another clock that
// lists them and claims none of them, as an inheriting open of to does. Each claim
// starts at the start of to, or after the newest stored sample of the key when that is
// later, or at the ClaimFrom of to while it is idle. w keeps the open segment of each
// key, which it still seals or releases at Close. When to holds no open segment of a
// key, it takes one over as an open does. MoveTo waits and fails as HandTo does. It
// returns false, and moves nothing, when w or to is bounded, when w does not claim one
// of keys, or when to claims one. After a move, Unclaimed returns the refusal of a
// write of each moved key on w. Neither writer may be in use during MoveTo.
func (w *Writer) MoveTo(ctx context.Context, to *Writer, keys []uint32) (bool, error) {
	return w.move(ctx, to, keys, true)
}

type claimFreeRequest struct {
	w    *Writer
	keys []uint32
	// claimed holds the keys that the claim took, and released is that of the delete
	// claim that it waits for. The owner sets both before it answers.
	claimed  []uint32
	released <-chan struct{}
}

func (r *claimFreeRequest) fail(err error) { r.w.done <- err }

func (r *claimFreeRequest) run(s *State) {
	var err error
	r.claimed, r.released, err = s.claimFree(r.w, r.keys)
	r.w.done <- err
}

// claimFree gives w a claim on each of keys that no other writer holds, after it waits
// as an open of w does, and renews the refusal of each other one.
func (s *State) claimFree(
	w *Writer,
	keys []uint32,
) (claimed []uint32, released <-chan struct{}, err error) {
	if err = s.core.liveIntent(keys); err != nil {
		return nil, nil, err
	}
	for _, key := range keys {
		start, end := w.claimFrom(w.startAfter(key))
		if o := s.holder(w, key); o != nil {
			w.unclaimed[key] = reachError(o, key, start, end)
			continue
		}
		if !w.cfg.Idle {
			if released = s.core.deleting(key, start, end); released != nil {
				return nil, released, nil
			}
		}
		claimed = append(claimed, key)
	}
	for _, key := range claimed {
		ch := s.core.channel(key)
		start, end := w.claimFrom(w.startAfter(key))
		c := &claim{w: w, start: start, end: end, idle: w.cfg.Idle}
		w.claims[key] = c
		ch.claims = append(ch.claims, c)
		w.gain(key)
		delete(w.unclaimed, key)
		s.takeOverKey(w, key, w.types[key], start)
	}
	return claimed, nil, nil
}

// ClaimFree claims each of keys, which w writes and does not claim, that no other
// writer holds now, and returns those. Each claim starts at the start of w, or after
// the newest stored sample of the key when that is later. ClaimFree waits for deletes,
// and fails on a live delete intent, as an open of w does. It never fails for stored
// data: each commit of w checks it. It takes over the open segment of each key that it
// claims, as an open does. Unclaimed then returns the current refusal of each other
// key.
func (w *Writer) ClaimFree(ctx context.Context, keys []uint32) ([]uint32, error) {
	for {
		r := &claimFreeRequest{w: w, keys: keys}
		if err := waitFor(ctx, w.s, r, w.done); err != nil {
			return nil, err
		}
		if r.released == nil {
			return r.claimed, nil
		}
		select {
		case <-r.released:
		case <-w.s.exit:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

type clockHeldRequest struct {
	w     *Writer
	first telem.TimeStamp
	held  error
}

func (r *clockHeldRequest) fail(err error) { r.w.done <- err }

func (r *clockHeldRequest) run(s *State) {
	if o := s.holder(r.w, r.w.cfg.Clock); o != nil {
		start, end := r.w.claimFrom(r.first)
		r.held = reachError(o, r.w.cfg.Clock, start, end)
	}
	r.w.done <- nil
}

// ClockHeld returns the refusal of a TakeClock of w at first by another writer that
// holds the clock, or nil when none holds it.
func (w *Writer) ClockHeld(first telem.TimeStamp) (held, err error) {
	r := &clockHeldRequest{w: w, first: first}
	if err = w.call(r); err != nil {
		return nil, err
	}
	return r.held, nil
}

// Unclaimed returns the refusal of a write of key, which another writer claims, or nil
// when w claims key or does not write it. Call it only between the calls of w.
func (w *Writer) Unclaimed(key uint32) error { return w.unclaimed[key] }

type claimFromRequest struct {
	w     *Writer
	first telem.TimeStamp
	// released is that of the delete claim that the claim waits for, or nil when the
	// claim ran. The owner sets it before it answers.
	released <-chan struct{}
}

func (r *claimFromRequest) fail(err error) { r.w.done <- err }

func (r *claimFromRequest) run(s *State) {
	var err error
	r.released, err = s.claimFrom(r.w, r.first)
	r.w.done <- err
}

// claimFrom gives the idle claims of w the start first, and moves each claim of w that
// starts after first back to first. It returns the released channel of a delete claim
// that one of them would reach, or the refusal of a move that reaches the claim of
// another writer that is not bounded.
func (s *State) claimFrom(
	w *Writer,
	first telem.TimeStamp,
) (<-chan struct{}, error) {
	start, end := w.claimFrom(first)
	for key, c := range w.claims {
		from, to := start, end
		if !c.idle {
			if first >= c.start {
				continue
			}
			from, to = first, c.start-1
		}
		if released := s.core.deleting(key, from, to); released != nil {
			return released, nil
		}
	}
	for key, c := range w.claims {
		if c.idle || first >= c.start {
			continue
		}
		if o := s.holder(w, key); o != nil && o.reaches(first, c.start-1) {
			return nil, reachError(o, key, first, c.start-1)
		}
	}
	for _, c := range w.claims {
		if c.idle {
			c.start, c.end, c.idle = start, end, false
		} else if first < c.start {
			c.start = first
		}
	}
	// A later HandTo gives w the claims of another writer from here.
	if w.cfg.Idle || first < w.cfg.Start {
		w.cfg.Start, w.cfg.Idle = first, false
	}
	return nil, nil
}

// ClaimFrom gives the claims of w, which opened idle, the start first. Call it before
// the first write of w, so that no other writer can commit over samples that w has not
// committed. For a writer that has a start, it moves each claim that starts after first
// back to first, so a first write before the start holds its time. It waits for each
// delete that the claims would reach. A move that reaches the claim of another writer
// that is not bounded fails with a claim.HeldError of the key, and changes nothing. A
// claim that reaches a bounded claim of another writer, or stored data, fails the
// commit of w that reaches it.
func (w *Writer) ClaimFrom(ctx context.Context, first telem.TimeStamp) error {
	for {
		r := &claimFromRequest{w: w, first: first}
		if err := waitFor(ctx, w.s, r, w.done); err != nil {
			return err
		}
		if r.released == nil {
			return nil
		}
		select {
		case <-r.released:
		case <-w.s.exit:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// TakenError is the refusal of samples whose time range reaches stored data, or the
// claim of a bounded writer.
type TakenError struct {
	// Key is the channel that holds the data or the claim.
	Key uint32
	// First and Last are the ends of the data or the claim.
	First, Last telem.TimeStamp
}

func (e TakenError) Error() string {
	return fmt.Sprintf(
		"%s: key %d is taken from %d to %d", errConflict, e.Key, e.First, e.Last,
	)
}

func (TakenError) Unwrap() error { return errConflict }

type claimForRequest struct {
	w           *Writer
	first, last telem.TimeStamp
	room        telem.TimeStamp
	// released is as in claimFromRequest.
	released <-chan struct{}
}

func (r *claimForRequest) fail(err error) { r.w.done <- err }

func (r *claimForRequest) run(s *State) {
	var err error
	if r.room, err = s.room(r.w, r.first, r.last); err == nil {
		r.released, err = s.claimFrom(r.w, r.first)
	}
	r.w.done <- err
}

// room returns the first stamp after last that stored data of a key of w or the claim
// of a bounded writer on one holds, or telem.TimeStampMax when there is none. It
// returns a TakenError when one of them reaches the range from first to last.
func (s *State) room(w *Writer, first, last telem.TimeStamp) (telem.TimeStamp, error) {
	room := telem.TimeStampMax
	for key := range w.claims {
		ch := s.core.channels[key]
		if ch == nil {
			continue
		}
		for _, o := range ch.claims {
			if !o.bounded || o.pinned || o.idle || o.w == nil || o.w == w {
				continue
			}
			if o.reaches(first, last) {
				return 0, TakenError{Key: key, First: o.start, Last: o.end}
			}
			if o.start > last {
				room = min(room, o.start)
			}
		}
		if ch.last() < first {
			continue
		}
		if p, ok := w.pre.overlaps(ch, first, last); ok {
			return 0, s.missingFirst(w, TakenError{
				Key: key, First: p.First, Last: p.Last,
			})
		}
		room = min(room, w.pre.next(ch, first, last))
	}
	return room, s.missingFirst(w, nil)
}

// ClaimFor is ClaimFrom for a write of samples from first to last. It returns the first
// stamp after last that stored data of a key of w, or the claim of a bounded writer on
// one, holds, or telem.TimeStampMax. While w holds its claims, no other writer stores
// data before that stamp. ClaimFor fails with a TakenError, and moves no claim, when
// such data or such a claim reaches the time of the write.
func (w *Writer) ClaimFor(
	ctx context.Context,
	first, last telem.TimeStamp,
) (telem.TimeStamp, error) {
	for {
		r := &claimForRequest{w: w, first: first, last: last}
		if err := w.s.preloaded(
			&w.pre,
			func() error { return waitFor(ctx, w.s, r, w.done) },
		); err != nil {
			return 0, err
		}
		if r.released == nil {
			return r.room, nil
		}
		select {
		case <-r.released:
		case <-w.s.exit:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

type takeClockRequest struct {
	w        *Writer
	first    telem.TimeStamp
	dataType uint8
	// released is that of the delete claim that the take waits for, or nil when the
	// take ran. The owner sets it before it answers.
	released <-chan struct{}
}

func (r *takeClockRequest) fail(err error) { r.w.done <- err }

func (r *takeClockRequest) run(s *State) {
	var err error
	r.released, err = s.takeClock(r.w, r.first, r.dataType)
	r.w.done <- err
}

// takeClock claims the clock of w from first, after the checks of an open of the clock
// at first, or returns the released channel of a delete claim that the claim reaches.
func (s *State) takeClock(
	w *Writer,
	first telem.TimeStamp,
	dataType uint8,
) (<-chan struct{}, error) {
	// The pin of w has claimed the clock since the open, so no Drop of it lands first.
	if err := s.core.liveIntent([]uint32{w.cfg.Clock}); err != nil {
		return nil, err
	}
	start, end := w.claimFrom(first)
	if released := s.core.deleting(w.cfg.Clock, start, end); released != nil {
		return released, nil
	}
	held, err := s.checkKeyReach(w, w.cfg.Clock, start, end)
	if err == nil {
		err = held
	}
	if err != nil {
		return nil, s.missingFirst(w, err)
	}
	if w.pre.missing {
		return nil, errMissing
	}
	w.pin = w.claims[w.cfg.Clock]
	c := &claim{w: w, start: start, end: end, bounded: w.cfg.Bounded}
	w.claims[w.cfg.Clock] = c
	ch := s.core.channel(w.cfg.Clock)
	ch.claims = append(ch.claims, c)
	w.types[w.cfg.Clock] = dataType
	w.cfg.Keys = append(w.cfg.Keys, WriterKey{Key: w.cfg.Clock, DataType: dataType})
	w.listed.Add(w.cfg.Clock)
	s.takeOverKey(w, w.cfg.Clock, dataType, first)
	s.storeKeysIfChanged()
	return nil, nil
}

// TakeClock makes w, which writes data against the stored stamps of its clock, a writer
// of its clock from first, with samples of dataType. It checks and waits as an open of
// the clock at first does, and returns the errors of that open. It then claims the
// clock from first, and takes over an open segment of the clock as an open does. w
// keeps its pin of the clock over its earlier commits until Unpin or Close.
func (w *Writer) TakeClock(
	ctx context.Context,
	first telem.TimeStamp,
	dataType uint8,
) error {
	for {
		r := &takeClockRequest{w: w, first: first, dataType: dataType}
		if err := w.s.preloaded(&w.pre, func() error {
			return waitFor(ctx, w.s, r, w.done)
		}); err != nil {
			return err
		}
		if r.released == nil {
			return nil
		}
		select {
		case <-r.released:
		case <-w.s.exit:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

type unpinRequest struct{ w *Writer }

func (r *unpinRequest) fail(err error) { r.w.done <- err }

func (r *unpinRequest) run(s *State) {
	s.unpin(r.w)
	r.w.done <- nil
}

// unpin releases the pin of w, when it holds one.
func (s *State) unpin(w *Writer) {
	pin := w.pin
	if pin == nil {
		return
	}
	ch := s.core.channels[w.cfg.Clock]
	ch.claims = slices.DeleteFunc(ch.claims, func(o *claim) bool { return o == pin })
	w.pin = nil
}

// Unpin releases the pin of the clock that w kept at TakeClock. Call it once the
// commits of w before TakeClock, and their stamps, are durable. A later Unpin, and an
// Unpin of a writer with no pin, change nothing.
func (w *Writer) Unpin() error { return w.call(&unpinRequest{w: w}) }

// Close releases the claims and the pin of w, and the open segments it holds, which a
// later writer may take over. Call it once the last entry of w is durable.
func (w *Writer) Close() error { return w.call(&closeRequest{w: w}) }

// CloseKeeping closes w as Close does, and keeps s as the stretch of its clock for a
// later session to go on with, unless s has no number or the clock keeps a stretch
// whose last stamp is not before that of s. Call it only when every alignment of s that
// w gave out is committed.
func (w *Writer) CloseKeeping(s Stretch) error {
	return w.call(&closeRequest{w: w, kept: s})
}

type claimedRequest struct {
	snap    *Snapshot
	claimed set.Set[uint32]
	done    chan error
}

func (r *claimedRequest) fail(err error) { r.done <- err }

func (r *claimedRequest) run(s *State) {
	r.snap = s.core.snapshot()
	r.claimed = set.New[uint32]()
	for _, key := range r.snap.Intents {
		if ch := s.core.channels[key]; ch != nil && len(ch.claims) > 0 {
			r.claimed.Add(key)
		}
	}
	r.done <- nil
}

// Claimed returns the durable state, as Snapshot does, and the keys of its intents that
// an open writer claims, as a key that it writes or as the clock that it pins, or that
// a delete claims. It reads both at one point, so a writer that closes after its last
// entry is durable shows in one of them.
func (s *State) Claimed() (*Snapshot, set.Set[uint32], error) {
	r := &claimedRequest{done: make(chan error, 1)}
	if err := s.enqueue(r); err != nil {
		return nil, nil, err
	}
	if err := wait(s, r.done); err != nil {
		return nil, nil, err
	}
	return r.snap, r.claimed, nil
}
