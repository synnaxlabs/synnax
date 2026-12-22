// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// partFailGone is an index that a Drop takes out while the switches fail.
const partFailGone cesium.ChannelKey = 4

var errPartFail = errors.New("disk fault of the check")

// partFailStep is a call that a switch makes for a file with suffix.
type partFailStep struct {
	suffix, call string
	// stays fails the removal of the file too.
	stays bool
}

// partFault fails each call of step in the root of a DB while armed, before the call
// reaches the disk.
type partFault struct {
	step partFailStep
	mu   sync.Mutex
	// armed, last, and gate are guarded by mu. last is the file of step whose directory
	// entry no sync covered yet. gate holds the next open of a new head, or is nil.
	armed bool
	last  string
	gate  *partFailGate
}

// partFailGate closes opened at the open of a new head, which then waits for release.
type partFailGate struct{ opened, release chan struct{} }

// hold returns a gate for the next open of a new head.
func (f *partFault) hold() *partFailGate {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gate = &partFailGate{
		opened: make(chan struct{}), release: make(chan struct{}),
	}
	return f.gate
}

// pass waits at the gate when name is a head.
func (f *partFault) pass(name string) {
	f.mu.Lock()
	gate := f.gate
	if gate == nil || !strings.HasSuffix(name, ".head") {
		f.mu.Unlock()
		return
	}
	f.gate = nil
	f.mu.Unlock()
	close(gate.opened)
	<-gate.release
}

func (f *partFault) arm(armed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.armed, f.last = armed, ""
}

func (f *partFault) fails(name, call string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.armed && f.step.call == call && strings.HasSuffix(name, f.step.suffix)
}

func (f *partFault) pending() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

func (f *partFault) setPending(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = name
}

// partFailFS is the root of a DB with fault.
type partFailFS struct {
	xfs.FS
	fault *partFault
}

// Sub returns the root with the fault, and each other directory without it.
func (f *partFailFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || (name != "" && name != ".") {
		return sub, err
	}
	return &partFailFS{FS: sub, fault: f.fault}, nil
}

func (f *partFailFS) Open(name string, flag int) (xfs.File, error) {
	if flag&os.O_CREATE == 0 {
		if f.fault.fails(name, "read") {
			return nil, errPartFail
		}
		return f.FS.Open(name, flag)
	}
	f.fault.pass(name)
	if f.fault.fails(name, "open") {
		return nil, errPartFail
	}
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if f.fault.fails(name, "directory sync") {
		f.fault.setPending(name)
	}
	return &partFailFile{File: file, fault: f.fault, name: name}, nil
}

// Remove fails only for a file that exists, since a removal of no file does no work.
func (f *partFailFS) Remove(name string) error {
	if f.fault.step.stays && f.fault.fails(name, f.fault.step.call) {
		if exists, err := f.Exists(name); err != nil || exists {
			return errors.Join(errPartFail, err)
		}
	}
	return f.FS.Remove(name)
}

// SyncDir fails from the open of a file of the step until the sync after its removal.
func (f *partFailFS) SyncDir(name string) error {
	last := f.fault.pending()
	if name != "" || last == "" {
		return f.FS.SyncDir(name)
	}
	exists, err := f.Exists(last)
	if !exists {
		f.fault.setPending("")
	}
	return errors.Join(errPartFail, err)
}

type partFailFile struct {
	xfs.File
	fault *partFault
	name  string
	// headed is true once the header write reached the disk.
	headed bool
}

func (f *partFailFile) WriteAt(p []byte, off int64) (int, error) {
	call := "body write"
	if off == 0 {
		call = "header write"
	}
	if f.fault.fails(f.name, call) {
		return 0, errPartFail
	}
	f.headed = off == 0
	return f.File.WriteAt(p, off)
}

func (f *partFailFile) Sync() error {
	call := "body sync"
	if f.headed {
		call = "header sync"
	}
	if f.fault.fails(f.name, call) {
		return errPartFail
	}
	return f.File.Sync()
}

