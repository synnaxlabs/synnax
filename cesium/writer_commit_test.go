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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer commit while another holder writes", func() {
	DescribeTable(
		"Should leave out of a group commit the data that another holder writes "+
			"while the commit runs",
		func(ctx SpecContext, closeOther bool) {
			gfs := newGatedFS(fs.NewMem())
			// Each data commit then opens a new file, where the gate holds it.
			db := mustOpenDBOnFS(ctx, gfs, cesium.WithFileSizeCap(8*telem.Byte))
			var (
				idx = GenerateChannelKey()
				d1  = GenerateChannelKey()
				d2  = GenerateChannelKey()
			)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: d1, Index: idx, DataType: telem.Int64T},
				cesium.Channel{Key: d2, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			open := func(keys ...cesium.ChannelKey) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    1 * telem.SecondTS,
				}))
			}
			w := open(idx, d1, d2)
			// The group commits its data channels in no fixed order, so the other
			// holder has a writer for each and writes the one the commit has not
			// reached.
			others := map[cesium.ChannelKey]*cesium.Writer{
				d1: open(idx, d1),
				d2: open(idx, d2),
			}
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{idx, d1, d2},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2),
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesV[int64](1, 2),
				},
			))
			gates := map[cesium.ChannelKey]*fileGate{
				d1: gfs.gateFor(d1),
				d2: gfs.gateFor(d2),
			}
			for _, g := range gates {
				g.armed.Store(true)
				DeferCleanup(g.open)
			}
			committed := make(chan telem.TimeStamp, 1)
			go func() {
				defer GinkgoRecover()
				committed <- mustCommit(ctx, w)
			}()
			var held, unheld cesium.ChannelKey
			Eventually(func() bool {
				select {
				case <-gates[d1].entered:
					held, unheld = d1, d2
				case <-gates[d2].entered:
					held, unheld = d2, d1
				default:
					return false
				}
				return true
			}).Should(BeTrue())
			gates[unheld].armed.Store(false)
			wrote := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				mustWrite(ctx, others[unheld], telem.MultiFrame(
					[]cesium.ChannelKey{idx, unheld},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(3),
						telem.NewSeriesV[int64](3),
					},
				))
				close(wrote)
			}()
			Consistently(wrote, 100*time.Millisecond).ShouldNot(BeClosed())
			gates[held].open()
			Eventually(committed).Should(Receive(Equal(2*telem.SecondTS + 1)))
			Eventually(wrote).Should(BeClosed())
			if closeOther {
				Expect(others[unheld].Close(ctx)).To(Succeed())
			}
			series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, unheld)).Get(unheld)
			values := make([]int64, 0, series.Len())
			for _, s := range series.Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			Expect(values).To(Equal([]int64{1, 2}))
			if !closeOther {
				Expect(others[unheld].Close(ctx)).To(Succeed())
			}
			Expect(others[held].Close(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
		},
		Entry("while the other holder stays open", false),
		Entry("after the other holder closes with no commit", true),
	)
})
