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
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a damaged data tail whose pointer ends inside a clock pointer",
	func() {
		DescribeTable("Should cut only the data key at a take over and keep the clock",
			func(ctx SpecContext, first telem.TimeStamp, n int, shared bool) {
				var (
					mu   sync.Mutex
					errs []error
					fs   = xfs.NewMem()
				)
				db := MustOpenContext(cesium.Open(
					ctx,
					"",
					cesium.WithFS(fs),
					cesium.WithPointerLog(),
					cesium.WithLogFileSize(minLogFileSize),
					cesium.WithErrorHandler(func(err error) {
						mu.Lock()
						errs = append(errs, err)
						mu.Unlock()
					}),
				))
				StartRun(db.Run)
				sent := func() []error {
					mu.Lock()
					defer mu.Unlock()
					return slices.Clone(errs)
				}
				idx, data := GenerateChannelKey(), GenerateChannelKey()
				keys := []cesium.ChannelKey{idx, data}
				types := testutil.Types(
					testutil.Channel{
						Key:      idx,
						IsIndex:  true,
						DataType: telem.TimestampT,
					},
					testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
				)
				open := func(start telem.TimeStamp) *cesium.Writer {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
						Clock:    idx,
						Start:    start * telem.SecondTS,
						Types:    types,
					}))
				}
				frame := func(stamps []telem.TimeStamp, values ...int64) cesium.Frame {
					return telem.MultiFrame(keys, []telem.Series{
						telem.NewSeries(stamps),
						telem.NewSeries(values),
					})
				}
				stamps := make([]telem.TimeStamp, 11)
				values := make([]int64, len(stamps))
				for i := range stamps {
					stamps[i] = (first + telem.TimeStamp(i)) * telem.SecondTS
					values[i] = int64(i + 1)
				}
				// The two writes put the end of the data pointer inside one clock
				// pointer.
				w := open(first)
				MustSucceed2(w.Write(ctx, frame(stamps[:n], values[:n]...), nil))
				_, skipped := MustSucceed2(w.Write(
					ctx, frame(stamps[n:], values[n:]...),
					func(k cesium.ChannelKey) bool { return k == data },
				))
				Expect(skipped).To(BeTrue())
				Expect(
					MustSucceed2(w.Commit(ctx, nil)),
				).To(Equal(stamps[len(stamps)-1] + 1))
				Expect(w.Close(ctx)).To(Succeed())
				other := GenerateChannelKey()
				if shared {
					types[other] = telem.Int64T
					w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{
							other,
						},
						Clock: idx,
						Start: stamps[n],
						Types: types,
					}))
					MustSucceed2(
						w.Write(
							ctx,
							telem.UnaryFrame(other, telem.NewSeriesV[int64](30, 40)),
							nil,
						),
					)
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Close(ctx)).To(Succeed())
				}
				dir := MustSucceed(fs.Sub(strconv.Itoa(int(data))))
				var names []string
				for _, info := range MustSucceed(dir.List("")) {
					if strings.HasSuffix(info.Name(), ".seg") {
						names = append(names, info.Name())
					}
				}
				Expect(names).To(HaveLen(1))
				f := MustSucceed(dir.Open(names[0], os.O_RDWR))
				last := MustSucceed(f.Stat()).Size() - 1
				Expect(f.Truncate(last)).To(Succeed())
				Expect(f.Close()).To(Succeed())
				w = open(30)
				reports := sent()
				Expect(reports).To(HaveLen(1))
				Expect(reports[0]).To(MatchError(place.ErrCorrupt))
				msg := reports[0].Error()
				id := MustSucceed(
					strconv.ParseUint(strings.TrimSuffix(names[0], ".seg"), 16, 64),
				)
				Expect(msg).To(ContainSubstring(
					"sealed segment %d of channel %d, whose tail fails its check",
					id,
					data,
				))
				// No replayed Commit links the tail, so the cut keeps the clock whole.
				Expect(strings.Count(msg, "dropped the samples of key")).To(Equal(1))
				Expect(msg).To(ContainSubstring(
					"dropped the samples of key %d from %d to %d ",
					data, stamps[0], stamps[n-1]+1,
				))
				at := []telem.TimeStamp{30 * telem.SecondTS}
				MustSucceed2(w.Write(ctx, frame(at, 30), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
				want := append(slices.Clone(stamps), at...)
				got := make([]telem.TimeStamp, 0, len(want))
				for _, series := range fr.Get(idx).Series {
					got = append(got, series.Unmarshal[telem.TimeStamp]()...)
				}
				Expect(got).To(Equal(want))
				Expect(fr.Get(data).Series).To(HaveLen(1))
				Expect(fr.Get(data).Series[0]).To(MatchSeriesDataV[int64](30))
				if shared {
					for i, value := range []int64{30, 40} {
						stamp := telem.TimeStamp(3+i) * telem.SecondTS
						fr = MustSucceed(db.Read(ctx, stamp.Range(stamp+1), idx, other))
						Expect(
							fr.Get(idx).Series,
						).To(ConsistOf(MatchSeriesDataV(stamp)))
						Expect(
							fr.Get(other).Series,
						).To(ConsistOf(MatchSeriesDataV(value)))
					}
				}
			},
			Entry("with no data after the cut", telem.TimeStamp(10), 3, false),
			Entry("with another key at 3 and 4 seconds", telem.TimeStamp(1), 2, true),
		)
	})
