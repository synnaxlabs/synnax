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
	"slices"
	"strings"
	"sync/atomic"
	"syscall"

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

// frameOn holds payload on keys, the clock of e first, at stamps one nanosecond apart
// from start.
func (e *handoffEngine) frameOn(
	keys channel.Keys,
	start telem.TimeStamp,
	payload []byte,
) frame.Frame {
	series := make([]telem.Series, 1, len(keys))
	series[0] = telem.NewSeries(stampsFrom(start, len(payload)))
	for range keys[1:] {
		series = append(series, telem.NewSeries(slices.Clone(payload)))
	}
	return frame.NewMulti(keys, series)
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
		_, authorized := MustSucceed2(holder.Commit())
		Expect(authorized).To(BeTrue())
		Expect(taker.Close()).To(MatchError(syscall.EIO))
		later := MustSucceed(e.open(ctx, "later", 250, start))
		at := start + 2*takerAt - 1
		Expect(write(later, e.frame(at, []byte{9}))).To(Succeed())
		MustSucceed2(later.Commit())
		Expect(later.Close()).To(Succeed())
		Expect(holder.Close()).To(Succeed())
		Expect(storedStamps(ctx, e)).To(Equal([]telem.TimeStamp{at}))
		Expect(e.Close()).To(Succeed())
		recovered := MustSucceed(openHandoffEngine(channels)(ctx, image))
		r, ok := recovered.(*handoffEngine)
		Expect(ok).To(BeTrue())
		Expect(storedStamps(ctx, r)).To(BeEmpty())
		Expect(recovered.Close()).To(Succeed())
	})
	DescribeTable("Should make the samples that the first write of the next holder "+
		"commits durable at the next commit of the last holder, with no error of the "+
		"writer of the next holder", func(ctx SpecContext, other, failSyncs bool) {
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
		failing.Store(failSyncs)
		_, authorized := MustSucceed2(holder.Commit())
		Expect(authorized).To(BeTrue())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		failing.Store(false)
		Expect(storedStamps(ctx, e)).To(Equal(held))
		Expect(taker.Close()).To(Succeed())
		Expect(holder.Close()).To(Succeed())
		Expect(e.Close()).To(Succeed())
		recovered := MustSucceed(openHandoffEngine(channels)(ctx, image))
		r, ok := recovered.(*handoffEngine)
		Expect(ok).To(BeTrue())
		Expect(storedStamps(ctx, r)).To(Equal(held))
		Expect(recovered.Close()).To(Succeed())
	},
		Entry("when the next holder writes the same keys", false, false),
		Entry(
			"when the next holder writes other keys, and each later segment sync fails",
			true,
			true,
		),
	)
})
