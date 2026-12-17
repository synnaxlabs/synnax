// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var errKeptRead = errors.New("part read fault of the check")

// keptFS is the root of a database in which the open for a read of some parts fails.
type keptFS struct {
	xfs.FS
	mu sync.Mutex
	// unread holds the file names of those parts, and is guarded by mu.
	unread set.Set[string]
}

func (f *keptFS) Open(name string, flag int) (xfs.File, error) {
	f.mu.Lock()
	fails := flag&os.O_CREATE == 0 && f.unread.Contains(name)
	f.mu.Unlock()
	if fails {
		return nil, errKeptRead
	}
	return f.FS.Open(name, flag)
}

func (f *keptFS) fail(names set.Set[string]) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unread = names
}

// keptParted is a call of OnParted.
type keptParted struct {
	generation uint64
	tags       []state.Tag
	ranges     []state.PartRange
	kept       []state.Kill
}

// keptState is a cutModel with what a state adds to it: the part tag of each segment,
// the kills that no head holds as dead marks, and the last head that it applied.
type keptState struct {
	*cutModel
	tags   map[uint64]uint64
	logged []state.Kill
	parted uint64
	// forgets is true for a state that holds no segment with a tag, as a state does
	// with no delete in progress.
	forgets bool
	// queue holds the calls of OnParted that the state did not apply yet.
	queue []keptParted
}

// change moves the model by one step. A cut segment loses its tag.
func (s *keptState) change() {
	s.step()
	for _, k := range s.kills {
		delete(s.tags, k.Segment)
	}
	s.logged = append(s.logged, s.kills...)
	s.kills = nil
}

// empty kills each segment of a random key in the newest part that holds one, so that
// the part range of the key ends at an older part.
func (s *keptState) empty() {
	keys := s.keys()
	if len(keys) == 0 {
		return
	}
	s.bury(keys[s.rng.IntN(len(keys))])
}

// bury kills each segment of key in the newest part that holds one.
func (s *keptState) bury(key uint32) {
	newest := uint64(0)
	for _, seg := range s.channels[key] {
		newest = max(newest, s.tags[seg.seg.ID])
	}
	for i := len(s.channels[key]) - 1; newest != 0 && i >= 0; i-- {
		if id := s.channels[key][i].seg.ID; s.tags[id] == newest {
			s.remove(key, i)
			delete(s.tags, id)
		}
	}
	s.logged = append(s.logged, s.kills...)
	s.kills = nil
}

// apply applies the queued calls of OnParted.
func (s *keptState) apply() {
	segs := map[uint64]cutSeg{}
	for _, all := range s.channels {
		for _, seg := range all {
			segs[seg.seg.ID] = seg
		}
	}
	for _, p := range s.queue {
		for _, t := range p.tags {
			seg, ok := segs[t.Segment.ID]
			if !ok {
				continue
			}
			var ptrs []state.Pointer
			for _, ptr := range t.Segment.Pointers.All() {
				ptrs = append(ptrs, ptr)
			}
			delete(s.tags, t.Segment.ID)
			if seg.seg.Sealed && slices.Equal(ptrs, seg.ptrs) {
				s.tags[t.Segment.ID] = t.Part
			}
		}
		s.logged = slices.DeleteFunc(s.logged, func(k state.Kill) bool {
			return k.Generation < p.generation && !slices.Contains(p.kept, k)
		})
		s.parted = p.generation
	}
	s.queue = nil
}

// snap returns the snapshot of the state for the head of generation, and what a
// recovery of it must give back.
func (s *keptState) snap(generation uint64) (*state.Snapshot, cutView) {
	snapshot, view := s.snapshot(generation)
	snapshot.Kills, snapshot.Parted = slices.Clone(s.logged), s.parted
	for i, ch := range snapshot.Channels {
		var kept []state.Segment
		last := telem.TimeStampMin
		for seg := range ch.All() {
			seg.Part = s.tags[seg.ID]
			if seg.Part == 0 || !s.forgets {
				kept = append(kept, *seg)
				continue
			}
			for _, p := range seg.Pointers.All() {
				last = max(last, p.Last)
			}
		}
		snapshot.Channels[i] = state.NewChannel(ch.Key, kept...)
		snapshot.Channels[i].PartedLast = last
	}
	return snapshot, view
}

