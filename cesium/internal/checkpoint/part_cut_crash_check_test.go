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
	"cmp"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	cutDB          = 0xC0FFEE
	cutGenerations = 6
)

// cutSeg is a segment of the model, with its pointers apart so that a snapshot gets
// arrays that no later step of the model changes.
type cutSeg struct {
	seg  state.Segment
	ptrs []state.Pointer
}

// cutModel walks the state of a database through cuts, burials, drops, and creates
// again of keys whose sealed segments parts hold, one step per switch.
type cutModel struct {
	rng      *rand.Rand
	next     uint64
	align    uint64
	at       telem.TimeStamp
	channels map[uint32][]cutSeg
	dropped  []uint32
	nextKey  uint32
}

func newCutModel(runKey uint64) *cutModel {
	m := &cutModel{
		rng:      rand.New(rand.NewPCG(runKey, 0x5a17)),
		next:     1,
		align:    1,
		at:       telem.SecondTS,
		channels: map[uint32][]cutSeg{},
		nextKey:  1,
	}
	for range 3 {
		m.create(m.nextKey)
		m.nextKey++
	}
	return m
}

// pointers returns n pointers of sample size 8 from stream offset 0, with gaps in time
// and stream, and the stream length after them.
func (m *cutModel) pointers(n int) ([]state.Pointer, uint32) {
	ptrs := make([]state.Pointer, 0, n)
	var off uint32
	for range n {
		samples := uint32(2 + m.rng.IntN(8))
		p := state.Pointer{
			First:     m.at,
			Last:      m.at + telem.TimeStamp(samples-1)*telem.SecondTS,
			Alignment: telem.Alignment(m.align),
			Offset:    off,
			Length:    samples * 8,
			Samples:   samples,
		}
		m.align += uint64(samples)
		m.at = p.Last + 2*telem.SecondTS
		off += p.Length + uint32(8*m.rng.IntN(3))
		ptrs = append(ptrs, p)
	}
	return ptrs, off
}

func (m *cutModel) segment(key uint32, sealed bool) cutSeg {
	ptrs, length := m.pointers(1 + m.rng.IntN(4))
	s := cutSeg{
		seg: state.Segment{
			ID:       m.next,
			Clock:    100 + key%2,
			Version:  1,
			DataType: uint8(1 + key%3),
			Sealed:   sealed,
			Length:   length,
			TailCRC:  m.rng.Uint32(),
		},
		ptrs: ptrs,
	}
	m.next++
	return s
}

// create gives key two to four sealed segments and an open one.
func (m *cutModel) create(key uint32) {
	n := 2 + m.rng.IntN(3)
	segs := make([]cutSeg, 0, n+1)
	for range n {
		segs = append(segs, m.segment(key, true))
	}
	m.channels[key] = append(segs, m.segment(key, false))
}

func (m *cutModel) keys() []uint32 { return slices.Sorted(maps.Keys(m.channels)) }

// sealedAt returns a random sealed segment as its key and index, or false.
func (m *cutModel) sealedAt() (uint32, int, bool) {
	type at struct {
		key uint32
		i   int
	}
	var all []at
	for _, key := range m.keys() {
		for i, s := range m.channels[key] {
			if s.seg.Sealed {
				all = append(all, at{key, i})
			}
		}
	}
	if len(all) == 0 {
		return 0, 0, false
	}
	a := all[m.rng.IntN(len(all))]
	return a.key, a.i, true
}

// remove takes segment i out of key, and the key out when it holds no segment.
func (m *cutModel) remove(key uint32, i int) {
	m.channels[key] = slices.Delete(slices.Clone(m.channels[key]), i, i+1)
	if len(m.channels[key]) == 0 {
		delete(m.channels, key)
	}
}

// cut takes samples out of one pointer of a sealed segment, as a Tombstone does: the
// whole pointer, its tail, or its head. A segment with no pointer left is buried.
func (m *cutModel) cut() {
	key, i, ok := m.sealedAt()
	if !ok {
		return
	}
	s := m.channels[key][i]
	ptrs := slices.Clone(s.ptrs)
	j := m.rng.IntN(len(ptrs))
	p := ptrs[j]
	d := uint32(1 + m.rng.IntN(int(p.Samples)))
	switch {
	case d >= p.Samples:
		ptrs = slices.Delete(ptrs, j, j+1)
	case m.rng.IntN(2) == 0:
		p.Samples -= d
		p.Length = p.Samples * 8
		p.Last -= telem.TimeStamp(d) * telem.SecondTS
		ptrs[j] = p
	default:
		p.Samples -= d
		p.Length = p.Samples * 8
		p.Offset += d * 8
		p.First += telem.TimeStamp(d) * telem.SecondTS
		p.Alignment += telem.Alignment(d)
		ptrs[j] = p
	}
	if len(ptrs) == 0 {
		m.remove(key, i)
		return
	}
	segs := slices.Clone(m.channels[key])
	segs[i].ptrs = ptrs
	m.channels[key] = segs
}

