// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	headsClock = 5
	headsData  = 6
)

// segmentView is a segment with its pointers in a list.
type segmentView struct {
	state.Segment
	Pointers []state.Pointer
}

// keyView holds what readers see of a key, in the state and in the parts of its range.
// It leaves out the Cuts, which count from the open, and which of the records in parts
// the state also holds.
type keyView struct {
	Key            uint32
	Oldest, Newest uint64
	Parts          []state.Part
	Kills          []state.Kill
	Clocks         []uint32
	Last           telem.TimeStamp
	Size           telem.Size
	Segments       []segmentView
	// Order holds the first stamp and the segment of each pointer in time order.
	Order [][2]uint64
}

// keyViewOf returns the view of ch with records, the live records of its range, or a
// zero view for a key with nothing in it, which reads as a key that the state does not
// hold.
func keyViewOf(ch *state.Channel, records []state.Segment) keyView {
	if ch == nil {
		return keyView{}
	}
	ch = withRecords(ch, records)
	if ch.Len() == 0 && ch.Oldest == 0 && len(ch.Kills) == 0 {
		return keyView{}
	}
	v := keyView{
		Key:    ch.Key,
		Oldest: ch.Oldest,
		Newest: ch.Newest,
		Parts:  append([]state.Part(nil), ch.Parts...),
		Kills:  append([]state.Kill(nil), ch.Kills...),
		Clocks: append([]uint32(nil), ch.Clocks()...),
		Last:   ch.Last(),
	}
	for _, seg := range segments(ch) {
		s := segmentView{Segment: seg, Pointers: pointerList(seg.Pointers)}
		v.Size += s.Segment.Pointers.Size()
		s.Segment.Pointers = state.Pointers{}
		v.Segments = append(v.Segments, s)
	}
	for i := 0; ; i++ {
		r, ok := ch.At(i)
		if !ok {
			return v
		}
		v.Order = append(v.Order, [2]uint64{uint64(r.Pointer.First), r.Segment.ID})
	}
}

// stateView holds what a State shows at one moment: its durable state, and what readers
// see of each key.
type stateView struct {
	state.Snapshot
	Durable, Visible map[uint32]keyView
	Parts            []state.Part
}

// stateViewOf returns the view of s, and reads the records of its parts from cache. It
// also checks that the size and the last stamp that s keeps of the records in parts fit
// those records.
func stateViewOf(s *state.State, cache *checkpoint.Cache) stateView {
	GinkgoHelper()
	v := stateView{
		Snapshot: *MustSucceed(s.Snapshot()),
		Durable:  map[uint32]keyView{},
		Visible:  map[uint32]keyView{},
		Parts:    append([]state.Part(nil), s.Parts()...),
	}
	records := map[uint32][]state.Segment{}
	for _, key := range []uint32{headsClock, headsData} {
		ch := s.Channel(key)
		if ch == nil {
			continue
		}
		if ch.Oldest != 0 {
			records[key] = liveRecords(cache, key, ch)
		}
		if view := keyViewOf(ch, records[key]); view.Key != 0 {
			v.Visible[key] = view
			Expect(ch.Size()).To(Equal(view.Size))
			Expect(ch.Last()).To(BeNumerically(">=", view.Last))
		}
	}
	for _, ch := range v.Channels {
		if view := keyViewOf(ch, records[ch.Key]); view.Key != 0 {
			v.Durable[ch.Key] = view
		}
	}
	v.Channels = nil
	// The checkpoint owner gives out the part identities, and only a head holds their
	// limit. The generation of the last Parted is not in a head.
	v.Limits.Parts, v.Parted = 0, 0
	return v
}

// journal stands for the log: it makes each entry durable at the next sequence at once,
// and keeps its bytes.
type journal struct {
	s  *state.State
	mu sync.Mutex
	// entries holds the entry of each sequence, from 1.
	entries [][]byte
}

func (j *journal) append(e *log.Entry) {
	GinkgoHelper()
	defer GinkgoRecover()
	j.mu.Lock()
	defer j.mu.Unlock()
	j.entries = append(j.entries, slices.Clone(e.Bytes()))
	Expect(j.s.Durable(uint64(len(j.entries)), decode(e.Bytes()))).To(Succeed())
}

func (j *journal) len() uint64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return uint64(len(j.entries))
}

// entry returns the records of the entry of sequence.
func (j *journal) entry(sequence uint64) []log.Record {
	GinkgoHelper()
	j.mu.Lock()
	defer j.mu.Unlock()
	return decode(j.entries[sequence-1])
}

// headsReached counts what the workloads reached.
type headsReached struct {
	tagged, inWindow, drops, loaded, clockDeletes, users int
}