// partFailState is what the DB holds: the values of partDelData, and the stamps of
// partFailGone in seconds, with whether the DB has that channel.
type partFailState struct {
	data, gone []int
	missing    bool
}

func (s partFailState) String() string {
	if s.missing {
		return fmt.Sprintf("%v, no other channel", s.data)
	}
	return fmt.Sprintf("%v, %v", s.data, s.gone)
}

// partFailRead returns what db holds, or an error when the size of a key is not that of
// its samples.
func partFailRead(ctx context.Context, db *cesium.DB) (string, error) {
	return partFailReadKept(ctx, db, nil)
}

// partFailReadKept is partFailRead for a DB whose sizes also hold kept, by key.
func partFailReadKept(
	ctx context.Context,
	db *cesium.DB,
	kept map[cesium.ChannelKey]telem.Size,
) (string, error) {
	values, err := partDelRead(ctx, db)
	if err != nil {
		return "", err
	}
	var s partFailState
	for _, v := range values {
		s.data = append(s.data, int(v))
	}
	if err = partFailSizes(
		db, len(values), kept, partDelIndex, partDelData,
	); err != nil {
		return "", err
	}
	stored, err := db.Keys()
	if err != nil {
		return "", err
	}
	s.missing = !slices.ContainsFunc(stored, func(k cesium.StoredKey) bool {
		return k.Key == partFailGone && !k.Deleted
	})
	if s.missing {
		return s.String(), nil
	}
	fr, err := db.Read(ctx, telem.TimeRangeMax, partFailGone)
	if err != nil {
		return "", err
	}
	for _, series := range fr.Get(partFailGone).Series {
		for _, t := range series.Unmarshal[telem.TimeStamp]() {
			s.gone = append(s.gone, int(t/telem.SecondTS))
		}
	}
	return s.String(), partFailSizes(db, len(s.gone), kept, partFailGone)
}

// partFailSizes returns an error when DB.Keys gives a size other than that of samples
// samples of 8 bytes, and that of kept, for one of keys.
func partFailSizes(
	db *cesium.DB,
	samples int,
	kept map[cesium.ChannelKey]telem.Size,
	keys ...cesium.ChannelKey,
) error {
	stored, err := db.Keys()
	if err != nil {
		return err
	}
	for _, k := range stored {
		want := telem.Size(8*samples) + kept[k.Key]
		if slices.Contains(keys, k.Key) && k.Size != want {
			return errors.Newf("key %d has size %d, not %d", k.Key, k.Size, want)
		}
	}
	return nil
}

// partFailLive reports whether log generation of fs has a header.
func partFailLive(fs xfs.FS, generation uint64) (live bool, err error) {
	f, err := fs.Open(log.Name(generation), os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	header := make([]byte, 512)
	if _, err = f.ReadAt(header, 0); err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	return slices.ContainsFunc(header, func(b byte) bool { return b != 0 }), nil
}

// partFailRecover opens a DB on image and returns what it reads. The sizes of that DB
// come from its newest head, so they also hold each segment whose kill the head keeps.
// When the log after that head is live, the DB writes the head of that log at once. It
// folds those kills, and the sizes are then exact.
func partFailRecover(ctx context.Context, image xfs.FS) (got string, err error) {
	kept, err := partKeptSizes(image)
	if err != nil {
		return "", errors.Wrap(err, "kept kills")
	}
	head, _ := partedNewest(image)
	live, err := partFailLive(image, head+1)
	if err != nil {
		return "", errors.Wrap(err, "the log after the newest head")
	}
	clock := timetestutil.NewClock(time.Unix(2_000_000, 0))
	db, err := partDelOpen(ctx, image, clock, telem.Byte)
	if err != nil {
		return "", errors.Wrap(err, "open")
	}
	stop := GoRun(ctx, db.Run)
	defer func() { err = errors.Join(err, stop(), db.Close(ctx)) }()
	if got, err = partFailReadKept(ctx, db, kept); err != nil && live {
		got, err = partFailRead(ctx, db)
	}
	return got, err
}

// partFailOp is a change of the DB, and the same change of the state that it must hold.
type partFailOp struct {
	do     func()
	change func(s *partFailState)
}

// partFailRun is a DB whose switches fail at one step while its FS is armed.
type partFailRun struct {
	disk  *fault.FS
	fault *partFault
	im    *partDelImages
	clock *timetestutil.Clock
	// watch makes each open of the database log to taken.
	watch  cesium.Option
	taken  *heads
	db     *cesium.DB
	nudges int
	mu     struct {
		sync.Mutex
		events []string
	}
	// states holds the state from before the first op and after each one, and starts
	// and ends the number of images at the start and the end of each op.
	states       []partFailState
	starts, ends []int
	// blind skips the read after each op. A read caches the records of the parts, so a
	// later switch reads no file for them.
	blind bool
}

func (r *partFailRun) event(e string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mu.events = append(r.mu.events, e)
}

func (r *partFailRun) events() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.mu.events)
}

