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
	"math/rand/v2"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a delete at the ends of samples that a writer did not sync",
	func() {
		var (
			fs             xfs.FS
			db             *cesium.DB
			stop           func()
			idx, data, str cesium.ChannelKey
			keys           []cesium.ChannelKey
			types          map[cesium.ChannelKey]telem.DataType
		)
		// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
		BeforeEach(func() { DeferCleanup(func() { fs, db, stop = nil, nil, nil }) })
		open := func(ctx context.Context) {
			GinkgoHelper()
			db = MustOpenContext(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithRandom(rand.NewPCG(1, 2)),
			))
			stop = StartRun(db.Run)
		}
		BeforeEach(func(ctx SpecContext) {
			fs = xfs.NewMem()
			open(ctx)
			idx, data = GenerateChannelKey(), GenerateChannelKey()
			str = GenerateChannelKey()
			keys = []cesium.ChannelKey{idx, data, str}
			types = testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
				testutil.Channel{Key: str, Index: idx, DataType: telem.StringT},
			)
		})
		// text is the string of the sample at second n, whose length changes with n.
		text := func(n int64) string {
			return strings.Repeat("s", int(n%4)) + strconv.FormatInt(n, 10)
		}
		// frame holds the samples at seconds, each with its second as its value in data
		// and its text in str.
		frame := func(seconds ...telem.TimeStamp) cesium.Frame {
			values := make([]int64, len(seconds))
			texts := make([]string, len(seconds))
			for i, s := range seconds {
				values[i], texts[i] = int64(s), text(int64(s))
			}
			return telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeries(values),
				telem.NewSeries(texts),
			})
		}
		// values returns the values of data, and fails when str does not hold the text
		// of each of them.
		values := func(ctx context.Context) []int64 {
			GinkgoHelper()
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data, str))
			vs := make([]int64, 0, fr.Get(data).Len())
			for _, s := range fr.Get(data).Series {
				vs = append(vs, s.Unmarshal[int64]()...)
			}
			want := make([]string, len(vs))
			for i, v := range vs {
				want[i] = text(v)
			}
			got := make([]string, 0, fr.Get(str).Len())
			for _, s := range fr.Get(str).Series {
				for j := range int(s.Len()) {
					got = append(got, string(s.At(j)))
				}
			}
			Expect(got).To(Equal(want))
			return vs
		}
		at := func(sec, ns telem.TimeStamp) telem.TimeStamp {
			return sec*telem.SecondTS + ns
		}

		DescribeTable("Should leave each sample that is not durable, and the newest "+
			"durable one before it when the range reaches past that, and keep the "+
			"samples it deletes out after the sync and the next Open",
			func(
				ctx SpecContext,
				synced bool,
				tr telem.TimeRange,
				left []int64,
				want []int64,
			) {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    5 * telem.SecondTS,
					Types:    types,
				}))
				MustSucceed2(w.Write(ctx, frame(5, 6), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    10 * telem.SecondTS,
					Types:    types,
				}))
				if synced {
					MustSucceed2(w.Write(ctx, frame(10), nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Sync(ctx)).To(Succeed())
					MustSucceed2(w.Write(ctx, frame(11), nil))
				} else {
					MustSucceed2(w.Write(ctx, frame(10, 11), nil))
				}
				MustSucceed2(w.Commit(ctx, nil))
				// The writer moves its claim to the new stretch, so only the samples
				// that are not durable end the range early.
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
				MustSucceed2(w.Write(ctx, frame(20, 21), nil))
				MustSucceed2(w.Commit(ctx, nil))
				remove := func() error {
					return db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{data, str},
						nil,
						tr,
					)
				}
				Expect(remove()).To(Succeed())
				Expect(values(ctx)).To(Equal(left))
				Expect(w.Sync(ctx)).To(Succeed())
				Expect(values(ctx)).To(Equal(left))
				Expect(remove()).To(Succeed())
				Expect(values(ctx)).To(Equal(want))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(values(ctx)).To(Equal(want))
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				open(ctx)
				Expect(values(ctx)).To(Equal(want))
			},
			Entry("that ends at the first sample that is not durable",
				false,
				telem.TimeRange{Start: at(5, 0), End: at(10, 0)},
				[]int64{10, 11, 20, 21},
				[]int64{10, 11, 20, 21},
			),
			Entry("that ends just after the first sample that is not durable",
				false,
				telem.TimeRange{Start: at(5, 0), End: at(10, 1)},
				[]int64{6, 10, 11, 20, 21},
				[]int64{11, 20, 21},
			),
			Entry("that starts at the last sample that is not durable",
				false,
				telem.TimeRange{Start: at(11, 0), End: at(12, 0)},
				[]int64{5, 6, 10, 11, 20, 21},
				[]int64{5, 6, 10, 20, 21},
			),
			Entry("that starts just after the last sample that is not durable",
				false,
				telem.TimeRange{Start: at(11, 1), End: at(12, 0)},
				[]int64{5, 6, 10, 11, 20, 21},
				[]int64{5, 6, 10, 11, 20, 21},
			),
			Entry("that ends just after the durable part of a pointer",
				true,
				telem.TimeRange{Start: at(5, 0), End: at(10, 1)},
				[]int64{11, 20, 21},
				[]int64{11, 20, 21},
			),
			Entry("that starts at the last sample past the durable part of a pointer",
				true,
				telem.TimeRange{Start: at(11, 0), End: at(12, 0)},
				[]int64{5, 6, 10, 11, 20, 21},
				[]int64{5, 6, 10, 20, 21},
			),
		)
	})
