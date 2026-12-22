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
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// iterStep is one call of a read plan and the name it is reported under.
type iterStep struct {
	name string
	call func(i *cesium.Iterator) bool
}

var _ = Describe("Check: Valid and Error between the calls of a read", func() {
	for fsName, makeFS := range FileSystems {
		Context("FS: "+fsName, func() {
			DescribeTable(
				"Should leave each later call and each frame as a read with no Valid "+
					"or Error gives them",
				func(ctx SpecContext, timed bool, opts ...cesium.Option) {
					db := mustOpenDBOnFS(ctx, makeFS(), opts...)
					idx, a, b := GenerateChannelKey(), GenerateChannelKey(),
						GenerateChannelKey()
					types := testutil.Types(
						testutil.Channel{
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						testutil.Channel{Key: a, Index: idx, DataType: telem.Int64T},
						testutil.Channel{Key: b, Index: idx, DataType: telem.Int64T},
					)
					keys := []cesium.ChannelKey{idx, a, b}
					for _, start := range []int{10, 20} {
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: keys,
							Clock:    idx,
							Start:    telem.TimeStamp(start) * telem.SecondTS,
							Types:    types,
						}))
						for k := range 2 {
							s := int64(start + 3*k)
							MustSucceed2(w.Write(ctx, telem.MultiFrame(
								keys,
								[]telem.Series{
									telem.NewSeriesSecondsTSV(
										telem.TimeStamp(s),
										telem.TimeStamp(s+1),
										telem.TimeStamp(s+2),
									),
									telem.NewSeriesV(s, s+1, s+2),
									telem.NewSeriesV(-s, -s-1, -s-2),
								},
							), nil))
							MustSucceed2(w.Commit(ctx, nil))
						}
						Expect(w.Close(ctx)).To(Succeed())
					}
					config := cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: keys,
					}
					if timed {
						config.Channels = []cesium.ChannelKey{a, b}
						config.Timed = []cesium.ChannelKey{a, b}
					}
					second := func(s int) telem.TimeStamp {
						return telem.TimeStamp(s) * telem.SecondTS
					}
					plan := []iterStep{
						{
							"SeekFirst",
							func(i *cesium.Iterator) bool { return i.SeekFirst(ctx) },
						},
						{"Next 2s", func(i *cesium.Iterator) bool {
							return i.Next(ctx, 2*telem.Second)
						}},
						{"Next 3s", func(i *cesium.Iterator) bool {
							return i.Next(ctx, 3*telem.Second)
						}},
						{"Prev 2s", func(i *cesium.Iterator) bool {
							return i.Prev(ctx, 2*telem.Second)
						}},
						{"SeekLE 21s", func(i *cesium.Iterator) bool {
							return i.SeekLE(ctx, second(21))
						}},
						{"Next auto", func(i *cesium.Iterator) bool {
							return i.Next(ctx, cesium.AutoSpan)
						}},
						{"Next 10s", func(i *cesium.Iterator) bool {
							return i.Next(ctx, 10*telem.Second)
						}},
						{"SeekGE 100s", func(i *cesium.Iterator) bool {
							return i.SeekGE(ctx, second(100))
						}},
						{"Next after a failed seek", func(i *cesium.Iterator) bool {
							return i.Next(ctx, 5*telem.Second)
						}},
						{"SetBounds 12s to 24s", func(i *cesium.Iterator) bool {
							i.SetBounds(second(12).Range(second(24)))
							return true
						}},
						{"Next after SetBounds", func(i *cesium.Iterator) bool {
							return i.Next(ctx, 5*telem.Second)
						}},
						{"SeekFirst in bounds", func(i *cesium.Iterator) bool {
							return i.SeekFirst(ctx)
						}},
						{"Next 4s in bounds", func(i *cesium.Iterator) bool {
							return i.Next(ctx, 4*telem.Second)
						}},
						{"SeekLast in bounds", func(i *cesium.Iterator) bool {
							return i.SeekLast(ctx)
						}},
						{"Prev auto in bounds", func(i *cesium.Iterator) bool {
							return i.Prev(ctx, cesium.AutoSpan)
						}},
						{"Prev 100s in bounds", func(i *cesium.Iterator) bool {
							return i.Prev(ctx, 100*telem.Second)
						}},
					}
					snap := func(fr cesium.Frame) []string {
						ks := slices.Clone(fr.KeysSlice())
						slices.Sort(ks)
						ks = slices.Compact(ks)
						out := make([]string, 0, len(ks))
						for _, k := range ks {
							for _, s := range fr.Get(k).Series {
								out = append(out, fmt.Sprintf(
									"%d %v %v %d",
									k,
									s.Alignment,
									s.TimeRange,
									s.Len(),
								))
							}
						}
						return out
					}
					type result struct {
						ok    bool
						frame []string
						valid bool
						err   error
					}
					run := func(probe bool) []result {
						GinkgoHelper()
						i := MustOpen(db.OpenIterator(config))
						results := make([]result, 0, len(plan))
						for _, st := range plan {
							r := result{ok: st.call(i)}
							r.frame = snap(i.Value())
							if probe {
								r.valid, r.err = i.Valid(), i.Error()
								Expect(i.Valid()).To(Equal(r.valid), st.name)
								Expect(snap(i.Value())).To(
									Equal(r.frame),
									"the frame after Valid and Error at %s",
									st.name,
								)
							}
							results = append(results, r)
						}
						Expect(i.Close()).To(Succeed())
						Expect(i.Valid()).To(BeFalse())
						Expect(i.Error()).To(MatchError(cesium.ErrIteratorClosed))
						return results
					}
					plain, probed := run(false), run(true)
					for n, st := range plan {
						Expect(probed[n].ok).To(Equal(plain[n].ok), st.name)
						Expect(probed[n].frame).To(Equal(plain[n].frame), st.name)
						Expect(probed[n].err).ToNot(HaveOccurred(), st.name)
					}
					for _, n := range []int{7, 9} {
						Expect(probed[n].valid).To(BeFalse(), plan[n].name)
						Expect(probed[n].frame).To(BeEmpty(), plan[n].name)
					}
					Expect(probed[7].ok).To(BeFalse())
					Expect(probed[1].frame).ToNot(BeEmpty())
					Expect(probed[1].valid).To(BeTrue())
				},
				Entry("on the old layout", false),
				Entry("on the old layout, with timed channels", true),
				Entry("on the pointer log", false, cesium.WithPointerLog()),
				Entry(
					"on the pointer log, with timed channels",
					true,
					cesium.WithPointerLog(),
				),
			)
		})
	}
})