// images returns the number of crash images.
func (r *partFailRun) images() int {
	r.im.mu.Lock()
	defer r.im.mu.Unlock()
	return len(r.im.list)
}

// commit writes the stamps from first to last, in seconds, to the clock of keys, and
// the same values to the other key.
func (r *partFailRun) commit(
	ctx context.Context,
	first, last int,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	var (
		stamps []telem.TimeStamp
		values []float64
	)
	for s := first; s <= last; s++ {
		stamps = append(stamps, telem.TimeStamp(s)*telem.SecondTS)
		values = append(values, float64(s))
	}
	series := []telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)}
	w := MustSucceed(r.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Start:    stamps[0],
		Types:    partFailTypes,
	}))
	MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series[:len(keys)]), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
}

func (r *partFailRun) nudge(ctx context.Context) {
	GinkgoHelper()
	r.nudges++
	r.commit(ctx, 10_000+r.nudges, 10_000+r.nudges, partDelNudge)
}

func (r *partFailRun) switchHead(ctx context.Context) {
	GinkgoHelper()
	partDelSwitch(r.taken, r.clock, func() { r.nudge(ctx) })
}

// failSwitch asks for a switch and waits until it fails.
func (r *partFailRun) failSwitch(ctx context.Context) {
	GinkgoHelper()
	r.nudge(ctx)
	before, n := r.newest(), len(r.events())
	Eventually(r.clock.Pending).Should(BeNumerically(">", 0))
	r.clock.Advance(25 * time.Hour)
	Eventually(func() []string { return r.events()[n:] }).Should(Equal([]string{
		"failed",
	}))
	if r.fault.step.stays {
		// The failed head is whole on disk, so a crash from here on can open it.
		before++
	}
	Expect(r.newest()).To(Equal(before))
}

func (r *partFailRun) newest() uint64 {
	g, _ := partedNewest(r.disk)
	return g
}

func (r *partFailRun) op(ctx context.Context, op partFailOp) {
	GinkgoHelper()
	r.starts = append(r.starts, r.images())
	op.do()
	r.ends = append(r.ends, r.images())
	next := r.states[len(r.states)-1]
	next.data, next.gone = slices.Clone(next.data), slices.Clone(next.gone)
	op.change(&next)
	r.states = append(r.states, next)
	if !r.blind {
		Expect(partFailRead(ctx, r.db)).To(Equal(next.String()))
	}
}

// check returns an error for each crash image that opens with a state other than the
// one after the last op that returned, or the one after the op that was open.
func (r *partFailRun) check(ctx context.Context) []string {
	var failures []string
	for i, img := range r.im.list {
		started, ended := 0, 0
		for k := range r.starts {
			if i >= r.starts[k] {
				started++
			}
			if i >= r.ends[k] {
				ended++
			}
		}
		for _, image := range []*fault.FS{img.strict, img.lossy} {
			got, err := partFailRecover(ctx, image)
			if err == nil && slices.ContainsFunc(
				r.states[ended:started+1],
				func(s partFailState) bool { return s.String() == got },
			) {
				continue
			}
			failures = append(failures, fmt.Sprintf(
				"image %d (lossy %t), after op %d of %d: %s, %v",
				i, image == img.lossy, ended, started, got, err,
			))
		}
		r.im.list[i] = partDelImage{}
	}
	return failures
}

