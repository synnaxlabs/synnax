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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Pointer log read shutdown", func() {
	callerErr := errors.New("emit failed")
	DescribeTable(
		"Should let Run end inside emit",
		func(ctx SpecContext, prev bool, size int64, emitErr, wantErr error) {
			db := MustSucceed(cesium.Open(ctx, GinkgoT().TempDir(),
				cesium.WithPointerLog(), cesium.WithChunkSize(size),
			))
			runCtx, cancel := context.WithCancel(ctx)
			stopped := make(chan struct{})
			var runErr error
			go func() {
				runErr = db.Run(runCtx)
				close(stopped)
			}()
			DeferCleanup(func(ctx SpecContext) {
				cancel()
				Eventually(stopped, 5*time.Second).Should(BeClosed())
				Expect(runErr).NotTo(HaveOccurred())
				Expect(db.Close(ctx)).To(Succeed())
			})
			Expect(db.CreateChannel(ctx,
				cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: 2, Index: 1, DataType: telem.Int64T},
			)).To(Succeed())
			keys := []cesium.ChannelKey{1, 2}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock: 1, Channels: keys, Start: 10 * telem.SecondTS,
			}))
			frame := telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12, 13),
				telem.NewSeriesV[int64](101, 202, 303, 404),
			})
			_, skipped := MustSucceed2(w.Write(ctx, frame, nil))
			Expect(skipped).To(BeFalse())
			_, skipped = MustSucceed2(w.Commit(ctx, nil))
			Expect(skipped).To(BeFalse())
			Expect(w.Close(ctx)).To(Succeed())
			it := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{2},
				Bounds:   (10 * telem.SecondTS).SpanRange(4 * telem.Second),
			}))
			seek, read := it.SeekFirst, it.NextChunks
			if prev {
				seek, read = it.SeekLast, it.PrevChunks
			}
			Expect(seek(ctx)).To(BeTrue())
			var values []int64
			emit := func(fr cesium.Frame) error {
				for _, s := range fr.Get(2).Series {
					values = append(values, s.Unmarshal[int64]()...)
				}
				cancel()
				Eventually(stopped, 5*time.Second).Should(BeClosed())
				Expect(runErr).NotTo(HaveOccurred())
				return emitErr
			}
			if wantErr == nil {
				Expect(MustSucceed(read(ctx, 4*telem.Second, emit))).To(BeTrue())
			} else {
				Expect(read(ctx, 4*telem.Second, emit)).Error().To(MatchError(wantErr))
			}
			Expect(values).To(Equal([]int64{101, 202, 303, 404}[:size]))
			Expect(it.Error()).To(Succeed())
			Expect(it.Close()).To(Succeed())
		},
		Entry("before another chunk", false, int64(2), nil, cesium.ErrDBClosed),
		Entry("before another reverse chunk", true, int64(2), nil, cesium.ErrDBClosed),
		Entry("on the last chunk", false, int64(4), nil, nil),
		Entry("on the last reverse chunk", true, int64(4), nil, nil),
		Entry(
			"on an error before another chunk",
			false,
			int64(2),
			callerErr,
			callerErr,
		),
		Entry("on an error in the last chunk", true, int64(4), callerErr, callerErr),
	)
})
