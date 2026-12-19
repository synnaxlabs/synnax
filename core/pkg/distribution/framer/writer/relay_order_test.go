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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("The relay of an auto commit session", func() {
	var (
		r         *testRelay
		db        *testDB
		idx, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		r = newTestRelay(10_000)
		db = mustOpenRelayDB(ctx, true, r)
		idx, data = db.createIndexed(ctx, telem.Int64T)
	})
	// open opens a session of name in mode on keys from 10 seconds, which auto commits.
	open := func(
		ctx context.Context,
		name string,
		mode writer.Mode,
		keys ...cesium.ChannelKey,
	) *writer.Writer {
		GinkgoHelper()
		chs := make(channel.Keys, len(keys))
		for i, k := range keys {
			chs[i] = channel.Key(k)
		}
		return MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: name, Name: name},
			Keys:                     chs,
			Start:                    10 * telem.SecondTS,
			Mode:                     mode,
			Authorities:              []control.Authority{control.AuthorityAbsolute},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Hour,
			Sync:                     new(true),
		}))
	}
	clockAt := func(seconds ...telem.TimeStamp) frame.Frame {
		return frame.NewUnary(channel.Key(idx), telem.NewSeriesSecondsTSV(seconds...))
	}
	values := func(key cesium.ChannelKey, v ...int64) frame.Frame {
		return frame.NewUnary(channel.Key(key), telem.NewSeriesV(v...))
	}
	// stamps returns the bytes of the stamps of the clock that reads can see.
	stamps := func(ctx context.Context) []byte {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).Get(idx).Data()
	}
	secondsAt := func(seconds ...telem.TimeStamp) []byte {
		return telem.NewSeriesSecondsTSV(seconds...).Data
	}
	// next returns the next frame that a session relays.
	next := func(ctx SpecContext) frame.Frame {
		GinkgoHelper()
		var res relay.Response
		Eventually(ctx, db.writes.Outlet()).Should(Receive(&res))
		return res.Frame
	}

	DescribeTable("Should relay its stamps before another session can write data on "+
		"them", func(ctx SpecContext, mode writer.Mode) {
		clock := open(ctx, "clock", writer.ModePersistStream, idx)
		Expect(clock.Write(clockAt(10))).To(BeTrue())
		Expect(next(ctx).Get(channel.Key(idx)).Series).
			To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(10))))
		d := open(ctx, "data", mode, data)
		var (
			visible []byte
			wrote   bool
		)
		r.onSend(func() {
			defer GinkgoRecover()
			visible = stamps(ctx)
			wrote = MustSucceed(d.Write(values(data, 1, 2, 3)))
		})
		Expect(clock.Write(clockAt(11, 12))).To(BeTrue())
		Expect(wrote).To(BeTrue())
		Expect(visible).To(Equal(secondsAt(10)))
		repeat := next(ctx)
		Expect(repeat.Get(channel.Key(data)).Data()).
			To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
		Expect(repeat.Get(channel.Key(idx)).Series).
			To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(10))))
		Expect(next(ctx).Get(channel.Key(idx)).Series).
			To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(11, 12))))
		Expect(stamps(ctx)).To(Equal(secondsAt(10, 11, 12)))
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	},
		Entry("with the data on an own writer", writer.ModeStreamOnly),
		Entry("with two sessions on shared writers", writer.ModePersistStream),
	)

	It("Should relay the stamps of a clock that a session of data takes before it "+
		"commits them", func(ctx SpecContext) {
		clock := open(ctx, "clock", writer.ModePersistStream, idx)
		Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
		Expect(clock.Close()).To(Succeed())
		d := open(ctx, "data", writer.ModePersistStream, data)
		Expect(d.Write(values(data, 1, 2, 3))).To(BeTrue())
		var visible []byte
		r.onSend(func() {
			defer GinkgoRecover()
			visible = stamps(ctx)
		})
		Expect(d.Write(frame.NewMulti(
			[]channel.Key{channel.Key(idx), channel.Key(data)},
			[]telem.Series{telem.NewSeriesSecondsTSV(20), telem.NewSeriesV[int64](4)},
		))).To(BeTrue())
		Expect(visible).To(Equal(secondsAt(10, 11, 12)))
		Expect(stamps(ctx)).To(Equal(secondsAt(10, 11, 12, 20)))
		Expect(d.Close()).To(Succeed())
	})
})