// partLoads returns the Preload of *s that reads parts through *cache, as the engine
// does.
func partLoads(
	s **state.State,
	cache **checkpoint.Cache,
	reached *headsReached,
) func([]state.Preload, state.Needs) ([]state.Preload, error) {
	return func(_ []state.Preload, needs state.Needs) ([]state.Preload, error) {
		GinkgoHelper()
		pre := make([]state.Preload, 0, len(needs.Keys))
		for _, key := range needs.Keys {
			p := state.Preload{
				Key:       key,
				Neighbors: slices.Contains(needs.Neighbors, key),
			}
			if ch := (*s).Channel(key); ch != nil {
				p.Parts, p.Kills = ch.Parts, ch.Kills
				if slices.Contains(needs.Users, key) {
					p.UserParts = (*s).Parts()
					p.Users, _ = MustSucceed2((*cache).Users(
						key, p.UserParts, needs.First, needs.Last, nil, false,
					))
				}
				if ch.Oldest != 0 {
					Expect((*cache).Reaching(&p, ch, needs.First, needs.Last, false)).
						To(BeTrue())
				}
			}
			reached.loaded += len(p.Segments)
			reached.users += len(p.Users)
			pre = append(pre, p)
		}
		return pre, nil
	}
}

// headsPoint is a live state after an event, with the newest head at that time.
type headsPoint struct {
	event string
	live  stateView
	head  uint64
}

// headsRig is a live state with a checkpoint owner that a random workload drives.
type headsRig struct {
	rnd     *rand.Rand
	s       *state.State
	log     journal
	ckpt    *checkpoint.Owner
	disk    *xfs.MemFS
	reached *headsReached
	// steps holds the steps of the checkpoint owner, which the workload runs at a later
	// event, so events land between a switch and its Parted.
	steps      chan func()
	generation uint64
	parting    bool
	points     []headsPoint
	// heads holds a copy of the root for each head.
	heads map[uint64]xfs.FS
	// written holds the stamps of each writer.
	written []telem.TimeRange
}

func headsConfig(a func(*log.Entry)) state.Config {
	cfg := config(&appended{})
	cfg.Append = a
	return cfg
}

func newHeadsRig(rnd *rand.Rand, reached *headsReached) *headsRig {
	GinkgoHelper()
	r := &headsRig{
		rnd:        rnd,
		disk:       xfs.NewMem(),
		reached:    reached,
		steps:      make(chan func(), 4),
		generation: 1,
		heads:      map[uint64]xfs.FS{},
	}
	r.ckpt = MustSucceed(checkpoint.New(checkpoint.Config{
		FS:         r.disk,
		DB:         7,
		LogSize:    1 << 20,
		OnPrepared: func(uint64, error) {},
		OnFailed: func(_ uint64, err error) {
			defer GinkgoRecover()
			Expect(err).ToNot(HaveOccurred())
		},
		Executor: func(f func()) { r.steps <- f },
		PartSize: 1,
		OnParted: func(
			generation uint64,
			tags []state.Tag,
			ranges []state.PartRange,
			parts []state.Part,
			carried []state.Kill,
			_ []uint64,
		) {
			defer GinkgoRecover()
			reached.tagged += len(tags)
			Expect(r.s.Parted(
				generation, tags, ranges, parts, carried, func(uint64) {},
			)).To(Succeed())
		},
	}))
	cache := r.ckpt.Cache()
	cfg := headsConfig(r.log.append)
	cfg.OnHead = r.ckpt.Head
	cfg.OpenPointers = rnd.IntN(3)
	cfg.Preload = partLoads(&r.s, &cache, reached)
	r.s = MustSucceed(state.Open(cfg, head(1, 1)))
	r.log.s = r.s
	return r
}

func (r *headsRig) add(records ...log.Record) {
	GinkgoHelper()
	var e log.Entry
	for _, rec := range records {
		e.Add(rec)
	}
	r.log.append(&e)
}

// point keeps the live state after event, once the state applied each entry, also the
// entries that the state logs itself. Between a switch and its Parted it keeps nothing,
// since no head holds that switch yet.
func (r *headsRig) point(event string) {
	GinkgoHelper()
	if r.parting {
		return
	}
	for n := uint64(0); n != r.log.len(); {
		n = r.log.len()
		Expect(r.s.Settle()).To(Succeed())
	}
	r.points = append(r.points, headsPoint{
		event: event, live: stateViewOf(r.s, r.ckpt.Cache()), head: r.generation,
	})
}

