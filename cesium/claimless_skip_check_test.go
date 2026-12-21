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
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a write of channels that another writer holds", func() {
	It("Should not write a held channel when the skip of the write skips it only at "+
		"its first call", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		clock, data := GenerateChannelKey(), GenerateChannelKey()
		types := testutil.Types(
			testutil.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: clock, DataType: telem.Int64T},
		)
		keys := []cesium.ChannelKey{clock, data}
		frame := func(seconds ...telem.TimeStamp) cesium.Frame {
			values := make([]int64, len(seconds))
			for i, s := range seconds {
				values[i] = int64(s)
			}
			return telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeriesV(values...),
			})
		}
		holder := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    clock,
			Start:    10 * telem.SecondTS,
			Types:    types,
		}))
		MustSucceed2(holder.Write(ctx, frame(10, 11), nil))
		MustSucceed2(holder.Commit(ctx, nil))
		next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels:   keys,
			Clock:      clock,
			Start:      20 * telem.SecondTS,
			Inheriting: true,
			Types:      types,
		}))
		// Control of each channel comes back to the session after the first call of
		// skip for it.
		calls := map[cesium.ChannelKey]int{}
		skip := func(k cesium.ChannelKey) bool {
			calls[k]++
			return calls[k] == 1
		}
		written, skipped, writeErr := next.Write(ctx, frame(20, 21), skip)
		_, _, commitErr := next.Commit(ctx, nil)
		closeErr := next.Close(ctx)
		outcome := []any{
			"write: %v, skipped %v, clock samples %d, data samples %d; commit: %v; " +
				"close: %v",
			writeErr, skipped, written.Get(clock).Len(), written.Get(data).Len(),
			commitErr, closeErr,
		}
		Expect(writeErr).To(Or(
			Succeed(),
			MatchError(ContainSubstring("reaches the claim of another writer")),
		), outcome...)
		Expect(writeErr != nil || skipped).To(BeTrue(), outcome...)
		MustSucceed2(holder.Write(ctx, frame(12), nil))
		MustSucceed2(holder.Commit(ctx, nil))
		Expect(holder.Close(ctx)).To(Succeed())
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock, data))
		stamps := make([]telem.TimeStamp, 0, fr.Get(clock).Len())
		for _, s := range fr.Get(clock).Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(stamps).To(Equal([]telem.TimeStamp{
			10 * telem.SecondTS,
			11 * telem.SecondTS,
			12 * telem.SecondTS,
		}), outcome...)
	})

	It("Should write the clock that the writer claims and skip a held data channel "+
		"when the skip of the write skips it only at its first call",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
			clock, data := GenerateChannelKey(), GenerateChannelKey()
			types := testutil.Types(
				testutil.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: clock, DataType: telem.Int64T},
			)
			stamper := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{clock},
				Clock:    clock,
				Start:    10 * telem.SecondTS,
				Types:    types,
			}))
			MustSucceed2(stamper.Write(ctx, telem.UnaryFrame(
				clock,
				telem.NewSeriesSecondsTSV(10, 11, 12),
			), nil))
			MustSucceed2(stamper.Commit(ctx, nil))
			Expect(stamper.Close(ctx)).To(Succeed())
			// The holder writes the data on the stored stamps, so it claims the data
			// and not the clock.
			holder := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{data},
				Clock:    clock,
				Start:    10 * telem.SecondTS,
				Types:    types,
			}))
			MustSucceed2(holder.Write(ctx, telem.UnaryFrame(
				data,
				telem.NewSeriesV[int64](1, 2),
			), nil))
			MustSucceed2(holder.Commit(ctx, nil))
			next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels:   []cesium.ChannelKey{clock, data},
				Clock:      clock,
				Start:      20 * telem.SecondTS,
				Inheriting: true,
				Types:      types,
			}))
			// Control of the data comes back to the session after the first call of
			// skip for it.
			dataCalls := 0
			skip := func(k cesium.ChannelKey) bool {
				if k != data {
					return false
				}
				dataCalls++
				return dataCalls == 1
			}
			written, skipped, writeErr := next.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{clock, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(20, 21),
					telem.NewSeriesV[int64](3, 4),
				},
			), skip)
			_, _, commitErr := next.Commit(ctx, nil)
			closeErr := next.Close(ctx)
			outcome := []any{
				"write: %v, skipped %v, clock samples %d, data samples %d; commit: %v; " +
					"close: %v",
				writeErr,
				skipped,
				written.Get(clock).Len(),
				written.Get(data).Len(),
				commitErr,
				closeErr,
			}
			Expect(writeErr).ToNot(HaveOccurred(), outcome...)
			Expect(skipped).To(BeTrue(), outcome...)
			Expect(written.Get(clock).Len()).To(BeEquivalentTo(2), outcome...)
			Expect(written.Get(data).Len()).To(BeZero(), outcome...)
			Expect(commitErr).ToNot(HaveOccurred(), outcome...)
			Expect(closeErr).ToNot(HaveOccurred(), outcome...)
			Expect(holder.Close(ctx)).To(Succeed())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock, data))
			stamps := make([]telem.TimeStamp, 0, fr.Get(clock).Len())
			for _, s := range fr.Get(clock).Series {
				stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
			}
			values := make([]int64, 0, fr.Get(data).Len())
			for _, s := range fr.Get(data).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			Expect(stamps).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS,
				11 * telem.SecondTS,
				12 * telem.SecondTS,
				20 * telem.SecondTS,
				21 * telem.SecondTS,
			}))
			Expect(values).To(Equal([]int64{1, 2}))
		})
})