func openPartFailRun(
	ctx context.Context,
	step partFailStep,
	opts ...cesium.Option,
) *partFailRun {
	GinkgoHelper()
	disk := MustSucceed(fault.New(fault.Config{}))
	r := &partFailRun{
		disk:  disk,
		im:    &partDelImages{disk: disk},
		clock: timetestutil.NewClock(time.Unix(1_000_000, 0)),
		fault: &partFault{step: step},
	}
	r.watch, r.taken = watchHeads()
	r.open(ctx, opts...)
	return r
}

// open opens the DB on the disk of r with opts.
func (r *partFailRun) open(ctx context.Context, opts ...cesium.Option) {
	GinkgoHelper()
	r.db = MustSucceed(partDelOpen(
		ctx,
		&partFailFS{FS: &partDelFS{FS: r.disk, im: r.im}, fault: r.fault},
		r.clock,
		telem.Byte,
		append(opts, r.watch, cesium.WithErrorHandler(func(err error) {
			if errors.Is(err, cesium.ErrCheckpointFailed) &&
				errors.Is(err, errPartFail) {
				r.event("failed")
				return
			}
			r.event(err.Error())
		}), cesium.WithClearHandler(func(err error) {
			r.event(fmt.Sprintf("%v cleared at head %d", err, r.newest()))
		}))...,
	))
}