// keptBrief returns the samples of each segment of each key of view.
func keptBrief(view cutView) string {
	var b strings.Builder
	for _, key := range slices.Sorted(maps.Keys(view)) {
		fmt.Fprintf(&b, "key %d:", key)
		for _, seg := range view[key] {
			n := uint32(0)
			for _, p := range seg.Ptrs {
				n += p.Samples
			}
			fmt.Fprintf(&b, " %d (%d)", seg.ID, n)
		}
		b.WriteString("; ")
	}
	return b.String()
}

// keptRange is what a head says about the records of a key in its parts.
type keptRange struct {
	oldest, newest uint64
	size           telem.Size
}

func keptRanges(ranges []state.PartRange) map[uint32]keptRange {
	out := map[uint32]keptRange{}
	for _, r := range ranges {
		out[r.Key] = keptRange{oldest: r.Oldest, newest: r.Newest, size: r.Size}
	}
	return out
}

// keptHead is what a head says about the parted records of each key, the same from the
// records with no dead mark, and the kills that the head keeps.
type keptHead struct {
	says, holds map[uint32]keptRange
	kept        []state.Kill
}

// keptUnread holds, for one head, each part whose key table no switch read since the
// open, with the generation of the switch that wrote it.
type keptUnread map[uint64]uint64

// wide reports whether a part range of key in h can end at part with no live record of
// key there.
func (u keptUnread) wide(h keptHead, key uint32, part uint64) bool {
	generation, ok := u[part]
	return ok && !slices.ContainsFunc(h.kept, func(k state.Kill) bool {
		return k.All && k.Key == key && k.Generation >= generation
	})
}

// faults returns what h says wrong about its parts: a size that is not the exact one, a
// part range that leaves out a live record, or one that ends at a part with no live
// record of its key that is not in unread.
func (h keptHead) faults(unread keptUnread) []string {
	var out []string
	keys := set.New(slices.Collect(maps.Keys(h.says))...)
	keys.Add(slices.Collect(maps.Keys(h.holds))...)
	for key := range keys {
		says, said := h.says[key]
		holds, held := h.holds[key]
		ok := said && says.size == holds.size && says.oldest <= says.newest
		if held {
			ok = ok && says.oldest <= holds.oldest && holds.newest <= says.newest
		}
		for _, end := range [][2]uint64{
			{says.oldest, holds.oldest}, {says.newest, holds.newest},
		} {
			ok = ok && (held && end[0] == end[1] || unread.wide(h, key, end[0]))
		}
		if !ok {
			out = append(out, fmt.Sprintf(
				"key %d: the head says %v, the parts hold %v, unread %v",
				key, says, holds, unread,
			))
		}
	}
	slices.Sort(out)
	return out
}

func readKeptHead(fs xfs.FS, generation uint64) (keptHead, error) {
	h, s, err := checkpoint.Read(fs, generation)
	if err != nil {
		return keptHead{}, err
	}
	out := keptHead{
		says: map[uint32]keptRange{}, holds: map[uint32]keptRange{}, kept: s.Kills,
	}
	for _, ch := range s.Channels {
		if ch.Oldest != 0 || ch.PartedSize != 0 {
			out.says[ch.Key] = keptRange{
				oldest: ch.Oldest, newest: ch.Newest, size: ch.PartedSize,
			}
		}
	}
	// A part range leaves out a key that a Drop ended, but the size of a key holds the
	// samples of each record whose own kill the head keeps.
	_, records, err := cutRecords(fs, h, s, slices.DeleteFunc(
		slices.Clone(s.Kills),
		func(k state.Kill) bool { return !k.All },
	))
	lasts := map[uint32]telem.TimeStamp{}
	for _, ch := range s.Channels {
		lasts[ch.Key] = ch.PartedLast
	}
	for _, record := range records {
		for _, p := range record.tag.Segment.Pointers.All() {
			if killed := slices.ContainsFunc(s.Kills, func(k state.Kill) bool {
				return k.Key == record.key && k.Segment == record.tag.Segment.ID
			}); !killed && p.Last > lasts[record.key] {
				err = errors.Newf(
					"a part holds %v of key %d, but the head says that the last is %v",
					p.Last, record.key, lasts[record.key],
				)
			}
		}
		r, ok := out.holds[record.key]
		if !ok {
			r.oldest, r.newest = record.tag.Part, record.tag.Part
		}
		r.oldest = min(r.oldest, record.tag.Part)
		r.newest = max(r.newest, record.tag.Part)
		r.size += record.tag.Segment.Pointers.Size()
		out.holds[record.key] = r
	}
	return out, err
}

