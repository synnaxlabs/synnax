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
	. "github.com/synnaxlabs/x/io/fs/testutil"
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
	// log is the generation of the live log, and kills the kills that the state logs
	// in it, as the snapshot of the next head carries them.
	log   uint64
	kills []state.Kill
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

// kill logs a kill of segment id of key, which a part may hold.
func (m *cutModel) kill(key uint32, id uint64) {
	m.kills = append(m.kills, state.Kill{Key: key, Segment: id, Generation: m.log})
}

// remove takes sealed segment i out of key, and the key out when it holds no segment.
func (m *cutModel) remove(key uint32, i int) {
	m.kill(key, m.channels[key][i].seg.ID)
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
	m.kill(key, s.seg.ID)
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
				m.kills = append(
					m.kills,
					state.Kill{Key: key, All: true, Generation: m.log},
				)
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

// snapshot returns the state of the model as a switch hands it to the owner, with the
// kills since the last snapshot, and the view of it that a recovery must give back.
func (m *cutModel) snapshot(generation uint64) (*state.Snapshot, cutView) {
	s := &state.Snapshot{
		Sequence: generation * 10,
		Limits:   state.Limits{Segments: m.next, Alignments: m.align},
		Kills:    m.kills,
	}
	m.kills = nil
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
			// No file stores the part tag: a load sets it from the part, and the model
			// writes none, so the view leaves it out.
			v.Pointers, v.Part = state.Pointers{}, 0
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

// cutImages takes the crash images of disk after each call that changes it.
type cutImages struct {
	mu     sync.Mutex
	disk   *fault.FS
	runKey uint64
	list   []cutImage
}

func (im *cutImages) take() {
	GinkgoHelper()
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

// cutRecord is a live record of a part that a head names.
type cutRecord struct {
	key uint32
	tag state.Tag
}

// cutRecords reads each part that h names, where s is the state that Read returns with
// h. It returns the index of the parts and their live records: each one with no dead
// mark that no kill of kills marks.
func cutRecords(
	fs xfs.FS,
	h checkpoint.Header,
	s *state.Snapshot,
	kills []state.Kill,
) (*checkpoint.Index, []cutRecord, error) {
	index := checkpoint.NewIndex(h, s)
	o, err := checkpoint.New(checkpoint.Config{
		FS:         fs,
		DB:         cutDB,
		LogSize:    1 << 20,
		OnPrepared: func(uint64, error) {},
		OnFailed:   func(uint64, error) {},
		Executor:   func(f func()) { f() },
		Parts:      index,
	})
	if err != nil {
		return nil, nil, err
	}
	var records []cutRecord
	for _, p := range index.Parts() {
		if err = o.Cache().Scan(
			p,
			func(key uint32) ([]state.Kill, bool) {
				return slices.DeleteFunc(
					slices.Clone(kills),
					func(k state.Kill) bool { return k.Key != key },
				), true
			},
			func(key uint32, seg state.Segment) {
				records = append(records, cutRecord{
					key: key, tag: state.Tag{Part: p.ID, Segment: seg},
				})
			},
		); err != nil {
			return nil, nil, err
		}
	}
	return index, records, nil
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
		_, records, err := cutRecords(fs, h, s, s.Kills)
		if err != nil {
			return 0, nil, errors.Wrapf(err, "parts of head %d", g)
		}
		added := map[uint32][]state.Segment{}
		for _, r := range records {
			added[r.key] = append(added[r.key], r.tag.Segment)
		}
		for key, segs := range added {
			s.Channels = append(s.Channels, state.NewChannel(key, segs...))
		}
		return g, cutViewOf(s), nil
	}
	return 0, nil, errors.New("no head passes")
}

const cutRunKeys = 24

// cutEntries returns an entry for each of the first n run keys, whose title starts with
// over, with params after the run key.
func cutEntries(n uint64, over string, params ...any) []TableEntry {
	entries := make([]TableEntry, 0, n)
	for runKey := range n {
		entries = append(entries, Entry(
			fmt.Sprintf("%srun key %d", over, runKey),
			append([]any{runKey}, params...)...,
		))
	}
	return entries
}

// check returns an error for each image that does not open with the view in want of its
// newest whole head, or opens with a head older than the newest synced one.
func (im *cutImages) check(want map[uint64]cutView) []string {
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
	return failures
}

// cutFailure is a call of OnFailed.
type cutFailure struct {
	generation uint64
	err        error
}

// cutOutcome is how the switch of generation ended: with what the state gets of its
// head, or with err.
type cutOutcome struct {
	generation uint64
	err        error
	tags       []state.Tag
	parts      []state.Part
}

// cutStates returns the state of the switch of generation, and what a recovery of its
// head must give back.
type cutStates = func(generation uint64) (*state.Snapshot, cutView)

// cutSwitch is an owner after head 1 of states, on a disk with the log of each
// generation.
type cutSwitch struct {
	disk *fault.FS
	// fs is the disk as the owner sees it.
	fs       *Interceptor
	owner    *checkpoint.Owner
	model    *cutModel
	states   cutStates
	outcomes chan cutOutcome
	// failed gets each failure that does not end a switch.
	failed chan cutFailure
	stop   func()
	// want holds what a recovery of each head must give back.
	want map[uint64]cutView
}

// openCut returns a cutSwitch over states, or over the states of its model when states
// is nil. It moves every sealed segment to a part.
func openCut(runKey uint64, states cutStates) *cutSwitch {
	GinkgoHelper()
	w := &cutSwitch{
		disk:     MustSucceed(fault.New(fault.Config{})),
		model:    newCutModel(runKey),
		states:   states,
		outcomes: make(chan cutOutcome, 8),
		failed:   make(chan cutFailure, 64),
		want:     map[uint64]cutView{},
	}
	if states == nil {
		w.states = w.model.snapshot
	}
	w.fs = Intercept(w.disk)
	createLogs(w.disk)
	Expect(checkpoint.Write(w.disk, cutDB, 1, w.snapshot(1))).To(Succeed())
	Expect(w.disk.SyncDir("")).To(Succeed())
	w.start(checkpoint.Config{PartSize: 1})
	return w
}

// createLogs creates the empty log file of each generation.
func createLogs(fs xfs.FS) {
	GinkgoHelper()
	for g := uint64(1); g <= cutGenerations; g++ {
		f := MustSucceed(fs.Open(log.Name(g), os.O_CREATE|os.O_RDWR))
		Expect(f.Close()).To(Succeed())
	}
}

// openCutSwitch returns a cutSwitch whose head 2 holds its sealed segments in parts.
func openCutSwitch() *cutSwitch {
	GinkgoHelper()
	w := openCut(7, nil)
	Expect(w.head(2, w.snapshot(2)).tags).ToNot(BeEmpty(), "a part of head 2")
	w.model.log = 2
	return w
}

// snapshot returns the state of the switch of generation.
func (w *cutSwitch) snapshot(generation uint64) *state.Snapshot {
	s, view := w.states(generation)
	w.want[generation] = view
	return s
}

// next moves the model by one step, and returns the state of the switch of generation.
func (w *cutSwitch) next(generation uint64) *state.Snapshot {
	w.model.log = generation - 1
	w.model.step()
	return w.snapshot(generation)
}

// images takes the crash images of the disk after each later change of the owner.
func (w *cutSwitch) images(runKey uint64) *cutImages {
	GinkgoHelper()
	im := &cutImages{disk: w.disk, runKey: runKey}
	w.fs.After(Changes, im.take)
	return im
}

// start makes an owner from the parts and the part size of cfg.
func (w *cutSwitch) start(cfg checkpoint.Config) {
	GinkgoHelper()
	cfg.FS, cfg.DB, cfg.LogSize = w.fs, cutDB, 1<<20
	cfg.OnPrepared = func(uint64, error) {}
	cfg.OnFailed = func(generation uint64, err error) {
		if errors.Is(err, checkpoint.ErrWriteFailed) {
			w.outcomes <- cutOutcome{generation: generation, err: err}
			return
		}
		w.failed <- cutFailure{generation: generation, err: err}
	}
	cfg.OnParted = func(
		generation uint64,
		tags []state.Tag,
		_ []state.PartRange,
		parts []state.Part,
		_ []state.Kill,
		_ []uint64,
	) {
		w.outcomes <- cutOutcome{generation: generation, tags: tags, parts: parts}
	}
	cfg.Executor = func(f func()) { f() }
	w.owner = MustSucceed(checkpoint.New(cfg))
	w.stop = start(w.owner)
}

// reopen closes the owner and starts one from head 2 with the default part size. It
// returns the part that holds each segment.
func (w *cutSwitch) reopen() map[uint64]uint64 {
	GinkgoHelper()
	w.close()
	h, s := MustSucceed2(checkpoint.Read(w.disk, 2))
	index, records := MustSucceed2(cutRecords(w.disk, h, s, s.Kills))
	w.start(checkpoint.Config{Parts: index, Live: 2})
	held := make(map[uint64]uint64, len(records))
	for _, r := range records {
		held[r.tag.Segment.ID] = r.tag.Part
	}
	return held
}

// end switches to head generation of s, and returns how the switch ended.
func (w *cutSwitch) end(generation uint64, s *state.Snapshot) cutOutcome {
	GinkgoHelper()
	w.owner.Head(generation, s)
	var o cutOutcome
	Eventually(w.outcomes).Should(Receive(&o))
	Expect(o.generation).To(Equal(generation))
	return o
}

// head is end for a switch that must commit.
func (w *cutSwitch) head(generation uint64, s *state.Snapshot) cutOutcome {
	GinkgoHelper()
	o := w.end(generation, s)
	Expect(o.err).ToNot(HaveOccurred())
	return o
}

// expectNewest expects the newest whole head of the disk to be the one of generation,
// and to give back want.
func (w *cutSwitch) expectNewest(generation uint64, want cutView) {
	GinkgoHelper()
	g, view := MustSucceed2(cutNewest(w.disk))
	Expect(g).To(Equal(generation))
	Expect(view).To(Equal(want))
}

func (w *cutSwitch) close() {
	GinkgoHelper()
	w.stop()
	Expect(w.failed).ToNot(Receive())
}

// cutWith returns view with seg of key, as from holds it.
func cutWith(view, from cutView, key uint32, seg uint64) cutView {
	GinkgoHelper()
	i := slices.IndexFunc(from[key], func(v cutSegView) bool { return v.ID == seg })
	Expect(i).To(BeNumerically(">=", 0))
	out := maps.Clone(view)
	out[key] = append(slices.Clone(view[key]), from[key][i])
	slices.SortFunc(
		out[key],
		func(a, b cutSegView) int { return cmp.Compare(a.ID, b.ID) },
	)
	return out
}

// takeOut takes a random sealed segment out of the state, and returns its key and
// identity.
func (w *cutSwitch) takeOut() (uint32, uint64) {
	GinkgoHelper()
	key, i, ok := w.model.sealedAt()
	Expect(ok).To(BeTrue())
	seg := w.model.channels[key][i].seg.ID
	w.model.remove(key, i)
	return key, seg
}

var errCutFault = errors.New("disk fault of the check")

// cutFaultPlan says which calls that change the root fail: count calls in a row, once
// after calls passed since the open of the file from, or since the start when from is
// empty.
type cutFaultPlan struct {
	from         string
	after, count int
	// late makes each call reach the disk before it fails.
	late bool
}

// on fails the calls of the plan until the end of the rule.
func (p cutFaultPlan) on(fs *Interceptor) *Rule {
	GinkgoHelper()
	return fs.Add(Changes, func(c *Call, next func() error) error {
		if c.Op == OpOpen && c.Path == p.from {
			p.from = ""
		}
		if p.from != "" || p.count == 0 {
			return next()
		}
		if p.after > 0 {
			p.after--
			return next()
		}
		p.count--
		if p.late {
			return errors.Join(errCutFault, next())
		}
		return errCutFault
	})
}

// cutFileCalls is the number of calls that a switch makes to write one file.
const cutFileCalls = 7

// cutFaultPlanOf returns the fault of head generation under runKey. Seven of eight run
// keys fail the head, each at its own call, and the last fails a part. The next calls
// remove the file and sync the root: with a count of 2, a head whose last sync fails
// stays whole on disk.
func cutFaultPlanOf(runKey, generation uint64, rng *rand.Rand) cutFaultPlan {
	plan := cutFaultPlan{
		from:  checkpoint.Name(generation),
		after: int(runKey % (cutFileCalls + 1)),
		count: 1 + int(runKey/(cutFileCalls+1))%3,
	}
	if plan.after == cutFileCalls {
		plan.from, plan.after = "", rng.IntN(cutFileCalls)
	}
	plan.late = plan.count != 2 && rng.IntN(2) == 0
	return plan
}

// fixedCut is the cutStates of three switches. Head 2 writes part 1. Head 3 kills two
// of
// its three segments, so it writes part 1 again as part 2. Switch 4 removes head 2, and
// no head that stays names part 1.
func fixedCut(generation uint64) (*state.Snapshot, cutView) {
	var s *state.Snapshot
	switch generation {
	case 1:
		s = withSealed()
	case 2:
		s = withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
	case 3:
		s = withKills(withSealed(sealed(1, 10)), 2, 2, 3)
	default:
		s = withSealed(sealed(1, 10))
	}
	return s, cutViewOf(s)
}

var _ = Describe("Check: a switch over parted segments", func() {
	DescribeTable("Should open the exact pointers of the newest whole head from each "+
		"crash image, never one older than the newest synced head", func(
		runKey, last uint64,
		states cutStates,
		minImages int,
	) {
		w := openCut(runKey, states)
		im := w.images(runKey)
		for g := uint64(2); g <= last; g++ {
			w.head(g, w.next(g))
		}
		w.close()
		w.expectNewest(last, w.want[last])
		failures := im.check(w.want)
		Expect(len(im.list)).To(BeNumerically(">", minImages))
		Expect(failures).To(BeEmpty(), "%d images", len(im.list))
	},
		cutEntries(cutRunKeys, "cut, buried, and dropped segments, ",
			uint64(cutGenerations), nil, 50),
		cutEntries(16, "a part written again, ", uint64(4), fixedCut, 25),
	)

	DescribeTable(
		"Should commit the state as it is now after two switches that failed, "+
			"and open the exact pointers of the newest whole head from each crash image",
		func(runKey uint64) {
			w := openCut(runKey, nil)
			im := w.images(runKey)
			rng := rand.New(rand.NewPCG(runKey, 0xfa17))
			// kept are the kills of the failed switches, which the state keeps.
			var kept []state.Kill
			next := func(g uint64) *state.Snapshot {
				s := w.next(g)
				s.Kills = append(slices.Clone(kept), s.Kills...)
				return s
			}
			w.head(2, next(2))
			for _, g := range []uint64{3, 4} {
				s := next(g)
				rule := cutFaultPlanOf(runKey+g-3, g, rng).on(w.fs)
				Expect(w.end(g, s).err).To(MatchError(errCutFault))
				rule.Stop()
				kept = s.Kills
			}
			for g := uint64(5); g <= cutGenerations; g++ {
				w.head(g, next(g))
				kept = nil
				w.expectNewest(g, w.want[g])
			}
			w.stop()
			Expect(im.check(w.want)).To(BeEmpty())
		},
		cutEntries(cutRunKeys, ""),
	)

	It("Should keep the record of a segment that the state takes out live with no "+
		"kill, and take it out at the switch that has the kill", func() {
		w := openCutSwitch()
		key, seg := w.takeOut()
		s := w.snapshot(3)
		kills := s.Kills
		s.Kills = nil
		w.head(3, s)
		w.expectNewest(3, cutWith(w.want[3], w.want[2], key, seg))
		s = w.snapshot(4)
		s.Kills = kills
		w.head(4, s)
		w.close()
		w.expectNewest(4, w.want[4])
	})
})

var _ = Describe(
	"Check: a switch whose state tags a segment with a part that the last "+
		"head does not name",
	func() {
		const stale = 99
		DescribeTable(
			"Should write the segment whole to a new part, name it to the state, "+
				"and report the tag once",
			func(forgotten bool) {
				w := openCutSwitch()
				held := w.reopen()
				key := w.model.keys()[0]
				segs := slices.Clone(w.model.channels[key])
				last := &segs[len(segs)-1]
				Expect(last.seg.Sealed).To(BeFalse())
				last.seg.Sealed = true
				tagged := last.seg.ID
				segs = append(segs, w.model.segment(key, true))
				other := segs[len(segs)-1].seg.ID
				w.model.channels[key] = append(segs, w.model.segment(key, false))

				// snapshot is the state with the tag of each segment that a part
				// holds, or with no such segment once the state forgot them.
				snapshot := func(generation uint64) (*state.Snapshot, cutView) {
					s, view := w.model.snapshot(generation)
					s.Parted = generation - 1
					for i, ch := range s.Channels {
						kept := make([]state.Segment, 0, ch.Len())
						for seg := range ch.All() {
							v := *seg
							v.Part = held[v.ID]
							if v.Part == 0 || v.Part == stale || !forgotten {
								kept = append(kept, v)
							}
						}
						s.Channels[i] = state.NewChannel(ch.Key, kept...)
					}
					return s, view
				}
				held[tagged] = stale
				s, want := snapshot(3)
				p := w.head(3, s)
				written := make(map[uint64]uint64, len(p.tags))
				for _, t := range p.tags {
					written[t.Segment.ID] = t.Part
				}
				Expect(written).To(HaveLen(2))
				Expect(written).To(HaveKey(tagged))
				Expect(written).To(HaveKeyWithValue(other, written[tagged]))
				Expect(written[tagged]).ToNot(BeEquivalentTo(stale))
				Expect(slices.ContainsFunc(p.parts, func(p state.Part) bool {
					return p.ID == written[tagged]
				})).To(BeTrue())
				w.expectNewest(3, want)

				var f cutFailure
				Eventually(w.failed).Should(Receive(&f))
				Expect(f.generation).To(BeEquivalentTo(3))
				Expect(f.err).To(MatchError(ContainSubstring(
					"segment %d of key %d with part %d, which the last head does not "+
						"name",
					tagged,
					key,
					stale,
				)))
				Expect(errors.Is(f.err, checkpoint.ErrWriteFailed)).To(BeFalse())

				maps.Copy(held, written)
				s, want = snapshot(4)
				w.head(4, s)
				w.close()
				w.expectNewest(4, want)
			},
			Entry("while the state still holds the segments of the parts", false),
			Entry("once the state forgot the segments of the parts", true),
		)
	},
)