// write opens a writer on both keys at start, seals what a closed writer left, and
// commits one to three pointers with a sample at each stamp, then may seal.
func (r *headsRig) write(start telem.TimeStamp) {
	GinkgoHelper()
	keys := []uint32{headsClock, headsData}
	w := MustSucceed(r.s.OpenWriter(context.Background(), state.WriterConfig{
		Keys: []state.WriterKey{
			{Key: keys[0], DataType: 4}, {Key: keys[1], DataType: 4},
		},
		Clock:   headsClock,
		Start:   start,
		Bounded: true,
		Drops:   r.s.Drops(),
	}))
	for _, key := range keys {
		if _, held := MustSucceed2(w.Held(key)); held {
			seal := MustSucceed(w.Seal(key))
			r.add(&seal)
			r.point("a takeover Seal")
		}
	}
	clock := MustSucceed(w.NewSegment(keys[0]))
	data := MustSucceed(w.NewSegment(keys[1]))
	r.add(create(clock, keys[0], headsClock), create(data, keys[1], headsClock))
	r.point("a Create")
	domain := MustSucceed(w.NewAlignment())
	n := uint32(0)
	for range 1 + r.rnd.IntN(3) {
		k := uint32(1 + r.rnd.IntN(4))
		first := int64(start) + int64(n)
		c := commit(
			k, domain, n, first, first+int64(k)-1,
			slot(clock, 8*(n+k)), slot(data, 8*(n+k)),
		)
		Expect(w.Commit(nil, c)).Error().To(Succeed())
		r.add(c)
		r.point("a commit")
		n += k
	}
	if r.rnd.IntN(2) == 0 {
		a, b := MustSucceed(w.Seal(keys[0])), MustSucceed(w.Seal(keys[1]))
		r.add(&a, &b)
		r.point("a Seal")
	}
	Expect(w.Close()).To(Succeed())
	r.written = append(r.written, start.Range(start+telem.TimeStamp(n)))
}

// headsCut returns the cut of the pointer of e at the stamp at, whose last live stamp
// or first live stamp is live.
func headsCut(e *state.Edge, at, live telem.TimeStamp) *log.Cut {
	if e == nil {
		return nil
	}
	i := uint32(at - e.Pointer.First)
	return &log.Cut{
		Segment:   e.Segment.ID,
		Offset:    e.Pointer.Offset + 8*i,
		Alignment: uint64(e.Pointer.Alignment) + uint64(i),
		Stamp:     int64(live),
	}
}

// remove deletes a part of the stamps of one writer from the data, and may delete them
// from the clock too.
func (r *headsRig) remove() {
	GinkgoHelper()
	w := r.written[r.rnd.IntN(len(r.written))]
	lo := w.Start + telem.TimeStamp(r.rnd.Int64N(int64(w.Span())))
	hi := lo + 1 + telem.TimeStamp(r.rnd.Int64N(int64(w.Span())))
	keys := []uint32{headsData}
	if r.rnd.IntN(3) == 0 {
		keys = append(keys, headsClock)
		r.reached.clockDeletes++
	}
	d := MustSucceed(beginDelete(r.s, keys, r.s.Drops(), lo, hi))
	ts := make([]*log.Tombstone, 0, len(d.Ends))
	for _, e := range d.Ends {
		ts = append(ts, &log.Tombstone{
			Key: e.Key, Start: int64(lo), End: int64(hi),
			Left: headsCut(e.Left, lo, lo-1), Right: headsCut(e.Right, hi, hi),
		})
	}
	Expect(d.Log(ts)).To(Succeed())
	r.point("a delete")
}

// drop drops the data, and may drop the clock after it.
func (r *headsRig) drop() {
	GinkgoHelper()
	keys := []uint32{headsData, headsClock}[:1+r.rnd.IntN(2)]
	for _, key := range keys {
		r.add(&log.Intent{Key: key})
		r.point("an Intent")
		r.add(&log.Drop{Key: key})
		// The next delete and the next writer open give the count of Drops, which
		// holds this Drop only once the state applied it.
		Expect(r.s.Settle()).To(Succeed())
		r.point("a Drop")
		r.reached.drops++
	}
}

// step runs the next step of the checkpoint owner.
func (r *headsRig) step() {
	GinkgoHelper()
	var step func()
	Eventually(r.steps).Should(Receive(&step))
	step()
}

// part runs the held step of the checkpoint owner, which writes the head and its parts
// and hands them to the state.
func (r *headsRig) part() {
	GinkgoHelper()
	r.step()
	r.parting = false
	disk := xfs.NewMem()
	Expect(xfs.CopyDir(r.disk, disk, "")).To(Succeed())
	r.heads[r.generation] = disk
	r.point("a Parted")
}

func (r *headsRig) event(i int) {
	GinkgoHelper()
	if r.parting {
		r.reached.inWindow++
	}
	switch k := r.rnd.IntN(16); {
	case k < 3 && !r.parting:
		r.generation++
		r.parting = true
		Expect(r.s.Switch(r.generation)).To(Succeed())
	case k < 6 && r.parting:
		r.part()
	case k == 6:
		r.drop()
	case k < 11 && len(r.written) > 0:
		r.remove()
	default:
		r.write(telem.TimeStamp(1000 * (i + 1)))
	}
}