// keptRun is an owner and the state that it checkpoints, on a disk whose crash images
// im takes.
type keptRun struct {
	disk  *fault.FS
	fs    *keptFS
	rng   *rand.Rand
	state *keptState
	owner *checkpoint.Owner
	cfg   checkpoint.Config
	// parted gets each call of OnParted.
	parted chan keptParted
	stop   func()
	// unread holds the parts that each switch could not read.
	unread map[uint64]set.Set[string]
	// wrote holds the generation of the switch that wrote each part, and tables the
	// parts whose key table a switch of the owner wrote or read.
	wrote  map[string]uint64
	tables set.Set[string]
	mu     sync.Mutex
	// failed is guarded by mu.
	failed []cutFailure
}

// newKeptRun returns a keptRun over model on a new disk with each log file, and the
// crash images of the disk.
func newKeptRun(runKey uint64, model *cutModel) (*keptRun, *cutImages) {
	GinkgoHelper()
	disk := MustSucceed(fault.New(fault.Config{}))
	for g := uint64(1); g <= cutGenerations; g++ {
		f := MustSucceed(disk.Open(log.Name(g), os.O_CREATE|os.O_RDWR))
		Expect(f.Close()).To(Succeed())
	}
	im := &cutImages{disk: disk, runKey: runKey}
	return &keptRun{
		disk: disk,
		fs:   &keptFS{FS: cutFS{FS: disk, im: im}},
		rng:  rand.New(rand.NewPCG(runKey, 0x4be9)),
		state: &keptState{
			cutModel: model,
			tags:     map[uint64]uint64{},
			forgets:  runKey%4 != 3,
		},
		cfg: checkpoint.Config{
			PartSize:  []int{1, 1, 400}[runKey%3],
			CacheSize: []int{1, 0}[runKey%2],
		},
		parted: make(chan keptParted, cutGenerations),
		unread: map[uint64]set.Set[string]{},
		wrote:  map[string]uint64{},
		tables: set.New[string](),
	}, im
}

func (r *keptRun) start(cfg checkpoint.Config) {
	GinkgoHelper()
	cfg.FS, cfg.DB, cfg.LogSize = r.fs, cutDB, 1<<20
	cfg.PartSize, cfg.CacheSize = r.cfg.PartSize, r.cfg.CacheSize
	cfg.OnPrepared = func(uint64, error) {}
	cfg.OnFailed = func(generation uint64, err error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.failed = append(r.failed, cutFailure{generation: generation, err: err})
	}
	cfg.Executor = func(f func()) { f() }
	cfg.OnParted = func(
		generation uint64,
		tags []state.Tag,
		ranges []state.PartRange,
		_ []state.Part,
		kept []state.Kill,
		_ []uint64,
	) {
		r.parted <- keptParted{
			generation: generation, tags: tags, ranges: ranges, kept: kept,
		}
	}
	r.owner = MustSucceed(checkpoint.New(cfg))
	r.stop = start(r.owner)
}

// switched returns the parts whose key table no switch of the owner read, once the
// switch of generation is done.
func (r *keptRun) switched(generation uint64) keptUnread {
	GinkgoHelper()
	out := keptUnread{}
	for _, name := range r.partNames() {
		if _, ok := r.wrote[name]; !ok {
			r.wrote[name] = generation
			r.tables.Add(name)
		}
		if !r.unread[generation].Contains(name) {
			r.tables.Add(name)
		}
		if !r.tables.Contains(name) {
			var id uint64
			MustSucceed(fmt.Sscanf(name, "%x.part", &id))
			out[id] = r.wrote[name]
		}
	}
	return out
}

