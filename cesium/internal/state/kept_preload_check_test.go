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
	"context"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const (
	keptClock = 5
	keptData  = 6
)

// keptReached counts what the workloads reached.
type keptReached struct {
	// loads counts the loads of part records. kept counts the commits below a stored
	// record that loaded none.
	loads, kept int
	// refused counts the commits that reached a stored sample, freed those that passed
	// after a delete of that time, and parted the switches that moved records to parts.
	refused, freed, parted int
}

// keptRig is a live state with the part cache of a checkpoint owner, and the model of
// its stored stamps.
type keptRig struct {
	rnd  *rand.Rand
	s    *state.State
	ckpt *checkpoint.Owner
	// mu guards sequence, the number of entries in the log.
	mu         sync.Mutex
	sequence   uint64
	reached    *keptReached
	steps      chan func()
	generation uint64
	parting    bool
	// live holds the stored stamps of each key.
	live map[uint32]set.Set[telem.TimeStamp]
}

func newKeptRig(rnd *rand.Rand, reached *keptReached) *keptRig {
	GinkgoHelper()
	r := &keptRig{
		rnd:        rnd,
		reached:    reached,
		steps:      make(chan func(), 4),
		generation: 1,
		live: map[uint32]set.Set[telem.TimeStamp]{
			keptClock: set.New[telem.TimeStamp](),
			keptData:  set.New[telem.TimeStamp](),
		},
	}
	r.ckpt = MustSucceed(checkpoint.New(checkpoint.Config{
		FS:         xfs.NewMem(),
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
			r.reached.parted += min(1, len(tags))
			Expect(
				r.s.Parted(generation, tags, ranges, parts, carried, func(uint64) {}),
			).
				To(Succeed())
		},
	}))
	cfg := config(&appended{})
	cfg.Append = r.append
	cfg.OnHead = r.ckpt.Head
	cfg.Preload = r.preload
	r.s = MustSucceed(state.Open(cfg, head(1, 1)))
	return r
}

