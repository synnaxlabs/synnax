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
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// heldStep is one step of a holder of a clock and its data channel. The clock writer
// is "a", an unstored holder is "u", and any other name is a stored holder. A holder
// other than "a" opens at its first write, and closes at its commit.
type heldStep struct {
	holder string
	// stamp is the second that the holder writes, or zero for a commit.
	stamp int64
}

var _ = Describe("Check: CommitHeld of a clock writer after the commits of other "+
	"holders of its clock", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db        *cesium.DB
				idx, data cesium.ChannelKey
			)
			BeforeEach(func(ctx SpecContext) {
				db = openDBOnFS(ctx, openFS())
				DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
				idx, data = GenerateChannelKey(), GenerateChannelKey()
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
					cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
				)).To(Succeed())
			})
			open := func(
				ctx SpecContext,
				start int64,
				unstored bool,
			) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idx, data},
					Clock:    idx,
					Start:    telem.TimeStamp(start) * telem.SecondTS,
					Unstored: unstored,
				}))
			}
			// write writes the stamp at second s and the sample s.
			write := func(ctx SpecContext, w *cesium.Writer, s int64) {
				GinkgoHelper()
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{idx, data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(telem.TimeStamp(s)),
						telem.NewSeriesV(s),
					},
				), nil))
			}
			read := func(ctx SpecContext, key cesium.ChannelKey) []int64 {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
				out := make([]int64, 0, fr.Get(key).Len())
				for _, s := range fr.Get(key).Series {
					out = append(out, s.Unmarshal[int64]()...)
				}
				return out
			}
			// check checks that the clock holds the stamps at the seconds of want, and
			// the data channel holds the samples of want.
			check := func(ctx SpecContext, when string, want []int64) {
				GinkgoHelper()
				stamps := make([]int64, len(want))
				for i, s := range want {
					stamps[i] = int64(telem.TimeStamp(s) * telem.SecondTS)
				}
				Expect(read(ctx, idx)).To(Equal(stamps), "the stamps %s", when)
				Expect(read(ctx, data)).To(Equal(want), "the samples %s", when)
			}
			// commit commits w, checks that the commit ends past the stamp at second
			// last, and closes w.
			commit := func(ctx SpecContext, w *cesium.Writer, last int64) {
				GinkgoHelper()
				Expect(MustSucceed2(w.Commit(ctx, nil))).
					To(Equal(telem.TimeStamp(last)*telem.SecondTS + 1))
				Expect(w.Close()).To(Succeed())
			}

			DescribeTable(
				"Should store each stamp and sample of the stored holders once, at "+
					"the commit of another holder or at CommitHeld of the clock",
				func(ctx SpecContext, steps []heldStep, want []int64) {
					a := open(ctx, 10, false)
					writers := map[string]*cesium.Writer{"a": a}
					last := map[string]int64{}
					for _, st := range steps {
						if st.stamp == 0 {
							commit(ctx, writers[st.holder], last[st.holder])
							delete(writers, st.holder)
							continue
						}
						w, ok := writers[st.holder]
						if !ok {
							w = open(ctx, st.stamp, st.holder == "u")
							writers[st.holder] = w
						}
						write(ctx, w, st.stamp)
						last[st.holder] = st.stamp
					}
					Expect(a.CommitHeld(ctx, []cesium.ChannelKey{idx, data})).
						To(Succeed())
					check(ctx, "at CommitHeld", want)
					Expect(a.Close()).To(Succeed())
					check(ctx, "after Close", want)
				},
				Entry(
					"when another holder's commit stored part of the stamps of the clock",
					[]heldStep{{"a", 10}, {"b", 11}, {"b", 0}, {"a", 12}},
					[]int64{10, 11, 12},
				),
				Entry(
					"when another holder's commit stored all of the stamps of the clock",
					[]heldStep{{"a", 10}, {"a", 11}, {"b", 12}, {"b", 0}},
					[]int64{10, 11, 12},
				),
				Entry(
					"when two other holders commit in turn after the stamps of the clock",
					[]heldStep{{"a", 10}, {"b", 11}, {"b", 0}, {"c", 12}, {"c", 0}},
					[]int64{10, 11, 12},
				),
				Entry(
					"when two other holders commit in turn around the stamps of the "+
						"clock",
					[]heldStep{
						{"a", 10}, {"b", 11}, {"b", 0}, {"a", 12}, {"c", 13}, {"c", 0},
					},
					[]int64{10, 11, 12, 13},
				),
				Entry(
					"when an unstored holder's commit stored part of the stamps of the "+
						"clock",
					[]heldStep{{"a", 10}, {"u", 11}, {"u", 0}, {"a", 12}},
					[]int64{10, 12},
				),
				Entry(
					"when an unstored holder's commit stored all of the stamps of the "+
						"clock",
					[]heldStep{{"a", 10}, {"a", 11}, {"u", 12}, {"u", 0}},
					[]int64{10, 11},
				),
				Entry(
					"when a stored holder and then an unstored holder commit in turn "+
						"around the stamps of the clock",
					[]heldStep{
						{"a", 10}, {"b", 11}, {"b", 0}, {"a", 12}, {"u", 13}, {"u", 0},
					},
					[]int64{10, 11, 12},
				),
			)

			DescribeTable(
				"Should keep at Close the samples of a data channel that a commit "+
					"skipped, once a commit stored their stamps",
				func(ctx SpecContext, holder string, want []int64) {
					a := open(ctx, 10, false)
					write(ctx, a, 10)
					end, skipped := MustSucceed2(a.Commit(
						ctx,
						func(k cesium.ChannelKey) bool { return k == data },
					))
					Expect(skipped).To(BeTrue())
					Expect(end).To(BeZero())
					write(ctx, a, 11)
					if holder != "" {
						w := open(ctx, 12, holder == "u")
						write(ctx, w, 12)
						commit(ctx, w, 12)
					}
					Expect(a.CommitHeld(ctx, []cesium.ChannelKey{data})).To(Succeed())
					check(ctx, "at CommitHeld", want)
					Expect(a.Close()).To(Succeed())
					check(ctx, "after Close", want)
				},
				Entry("when no other holder commits", "", []int64{10}),
				Entry(
					"when a stored holder commits after the clock",
					"b",
					[]int64{10, 11, 12},
				),
				Entry(
					"when an unstored holder commits after the clock",
					"u",
					[]int64{10, 11},
				),
			)
		})
	}
})
