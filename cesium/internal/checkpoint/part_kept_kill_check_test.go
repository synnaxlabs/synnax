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
	for _, ch := range snapshot.Channels {
		for seg := range ch.All() {
			seg.Part = s.tags[seg.ID]
		}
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
	// With no kill, LoadParts takes each record with no dead mark as live.
	s.Kills = nil
	parts, err := checkpoint.LoadParts(fs, h, s)
	if err != nil {
		return keptHead{}, err
	}
	keys := map[uint64]uint32{}
	for _, ch := range s.Channels {
		for seg := range ch.All() {
			keys[seg.ID] = ch.Key
		}
	}
	for _, t := range parts.Tags() {
		key := keys[t.Segment.ID]
		r, ok := out.holds[key]
		if !ok {
			r.oldest, r.newest = t.Part, t.Part
		}
		r.oldest, r.newest = min(r.oldest, t.Part), max(r.newest, t.Part)
		r.size += t.Segment.Pointers.Size()
		out.holds[key] = r
	}
	return out, nil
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
	mu     sync.Mutex
	// failed is guarded by mu.
	failed []cutFailure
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
	parts := MustSucceed(checkpoint.LoadParts(r.disk, h, s))
	r.state.tags = make(map[uint64]uint64, len(parts.Tags()))
	for _, t := range parts.Tags() {
		r.state.tags[t.Segment.ID] = t.Part
	}
	r.state.parted, r.state.queue = s.Parted, nil
	r.state.logged = slices.Clone(s.Kills)
	r.start(checkpoint.Config{Parts: parts, Live: generation})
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
			disk := MustSucceed(fault.New(fault.Config{}))
			for g := uint64(1); g <= cutGenerations; g++ {
				f := MustSucceed(disk.Open(log.Name(g), os.O_CREATE|os.O_RDWR))
				Expect(f.Close()).To(Succeed())
			}
			im := &cutImages{disk: disk, runKey: runKey}
			r := &keptRun{
				disk:  disk,
				fs:    &keptFS{FS: cutFS{FS: disk, im: im}},
				rng:   rand.New(rand.NewPCG(runKey, 0x4be9)),
				state: &keptState{cutModel: newCutModel(runKey)},
				cfg: checkpoint.Config{
					PartSize:  []int{1, 1, 400}[runKey%3],
					CacheSize: []int{1, 0}[runKey%2],
				},
				parted: make(chan keptParted, cutGenerations),
				unread: map[uint64]set.Set[string]{},
			}
			r.state.tags = map[uint64]uint64{}
			want := map[uint64]cutView{}
			s, view := r.state.snap(1)
			want[1] = view
			Expect(checkpoint.Write(disk, cutDB, 1, s)).To(Succeed())
			Expect(disk.SyncDir("")).To(Succeed())
			r.start(checkpoint.Config{})
			for g := uint64(2); g <= cutGenerations; g++ {
				if g == 5 && runKey%4 < 2 {
					r.reopen(g - 1)
				}
				r.state.log = g - 1
				if r.rng.IntN(2) == 0 {
					r.state.apply()
				}
				r.state.change()
				if r.rng.IntN(2) == 0 {
					r.state.apply()
				}
				s, want[g] = r.state.snap(g)
				r.unread[g] = set.New[string]()
				for _, name := range r.partNames() {
					if g < cutGenerations && r.rng.IntN(2) == 0 {
						r.unread[g].Add(name)
					}
				}
				r.fs.fail(r.unread[g])
				r.owner.Head(g, s)
				var p keptParted
				Eventually(r.parted).Should(Receive(&p))
				Expect(p.generation).To(Equal(g))
				r.state.queue = append(r.state.queue, p)
				head := MustSucceed(readKeptHead(disk, g))
				Expect(keptRanges(p.ranges)).To(Equal(head.says))
				Expect(p.kept).To(Equal(head.kept))
			}
			Expect(r.state.queue[len(r.state.queue)-1].kept).To(BeEmpty())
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
					if err != nil || !maps.Equal(h.says, h.holds) {
						failures = append(failures, fmt.Sprintf(
							"image %d: head %d says %v, and its parts hold %v: %v",
							i, g, h.says, h.holds, err,
						))
					}
				}
			}
			Expect(len(im.list)).To(BeNumerically(">", 50))
			Expect(failures).To(BeEmpty(), "%d images", len(im.list))
		}, cutEntries())
})
