// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"fmt"
	"path"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// segmentSyncFS fails each Sync of a segment file with EIO while failing holds.
type segmentSyncFS struct {
	xfs.FS
	failing *atomic.Bool
}

func (f segmentSyncFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".seg") {
		return file, err
	}
	return segmentSyncFile{File: file, failing: f.failing}, nil
}

func (f segmentSyncFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return segmentSyncFS{FS: sub, failing: f.failing}, nil
}

type segmentSyncFile struct {
	xfs.File
	failing *atomic.Bool
}

func (f segmentSyncFile) Sync() error {
	if f.failing.Load() {
		return syscall.EIO
	}
	return f.File.Sync()
}

// storedStamps returns the stamps of the clock that e holds.
func storedStamps(ctx context.Context, e *handoffEngine) []telem.TimeStamp {
	GinkgoHelper()
	stamps, _, _, err := e.read(ctx, telem.TimeRangeMax)
	Expect(err).ToNot(HaveOccurred())
	return stamps
}

// openOn opens a session of keys, the clock of e first, that commits with a sync.
func (e *handoffEngine) openOn(
	ctx context.Context,
	subject string,
	authority control.Authority,
	start telem.TimeStamp,
	keys channel.Keys,
) (*writer.Writer, error) {
	return e.node.Framer.OpenWriter(ctx, writer.Config{
		ControlSubject:   control.Subject{Key: subject, Name: subject},
		Keys:             keys,
		Start:            start,
		Authorities:      []control.Authority{authority},
		EnableAutoCommit: new(false),
		Sync:             new(true),
	})
}

// openAuto opens a session of the channels of e that commits after each write, and
// syncs no auto commit before its close.
func (e *handoffEngine) openAuto(
	ctx context.Context,
	subject string,
	authority control.Authority,
	start telem.TimeStamp,
) (*writer.Writer, error) {
	return e.node.Framer.OpenWriter(ctx, writer.Config{
		ControlSubject:           control.Subject{Key: subject, Name: subject},
		Keys:                     e.channels.keys(),
		Start:                    start,
		Authorities:              []control.Authority{authority},
		EnableAutoCommit:         new(true),
		AutoIndexPersistInterval: telem.Hour,
		Sync:                     new(true),
	})
}

// frameOn holds payload on keys, the clock of e first, at stamps one nanosecond apart
// from start.
func (e *handoffEngine) frameOn(
	keys channel.Keys,
	start telem.TimeStamp,
	payload []byte,
) frame.Frame {
	return frameAt(keys, stampsFrom(start, len(payload)), payload)
}

// frameAt holds payload on keys, the clock first, at stamps.
func frameAt(keys channel.Keys, stamps []telem.TimeStamp, payload []byte) frame.Frame {
	series := make([]telem.Series, 1, len(keys))
	series[0] = telem.NewSeries(stamps)
	for range keys[1:] {
		series = append(series, telem.NewSeries(slices.Clone(payload)))
	}
	return frame.NewMulti(keys, series)
}

// expectLost expects the next commit of w, whose samples a failed sync took back, to be
// refused or to fail with EIO.
func expectLost(w *writer.Writer) {
	GinkgoHelper()
	end, authorized, err := w.Commit()
	if err != nil {
		Expect(err).To(MatchError(syscall.EIO))
		return
	}
	Expect(authorized).To(
		BeFalse(),
		"the commit to %s reports samples that a failed sync took back as committed",
		end,
	)
}

