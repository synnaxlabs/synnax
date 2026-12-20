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
	"bytes"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

// heldWrite holds the first file write in the directory dir once armed, until release
// closes.
type heldWrite struct {
	dir     string
	armed   atomic.Bool
	held    chan struct{}
	release chan struct{}
	free    sync.Once
}

func (h *heldWrite) Free() { h.free.Do(func() { close(h.release) }) }

// heldWriteFS gives each file that it opens its hold. Sub wraps the sub FS, since
// Cesium reaches every file through one.
type heldWriteFS struct {
	xfs.FS
	dir  string
	hold *heldWrite
}

func (f heldWriteFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return heldWriteFS{FS: sub, dir: path.Join(f.dir, name), hold: f.hold}, nil
}

func (f heldWriteFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return heldWriteFile{
		File: file,
		dir:  path.Join(f.dir, path.Dir(name)),
		hold: f.hold,
	}, nil
}

type heldWriteFile struct {
	xfs.File
	dir  string
	hold *heldWrite
}

func (f heldWriteFile) Write(p []byte) (int, error) {
	f.wait()
	return f.File.Write(p)
}

// WriteAt holds as Write does, since the pointer log writes segments at an offset.
func (f heldWriteFile) WriteAt(p []byte, off int64) (int, error) {
	f.wait()
	return f.File.WriteAt(p, off)
}

func (f heldWriteFile) wait() {
	h := f.hold
	if slices.Contains(strings.Split(f.dir, "/"), h.dir) &&
		h.armed.CompareAndSwap(true, false) {
		close(h.held)
		<-h.release
	}
}

var _ = Describe("Check: the stream order of a handoff during a held Cesium write",
	func() {
		var (
			index = channel.NewKey(1, 1)
			data  = channel.NewKey(1, 2)
		)

		It("Should stream no write of a writer that lost a channel after a write of "+
			"the writer that took it, while Cesium holds the old write", func(
			ctx SpecContext,
		) {
			hold := &heldWrite{
				dir:     strconv.FormatUint(uint64(cesium.ChannelKey(index)), 10),
				held:    make(chan struct{}),
				release: make(chan struct{}),
			}
			DeferCleanup(hold.Free)
			reports := make(chan error, 16)
			db := MustOpenContext(cesium.Open(
				ctx,
				"",
				cesium.WithFS(heldWriteFS{FS: xfs.NewMem(), hold: hold}),
				cesium.WithErrorHandler(func(err error) { reports <- err }),
			))
			DeferCleanup(StartRun(db.Run))
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{
					Key:      cesium.ChannelKey(index),
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key:      cesium.ChannelKey(data),
					Index:    cesium.ChannelKey(index),
					DataType: telem.Int64T,
				},
			)).To(Succeed())
			writes := confluence.NewStream[relay.Response](10)
			svc := MustSucceed(writer.NewService(writer.ServiceConfig{
				TS:                db,
				Writes:            writes,
				RelayStopped:      make(chan struct{}),
				PointerLogEnabled: new(true),
				Clock:             xtime.Real,
			}))
			lowData, highData := telem.NewSeriesV[int64](1), telem.NewSeriesV[int64](2)
			// A session that writes only the data channel starts at a stamp that the
			// index holds.
			clock := MustSucceed(
				svc.Open(ctx, controlConfig("clock", 100, index)),
			)
			Expect(MustSucceed(clock.Write(
				frame.NewUnary(index, telem.NewSeriesSecondsTSV(10)),
			))).To(BeTrue())
			_, authorized := MustSucceed2(clock.Commit())
			Expect(authorized).To(BeTrue())
			Expect(clock.Close()).To(Succeed())
			lowCfg := controlConfig("low", 100, index, data)
			lowCfg.Start = 11 * telem.SecondTS
			low := MustSucceed(svc.Open(ctx, lowCfg))
			// The write of low passes its gate, then Cesium holds it at its first file
			// write of the index.
			hold.armed.Store(true)
			lowWrote := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				_, err := low.Write(frame.NewMulti(
					channel.Keys{index, data},
					[]telem.Series{telem.NewSeriesSecondsTSV(11), lowData},
				))
				lowWrote <- err
			}()
			Eventually(ctx, hold.held).Should(BeClosed())
			type opened struct {
				w   *writer.Writer
				err error
			}
			// high takes the data channel from low, and writes it.
			highs := make(chan opened, 1)
			go func() {
				defer GinkgoRecover()
				w, err := svc.Open(ctx, controlConfig("high", 200, data))
				if err == nil {
					_, err = w.Write(frame.NewUnary(data, highData))
				}
				highs <- opened{w: w, err: err}
			}()
			// A writer that holds high back until low sends is correct, so the spec
			// gives high only a short time to write while Cesium holds low.
			select {
			case o := <-highs:
				highs <- o
			case <-time.After(500 * time.Millisecond):
			}
			Consistently(
				lowWrote,
			).ShouldNot(Receive(), "the hold did not catch the write")
			hold.Free()
			Expect(receive(ctx, lowWrote)).To(Succeed())
			var high opened
			Eventually(ctx, highs).Should(Receive(&high))
			Expect(high.err).ToNot(HaveOccurred())
			Expect(low.Close()).To(Succeed())
			// A commit asks to store the write of high, so its drop reports.
			_, authorized = MustSucceed2(high.w.Commit())
			Expect(authorized).To(BeTrue())
			Expect(high.w.Close()).To(Succeed())
			By("Storing no sample of high, and reporting its write once")
			stored := MustSucceed(db.Read(
				ctx,
				telem.TimeRangeMax,
				cesium.ChannelKey(data),
			)).Get(cesium.ChannelKey(data))
			for _, s := range stored.Series {
				Expect(s.Unmarshal[int64]()).ToNot(ContainElement(int64(2)))
			}
			Eventually(
				ctx,
				reports,
			).WithTimeout(5 * time.Second).
				Should(Receive(SatisfyAll(
					MatchError(cesium.ErrSamplesDropped),
					MatchError(ContainSubstring(
						fmt.Sprintf("channel <%d>: count 1:", cesium.ChannelKey(data)),
					)),
				)))
			Consistently(reports, 250*time.Millisecond).ShouldNot(Receive())
			var order []string
			for len(writes.Outlet()) > 0 {
				var res relay.Response
				Expect(writes.Outlet()).To(Receive(&res))
				for key, series := range res.Frame.Entries() {
					if key != data {
						continue
					}
					if bytes.Equal(series.Data, lowData.Data) {
						order = append(order, "low")
					} else {
						order = append(order, "high")
					}
				}
			}
			Expect(order).To(
				Or(Equal([]string{"low", "high"}), Equal([]string{"high"})),
				"streamed a write of low after a write of high",
			)
		}, SpecTimeout(15*time.Second))
	})
