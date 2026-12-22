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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Break: the next writer of a clock after a close", func() {
	var (
		db        *testDB
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, xfs.NewMem())
		idx, data = db.createIndexed(ctx, telem.Int64T)
		keys = []cesium.ChannelKey{idx, data}
	})
	fr := func(stamps ...int64) cesium.Frame {
		ts := make([]telem.TimeStamp, len(stamps))
		for i, s := range stamps {
			ts[i] = telem.TimeStamp(s) * telem.SecondTS
		}
		return telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(ts),
			telem.NewSeries(stamps),
		})
	}
	open := func(
		ctx SpecContext,
		name string,
		start int64,
		auth control.Authority,
		mode writer.Mode,
	) *storageWriter {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: name, Name: name},
			Channels:       keys,
			Start:          telem.TimeStamp(start) * telem.SecondTS,
			Authorities:    []control.Authority{auth},
			Mode:           mode,
		}))
	}
	stored := func(ctx SpecContext) []telem.TimeStamp {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).Get(idx).Series
		out := make([]telem.TimeStamp, 0, len(series))
		for _, s := range series {
			out = append(out, s.Unmarshal[telem.TimeStamp]()...)
		}
		return out
	}

	It("Should let a persisted writer take the clock and store only its samples "+
		"after a stream-only writer wrote stamps that do not rise", func(
		ctx SpecContext,
	) {
		streamOnly := open(
			ctx, "stream", 10, control.AuthorityAbsolute, writer.ModeStreamOnly,
		)
		persisted := open(
			ctx, "persist", 10, control.AuthorityAbsolute-1, writer.ModePersistStream,
		)
		DeferCleanup(func() { Expect(persisted.Close()).To(Succeed()) })
		streamed := MustSucceed(streamOnly.Write(ctx, fr(30, 5)))
		Expect(streamed.Get(idx).Series[0].Unmarshal[telem.TimeStamp]()).
			To(Equal([]telem.TimeStamp{30 * telem.SecondTS, 5 * telem.SecondTS}))
		MustSucceed(streamOnly.Write(ctx, fr(4)))
		MustSucceed(streamOnly.Commit(ctx))
		Expect(streamOnly.Close()).To(Succeed())
		MustSucceed(persisted.Write(ctx, fr(10, 11, 12)))
		MustSucceed(persisted.Commit(ctx))
		Expect(stored(ctx)).To(Equal([]telem.TimeStamp{
			10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
		}))
	})

	It("Should let the next leader of a clock store its samples once the holder "+
		"whose commit failed over stored data closes", func(ctx SpecContext) {
		backfill := MustSucceed(db.DB.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Types: cesiumtestutil.Types(
				cesiumtestutil.Channel{
					Key:      idx,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesiumtestutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			),
			Start: 19 * telem.SecondTS,
		}))
		MustSucceed2(backfill.Write(ctx, fr(19, 20, 21), nil))
		MustSucceed2(backfill.Commit(ctx, nil))
		Expect(backfill.Close(ctx)).To(Succeed())
		first := open(
			ctx,
			"first",
			10,
			control.AuthorityAbsolute,
			writer.ModePersistStream,
		)
		failing := open(
			ctx, "failing", 20, control.AuthorityAbsolute-1, writer.ModePersistStream,
		)
		third := open(
			ctx, "third", 22, control.AuthorityAbsolute-2, writer.ModePersistStream,
		)
		DeferCleanup(func() { Expect(third.Close()).To(Succeed()) })
		Expect(first.Close()).To(Succeed())
		overlap := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("its stored data from")),
		)
		MustSucceed(failing.Write(ctx, fr(20)))
		Expect(failing.Commit(ctx)).Error().To(overlap)
		Expect(failing.Close()).To(overlap)
		MustSucceed(third.Write(ctx, fr(22, 23)))
		MustSucceed(third.Commit(ctx))
		Expect(stored(ctx)).To(Equal([]telem.TimeStamp{
			19 * telem.SecondTS, 20 * telem.SecondTS, 21 * telem.SecondTS,
			22 * telem.SecondTS, 23 * telem.SecondTS,
		}))
	})
})
