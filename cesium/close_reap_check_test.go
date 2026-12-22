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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// reapRemoveFS fails each Remove of a segment file whose name starts with prefix while
// on is set.
type reapRemoveFS struct {
	xfs.FS
	prefix string
	on     *atomic.Bool
}

func (f reapRemoveFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

func (f reapRemoveFS) Remove(name string) error {
	if f.on.Load() && strings.HasPrefix(name, f.prefix) &&
		strings.HasSuffix(name, ".seg") {
		return errRemoveFault
	}
	return f.FS.Remove(name)
}

// reapSegs returns the names of the segment files of key in fs.
func reapSegs(fs xfs.FS, key cesium.ChannelKey) []string {
	GinkgoHelper()
	// The orphan pass of an Open removes the directory of a key that keeps no data.
	dir := strconv.Itoa(int(key))
	if !MustSucceed(fs.Exists(dir)) {
		return nil
	}
	var out []string
	for _, info := range MustSucceed(fs.List(dir)) {
		if strings.HasSuffix(info.Name(), ".seg") {
			out = append(out, info.Name())
		}
	}
	return out
}

// reapEnv is a DB whose writer faulted has one new segment of idx and one of data,
// which discard makes dead.
type reapEnv struct {
	mem                xfs.FS
	db                 *cesium.DB
	faults             *syncFaults
	part               *atomic.Bool
	other, idx, data   cesium.ChannelKey
	clean, faulted     *cesium.Writer
	release, cancelRun func()
	stop               func() error
}

var _ = Describe("Check: a failed unlink of the dead segments of a faulted writer",
	func() {
		setup := func(ctx context.Context, handler func(error)) *reapEnv {
			GinkgoHelper()
			e := &reapEnv{
				mem:    xfs.NewMem(),
				faults: &syncFaults{},
				part:   new(atomic.Bool),
				other:  GenerateChannelKey(),
				idx:    GenerateChannelKey(),
				data:   GenerateChannelKey(),
			}
			// The held removal of gone keeps Run in removeDeleted, so no reap of Run
			// takes the dead segments.
			gone := GenerateChannelKey()
			hold := removeHoldFS{
				FS:      e.mem,
				name:    strconv.Itoa(int(gone)),
				err:     xerrors.New("the held removal failed"),
				held:    new(atomic.Bool),
				entered: make(chan struct{}, 1),
				fail:    make(chan struct{}),
			}
			e.release = sync.OnceFunc(func() { close(hold.fail) })
			fs := reapRemoveFS{
				FS:     syncFaultFS{FS: hold, faults: e.faults},
				prefix: fmt.Sprintf("%d/", e.data),
				on:     e.part,
			}
			e.db = MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithErrorHandler(handler),
			))
			var runCtx context.Context
			runCtx, e.cancelRun = context.WithCancel(ctx)
			e.stop = GoRun(runCtx, e.db.Run)
			keys := []cesium.ChannelKey{e.idx, e.data}
			types := testutil.Types(
				testutil.Channel{Key: gone, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{
					Key:      e.other,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				testutil.Channel{Key: e.idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: e.data, Index: e.idx, DataType: telem.Int64T},
			)
			held := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{gone},
				Clock:    gone,
				Start:    telem.SecondTS,
				Types:    types,
			}))
			MustSucceed2(held.Write(
				ctx, telem.UnaryFrame(gone, telem.NewSeriesSecondsTSV(1)), nil,
			))
			MustSucceed2(held.Commit(ctx, nil))
			Expect(held.Close(ctx)).To(Succeed())
			Expect(e.db.Delete([]cesium.ChannelKey{gone})).To(Succeed())
			Eventually(hold.entered).Should(Receive())
			e.clean = MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{e.other},
				Clock:    e.other,
				Start:    telem.SecondTS,
				Types:    types,
			}))
			for _, s := range []telem.TimeStamp{1, 2} {
				MustSucceed2(e.clean.Write(
					ctx, telem.UnaryFrame(e.other, telem.NewSeriesSecondsTSV(s)), nil,
				))
				MustSucceed2(e.clean.Commit(ctx, nil))
				Expect(e.clean.Sync(ctx)).To(Succeed())
			}
			e.faulted = MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    e.idx,
				Start:    telem.SecondTS,
				Types:    types,
			}))
			MustSucceed2(e.faulted.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1),
				telem.NewSeriesV[int64](1),
			}), nil))
			MustSucceed2(e.faulted.Commit(ctx, nil))
			return e
		}
		// discard makes a failed directory sync discard both new segments of faulted as
		// dead segments, and the next durable entry of clean cover their record. Their
		// unlink can run from the sync on, or at the latest at the Close of a writer,
		// so a spec sets its removal faults before discard.
		discard := func(ctx context.Context, e *reapEnv) {
			GinkgoHelper()
			e.faults.dirs.Store(true)
			Expect(e.faulted.Sync(ctx)).To(MatchError(errSyncFault))
			e.faults.dirs.Store(false)
			MustSucceed2(e.clean.Write(
				ctx, telem.UnaryFrame(e.other, telem.NewSeriesSecondsTSV(3)), nil,
			))
			MustSucceed2(e.clean.Commit(ctx, nil))
			Expect(e.clean.Sync(ctx)).To(Succeed())
		}
		// split sends the report of the samples that the failed sync takes back to
		// taken, and each other report to handled.
		split := func(handled, taken chan error) func(error) {
			return func(err error) {
				if xerrors.Is(err, cesium.ErrSamplesTakenBack) {
					taken <- err
					return
				}
				handled <- err
			}
		}
		// expectTaken expects the one report of the commit of faulted that the failed
		// sync takes back, which readers may have seen.
		expectTaken := func(e *reapEnv, taken chan error) {
			GinkgoHelper()
			var got error
			Eventually(taken).Should(Receive(&got))
			Expect(got).To(MatchError(errSyncFault))
			Expect(got).To(MatchError(ContainSubstring("took back the samples from")))
			for _, key := range []cesium.ChannelKey{e.idx, e.data} {
				name := fmt.Sprintf("channel <%d>", key)
				Expect(got).To(MatchError(ContainSubstring(name)))
			}
			Expect(taken).ToNot(Receive())
		}
		shut := func(ctx context.Context, e *reapEnv) {
			GinkgoHelper()
			e.release()
			e.cancelRun()
			Expect(e.stop()).To(Succeed())
			Expect(e.db.Close(ctx)).To(Succeed())
		}

		It("Should return only the writer's own error from its Close, and hand the "+
			"unlink fault to the handler as a failed clean", func(ctx SpecContext) {
			handled, taken := make(chan error, 8), make(chan error, 8)
			e := setup(ctx, split(handled, taken))
			e.faults.segmentRemoves.Store(true)
			discard(ctx, e)
			expectTaken(e, taken)
			err := e.faulted.Close(ctx)
			Expect(err).To(MatchError(errSyncFault))
			Expect(err).ToNot(MatchError(errRemoveFault))
			// The unlink may take the two dead segments in one pass or in two.
			idxName := fmt.Sprintf("of channel %d", e.idx)
			dataName := fmt.Sprintf("of channel %d", e.data)
			text := ""
			for !strings.Contains(text, idxName) || !strings.Contains(text, dataName) {
				var got error
				Eventually(handled).Should(Receive(&got))
				Expect(got).To(SatisfyAll(
					beMarked(cesium.ErrCleanFailed),
					MatchError(errRemoveFault),
				))
				text += got.Error()
			}
			e.faults.segmentRemoves.Store(false)
			Expect(reapSegs(e.mem, e.idx)).To(HaveLen(1))
			Expect(reapSegs(e.mem, e.data)).To(HaveLen(1))
			Expect(e.clean.Close(ctx)).To(Succeed())
			shut(ctx, e)
		})

		It("Should unlink the dead segments that it can, name only the failed one, "+
			"and leave the rest to the orphan pass of the next Open",
			func(ctx SpecContext) {
				handled, taken := make(chan error, 8), make(chan error, 8)
				e := setup(ctx, split(handled, taken))
				e.part.Store(true)
				discard(ctx, e)
				expectTaken(e, taken)
				Expect(e.clean.Close(ctx)).To(Succeed())
				var got error
				Eventually(handled).Should(Receive(&got))
				Eventually(func() []string { return reapSegs(e.mem, e.idx) }).
					Should(BeEmpty())
				e.part.Store(false)
				Expect(got).To(SatisfyAll(
					beMarked(cesium.ErrCleanFailed),
					MatchError(errRemoveFault),
					MatchError(ContainSubstring(fmt.Sprintf("of channel %d", e.data))),
					Not(MatchError(ContainSubstring(
						fmt.Sprintf("of channel %d", e.idx),
					))),
				))
				Expect(reapSegs(e.mem, e.data)).To(HaveLen(1))
				Expect(e.faulted.Close(ctx)).To(MatchError(errSyncFault))
				shut(ctx, e)
				reopened := make(chan error, 8)
				db := MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(e.mem), heldIdentity(e.mem),
					cesium.WithPointerLog(),
					cesium.WithLogFileSize(minLogFileSize),
					cesium.WithErrorHandler(func(err error) { reopened <- err }),
				))
				runCtx, cancel := context.WithCancel(ctx)
				stop := GoRun(runCtx, db.Run)
				Eventually(func() []string { return reapSegs(e.mem, e.data) }).
					Should(BeEmpty())
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, e.other))
				Expect(fr.Get(e.other).Len()).To(Equal(int64(3)))
				Consistently(reopened).ShouldNot(Receive())
				cancel()
				Expect(stop()).To(Succeed())
				Expect(db.Close(ctx)).To(Succeed())
			})

		It("Should close the writer with no panic when the handler is nil",
			func(ctx SpecContext) {
				e := setup(ctx, nil)
				e.faults.segmentRemoves.Store(true)
				discard(ctx, e)
				Expect(e.clean.Close(ctx)).To(Succeed())
				Expect(e.faulted.Close(ctx)).To(MatchError(errSyncFault))
				shut(ctx, e)
				e.faults.segmentRemoves.Store(false)
				Expect(reapSegs(e.mem, e.idx)).To(HaveLen(1))
				Expect(reapSegs(e.mem, e.data)).To(HaveLen(1))
			})
	})
