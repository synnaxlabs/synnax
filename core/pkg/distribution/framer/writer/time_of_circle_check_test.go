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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the time of two channels that time each other", func() {
	var (
		db   *testDB
		a, b cesium.ChannelKey
	)
	open := func(
		ctx SpecContext,
		name string,
		auth control.Authority,
		key cesium.ChannelKey,
		start int64,
		change func(*writer.Config),
	) *writer.Writer {
		GinkgoHelper()
		cfg := controlConfig(name, auth, channel.Key(key))
		cfg.EnableAutoCommit = new(true)
		cfg.Start = telem.TimeStamp(start) * telem.SecondTS
		if change != nil {
			change(&cfg)
		}
		return MustSucceed(db.svc.Open(ctx, cfg))
	}
	timeOf := func(source cesium.ChannelKey) func(*writer.Config) {
		return func(cfg *writer.Config) { cfg.TimeOf = channel.Key(source) }
	}
	// fill stores a sample of key at each of seconds.
	fill := func(ctx SpecContext, key cesium.ChannelKey, seconds ...telem.TimeStamp) {
		GinkgoHelper()
		w := open(ctx, "fill", 200, key, int64(seconds[0]), nil)
		keys := channel.Keys{channel.Key(key)}
		for _, s := range seconds {
			Expect(w.Write(timedFrame(
				w, []telem.TimeStamp{s}, keys, telem.NewSeriesV(int64(s)),
			))).To(BeTrue())
		}
		Expect(w.Close()).To(Succeed())
	}
	value := func(key cesium.ChannelKey, v int64) frame.Frame {
		return frame.NewUnary(channel.Key(key), telem.NewSeriesV(v))
	}
	// within expects call to return a value that match accepts, and not to hang.
	within := func(ctx SpecContext, call func() error, match types.GomegaMatcher) {
		GinkgoHelper()
		done := make(chan error, 1)
		go func() { done <- call() }()
		Eventually(ctx, done).WithTimeout(10 * time.Second).Should(Receive(match))
	}
	BeforeEach(func(ctx SpecContext) {
		db = openTestDB(ctx, fs.NewMem())
		a, b = db.createStored(ctx, telem.Int64T), db.createStored(ctx, telem.Int64T)
		fill(ctx, a, 10, 20)
		fill(ctx, b, 50, 60)
	})

	It("Should not hang a third writer that only streams", func(ctx SpecContext) {
		later := open(ctx, "later", 200, a, 50, timeOf(b))
		Expect(later.Write(value(a, 50))).To(BeTrue())
		earlier := open(ctx, "earlier", 200, b, 10, timeOf(a))
		Expect(earlier.Write(value(b, 10))).To(BeTrue())
		live := open(ctx, "live", 250, a, 70, func(cfg *writer.Config) {
			cfg.Mode = writer.ModeStreamOnly
		})
		within(ctx, func() error {
			_, err := live.Write(timedFrame(
				live,
				[]telem.TimeStamp{70},
				channel.Keys{channel.Key(a)},
				telem.NewSeriesV(int64(70)),
			))
			return err
		}, Succeed())
		Expect(live.Close()).To(Succeed())
		Expect(earlier.Close()).To(Succeed())
		Expect(later.Close()).To(Succeed())
	})

	It("Should not hang the close of a writer with a value that waits", func(
		ctx SpecContext,
	) {
		later := open(ctx, "later", 200, a, 50, timeOf(b))
		for _, v := range []int64{50, 60, 70} {
			Expect(later.Write(value(a, v))).To(BeTrue())
		}
		earlier := open(ctx, "earlier", 200, b, 10, timeOf(a))
		Expect(earlier.Write(value(b, 10))).To(BeTrue())
		within(ctx, later.Close, MatchError(cesium.ErrSamplesDropped))
		Expect(earlier.Close()).To(Succeed())
	})
})