var _ = Describe("Handoff sync check", func() {
	It("Should give the taker the error of a failed sync after a commit-first "+
		"handoff, take back each sample that the sync covered, the holder's included, "+
		"and keep the Core up", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		failing := &atomic.Bool{}
		channels := &handoffChannels{}
		engine := MustSucceed(
			openHandoffEngine(channels)(ctx, segmentSyncFS{FS: disk, failing: failing}),
		)
		e, ok := engine.(*handoffEngine)
		Expect(ok).To(BeTrue())
		start := 10 * telem.SecondTS
		holder := MustSucceed(e.open(ctx, "holder", 100, start))
		Expect(write(holder, e.frame(start, []byte{1, 2, 3, 4}))).To(Succeed())
		taker := MustSucceed(e.open(ctx, "taker", 200, start))
		// The taker's first write commits the holder's samples first, and its commit
		// syncs them with its own.
		Expect(write(taker, e.frame(start+takerAt, []byte{0xA5}))).To(Succeed())
		failing.Store(true)
		Expect(taker.Commit()).Error().To(MatchError(syscall.EIO))
		// No sync runs before this crash, so it keeps no sample of either session.
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		failing.Store(false)
		Expect(storedStamps(ctx, e)).To(BeEmpty())
		Expect(taker.Close()).To(MatchError(syscall.EIO))
		later := MustSucceed(e.open(ctx, "later", 250, start))
		at := start + 2*takerAt - 1
		Expect(write(later, e.frame(at, []byte{9}))).To(Succeed())
		MustSucceed2(later.Commit())
		Expect(later.Close()).To(Succeed())
		Expect(holder.Close()).To(Or(Succeed(), MatchError(syscall.EIO)))
		Expect(storedStamps(ctx, e)).To(Equal([]telem.TimeStamp{at}))
		Expect(e.Close(ctx)).To(Succeed())
		recovered := MustSucceed(openHandoffEngine(channels)(ctx, image))
		r, ok := recovered.(*handoffEngine)
		Expect(ok).To(BeTrue())
		Expect(storedStamps(ctx, r)).To(BeEmpty())
		Expect(recovered.Close(ctx)).To(Succeed())
	})
	DescribeTable("Should make the samples that the first write of the next holder "+
		"commits durable at the next commit of the last holder, with no error of the "+
		"writer of the next holder", func(ctx SpecContext, other bool) {
		disk := MustSucceed(fault.New(fault.Config{}))
		failing := &atomic.Bool{}
		channels := &handoffChannels{}
		engine := MustSucceed(
			openHandoffEngine(channels)(ctx, segmentSyncFS{FS: disk, failing: failing}),
		)
		e, ok := engine.(*handoffEngine)
		Expect(ok).To(BeTrue())
		start := 10 * telem.SecondTS
		held := stampsFrom(start, 4)
		holder := MustSucceed(e.open(ctx, "holder", 100, start))
		Expect(write(holder, e.frame(start, []byte{1, 2, 3, 4}))).To(Succeed())
		keys := channels.keys()
		if other {
			keys = keys[:2]
		}
		taker := MustSucceed(e.openOn(ctx, "taker", 200, start, keys))
		Expect(write(taker, e.frameOn(keys, start+takerAt, []byte{0xA5}))).
			To(Succeed())
		_, authorized := MustSucceed2(holder.Commit())
		Expect(authorized).To(BeTrue())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		Expect(storedStamps(ctx, e)).To(Equal(held))
		Expect(taker.Close()).To(Succeed())
		Expect(holder.Close()).To(Succeed())
		Expect(e.Close(ctx)).To(Succeed())
		recovered := MustSucceed(openHandoffEngine(channels)(ctx, image))
		r, ok := recovered.(*handoffEngine)
		Expect(ok).To(BeTrue())
		Expect(storedStamps(ctx, r)).To(Equal(held))
		Expect(recovered.Close(ctx)).To(Succeed())
	},
		Entry("when the next holder writes the same keys", false),
	)
	// The commit of the last holder syncs the group of the clock in the writer of the
	// next holder, which holds the moved samples.
	It("Should give a failed sync of the writer of the next holder to the commit of "+
		"the last holder, and keep no sample of that sync", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		failing := &atomic.Bool{}
		channels := &handoffChannels{}
		engine := MustSucceed(
			openHandoffEngine(channels)(ctx, segmentSyncFS{FS: disk, failing: failing}),
		)
		e, ok := engine.(*handoffEngine)
		Expect(ok).To(BeTrue())
		start := 10 * telem.SecondTS
		holder := MustSucceed(e.open(ctx, "holder", 100, start))
		Expect(write(holder, e.frame(start, []byte{1, 2, 3, 4}))).To(Succeed())
		keys := channels.keys()[:2]
		taker := MustSucceed(e.openOn(ctx, "taker", 200, start, keys))
		Expect(write(taker, e.frameOn(keys, start+takerAt, []byte{0xA5}))).
			To(Succeed())
		failing.Store(true)
		Expect(holder.Commit()).Error().To(MatchError(syscall.EIO))
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		failing.Store(false)
		Expect(storedStamps(ctx, e)).ToNot(ContainElement(start))
		Expect(taker.Close()).To(Or(Succeed(), MatchError(syscall.EIO)))
		Expect(holder.Close()).To(Or(Succeed(), MatchError(syscall.EIO)))
		Expect(storedStamps(ctx, e)).ToNot(ContainElement(start))
		Expect(e.Close(ctx)).To(Succeed())
		recovered := MustSucceed(openHandoffEngine(channels)(ctx, image))
		r, ok := recovered.(*handoffEngine)
		Expect(ok).To(BeTrue())
		Expect(storedStamps(ctx, r)).ToNot(ContainElement(start))
		Expect(recovered.Close(ctx)).To(Succeed())
	})
	DescribeTable("Should refuse or fail the next commit of the last holder when a "+
		"failed sync took back the samples that the handoff committed for it", func(
		ctx SpecContext,
		stamps []telem.TimeStamp,
		other bool,
	) {
		disk := MustSucceed(fault.New(fault.Config{}))
		failing := &atomic.Bool{}
		channels := &handoffChannels{}
		log := &probeLog{}
		engine := MustSucceed(
			openHandoffEngine(channels)(ctx, probeFS{
				FS:  segmentSyncFS{FS: disk, failing: failing},
				log: log,
			}),
		)
		e, ok := engine.(*handoffEngine)
		Expect(ok).To(BeTrue())
		start := 10 * telem.SecondTS
		payload := make([]byte, len(stamps))
		for i := range payload {
			payload[i] = byte(i + 1)
		}
		holder := MustSucceed(e.open(ctx, "holder", 100, start))
		Expect(write(holder, frameAt(channels.keys(), stamps, payload))).To(Succeed())
		keys := channels.keys()
		if other {
			keys = keys[:2]
		}
		taker := MustSucceed(e.openOn(ctx, "taker", 200, start, keys))
		// A move of the whole clock syncs nothing, so the first write of the next
		// holder goes on while each sync fails, and its commit gets the fault.
		failing.Store(true)
		at := stamps[len(stamps)-1] + takerAt
		Expect(write(taker, e.frameOn(keys, at, []byte{0xA5}))).To(Succeed())
		log.add("PROBE taker commit starts")
		cEnd, cRefused, cErr := taker.Commit()
		log.add(
			fmt.Sprintf(
				"PROBE taker commit end=%v refused=%v err=%v",
				cEnd,
				cRefused,
				cErr,
			),
		)
		if cErr == nil {
			time.Sleep(200 * time.Millisecond)
			failing.Store(false)
			log.add(fmt.Sprintf("PROBE stored=%v", storedStamps(ctx, e)))
			hEnd, hRefused, hErr := holder.Commit()
			log.add(
				fmt.Sprintf(
					"PROBE holder commit end=%v refused=%v err=%v",
					hEnd,
					hRefused,
					hErr,
				),
			)
			tEnd, tRefused, tErr := taker.Commit()
			log.add(
				fmt.Sprintf(
					"PROBE taker commit2 end=%v refused=%v err=%v",
					tEnd,
					tRefused,
					tErr,
				),
			)
			log.add(fmt.Sprintf("PROBE taker close=%v", taker.Close()))
			log.add(fmt.Sprintf("PROBE holder close=%v", holder.Close()))
			log.add(fmt.Sprintf("PROBE stored after close=%v", storedStamps(ctx, e)))
			Fail("PROBE REPRODUCED\n" + log.String())
		}
		Expect(cErr).To(MatchError(syscall.EIO))
		failing.Store(false)
		Expect(storedStamps(ctx, e)).ToNot(ContainElement(stamps[0]))
		expectLost(holder)
		Expect(taker.Close()).To(Or(Succeed(), MatchError(syscall.EIO)))
		Expect(holder.Close()).To(Or(Succeed(), MatchError(syscall.EIO)))
		Expect(e.Close(ctx)).To(Succeed())
	},
		// The samples span the 7 day bound of a segment.
		Entry(
			"when the first sync of the next holder fails after a sealed segment",
			[]telem.TimeStamp{
				10 * telem.SecondTS,
				10*telem.SecondTS + telem.TimeStamp(7*telem.Day),
			},
			false,
		),
		Entry(
			"when the first sync of the next holder fails",
			stampsFrom(10*telem.SecondTS, 4),
			false,
		),
		Entry(
			"when the first sync of the next holder of other keys fails",
			stampsFrom(10*telem.SecondTS, 4),
			true,
		),
	)
	It("Should make the auto commits of the last holder durable at its close after a "+
		"handoff in place", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		channels := &handoffChannels{}
		engine := MustSucceed(openHandoffEngine(channels)(ctx, disk))
		e, ok := engine.(*handoffEngine)
		Expect(ok).To(BeTrue())
		start := 10 * telem.SecondTS
		holder := MustSucceed(e.openAuto(ctx, "holder", 100, start))
		Expect(write(holder, e.frame(start, []byte{1, 2, 3, 4}))).To(Succeed())
		taker := MustSucceed(e.open(ctx, "taker", 200, start))
		Expect(write(taker, e.frame(start+takerAt, []byte{0xA5}))).To(Succeed())
		Expect(holder.Close()).To(Succeed())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		Expect(taker.Close()).To(Succeed())
		Expect(e.Close(ctx)).To(Succeed())
		recovered := MustSucceed(openHandoffEngine(channels)(ctx, image))
		r, ok := recovered.(*handoffEngine)
		Expect(ok).To(BeTrue())
		Expect(storedStamps(ctx, r)).To(Equal(stampsFrom(start, 4)))
		Expect(recovered.Close(ctx)).To(Succeed())
	})
})

