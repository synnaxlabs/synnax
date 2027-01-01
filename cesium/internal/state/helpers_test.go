// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"context"
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// between returns the text of the stamps from first to last in an error of the state.
func between(first, last telem.TimeStamp) string {
	return "from " + first.Time().UTC().Format(time.RFC3339Nano) +
		" to " + last.Time().UTC().Format(time.RFC3339Nano)
}

// appended holds the entries that a state appends to its log, and the snapshots that it
// hands to its OnHead hook. Once s is set, it acts as the log for Reserves and
// Tombstones: it hands s each such entry as durable at the next sequence, or as refused
// with refusal when that is set.
type appended struct {
	mu      sync.Mutex
	entries [][]byte
	heads   []*state.Snapshot
	dead    []state.Dead
	s       *state.State
	seq     uint64
	refusal error
}

// pushDead collects the Deads that the state pushes to its OnDead hook.
func (a *appended) pushDead(dead []state.Dead) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dead = append(a.dead, dead...)
}

// takeDead returns the Deads that s pushed since the last call, once s ran every
// request queued before the call.
func (a *appended) takeDead(s *state.State) []state.Dead {
	GinkgoHelper()
	Expect(s.Settle()).To(Succeed())
	a.mu.Lock()
	defer a.mu.Unlock()
	dead := a.dead
	a.dead = nil
	return dead
}

// durable hands a.s records as durable at the next sequence.
func (a *appended) durable(records []log.Record) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seq++
	return a.s.Durable(a.seq, records)
}

// last returns the last sequence that a handed to a.s.
func (a *appended) last() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.seq
}

// refuse makes a refuse each later Reserve and Tombstone entry with err.
func (a *appended) refuse(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.refusal = err
}

func (a *appended) onHead(_ uint64, s *state.Snapshot) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.heads = append(a.heads, s)
}

// switched returns the snapshots of the switches so far.
func (a *appended) switched() []*state.Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*state.Snapshot(nil), a.heads...)
}

// tombstones returns the Tombstone records of each appended entry that holds one, in
// order.
func (a *appended) tombstones() [][]log.Tombstone {
	GinkgoHelper()
	a.mu.Lock()
	defer a.mu.Unlock()
	var out [][]log.Tombstone
	for _, b := range a.entries {
		var entry []log.Tombstone
		for _, r := range decode(b) {
			if t, ok := r.(*log.Tombstone); ok {
				entry = append(entry, *t)
			}
		}
		if len(entry) > 0 {
			out = append(out, entry)
		}
	}
	return out
}

// all returns the records of each appended entry, in order.
func (a *appended) all() [][]log.Record {
	GinkgoHelper()
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([][]log.Record, len(a.entries))
	for i, b := range a.entries {
		out[i] = decode(b)
	}
	return out
}

// seals returns the Seal records of the appended entries, in order.
func (a *appended) seals() []log.Seal {
	GinkgoHelper()
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []log.Seal
	for _, b := range a.entries {
		var d log.Decoder
		MustSucceed(d.Reset(b))
		for {
			r, ok := MustSucceed2(d.Next())
			if !ok {
				break
			}
			if v, ok := r.(*log.Seal); ok {
				out = append(out, *v)
			}
		}
	}
	return out
}

func (a *appended) append(e *log.Entry) {
	GinkgoHelper()
	defer GinkgoRecover()
	a.mu.Lock()
	defer a.mu.Unlock()
	b := append([]byte(nil), e.Bytes()...)
	a.entries = append(a.entries, b)
	if a.s == nil {
		return
	}
	records := decode(b)
	switch records[0].(type) {
	case *log.Reserve, *log.Tombstone:
	default:
		return
	}
	if a.refusal != nil {
		Expect(a.s.Refused(records, a.refusal)).To(Succeed())
		return
	}
	a.seq++
	Expect(a.s.Durable(a.seq, records)).To(Succeed())
}

// replaceEntries returns the records of each appended entry that holds a Replace, in
// order.
func (a *appended) replaceEntries() [][]log.Record {
	GinkgoHelper()
	a.mu.Lock()
	defer a.mu.Unlock()
	var out [][]log.Record
	for _, b := range a.entries {
		records := decode(b)
		if slices.ContainsFunc(records, func(r log.Record) bool {
			_, ok := r.(*log.Replace)
			return ok
		}) {
			out = append(out, records)
		}
	}
	return out
}