// first writes head 1 of the state and starts an owner after it. It returns what a
// recovery of the head must give back.
func (r *keptRun) first() cutView {
	GinkgoHelper()
	s, view := r.state.snap(1)
	Expect(checkpoint.Write(r.disk, cutDB, 1, s)).To(Succeed())
	Expect(r.disk.SyncDir("")).To(Succeed())
	r.start(checkpoint.Config{})
	return view
}

// next writes the head of generation with a switch that cannot read the parts of
// unread, and checks what it says about its parts. It returns the head, and what a
// recovery of it must give back.
func (r *keptRun) next(generation uint64, unread set.Set[string]) (keptHead, cutView) {
	GinkgoHelper()
	s, view := r.state.snap(generation)
	r.unread[generation] = unread
	r.fs.fail(unread)
	r.owner.Head(generation, s)
	var p keptParted
	Eventually(r.parted).Should(Receive(&p))
	Expect(p.generation).To(Equal(generation))
	r.state.queue = append(r.state.queue, p)
	head := MustSucceed(readKeptHead(r.disk, generation))
	Expect(keptRanges(p.ranges)).To(Equal(head.says))
	Expect(p.kept).To(Equal(head.kept))
	Expect(head.faults(r.switched(generation))).To(BeEmpty(), "head %d", generation)
	return head, view
}

func (r *keptRun) close() {
	GinkgoHelper()
	r.stop()
}

// reopen closes the owner and opens the state and an owner from head generation, as a
// recovery does.
func (r *keptRun) reopen(generation uint64) {
	GinkgoHelper()
	r.close()
	h, s := MustSucceed2(checkpoint.Read(r.disk, generation))
	index, records := MustSucceed2(cutRecords(r.disk, h, s, s.Kills))
	open := keptParted{generation: generation, kept: slices.Clone(s.Kills)}
	for _, record := range records {
		open.tags = append(open.tags, record.tag)
	}
	r.state.tags, r.state.queue = map[uint64]uint64{}, []keptParted{open}
	r.state.logged = slices.Clone(s.Kills)
	r.state.apply()
	r.tables = set.New[string]()
	r.start(checkpoint.Config{Parts: index, Live: generation})
}

// partNames returns the names of the part files of the disk.
func (r *keptRun) partNames() []string {
	GinkgoHelper()
	var names []string
	for _, e := range MustSucceed(r.disk.List("")) {
		if strings.HasSuffix(e.Name(), ".part") {
			names = append(names, e.Name())
		}
	}
	return names
}