// step moves the model by one switch: open segments grow or seal, keys appear, drop,
// and come back, and sealed segments get cut and buried.
func (m *cutModel) step() {
	for _, key := range m.keys() {
		segs := slices.Clone(m.channels[key])
		last := &segs[len(segs)-1]
		if !last.seg.Sealed && m.rng.IntN(2) == 0 {
			last.seg.Sealed = true
			segs = append(segs, m.segment(key, false))
		}
		m.channels[key] = segs
	}
	for range 2 + m.rng.IntN(4) {
		switch m.rng.IntN(6) {
		case 0:
			if key, i, ok := m.sealedAt(); ok {
				m.remove(key, i)
			}
		case 1:
			if keys := m.keys(); len(keys) > 1 {
				key := keys[m.rng.IntN(len(keys))]
				delete(m.channels, key)
				m.dropped = append(m.dropped, key)
			}
		case 2:
			if len(m.dropped) > 0 {
				i := m.rng.IntN(len(m.dropped))
				m.create(m.dropped[i])
				m.dropped = slices.Delete(m.dropped, i, i+1)
			} else {
				m.create(m.nextKey)
				m.nextKey++
			}
		default:
			m.cut()
		}
	}
}

// snapshot returns the state of the model as a switch hands it to the owner, and the
// view of it that a recovery must give back.
func (m *cutModel) snapshot(generation uint64) (*state.Snapshot, cutView) {
	s := &state.Snapshot{
		Sequence: generation * 10,
		Limits:   state.Limits{Segments: m.next, Alignments: m.align},
	}
	view := cutView{}
	for _, key := range m.keys() {
		segs := make([]state.Segment, 0, len(m.channels[key]))
		for _, cs := range m.channels[key] {
			seg := cs.seg
			seg.Pointers = state.NewPointers(cs.ptrs...)
			segs = append(segs, seg)
			view[key] = append(view[key], cutSegView{
				Segment: cs.seg,
				Ptrs:    slices.Clone(cs.ptrs),
			})
		}
		s.Channels = append(s.Channels, state.NewChannel(key, segs...))
	}
	return s, view
}

// cutView is the state of each key: its segments in rising order of identity, each with
// its pointers.
type cutView map[uint32][]cutSegView

type cutSegView struct {
	state.Segment
	Ptrs []state.Pointer
}

func cutViewOf(s *state.Snapshot) cutView {
	view := cutView{}
	for _, ch := range s.Channels {
		for seg := range ch.All() {
			v := cutSegView{Segment: *seg}
			v.Pointers = state.Pointers{}
			for _, p := range seg.Pointers.All() {
				v.Ptrs = append(v.Ptrs, p)
			}
			view[ch.Key] = append(view[ch.Key], v)
		}
		slices.SortFunc(view[ch.Key], func(a, b cutSegView) int {
			return cmp.Compare(a.ID, b.ID)
		})
	}
	return view
}

// cutImage is the disk after one call: a crash that keeps only what is synced, and one
// that keeps a part of the rest, with torn blocks.
type cutImage struct {
	strict, lossy *fault.FS
}

type cutImages struct {
	mu     sync.Mutex
	disk   *fault.FS
	runKey uint64
	list   []cutImage
}

func (im *cutImages) take() {
	im.mu.Lock()
	defer im.mu.Unlock()
	n := uint64(len(im.list))
	im.list = append(im.list, cutImage{
		strict: MustSucceed(im.disk.Crash(fault.CrashConfig{RunKey: im.runKey})),
		lossy: MustSucceed(im.disk.Crash(fault.CrashConfig{
			RunKey:            im.runKey*10_000 + n,
			DataSurvivalRate:  0.5,
			TornRate:          0.25,
			EntrySurvivalRate: 0.5,
		})),
	})
}

type cutFS struct {
	xfs.FS
	im *cutImages
}

func (f cutFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if flag&os.O_CREATE != 0 {
		f.im.take()
	}
	return cutFile{File: file, im: f.im}, nil
}

func (f cutFS) Remove(name string) error {
	defer f.im.take()
	return f.FS.Remove(name)
}

func (f cutFS) SyncDir(name string) error {
	defer f.im.take()
	return f.FS.SyncDir(name)
}

type cutFile struct {
	xfs.File
	im *cutImages
}

func (f cutFile) WriteAt(p []byte, off int64) (int, error) {
	defer f.im.take()
	return f.File.WriteAt(p, off)
}