var _ = Describe("Leave transfer check", func() {
	// open opens a handoff engine on a disk whose segment syncs fail while failing
	// holds, and returns the engine, the disk, and its channels.
	open := func(
		ctx SpecContext,
		failing *atomic.Bool,
	) (*handoffEngine, *fault.FS, *handoffChannels) {
		GinkgoHelper()
		disk := MustSucceed(fault.New(fault.Config{}))
		channels := &handoffChannels{}
		engine := MustSucceed(
			openHandoffEngine(channels)(ctx, segmentSyncFS{FS: disk, failing: failing}),
		)
		e, ok := engine.(*handoffEngine)
		Expect(ok).To(BeTrue())
		return e, disk, channels
	}
	// expectImage expects the crash image to hold the stamps want and the data payload.
	expectImage := func(
		ctx SpecContext,
		channels *handoffChannels,
		image xfs.FS,
		want []telem.TimeStamp,
		payload []byte,
	) {
		GinkgoHelper()
		recovered := MustSucceed(openHandoffEngine(channels)(ctx, image))
		r, ok := recovered.(*handoffEngine)
		Expect(ok).To(BeTrue())
		stamps, data, _, err := r.read(ctx, telem.TimeRangeMax)
		Expect(err).ToNot(HaveOccurred())
		Expect(stamps).To(Equal(want))
		Expect(data).To(Equal(payload))
		Expect(recovered.Close(ctx)).To(Succeed())
	}
	start := 10 * telem.SecondTS
	held := stampsFrom(start, 4)
	at := start + takerAt

	DescribeTable("Should store and make durable the samples that the last holder "+
		"wrote before it lost the clock, when it closes", func(
		ctx SpecContext,
		closeFirst, tryCommit bool,
	) {
		e, disk, channels := open(ctx, &atomic.Bool{})
		holder := MustSucceed(e.open(ctx, "holder", 100, start))
		Expect(write(holder, e.frame(start, []byte{1, 2, 3, 4}))).To(Succeed())
		taker := MustSucceed(e.open(ctx, "taker", 200, start))
		if tryCommit {
			MustSucceed2(holder.Commit())
		}
		if !closeFirst {
			Expect(write(taker, e.frame(at, []byte{0xA5}))).To(Succeed())
		}
		Expect(holder.Close()).To(Succeed())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		if closeFirst {
			Expect(write(taker, e.frame(at, []byte{0xA5}))).To(Succeed())
		}
		_, authorized := MustSucceed2(taker.Commit())
		Expect(authorized).To(BeTrue())
		Expect(taker.Close()).To(Succeed())
		stamps, data, _, err := e.read(ctx, telem.TimeRangeMax)
		Expect(err).ToNot(HaveOccurred())
		Expect(stamps).To(Equal(append(slices.Clone(held), at)))
		Expect(data).To(Equal([]byte{1, 2, 3, 4, 0xA5}))
		Expect(e.Close(ctx)).To(Succeed())
		expectImage(ctx, channels, image, held, []byte{1, 2, 3, 4})
	},
		Entry("before the first write of the next holder", true, false),
		Entry("after the first write of the next holder", false, false),
		Entry("before the first write of the next holder, after a commit that the "+
			"control of the next holder refused", true, true),
		Entry("after the first write of the next holder, after a commit that the "+
			"control of the next holder refused", false, true),
	)

	DescribeTable("Should fail the close of the last holder, and let the next holder "+
		"write, commit, and close, when the commit or sync at its leave fails", func(
		ctx SpecContext,
		stamps []telem.TimeStamp,
	) {
		failing := &atomic.Bool{}
		e, _, channels := open(ctx, failing)
		payload := make([]byte, len(stamps))
		for i := range payload {
			payload[i] = byte(i + 1)
		}
		holder := MustSucceed(e.open(ctx, "holder", 100, start))
		Expect(write(holder, frameAt(channels.keys(), stamps, payload))).To(Succeed())
		taker := MustSucceed(e.open(ctx, "taker", 200, start))
		failing.Store(true)
		Expect(holder.Close()).To(MatchError(syscall.EIO))
		failing.Store(false)
		after := stamps[len(stamps)-1] + takerAt
		Expect(write(taker, e.frame(after, []byte{0xA5}))).To(Succeed())
		_, authorized := MustSucceed2(taker.Commit())
		Expect(authorized).To(BeTrue())
		Expect(taker.Close()).To(Succeed())
		Expect(storedStamps(ctx, e)).To(Equal([]telem.TimeStamp{after}))
		Expect(e.Close(ctx)).To(Succeed())
	},
		// The samples span the 7 day bound of a segment, so the commit at the leave
		// syncs to seal the segment.
		Entry(
			"when the commit at the leave fails",
			[]telem.TimeStamp{
				10 * telem.SecondTS,
				10*telem.SecondTS + telem.TimeStamp(7*telem.Day),
			},
		),
		Entry("when the sync at the leave fails", stampsFrom(10*telem.SecondTS, 4)),
	)

	It("Should store each sample of the last holder after the next holder writes and "+
		"closes, and control comes back to it", func(ctx SpecContext) {
		e, disk, channels := open(ctx, &atomic.Bool{})
		holder := MustSucceed(e.open(ctx, "holder", 100, start))
		Expect(write(holder, e.frame(start, []byte{1, 2, 3, 4}))).To(Succeed())
		taker := MustSucceed(e.open(ctx, "taker", 200, start))
		Expect(write(taker, e.frame(at, []byte{0xA5}))).To(Succeed())
		MustSucceed2(taker.Commit())
		Expect(taker.Close()).To(Succeed())
		later := 11 * telem.SecondTS
		Expect(write(holder, e.frame(later, []byte{5, 6}))).To(Succeed())
		_, authorized := MustSucceed2(holder.Commit())
		Expect(authorized).To(BeTrue())
		Expect(holder.Close()).To(Succeed())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		want := slices.Concat(held, []telem.TimeStamp{at}, stampsFrom(later, 2))
		Expect(storedStamps(ctx, e)).To(Equal(want))
		Expect(e.Close(ctx)).To(Succeed())
		expectImage(ctx, channels, image, want, []byte{1, 2, 3, 4, 0xA5, 5, 6})
	})

	It("Should store each sample of the last holder when the next holder takes the "+
		"clock, writes nothing, and closes", func(ctx SpecContext) {
		e, disk, channels := open(ctx, &atomic.Bool{})
		holder := MustSucceed(e.open(ctx, "holder", 100, start))
		Expect(write(holder, e.frame(start, []byte{1, 2, 3, 4}))).To(Succeed())
		taker := MustSucceed(e.open(ctx, "taker", 200, start))
		Expect(taker.Close()).To(Succeed())
		later := 11 * telem.SecondTS
		Expect(write(holder, e.frame(later, []byte{5, 6}))).To(Succeed())
		_, authorized := MustSucceed2(holder.Commit())
		Expect(authorized).To(BeTrue())
		Expect(holder.Close()).To(Succeed())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		want := slices.Concat(held, stampsFrom(later, 2))
		Expect(storedStamps(ctx, e)).To(Equal(want))
		Expect(e.Close(ctx)).To(Succeed())
		expectImage(ctx, channels, image, want, []byte{1, 2, 3, 4, 5, 6})
	})

	It("Should drop the uncommitted samples of a holder that gets control back and "+
		"closes, and store the samples of the next session", func(ctx SpecContext) {
		e, _, _ := open(ctx, &atomic.Bool{})
		holder := MustSucceed(e.open(ctx, "holder", 100, start))
		Expect(write(holder, e.frame(start, []byte{1, 2, 3, 4}))).To(Succeed())
		taker := MustSucceed(e.open(ctx, "taker", 200, start))
		Expect(taker.SetAuthority(writer.Config{
			Authorities: []control.Authority{50},
		})).To(Succeed())
		Expect(holder.Close()).To(Succeed())
		Expect(write(taker, e.frame(at, []byte{0xA5}))).To(Succeed())
		_, authorized := MustSucceed2(taker.Commit())
		Expect(authorized).To(BeTrue())
		Expect(taker.Close()).To(Succeed())
		Expect(storedStamps(ctx, e)).To(Equal([]telem.TimeStamp{at}))
		Expect(e.Close(ctx)).To(Succeed())
	})

	DescribeTable("Should keep the samples that a sync made durable when the first "+
		"sync of the next holder fails", func(ctx SpecContext, more bool) {
		failing := &atomic.Bool{}
		e, disk, channels := open(ctx, failing)
		holder := MustSucceed(e.open(ctx, "holder", 100, start))
		Expect(write(holder, e.frame(start, []byte{1, 2, 3, 4}))).To(Succeed())
		_, authorized := MustSucceed2(holder.Commit())
		Expect(authorized).To(BeTrue())
		if more {
			Expect(write(holder, e.frame(start+4, []byte{5, 6}))).To(Succeed())
		}
		taker := MustSucceed(e.open(ctx, "taker", 200, start))
		Expect(write(taker, e.frame(at, []byte{0xA5}))).To(Succeed())
		failing.Store(true)
		Expect(taker.Commit()).Error().To(MatchError(syscall.EIO))
		failing.Store(false)
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		Expect(storedStamps(ctx, e)).To(Equal(held))
		if more {
			expectLost(holder)
			Expect(holder.Close()).To(Or(Succeed(), MatchError(syscall.EIO)))
		} else {
			_, authorized = MustSucceed2(holder.Commit())
			Expect(authorized).To(BeTrue())
			Expect(holder.Close()).To(Succeed())
		}
		Expect(taker.Close()).To(Or(Succeed(), MatchError(syscall.EIO)))
		Expect(e.Close(ctx)).To(Succeed())
		expectImage(ctx, channels, image, held, []byte{1, 2, 3, 4})
	},
		Entry("when the last holder wrote nothing after its synced commit", false),
		Entry("when the last holder wrote samples after its synced commit, which the "+
			"failed sync takes back", true),
	)
})

type probeLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *probeLog) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, time.Now().Format("15:04:05.000000")+" "+line)
}

func (l *probeLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

type probeFS struct {
	xfs.FS
	log *probeLog
}

func (f probeFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return probeFS{FS: sub, log: f.log}, nil
}

func (f probeFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || path.Ext(name) != ".seg" {
		return file, err
	}
	return probeFile{File: file, name: name, log: f.log}, nil
}

type probeFile struct {
	xfs.File
	name string
	log  *probeLog
}

func (f probeFile) Sync() error {
	err := f.File.Sync()
	var frames []string
	for _, l := range strings.Split(string(debug.Stack()), "\n") {
		if strings.Contains(l, "synnaxlabs") && !strings.HasPrefix(l, "\t") {
			l = l[strings.LastIndex(l, "/")+1:]
			if i := strings.Index(l, "("); i > 0 {
				l = l[:i]
			}
			frames = append(frames, l)
		}
	}
	f.log.add(fmt.Sprintf("PROBE sync %s err=%v via %v", f.name, err, frames))
	return err
}
