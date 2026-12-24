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
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer.Uncommitted", func() {
	var (
		db     *cesium.DB
		a, b   cesium.ChannelKey
		config cesium.WriterConfig
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(
			ctx, fs.NewMem(), cesium.WithClockKeys((&clockLease{}).take),
		)
		db.SetRecordedClocks(nil)
		a, b = GenerateChannelKey(), GenerateChannelKey()
		config = cesium.WriterConfig{
			Types: testutil.Types(
				testutil.Channel{Key: a, DataType: telem.Int64T},
				testutil.Channel{Key: b, DataType: telem.Int64T},
			),
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{a, b}}},
			Start:  10 * telem.SecondTS,
		}
	})
	open := func(ctx SpecContext) *cesium.Writer {
		GinkgoHelper()
		return MustOpenContext(db.OpenWriter(ctx, config))
	}
	write := func(ctx SpecContext, w *cesium.Writer, second int64) {
		GinkgoHelper()
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{w.Clocks()[0], a, b},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(telem.TimeStamp(second)),
				telem.NewSeriesV(second),
				telem.NewSeriesV(second),
			},
		), nil))
	}

	It("Should return the channels of a write until a commit stores it", func(
		ctx SpecContext,
	) {
		w := open(ctx)
		Expect(w.Uncommitted()).To(BeEmpty())
		write(ctx, w, 10)
		Expect(w.Uncommitted()).To(ConsistOf(w.Clocks()[0], a, b))
		mustCommit(ctx, w)
		Expect(w.Uncommitted()).To(BeEmpty())
	})

	It("Should return only the channel that a commit skipped", func(ctx SpecContext) {
		w := open(ctx)
		write(ctx, w, 10)
		_, skipped := MustSucceed2(w.Commit(ctx, skipping(a)))
		Expect(skipped).To(BeTrue())
		Expect(w.Uncommitted()).To(ConsistOf(a))
	})

	It("Should return each written channel of a writer that stores nothing", func(
		ctx SpecContext,
	) {
		config.Unstored = true
		w := open(ctx)
		Expect(w.Uncommitted()).To(BeEmpty())
		write(ctx, w, 10)
		mustCommit(ctx, w)
		Expect(w.Uncommitted()).To(ContainElements(a, b))
	})

	It("Should return a channel whose samples wait for a first stamp", func(
		ctx SpecContext,
	) {
		config.Groups = []cesium.Group{{Keys: []cesium.ChannelKey{a}}}
		source := MustSucceed(db.OpenWriter(ctx, config))
		config.Groups = []cesium.Group{{Keys: []cesium.ChannelKey{b}, TimeOf: a}}
		w := open(ctx)
		MustSucceed2(
			w.Write(ctx, telem.UnaryFrame(b, telem.NewSeriesV[int64](10)), nil),
		)
		Expect(w.Uncommitted()).To(ConsistOf(b))
		MustSucceed2(source.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{source.Clocks()[0], a},
			[]telem.Series{telem.NewSeriesSecondsTSV(10), telem.NewSeriesV[int64](10)},
		), nil))
		mustCommit(ctx, source)
		Expect(source.Close(ctx)).To(Succeed())
		mustCommit(ctx, w)
		Expect(w.Uncommitted()).To(BeEmpty())
	})
})