func (f cutFile) Truncate(size int64) error {
	defer f.im.take()
	return f.File.Truncate(size)
}

func (f cutFile) Sync() error {
	defer f.im.take()
	return f.File.Sync()
}

// cutNewest returns the generation of the newest head in fs that passes its checks, and
// the state that it and its parts hold. A head that is missing, not complete, or fails
// a check gives way to the head before it. A part that fails is an error.
func cutNewest(fs xfs.FS) (uint64, cutView, error) {
	for g := uint64(cutGenerations); g >= 1; g-- {
		h, s, err := checkpoint.Read(fs, g)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, checkpoint.ErrIncomplete) ||
			errors.Is(err, place.ErrCorrupt) {
			continue
		}
		if err != nil {
			return 0, nil, errors.Wrapf(err, "head %d", g)
		}
		if _, err = checkpoint.LoadParts(fs, h, s); err != nil {
			return 0, nil, errors.Wrapf(err, "parts of head %d", g)
		}
		return g, cutViewOf(s), nil
	}
	return 0, nil, errors.New("no head passes")
}

const cutRunKeys = 24

func cutEntries() []TableEntry {
	entries := make([]TableEntry, 0, cutRunKeys)
	for runKey := range uint64(cutRunKeys) {
		entries = append(entries, Entry(fmt.Sprintf("run key %d", runKey), runKey))
	}
	return entries
}

var _ = Describe("Check: a crash in a switch over cut, buried, and dropped parted "+
	"segments", func() {
	DescribeTable("Should open the exact pointers of the newest whole head, never one "+
		"older than the newest synced head", func(runKey uint64) {
		disk := MustSucceed(fault.New(fault.Config{}))
		for g := uint64(1); g <= cutGenerations; g++ {
			f := MustSucceed(disk.Open(log.Name(g), os.O_CREATE|os.O_RDWR))
			Expect(f.Close()).To(Succeed())
		}
		m := newCutModel(runKey)
		want := map[uint64]cutView{}
		s, view := m.snapshot(1)
		want[1] = view
		Expect(checkpoint.Write(disk, cutDB, 1, s)).To(Succeed())
		Expect(disk.SyncDir("")).To(Succeed())
		im := &cutImages{disk: disk, runKey: runKey}
		var (
			failedMu sync.Mutex
			failed   []error
		)
		c := MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         cutFS{FS: disk, im: im},
			DB:         cutDB,
			LogSize:    1 << 20,
			OnPrepared: func(uint64, error) {},
			OnFailed: func(g uint64, err error) {
				failedMu.Lock()
				defer failedMu.Unlock()
				failed = append(failed, errors.Wrapf(err, "head %d", g))
			},
			Executor: func(f func()) { f() },
			PartSize: 1,
		}))
		stop := start(c)
		for g := uint64(2); g <= cutGenerations; g++ {
			m.step()
			s, view = m.snapshot(g)
			want[g] = view
			c.Head(g, s)
			Eventually(func() error {
				_, _, err := checkpoint.Read(disk, g)
				return err
			}).Should(Succeed())
		}
		stop()
		failedMu.Lock()
		Expect(failed).To(BeEmpty())
		failedMu.Unlock()
		Expect(
			MustSucceed(cutNewestGeneration(disk)),
		).To(BeEquivalentTo(cutGenerations))
		im.mu.Lock()
		defer im.mu.Unlock()
		var failures []string
		for i, image := range im.list {
			synced, view, err := cutNewest(image.strict)
			if err != nil {
				failures = append(failures, fmt.Sprintf("image %d, synced: %v", i, err))
				continue
			}
			if !reflect.DeepEqual(want[synced], view) {
				failures = append(failures, fmt.Sprintf(
					"image %d, synced: head %d gives %v, not %v",
					i, synced, view, want[synced],
				))
			}
			g, view, err := cutNewest(image.lossy)
			switch {
			case err != nil:
				failures = append(failures, fmt.Sprintf("image %d: %v", i, err))
			case g < synced:
				failures = append(failures, fmt.Sprintf(
					"image %d: opens head %d, but head %d is synced", i, g, synced,
				))
			case !reflect.DeepEqual(want[g], view):
				failures = append(failures, fmt.Sprintf(
					"image %d: head %d gives %v, not %v", i, g, view, want[g],
				))
			}
		}
		Expect(len(im.list)).To(BeNumerically(">", 50))
		Expect(failures).To(BeEmpty(), "%d images", len(im.list))
	}, cutEntries())
})

func cutNewestGeneration(fs xfs.FS) (uint64, error) {
	g, _, err := cutNewest(fs)
	return g, err
}