var _ = Describe("Check: switches that cannot read some parts, over cut, buried, and "+
	"dropped parted segments", func() {
	DescribeTable("Should commit each head, keep each kill until a fold, and give the "+
		"exact size and parts of each key at any crash",
		func(runKey uint64) {
			r, im := newKeptRun(runKey, newCutModel(runKey))
			want, unread := map[uint64]cutView{}, map[uint64]keptUnread{}
			want[1] = r.first()
			wide := 0
			for g := uint64(2); g <= cutGenerations; g++ {
				// A part range can be wide only while a part is unread since the open.
				if g > 2 && runKey%4 < 2 && (g == 5 || r.rng.IntN(3) > 0) {
					r.reopen(g - 1)
				}
				r.state.log = g - 1
				if r.rng.IntN(2) == 0 {
					r.state.apply()
				}
				r.state.change()
				if r.rng.IntN(2) == 0 {
					r.state.empty()
				}
				if r.rng.IntN(2) == 0 {
					r.state.apply()
				}
				fails := set.New[string]()
				for _, name := range r.partNames() {
					if g < cutGenerations && r.rng.IntN(2) == 0 {
						fails.Add(name)
					}
				}
				var head keptHead
				head, want[g] = r.next(g, fails)
				unread[g] = r.switched(g)
				if len(unread[g]) > 0 && !maps.Equal(head.says, head.holds) {
					wide++
				}
			}
			Expect(r.state.queue[len(r.state.queue)-1].kept).To(BeEmpty())
			Expect(unread[cutGenerations]).To(BeEmpty(), "each part is read at last")
			AddReportEntry("heads with a wide part range", wide)
			r.close()
			for _, f := range r.failed {
				err, ok := errors.AsType[checkpoint.PartError](f.err)
				Expect(ok).To(BeTrue(), "head %d: %v", f.generation, f.err)
				Expect(f.err).To(SatisfyAll(
					MatchError(checkpoint.ErrPartReadFailed),
					MatchError(errKeptRead),
					Not(MatchError(checkpoint.ErrWriteFailed)),
				))
				Expect(r.unread[f.generation].Contains(checkpoint.PartName(err.ID))).
					To(BeTrue(), "head %d: %v", f.generation, f.err)
			}
			im.mu.Lock()
			defer im.mu.Unlock()
			var failures []string
			for i, image := range im.list {
				synced := uint64(0)
				for _, fs := range []*fault.FS{image.strict, image.lossy} {
					g, view, err := cutNewest(fs)
					if err != nil || g < synced {
						failures = append(failures, fmt.Sprintf(
							"image %d opens head %d after head %d: %v",
							i,
							g,
							synced,
							err,
						))
						continue
					}
					synced = g
					if !reflect.DeepEqual(want[g], view) {
						failures = append(failures, fmt.Sprintf(
							"image %d: head %d gives %v, not %v", i, g,
							keptBrief(view), keptBrief(want[g]),
						))
					}
					h, err := readKeptHead(fs, g)
					if faults := h.faults(unread[g]); err != nil || len(faults) > 0 {
						failures = append(failures, fmt.Sprintf(
							"image %d, head %d: %v, %v", i, g, faults, err,
						))
					}
				}
			}
			Expect(len(im.list)).To(BeNumerically(">", 50))
			Expect(failures).To(BeEmpty(), "%d images", len(im.list))
		}, cutEntries())

	DescribeTable(
		"Should take a key whose range ends at an unread part with no sample "+
			"of it out of the head, at its Drop and at a switch that reads the part",
		func(runKey uint64, drop bool) {
			const key, other = uint32(1), uint32(2)
			model := newCutModel(runKey)
			model.channels = map[uint32][]cutSeg{}
			r, _ := newKeptRun(runKey, model)
			r.cfg.PartSize = 1
			// Each part holds three segments of other, and the first and the last one
			// also hold one of key.
			fill := func(keys ...uint32) {
				for _, k := range keys {
					model.channels[k] = append(
						model.channels[k], model.segment(k, true),
					)
				}
			}
			r.first()
			for g := uint64(2); g <= 4; g++ {
				r.state.log = g - 1
				fill(other, other, other)
				if g != 3 {
					fill(key)
				}
				r.next(g, set.New[string]())
				r.state.apply()
			}
			names := r.partNames()
			Expect(names).To(HaveLen(3))
			var middle string
			for name, g := range r.wrote {
				if g == 3 {
					middle = name
				}
			}
			r.reopen(4)

			r.state.log = 4
			r.state.bury(key)
			r.state.bury(key)
			Expect(r.state.channels).ToNot(HaveKey(key))
			model.channels[key] = []cutSeg{model.segment(key, false)}
			head, _ := r.next(5, set.New(middle))
			r.state.apply()
			Expect(head.holds).ToNot(HaveKey(key))
			Expect(head.says).To(HaveKey(key), "a range that ends at the unread part")

			r.state.log = 5
			unread := set.New[string]()
			if drop {
				unread.Add(middle)
				delete(model.channels, key)
				r.state.logged = append(
					r.state.logged, state.Kill{Key: key, All: true, Generation: 5},
				)
			}
			head, _ = r.next(6, unread)
			Expect(head.says).ToNot(HaveKey(key))
			r.close()
		},
		Entry("a Drop, with a state that forgets", uint64(0), true),
		Entry("a Drop, with a part cache", uint64(1), true),
		Entry("a Drop, with a state that keeps its segments", uint64(3), true),
		Entry("a read, with a state that forgets", uint64(0), false),
		Entry("a read, with a part cache", uint64(1), false),
		Entry("a read, with a state that keeps its segments", uint64(3), false),
	)
})