// decode returns a copy of each record of the entry b, since the decoder reuses them.
func decode(b []byte) []log.Record {
	GinkgoHelper()
	var (
		d   log.Decoder
		out []log.Record
	)
	MustSucceed(d.Reset(b))
	for {
		r, ok := MustSucceed2(d.Next())
		if !ok {
			return out
		}
		out = append(out, log.Clone(r))
	}
}

// reserves returns the Reserve records of the appended entries, in order.
func (a *appended) reserves() []log.Reserve {
	GinkgoHelper()
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []log.Reserve
	for _, b := range a.entries {
		var d log.Decoder
		MustSucceed(d.Reset(b))
		for {
			r, ok := MustSucceed2(d.Next())
			if !ok {
				break
			}
			if v, ok := r.(*log.Reserve); ok {
				out = append(out, *v)
			}
		}
	}
	return out
}

func config(a *appended) state.Config {
	return state.Config{
		Versions: set.New[uint16](0, 1),
		Version:  testutil.Version(1),
		Append:   a.append,
		Executor: func(f func()) { go f() },
		OnHead:   a.onHead,
		OnDead:   a.pushDead,
		Bounds:   state.Bounds{Length: 1 << 30, Pointers: 4096, Span: 7 * telem.Day},
		Now:      func() telem.TimeStamp { return 0 },
	}
}

// pointerList returns the pointers of p in order, or nil when p holds none.
func pointerList(p state.Pointers) []state.Pointer {
	var out []state.Pointer
	for _, ptr := range p.All() {
		out = append(out, ptr)
	}
	return out
}

// segments returns the segments of ch, in rising order of identity.
func segments(ch *state.Channel) []state.Segment {
	out := make([]state.Segment, 0, ch.Len())
	for seg := range ch.All() {
		out = append(out, *seg)
	}
	return out
}

// beMarked matches an error that is ref or carries its mark.
func beMarked(ref error) types.GomegaMatcher {
	return Satisfy(func(err error) bool { return errors.Is(err, ref) })
}

// emptyChannel matches the Channel of a key that the state holds with no segment.
func emptyChannel() types.GomegaMatcher {
	return And(Not(BeNil()), WithTransform(segments, BeEmpty()))
}

// head returns an empty durable state with limits.
func head(segments, alignments uint64) *state.Snapshot {
	return &state.Snapshot{
		Limits: state.Limits{Segments: segments, Alignments: alignments},
	}
}

// run runs s until the spec ends, and returns a function that stops it first. Run
// returns the error that failed s, or nil.
func run(s *state.State) (stop func()) {
	GinkgoHelper()
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() { ran <- s.Run(ctx) }()
	stop = sync.OnceFunc(func() {
		cancel()
		var err error
		Eventually(ran).Should(Receive(&err))
		if failed := s.Err(); failed != nil {
			Expect(err).To(MatchError(failed))
		} else {
			Expect(err).ToNot(HaveOccurred())
		}
	})
	DeferCleanup(stop)
	return stop
}

func create(id uint64, key, clock uint32) *log.Create {
	return &log.Create{Segment: id, Key: key, Clock: clock, Version: 1, DataType: 4}
}

func commit(
	samples uint32,
	number, index uint32,
	first, last int64,
	slots ...log.Slot,
) *log.Commit {
	return &log.Commit{
		Samples:   samples,
		Alignment: uint64(telem.NewAlignment(number, index)),
		First:     first,
		Last:      last,
		Slots:     slots,
	}
}

func slot(id uint64, length uint32) log.Slot {
	return log.Slot{Segment: id, Length: length, TailCRC: length * 3}
}

func pointer(
	number, index uint32,
	first, last int64,
	off, length, samples uint32,
) state.Pointer {
	return state.Pointer{
		First:     telem.TimeStamp(first),
		Last:      telem.TimeStamp(last),
		Alignment: telem.NewAlignment(number, index),
		Offset:    off,
		Length:    length,
		Samples:   samples,
	}
}

// deadSegment matches the Dead of segment of key that the entry of sequence took out,
// at any publish count.
func deadSegment(segment uint64, key uint32, sequence uint64) types.GomegaMatcher {
	return MatchFields(IgnoreExtras, Fields{
		"Segment":  Equal(segment),
		"Key":      Equal(key),
		"Sequence": Equal(sequence),
	})
}

// deleteRange logs t in s through a delete, which puts back the part records that t
// reaches.
func deleteRange(s *state.State, t *log.Tombstone) {
	GinkgoHelper()
	start, end := telem.TimeStamp(t.Start), telem.TimeStamp(t.End)
	d := MustSucceed(beginDelete(s, []uint32{t.Key}, s.Drops(), start, end))
	Expect(d.Log([]*log.Tombstone{t})).To(Succeed())
}

