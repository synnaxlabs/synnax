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
	var out []string
	for _, info := range MustSucceed(fs.List(strconv.Itoa(int(key)))) {
		if strings.HasSuffix(info.Name(), ".seg") {
			out = append(out, info.Name())
		}
	}
	return out
}

// reapEnv is a DB whose writer faulted holds one dead segment of idx and one of data,
// which the log covers and which no reap has taken yet.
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

var _ = Describe("Check: the Close of a writer with a failed unlink of dead segments",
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
			// The held removal of gone keeps Run in removeDeleted, so only the Close of
			// a writer reaps.
			gone := GenerateChannelKey()
			hold := removeHoldFS{
				FS:      e.mem,
				name:    strconv.Itoa(int(gone)) + "/channel",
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
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(handler),
			))
			var runCtx context.Context
			runCtx, e.cancelRun = context.WithCancel(ctx)
			e.stop = GoRun(runCtx, e.db.Run)
			keys := []cesium.ChannelKey{e.idx, e.data}
			Expect(e.db.CreateChannel(
				ctx,
				cesium.Channel{Key: gone, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: e.other, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: e.idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: e.data, Index: e.idx, DataType: telem.Int64T},
			)).To(Succeed())
			Expect(e.db.Delete([]cesium.ChannelKey{gone})).To(Succeed())
			Eventually(hold.entered).Should(Receive())
			e.clean = MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{e.other},
				Clock:    e.other,
				Start:    telem.SecondTS,
			}))
			for _, s := range []telem.TimeStamp{1, 2} {
				MustSucceed2(e.clean.Write(
					ctx, telem.UnaryFrame(e.other, telem.NewSeriesSecondsTSV(s)), nil,
				))
				MustSucceed2(e.clean.Commit(ctx, nil))
				Expect(e.clean.Sync()).To(Succeed())
			}
			e.faulted = MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    e.idx,
				Start:    telem.SecondTS,
			}))
			MustSucceed2(e.faulted.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1),
				telem.NewSeriesV[int64](1),
			}), nil))
			MustSucceed2(e.faulted.Commit(ctx, nil))
			// A failed directory sync discards both new segments of faulted as dead
			// segments, and the next durable entry of clean covers their record.
			e.faults.dirs.Store(true)
			Expect(e.faulted.Sync()).To(MatchError(errSyncFault))
			e.faults.dirs.Store(false)
			Expect(reapSegs(e.mem, e.idx)).To(HaveLen(1))
			Expect(reapSegs(e.mem, e.data)).To(HaveLen(1))
			MustSucceed2(e.clean.Write(
				ctx, telem.UnaryFrame(e.other, telem.NewSeriesSecondsTSV(3)), nil,
			))
			MustSucceed2(e.clean.Commit(ctx, nil))
			Expect(e.clean.Sync()).To(Succeed())
			return e
		}
		shut := func(e *reapEnv) {
			GinkgoHelper()
			e.release()
			e.cancelRun()
			Expect(e.stop()).To(Succeed())
			Expect(e.db.Close()).To(Succeed())
		}

		It("Should return only the writer's own error, and hand the reap fault to "+
			"the handler, when both fail at one Close", func(ctx SpecContext) {
			handled := make(chan error, 8)
			e := setup(ctx, func(err error) { handled <- err })
			e.faults.segmentRemoves.Store(true)
			err := e.faulted.Close()
			e.faults.segmentRemoves.Store(false)
			Expect(err).To(MatchError(errSyncFault))
			Expect(err).ToNot(MatchError(errRemoveFault))
			Expect(handled).To(Receive(SatisfyAll(
				MatchError(errRemoveFault),
				MatchError(ContainSubstring(fmt.Sprintf("of channel %d", e.idx))),
				MatchError(ContainSubstring(fmt.Sprintf("of channel %d", e.data))),
			)))
			Expect(e.clean.Close()).To(Succeed())
			shut(e)
		})

		It("Should unlink the dead segments that it can, name only the failed one, "+
			"and leave the rest to the orphan pass of the next Open",
			func(ctx SpecContext) {
				handled := make(chan error, 8)
				e := setup(ctx, func(err error) { handled <- err })
				e.part.Store(true)
				Expect(e.clean.Close()).To(Succeed())
				e.part.Store(false)
				var got error
				Expect(handled).To(Receive(&got))
				Expect(got).To(MatchError(errRemoveFault))
				Expect(got).To(MatchError(ContainSubstring(
					fmt.Sprintf("of channel %d", e.data),
				)))
				Expect(got).ToNot(MatchError(ContainSubstring(
					fmt.Sprintf("of channel %d", e.idx),
				)))
				Expect(reapSegs(e.mem, e.idx)).To(BeEmpty())
				Expect(reapSegs(e.mem, e.data)).To(HaveLen(1))
				Expect(e.faulted.Close()).To(MatchError(errSyncFault))
				shut(e)
				reopened := make(chan error, 8)
				db := MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(e.mem),
					cesium.WithPointerLog(),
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
				Expect(db.Close()).To(Succeed())
			})

		It("Should close the writer with no panic when the handler is nil",
			func(ctx SpecContext) {
				e := setup(ctx, nil)
				e.faults.segmentRemoves.Store(true)
				Expect(e.clean.Close()).To(Succeed())
				e.faults.segmentRemoves.Store(false)
				Expect(e.faulted.Close()).To(MatchError(errSyncFault))
				shut(e)
			})
	})
