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
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Clocks of many channels", func() {
	const dataCount = 12
	var (
		db *testDB
		// clockA is an index and dataCount data channels of it, the index first.
		clockA channel.Keys
		// clockB is an index and one data channel of it.
		clockB channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, fs.NewMem())
		newClock := func(data int) channel.Keys {
			idx := channel.Key(GenerateChannelKey())
			Expect(db.CreateChannel(ctx, indexChannel(idx))).To(Succeed())
			keys := channel.Keys{idx}
			for range data {
				key := channel.Key(GenerateChannelKey())
				Expect(db.CreateChannel(ctx, dataChannel(key, idx))).To(Succeed())
				keys = append(keys, key)
			}
			return keys
		}
		clockA, clockB = newClock(dataCount), newClock(1)
	})
	open := func(
		ctx SpecContext,
		name string,
		keys channel.Keys,
		auth control.Authority,
	) *writer.Writer {
		GinkgoHelper()
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject:   control.Subject{Key: name, Name: name},
			Keys:             keys,
			Start:            10 * telem.SecondTS,
			Authorities:      []control.Authority{auth},
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		return w
	}
	// frameOf returns a frame with the stamp s on the index of each clock and the value
	// s on each of its data channels.
	frameOf := func(s telem.TimeStamp, clocks ...channel.Keys) frame.Frame {
		var (
			keys   channel.Keys
			series []telem.Series
		)
		for _, c := range clocks {
			keys = append(keys, c...)
			series = append(series, telem.NewSeriesSecondsTSV(s))
			for range c[1:] {
				series = append(series, telem.NewSeriesV(int64(s)))
			}
		}
		return frame.NewMulti(keys, series)
	}
	// stored returns the number of samples that a read of key finds.
	stored := func(ctx SpecContext, key channel.Key) int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(key)))
		return fr.Get(uint32(key)).Len()
	}
	commit := func(w *writer.Writer) bool {
		GinkgoHelper()
		_, authorized := MustSucceed2(w.Commit())
		return authorized
	}

	It("Should commit a write that holds each channel of a large clock", func(
		ctx SpecContext,
	) {
		w := open(ctx, "w", append(clockA, clockB...), control.AuthorityAbsolute)
		Expect(w.Write(frameOf(10, clockA, clockB))).To(BeTrue())
		Expect(commit(w)).To(BeTrue())
		for _, key := range append(clockA, clockB...) {
			Expect(stored(ctx, key)).To(Equal(int64(1)))
		}
	})

	It("Should commit a write that holds the channels of a large clock last and in "+
		"reverse", func(ctx SpecContext) {
		w := open(ctx, "w", append(clockA, clockB...), control.AuthorityAbsolute)
		fr := frameOf(10, clockA)
		keys := slices.Clone(fr.KeysSlice())
		series := slices.Clone(fr.SeriesSlice())
		slices.Reverse(keys)
		slices.Reverse(series)
		b := frameOf(10, clockB)
		fr = frame.NewMulti(
			append(b.KeysSlice(), keys...),
			append(b.SeriesSlice(), series...),
		)
		Expect(w.Write(fr)).To(BeTrue())
		Expect(commit(w)).To(BeTrue())
		for _, key := range append(clockA, clockB...) {
			Expect(stored(ctx, key)).To(Equal(int64(1)))
		}
	})

	It("Should commit a write that holds no channel of a large clock", func(
		ctx SpecContext,
	) {
		w := open(ctx, "w", append(clockA, clockB...), control.AuthorityAbsolute)
		Expect(w.Write(frameOf(10, clockB))).To(BeTrue())
		Expect(commit(w)).To(BeTrue())
		Expect(stored(ctx, clockB[1])).To(Equal(int64(1)))
		for _, key := range clockA {
			Expect(stored(ctx, key)).To(BeZero())
		}
	})

	It("Should accept an empty write to a large clock", func(ctx SpecContext) {
		w := open(ctx, "w", clockA, control.AuthorityAbsolute)
		Expect(w.Write(frame.Frame{})).To(BeTrue())
		Expect(commit(w)).To(BeTrue())
		for _, key := range clockA {
			Expect(stored(ctx, key)).To(BeZero())
		}
	})

	It("Should refuse a write of a large clock that another session controls", func(
		ctx SpecContext,
	) {
		holder := open(ctx, "holder", clockA, 200)
		low := open(ctx, "low", clockA, 100)
		Expect(low.Write(frameOf(10, clockA))).To(BeFalse())
		Expect(holder.Write(frameOf(11, clockA))).To(BeTrue())
		Expect(commit(holder)).To(BeTrue())
		for _, key := range clockA {
			Expect(stored(ctx, key)).To(Equal(int64(1)))
		}
	})

	It("Should write each channel of a large clock except the one that another "+
		"session controls", func(ctx SpecContext) {
		last := clockA[len(clockA)-1]
		auths := make([]control.Authority, len(clockA))
		for i := range auths {
			auths[i] = 50
		}
		auths[len(auths)-1] = 200
		holder := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject: control.Subject{Key: "holder", Name: "holder"},
			Keys:           clockA,
			Start:          10 * telem.SecondTS,
			Authorities:    auths,
		}))
		low := open(ctx, "low", clockA, 100)
		Expect(low.Write(frameOf(10, clockA))).To(BeFalse())
		commit(low)
		Expect(holder.Close()).To(Succeed())
		for _, key := range clockA[:len(clockA)-1] {
			Expect(stored(ctx, key)).To(Equal(int64(1)))
		}
		Expect(stored(ctx, last)).To(BeZero())
	})
})