var (
	partFailKeys  = []cesium.ChannelKey{partDelIndex, partDelData}
	partFailTypes = testutil.Types(
		testutil.Channel{Key: partDelIndex, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{
			Key:      partDelData,
			Index:    partDelIndex,
			DataType: telem.Float64T,
		},
		testutil.Channel{Key: partDelNudge, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{Key: partFailGone, IsIndex: true, DataType: telem.TimestampT},
	)
)

// create makes the channels with their first samples, and switches until parts hold
// them. It returns the event of the first switch.
func (r *partFailRun) create(ctx context.Context) string {
	GinkgoHelper()
	first := partFailState{gone: []int{50, 51, 52, 53}}
	for s := 100; s <= 600; s += 100 {
		r.commit(ctx, s, s+9, partFailKeys...)
		for j := range 10 {
			first.data = append(first.data, s+j)
		}
	}
	r.commit(ctx, 50, 53, partFailGone)
	r.states = []partFailState{first}
	r.switchHead(ctx)
	cleared := fmt.Sprintf(
		"%v cleared at head %d", cesium.ErrCheckpointFailed, r.newest(),
	)
	Eventually(r.events).Should(Equal([]string{cleared}))
	r.switchHead(ctx)
	_, parts := partedNewest(r.disk)
	Expect(parts).To(BeNumerically(">", 0), "parts before the fault")
	return cleared
}

// write commits the samples from first to last.
func (r *partFailRun) write(ctx context.Context, first, last int) {
	GinkgoHelper()
	r.op(ctx, partFailOp{
		do: func() { r.commit(ctx, first, last, partFailKeys...) },
		change: func(s *partFailState) {
			for v := first; v <= last; v++ {
				s.data = append(s.data, v)
			}
		},
	})
}

// cut deletes the samples from first up to last.
func (r *partFailRun) cut(ctx context.Context, first, last int) {
	GinkgoHelper()
	r.op(ctx, partFailOp{
		do: func() {
			Expect(r.db.DeleteTimeRange(ctx, partFailKeys, nil, telem.TimeRange{
				Start: telem.TimeStamp(first) * telem.SecondTS,
				End:   telem.TimeStamp(last) * telem.SecondTS,
			})).To(Succeed())
		},
		change: func(s *partFailState) {
			s.data = slices.DeleteFunc(s.data, func(v int) bool {
				return v >= first && v < last
			})
		},
	})
}

// drop deletes the channel partFailGone, and waits until Run removes its files. The
// removal starts once a later entry of the log covers the Drop, and it ends with a sync
// of the root, which the fault of a switch also fails. A commit after the Delete
// covers the Drop, so that the removal ends before the next switch. The fault can fail
// the removal, which goes to the events that each caller checks.
func (r *partFailRun) drop(ctx context.Context) {
	GinkgoHelper()
	r.op(ctx, partFailOp{
		do: func() {
			Expect(r.db.Delete([]cesium.ChannelKey{partFailGone})).To(Succeed())
			r.nudge(ctx)
			Expect(r.db.WaitRemoved(
				ctx, []cesium.ChannelKey{partFailGone},
			)).To(Or(Succeed(), SatisfyAll(
				beMarked(cesium.ErrRemoveFailed),
				MatchError(errPartFail),
			)))
		},
		change: func(s *partFailState) { s.gone, s.missing = nil, true },
	})
}

var _ = Describe(
	"Check: writes, deletes, and a Drop while the switches of the log fail",
	func() {
		DescribeTable(
			"Should lose and double nothing at any crash, commit the next head "+
				"once the fault ends, and clear the fault there",
			func(
				ctx SpecContext,
				step partFailStep,
			) {
				r := openPartFailRun(ctx, step)
				stop := StartRun(r.db.Run)
				cleared := r.create(ctx)
				r.im.set(true, false)
				r.cut(ctx, 205, 305)
				r.fault.arm(true)
				r.failSwitch(ctx)
				r.write(ctx, 700, 709)
				r.cut(ctx, 508, 703)
				r.drop(ctx)
				r.failSwitch(ctx)
				r.op(ctx, partFailOp{
					do: func() {
						Eventually(func() error {
							w, err := r.db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{partFailGone},
								Clock:    partFailGone,
								Start:    80 * telem.SecondTS,
								Types:    partFailTypes,
							})
							if errors.Is(err, cesium.ErrChannelNotFound) {
								return err
							}
							if err != nil {
								return StopTrying("open refused").Wrap(err)
							}
							return w.Close(ctx)
						}).Should(Succeed())
						r.commit(ctx, 80, 82, partFailGone)
					},
					change: func(s *partFailState) {
						s.gone, s.missing = []int{80, 81, 82}, false
					},
				})
				r.write(ctx, 800, 809)
				Expect(r.events()).To(Equal([]string{cleared, "failed", "failed"}))

				r.fault.arm(false)
				r.switchHead(ctx)
				events := []string{cleared, "failed", "failed", fmt.Sprintf(
					"%v cleared at head %d", cesium.ErrCheckpointFailed, r.newest(),
				)}
				Eventually(r.events).Should(Equal(events))
				r.cut(ctx, 100, 104)
				r.switchHead(ctx)
				r.im.set(false, true)
				want := r.states[len(r.states)-1].String()
				Expect(partFailRead(ctx, r.db)).To(Equal(want))
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				Expect(r.events()).To(Equal(events))
				Expect(partFailRecover(ctx, r.disk)).To(Equal(want), "after a reopen")
				Expect(r.im.err).ToNot(HaveOccurred())
				Expect(len(r.im.list)).To(BeNumerically(">", 30), "crash images")
				Expect(r.check(ctx)).To(BeEmpty())
			},
			Entry("at the open of a part", partFailStep{
				suffix: ".part", call: "open",
			}),
			Entry("at the directory sync of a part", partFailStep{
				suffix: ".part", call: "directory sync",
			}),
			Entry("at the body write of a head", partFailStep{
				suffix: ".head", call: "body write",
			}),
			Entry("at the body sync of a head", partFailStep{
				suffix: ".head", call: "body sync",
			}),
			Entry("at the directory sync of a head", partFailStep{
				suffix: ".head", call: "directory sync",
			}),
			Entry("at the header write of a head", partFailStep{
				suffix: ".head", call: "header write",
			}),
			Entry("at the header sync of a head", partFailStep{
				suffix: ".head", call: "header sync",
			}),
			Entry("at the header sync of a head that then stays", partFailStep{
				suffix: ".head", call: "header sync", stays: true,
			}),
		)
	},
)
