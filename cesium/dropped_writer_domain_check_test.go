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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the commit of a writer of data after a domain ended", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			const idx, data cesium.ChannelKey = 1, 2
			var (
				db      *cesium.DB
				writers []*cesium.Writer
			)
			create := func(ctx SpecContext, o ...cesium.Option) {
				GinkgoHelper()
				writers = nil
				opened := openDBOnFS(ctx, openFS(), o...)
				DeferCleanup(func() { Expect(opened.Close()).To(Succeed()) })
				db = opened
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
					cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
				)).To(Succeed())
			}
			// stamp writes the stamps of the index, in seconds, with a writer of the
			// index alone, and closes it.
			stamp := func(ctx SpecContext, seconds ...int) {
				GinkgoHelper()
				ts := make([]telem.TimeStamp, len(seconds))
				for i, s := range seconds {
					ts[i] = telem.TimeStamp(s) * telem.SecondTS
				}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idx},
					Clock:    idx,
					Start:    ts[0],
				}))
				MustSucceed2(
					w.Write(ctx, telem.UnaryFrame(idx, telem.NewSeries(ts)), nil),
				)
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close()).To(Succeed())
			}
			open := func(
				ctx SpecContext,
				s int,
				keys ...cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    telem.TimeStamp(s) * telem.SecondTS,
				}))
				writers = append(writers, w)
				return w
			}
			write := func(ctx SpecContext, w *cesium.Writer, values ...int64) {
				GinkgoHelper()
				MustSucceed2(w.Write(
					ctx,
					telem.UnaryFrame(data, telem.NewSeriesV(values...)),
					nil,
				))
			}
			endDomain := func(ctx SpecContext, w *cesium.Writer) {
				GinkgoHelper()
				MustSucceed(w.EndDomain(ctx, nil))
			}
			// closeAll closes each open writer, and returns their errors.
			closeAll := func() []error {
				errs := make([]error, 0, len(writers))
				for _, w := range writers {
					errs = append(errs, w.Close())
				}
				writers = nil
				return errs
			}
			// at returns the samples of the data channel in the second that starts at
			// second s.
			at := func(ctx SpecContext, s int) []int64 {
				GinkgoHelper()
				series := MustSucceed(
					db.Read(ctx, telem.NewRangeSeconds(s, s+1), data),
				).Get(data)
				out := make([]int64, 0, series.Len())
				for _, s := range series.Series {
					out = append(out, s.Unmarshal[int64]()...)
				}
				return out
			}
			type result struct {
				end     telem.TimeStamp
				skipped bool
				err     error
			}
			commit := func(ctx SpecContext, w *cesium.Writer) result {
				end, skipped, err := w.Commit(ctx, nil)
				return result{end: end, skipped: skipped, err: err}
			}

			DescribeTable(
				"Should return the end of the domain at the drop, when the writer "+
					"whose write dropped commits after a later domain starts",
				func(ctx SpecContext, o ...cesium.Option) {
					create(ctx, o...)
					stamp(ctx, 10, 11, 12, 13)
					stamp(ctx, 30, 31)
					dropped := open(ctx, 10, data)
					write(ctx, dropped, 100)
					MustSucceed2(dropped.Commit(ctx, nil))
					ender := open(ctx, 20, idx, data)
					endDomain(ctx, ender)
					other := open(ctx, 12, data)
					write(ctx, other, 120, 130, 140)
					By("Dropping the write of the writer whose domain ended")
					write(ctx, dropped, 998, 999)
					endDomain(ctx, ender)
					later := open(ctx, 30, data)
					write(ctx, later, 300)
					got := commit(ctx, dropped)
					Expect(closeAll()).To(HaveEach(Succeed()))
					Expect(got).To(Equal(result{end: 13*telem.SecondTS + 1}))
				},
				Entry("in one file"),
				Entry("with a file size cap", cesium.WithFileSizeCap(8*telem.Byte)),
			)

			DescribeTable(
				"Should store at most one sample at each stamp, each at its own stamp, "+
					"when the writer whose write dropped commits",
				func(ctx SpecContext, storedFirst bool, o ...cesium.Option) {
					create(ctx, o...)
					stamp(ctx, 10, 11, 12, 13)
					start := 11
					if storedFirst {
						start = 10
					}
					dropped := open(ctx, start, data)
					if storedFirst {
						write(ctx, dropped, 100)
						MustSucceed2(dropped.Commit(ctx, nil))
						endDomain(ctx, open(ctx, 20, idx, data))
					}
					other := open(ctx, 12, data)
					write(ctx, other, 120)
					By("Dropping the write of the writer")
					write(ctx, dropped, 998, 999)
					write(ctx, other, 130)
					got := commit(ctx, dropped)
					at12, at13 := at(ctx, 12), at(ctx, 13)
					closeErrs := closeAll()
					closed12, closed13 := at(ctx, 12), at(ctx, 13)
					Expect(closeErrs).To(HaveEach(Succeed()))
					Expect(got).To(Equal(result{end: 12*telem.SecondTS + 1}))
					Expect(
						at12,
					).To(Or(BeEmpty(), Equal([]int64{120})), "12 s after commit")
					Expect(
						at13,
					).To(Or(BeEmpty(), Equal([]int64{130})), "13 s after commit")
					Expect(
						closed12,
					).To(Or(BeEmpty(), Equal([]int64{120})), "12 s after close")
					Expect(
						closed13,
					).To(Or(BeEmpty(), Equal([]int64{130})), "13 s after close")
				},
				Entry(
					"after the writer stored in a domain that ended, in one file",
					true,
				),
				Entry(
					"after the writer stored in a domain that ended, with a file size cap",
					true,
					cesium.WithFileSizeCap(8*telem.Byte),
				),
				Entry("when the first write of the writer drops, in one file", false),
			)

			DescribeTable(
				"Should return the end of the last commit, and keep its samples, when "+
					"another writer's domain end dropped the writer's held samples and "+
					"a later domain starts",
				func(ctx SpecContext, later int, o ...cesium.Option) {
					create(ctx, o...)
					stamp(ctx, 10, 11)
					stamp(ctx, 20, 21, 22, 23)
					held := open(ctx, 10, data)
					write(ctx, held, 100, 110, 120)
					Expect(commit(ctx, held)).
						To(Equal(result{end: 11*telem.SecondTS + 1}))
					endDomain(ctx, open(ctx, 15, idx, data))
					write(ctx, open(ctx, later, data), 220)
					got := commit(ctx, held)
					at10, at11 := at(ctx, 10), at(ctx, 11)
					Expect(closeAll()).To(HaveEach(Succeed()))
					Expect(got).To(Equal(result{end: 11*telem.SecondTS + 1}))
					Expect(at10).To(Equal([]int64{100}))
					Expect(at11).To(Equal([]int64{110}))
				},
				Entry("when the later domain starts at 22 s, in one file", 22),
				Entry(
					"when the later domain starts at 22 s, with a file size cap",
					22,
					cesium.WithFileSizeCap(8*telem.Byte),
				),
				Entry("when the later domain starts at 20 s, in one file", 20),
			)
		})
	}
})