// partSix hands s the head of generation, which names parts and tags record, a segment
// of key 6 of 12 bytes, with the last of them, or with tag when it is not zero.
func partSix(
	s *state.State,
	record *state.Segment,
	generation, tag uint64,
	parts ...state.Part,
) {
	GinkgoHelper()
	last := parts[len(parts)-1].ID
	if tag == 0 {
		tag = last
	}
	record.Part = tag
	Expect(s.Parted(
		generation,
		[]state.Tag{{Part: tag, Segment: *record}},
		[]state.PartRange{{Key: 6, Oldest: last, Newest: last, Size: 12}},
		parts,
		nil,
		func(uint64) {},
	)).To(Succeed())
}

// preloadOf returns a Preload of *s that gives record for key 6, and no record for each
// other key.
func preloadOf(
	s **state.State,
	record *state.Segment,
) func([]state.Preload, state.Needs) ([]state.Preload, error) {
	return func(_ []state.Preload, needs state.Needs) ([]state.Preload, error) {
		pre := make([]state.Preload, len(needs.Keys))
		for i, key := range needs.Keys {
			pre[i] = state.Preload{
				Key:       key,
				Parts:     (*s).Parts(),
				Kills:     (*s).Channel(key).Kills,
				UserParts: (*s).Parts(),
			}
			if key == 6 {
				pre[i].Segments = []state.Segment{*record}
			}
		}
		return pre, nil
	}
}

// logSize is the size of the log files of a state that runLogged runs.
const logSize = 8 * log.DeleteReserve

// runLogged runs a state with no data over log 1 of fs, a prepared file that takes the
// entries of the state. prepare makes each next log file. stop stops both, and expects
// that neither they nor the hooks of the log failed. The end of the spec calls it too.
func runLogged(
	fs xfs.FS,
	prepare func(next uint64) error,
) (s *state.State, l *log.Log, stop func()) {
	GinkgoHelper()
	var (
		mu     sync.Mutex
		failed error
		add    = func(err error) {
			mu.Lock()
			defer mu.Unlock()
			failed = errors.Join(failed, err)
		}
		wg sync.WaitGroup
		// The state stops after the log, so the entries that the log writes as it stops
		// reach the state.
		logDone = make(chan struct{})
		cfg     = config(&appended{})
	)
	cfg.After = logDone
	cfg.Append = func(e *log.Entry) { l.Append(e) }
	cfg.OnHead = func(uint64, *state.Snapshot) {}
	s = MustSucceed(state.Open(cfg, head(1, 1)))
	l = MustSucceed(log.Start(log.Config{
		FS:       fs,
		Executor: cfg.Executor,
		OnDurable: func(seq uint64, records []log.Record) {
			add(s.Durable(seq, records))
		},
		OnRefused: func(records []log.Record, err error) {
			add(s.Refused(records, err))
		},
		Prepare: func(next uint64) {
			go func() { l.Prepared(next, prepare(next)) }()
		},
		OnSwitched: func(g uint64) { add(s.Switch(g)) },
		DB:         7,
		Generation: 1,
		Sequence:   1,
	}))
	ctx, cancel := context.WithCancel(context.Background())
	wg.Go(func() { add(s.Run(ctx)) })
	wg.Go(func() {
		add(l.Run(ctx))
		close(logDone)
	})
	stop = sync.OnceFunc(func() {
		GinkgoHelper()
		cancel()
		wg.Wait()
		mu.Lock()
		defer mu.Unlock()
		Expect(failed).ToNot(HaveOccurred())
	})
	DeferCleanup(stop)
	return s, l, stop
}

// appendTo appends an entry of r to l.
func appendTo(l *log.Log, r log.Record) log.Ack {
	var e log.Entry
	e.Add(r)
	return l.Append(&e)
}

// expectDeleteWaits begins a delete of key on a.s, and expects the delete to wait until
// a hands records as durable and done receives no error.
func expectDeleteWaits(a *appended, key uint32, records []log.Record, done chan error) {
	GinkgoHelper()
	began := make(chan *state.Delete, 1)
	go func() {
		defer GinkgoRecover()
		began <- MustSucceed(beginDelete(a.s, []uint32{key}, a.s.Drops(), 0, 100))
	}()
	Consistently(began, 20*time.Millisecond).ShouldNot(Receive())
	Expect(a.durable(records)).To(Succeed())
	Eventually(done).Should(Receive(Succeed()))
	var d *state.Delete
	Eventually(began).Should(Receive(&d))
	Expect(d.Release()).To(Succeed())
}