// run runs n events, and then stops the live state and its checkpoint owner.
func (r *headsRig) run(n int) {
	GinkgoHelper()
	stateErr, ckptDone := make(chan error, 1), make(chan struct{})
	stateCtx, stopState := context.WithCancel(context.Background())
	go func() { stateErr <- r.s.Run(stateCtx) }()
	ckptCtx, stopCkpt := context.WithCancel(context.Background())
	go func() {
		r.ckpt.Run(ckptCtx)
		close(ckptDone)
	}()
	r.point("the open")
	for i := range n {
		r.event(i)
	}
	if r.parting {
		r.part()
	}
	stopState()
	Eventually(stateErr).Should(Receive(BeNil()))
	stopCkpt()
	r.step()
	Eventually(ckptDone).Should(BeClosed())
}

// replay returns the state that the newest head of p and the entries after it give.
func (r *headsRig) replay(p headsPoint) stateView {
	GinkgoHelper()
	var (
		start = head(1, 1)
		parts = &checkpoint.Index{}
	)
	disk := r.heads[p.head]
	if p.head > 1 {
		hdr, snap := MustSucceed2(checkpoint.Read(disk, p.head))
		start, parts = snap, checkpoint.NewIndex(hdr, snap)
	} else {
		disk = xfs.NewMem()
	}
	cache := MustSucceed(checkpoint.New(checkpoint.Config{
		FS:         disk,
		DB:         7,
		LogSize:    1 << 20,
		OnPrepared: func(uint64, error) {},
		OnFailed:   func(uint64, error) {},
		Executor:   func(func()) {},
		Parts:      parts,
	})).Cache()
	var s *state.State
	cfg := headsConfig(func(*log.Entry) {})
	cfg.Generation = p.head
	cfg.Parts = parts.Parts()
	cfg.Preload = partLoads(&s, &cache, r.reached)
	sequence := start.Sequence
	s = MustSucceed(state.Open(cfg, start))
	for sequence < p.live.Sequence {
		sequence++
		Expect(s.Replay(sequence, r.log.entry(sequence))).To(Succeed())
	}
	s.EndReplay()
	ran := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { ran <- s.Run(ctx) }()
	v := stateViewOf(s, cache)
	cancel()
	Eventually(ran).Should(Receive(BeNil()))
	return v
}

var _ = Describe("Check: the state replayed from its newest head and the live state",
	func() {
		It("Should agree in every field after each event, across switches and parts",
			func() {
				var reached headsReached
				for key := range uint64(64) {
					r := newHeadsRig(rand.New(rand.NewPCG(key, 11)), &reached)
					r.run(32)
					for _, p := range r.points {
						Expect(r.replay(p)).To(Equal(p.live), func() string {
							return fmt.Sprintf(
								"workload %d: after %s, at entry %d, from head %d",
								key, p.event, p.live.Sequence, p.head,
							)
						})
					}
				}
				GinkgoWriter.Printf("reached %+v\n", reached)
				Expect(reached.tagged).To(BeNumerically(">", 0))
				Expect(reached.inWindow).To(BeNumerically(">", 0))
				Expect(reached.drops).To(BeNumerically(">", 0))
				Expect(reached.loaded).To(BeNumerically(">", 0))
				Expect(reached.clockDeletes).To(BeNumerically(">", 0))
				Expect(reached.users).To(BeNumerically(">", 0))
			},
		)
	},
)

// liveRecords returns the live records of key in the parts of the range of ch, records
// with no pointers included.
func liveRecords(
	cache *checkpoint.Cache,
	key uint32,
	ch *state.Channel,
) []state.Segment {
	GinkgoHelper()
	var out []state.Segment
	for _, p := range ch.Parts {
		if p.ID < ch.Oldest || p.ID > ch.Newest {
			continue
		}
		Expect(cache.Scan(
			p,
			func(k uint32) ([]state.Kill, bool) { return ch.Kills, k == key },
			func(_ uint32, seg state.Segment) { out = append(out, seg) },
		)).To(Succeed())
	}
	return out
}

// withRecords returns a copy of ch that holds its segments outside parts and records.
func withRecords(ch *state.Channel, records []state.Segment) *state.Channel {
	segs := make([]state.Segment, 0, ch.Len()+len(records))
	for seg := range ch.All() {
		if seg.Part == 0 {
			segs = append(segs, *seg)
		}
	}
	segs = append(segs, records...)
	slices.SortFunc(
		segs,
		func(a, b state.Segment) int { return cmp.Compare(a.ID, b.ID) },
	)
	out := state.NewChannel(ch.Key, segs...)
	out.Cuts, out.Kills = ch.Cuts, ch.Kills
	out.Oldest, out.Newest, out.Parts = ch.Oldest, ch.Newest, ch.Parts
	return out
}
