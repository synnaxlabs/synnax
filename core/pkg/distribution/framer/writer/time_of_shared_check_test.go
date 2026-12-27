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
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a time_of writer behind a source that changed hands", func() {
	second := func(s ...int64) []telem.TimeStamp {
		out := make([]telem.TimeStamp, len(s))
		for i, v := range s {
			out[i] = telem.TimeStamp(v) * telem.SecondTS
		}
		return out
	}
	var (
		db            *testDB
		data, derived cesium.ChannelKey
	)
	open := func(
		ctx SpecContext,
		subject string,
		auth control.Authority,
		start int64,
		commits bool,
	) *writer.Writer {
		GinkgoHelper()
		cfg := controlConfig(subject, auth, channel.Key(data))
		if subject == "timed" {
			cfg.Keys, cfg.TimeOf = channel.Keys{channel.Key(derived)}, channel.Key(data)
		}
		cfg.Start, cfg.EnableAutoCommit = second(start)[0], new(commits)
		return MustSucceed(db.svc.Open(ctx, cfg))
	}
	// write writes the numbers of the samples from first on at times to key.
	write := func(w *writer.Writer, key cesium.ChannelKey, first int, times ...int64) {
		GinkgoHelper()
		Expect(w.Write(framesAt(w, second(times...), first, key))).To(BeTrue())
	}
	// openSource opens a DB with a source that holds 5, 10, and 30 from one writer, and
	// 20 from another one.
	openSource := func(ctx SpecContext, opts ...cesium.Option) {
		GinkgoHelper()
		db = openTestDB(ctx, xfs.NewMem(), opts...)
		data = db.createStored(ctx, telem.Int64T)
		derived = db.createStored(ctx, telem.Int64T)
		first := open(ctx, "first", 200, 5, true)
		write(first, data, 0, 5, 10)
		live := open(ctx, "live", 250, 20, true)
		write(live, data, 2, 20)
		Expect(live.Close()).To(Succeed())
		write(first, data, 3, 30)
		Expect(first.Close()).To(Succeed())
		Expect(db.stamps(ctx, data)).To(Equal(second(5, 10, 20, 30)))
		drain(db)
	}
	expectStored := func(ctx SpecContext) {
		GinkgoHelper()
		times := second(5, 10, 20, 30)
		Expect(db.values(ctx, telem.TimeRangeMax, derived)).
			To(Equal([]int64{0, 1, 2, 3}))
		Expect(db.stamps(ctx, derived)).To(Equal(times))
		Expect(liveTimes(drain(db), channel.Key(derived))).To(Equal(
			map[int64]telem.TimeStamp{
				0: times[0], 1: times[1], 2: times[2], 3: times[3],
			},
		))
	}

	It("Should store a sample of a new writer after the first one came back", func(
		ctx SpecContext,
	) {
		openSource(ctx)
		w := open(ctx, "timed", 200, 5, true)
		write(w, derived, 0, 5, 10, 20)
		Expect(w.Close()).To(Succeed())
		w = open(ctx, "timed", 200, 30, true)
		write(w, derived, 3, 30)
		Expect(w.Close()).To(Succeed())
		expectStored(ctx)
	})

	DescribeTable(
		"Should store each sample of one writer that follows the source",
		func(
			ctx SpecContext,
			opts ...cesium.Option,
		) {
			openSource(ctx, opts...)
			w := open(ctx, "timed", 200, 5, false)
			write(w, derived, 0, 5, 10)
			write(w, derived, 2, 20)
			write(w, derived, 3, 30)
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			expectStored(ctx)
		},
		Entry("in open files"),
		Entry(
			"after the samples of the first writer filled a file",
			cesium.WithFileSizeCap(16*telem.Byte),
		),
	)
})