// preload reads the records of needs from the parts, as the engine does.
func (r *keptRig) preload(
	_ []state.Preload,
	needs state.Needs,
) ([]state.Preload, error) {
	defer GinkgoRecover()
	r.reached.loads++
	out := make([]state.Preload, 0, len(needs.Keys))
	for _, key := range needs.Keys {
		p := state.Preload{Key: key, Neighbors: slices.Contains(needs.Neighbors, key)}
		if ch := r.s.Channel(key); ch != nil {
			p.Parts, p.Kills = ch.Parts, ch.Kills
			if ch.Oldest != 0 {
				Expect(r.ckpt.Cache().Reaching(&p, ch, needs.First, needs.Last, false)).
					To(BeTrue())
			}
			if slices.Contains(needs.Users, key) {
				p.Next, p.UserParts = 0, r.s.Parts()
				p.Users, _ = MustSucceed2(r.ckpt.Cache().Users(
					key, p.UserParts, needs.First, needs.Last, nil, false,
				))
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// append makes e durable at once.
func (r *keptRig) append(e *log.Entry) {
	defer GinkgoRecover()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sequence++
	Expect(r.s.Durable(r.sequence, decode(e.Bytes()))).To(Succeed())
}

func (r *keptRig) add(records ...log.Record) {
	GinkgoHelper()
	var e log.Entry
	for _, rec := range records {
		e.Add(rec)
	}
	r.append(&e)
	Expect(r.s.Settle()).To(Succeed())
}

// stored returns whether a key holds a stamp from first to last.
func (r *keptRig) stored(first, last telem.TimeStamp) bool {
	for s := first; s <= last; s++ {
		if r.live[keptClock].Contains(s) || r.live[keptData].Contains(s) {
			return true
		}
	}
	return false
}

// check expects the state and its parts to hold the stamps of the model, each once.
func (r *keptRig) check() {
	GinkgoHelper()
	for key, live := range r.live {
		var found []telem.TimeStamp
		if ch := r.s.Channel(key); ch != nil {
			if ch.Oldest != 0 {
				ch = ch.WithRecords(MustSucceed(r.ckpt.Cache().Range(
					key, ch.Parts, ch.Oldest, ch.Newest, ch.Kills,
				)))
			}
			for _, seg := range segments(ch) {
				for _, p := range seg.Pointers.All() {
					for s := p.First; s <= p.Last; s++ {
						found = append(found, s)
					}
				}
			}
		}
		slices.Sort(found)
		Expect(found).To(Equal(slices.Sorted(maps.Keys(live))))
	}
}

// keptWriter is a bounded writer of both keys, with one segment for each.
type keptWriter struct {
	*state.Writer
	r           *keptRig
	clock, data uint64
	// samples counts its samples. Its next commit starts at next or later.
	samples     uint32
	start, next telem.TimeStamp
	// end is the stamp after its last sample. alignment is the number of its last
	// stretch with no gap, and index the count of samples in it.
	end              telem.TimeStamp
	alignment, index uint32
}

// open opens a writer at start, or returns nil when a key holds a stamp there.
func (r *keptRig) open(start telem.TimeStamp) *keptWriter {
	GinkgoHelper()
	cfg := clockWriter(int64(start), true, keptClock, keptData)
	if r.stored(start, start) {
		Expect(r.s.OpenWriter(context.Background(), cfg)).Error().
			To(MatchError(ContainSubstring("inside its stored data")))
		return nil
	}
	w := &keptWriter{r: r, start: start, next: start}
	w.Writer = MustSucceed(r.s.OpenWriter(context.Background(), cfg))
	w.clock = MustSucceed(w.NewSegment(keptClock))
	w.data = MustSucceed(w.NewSegment(keptData))
	r.add(create(w.clock, keptClock, keptClock), create(w.data, keptData, keptClock))
	return w
}

// commit commits a sample at each stamp from first on, n in all, and returns whether
// the state took them. It expects a refusal when a key holds one of the stamps, and
// none otherwise.
func (w *keptWriter) commit(first telem.TimeStamp, n uint32) bool {
	GinkgoHelper()
	r, last := w.r, first+telem.TimeStamp(n)-1
	if w.samples == 0 || first != w.end {
		// The state joins the commits of one alignment into one pointer, also over a
		// gap.
		w.alignment, w.index = MustSucceed(w.NewAlignment()), 0
	}
	length := 8 * (w.samples + n)
	c := commit(
		n, w.alignment, w.index, int64(first), int64(last),
		slot(w.clock, length), slot(w.data, length),
	)
	ch, loads := r.s.Channel(keptData), r.reached.loads
	_, err := w.Commit(nil, c)
	if ch != nil && ch.Oldest != 0 && r.reached.loads == loads {
		for stamp := range r.live[keptData] {
			if stamp > last {
				r.reached.kept++
				break
			}
		}
	}
	if r.stored(first, last) {
		Expect(err).To(MatchError(validate.ErrValidation))
		Expect(err).To(MatchError(ContainSubstring("overlaps its stored data")))
		r.reached.refused++
		return false
	}
	Expect(err).ToNot(HaveOccurred())
	r.add(c)
	w.samples += n
	w.index += n
	w.next, w.end = last+1, last+1
	for s := first; s <= last; s++ {
		r.live[keptClock].Add(s)
		r.live[keptData].Add(s)
	}
	return true
}

// finish seals the segments of w, which need a sample each, and closes it.
func (w *keptWriter) finish() {
	GinkgoHelper()
	if w.samples == 0 {
		at := w.next
		for w.r.stored(at, at) {
			at++
		}
		Expect(w.commit(at, 1)).To(BeTrue())
	}
	clock, data := MustSucceed(w.Seal(keptClock)), MustSucceed(w.Seal(keptData))
	w.r.add(&clock, &data)
	Expect(w.Close()).To(Succeed())
}

// remove deletes the stamps from lo to hi of the data, and with both of the clock too.
func (r *keptRig) remove(lo, hi telem.TimeStamp, both bool) {
	GinkgoHelper()
	keys := []uint32{keptData}
	if both {
		keys = append(keys, keptClock)
	}
	cut := func(e *state.Edge, at, live telem.TimeStamp) *log.Cut {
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
	d := MustSucceed(r.s.BeginDelete(keys, r.s.Drops(), lo, hi))
	ts := make([]*log.Tombstone, 0, len(d.Ends))
	for _, e := range d.Ends {
		ts = append(ts, &log.Tombstone{
			Key: e.Key, Start: int64(lo), End: int64(hi),
			Left: cut(e.Left, lo, lo-1), Right: cut(e.Right, hi, hi),
		})
	}
	Expect(d.Log(ts)).To(Succeed())
	Expect(r.s.Settle()).To(Succeed())
	for _, key := range keys {
		for s := lo; s < hi; s++ {
			r.live[key].Remove(s)
		}
	}
}

// part starts a switch, or ends the one in progress, which moves the sealed records to
// a part.
func (r *keptRig) part() {
	GinkgoHelper()
	if !r.parting {
		r.generation++
		Expect(r.s.Switch(r.generation)).To(Succeed())
	} else {
		var step func()
		Eventually(r.steps).Should(Receive(&step))
		step()
		Expect(r.s.Settle()).To(Succeed())
	}
	r.parting = !r.parting
}

// up returns a random stamp or count from 1 to n.
func (r *keptRig) up(n int) telem.TimeStamp {
	return telem.TimeStamp(1 + r.rnd.IntN(n))
}

// history writes n sealed segments with gaps between and inside them, and moves them to
// a part.
func (r *keptRig) history(n int) {
	GinkgoHelper()
	at := r.up(20)
	for range n {
		w := r.open(at)
		for range r.up(4) {
			Expect(w.commit(at, uint32(r.up(4)))).To(BeTrue())
			at = w.next + r.up(25)
		}
		w.finish()
	}
	r.part()
	r.part()
}

// step does one random thing while w is open: a commit, or a change of what lies ahead
// of it.
func (r *keptRig) step(w *keptWriter) {
	GinkgoHelper()
	ahead := w.next + r.up(30)
	switch k := r.rnd.IntN(12); k {
	case 0:
		r.remove(ahead, ahead+r.up(20), r.rnd.IntN(3) > 0)
	case 1, 2:
		r.part()
	case 3:
		if o := r.open(ahead); o != nil {
			o.commit(ahead, uint32(r.up(4)))
			o.finish()
		}
	default:
		first, n := w.next+r.up(8)-1, uint32(r.up(4))
		if w.commit(first, n) {
			return
		}
		if r.rnd.IntN(2) == 0 {
			// The claim of w holds its start, which no key holds a stamp at.
			lo := first
			if lo == w.start {
				lo++
			}
			r.remove(lo, first+telem.TimeStamp(n), true)
			Expect(w.commit(first, n)).To(BeTrue())
			r.reached.freed++
			return
		}
		w.next = first + telem.TimeStamp(n)
	}
}

// A writer keeps the part records of its last load for its later commits, until it
// reaches the next stored pointer. So each commit must still find every stored sample
// in its way, and none that a delete took out, whatever else changes the parts.
var _ = Describe("Check: a late writer that keeps its part records between commits",
	func() {
		It("Should refuse a commit at each stored stamp, and at no other", func() {
			var reached keptReached
			for key := range uint64(96) {
				r := newKeptRig(rand.New(rand.NewPCG(key, 13)), &reached)
				stopState := run(r.s)
				ckptCtx, cancel := context.WithCancel(context.Background())
				ckptDone := make(chan struct{})
				go func() {
					defer close(ckptDone)
					r.ckpt.Run(ckptCtx)
				}()
				r.history(6)
				for range 6 {
					w := r.open(r.up(200))
					if w == nil {
						continue
					}
					for range 12 {
						r.step(w)
						r.check()
					}
					w.finish()
				}
				if r.parting {
					r.part()
				}
				r.check()
				stopState()
				cancel()
				var step func()
				Eventually(r.steps).Should(Receive(&step))
				step()
				Eventually(ckptDone).Should(BeClosed())
			}
			GinkgoWriter.Printf("reached %+v\n", reached)
			Expect(reached.kept).To(BeNumerically(">", 0))
			Expect(reached.refused).To(BeNumerically(">", 0))
			Expect(reached.freed).To(BeNumerically(">", 0))
			Expect(reached.parted).To(BeNumerically(">", 0))
		})
	},
)
