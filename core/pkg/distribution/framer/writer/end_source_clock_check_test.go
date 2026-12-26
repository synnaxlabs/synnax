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
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the end of the clock of a source", func() {
	DescribeTable("Should end nothing, and return whether the session that takes its "+
		"time from the source controls its channel",
		func(ctx SpecContext, lacks bool) {
			var leased atomic.Uint32
			db := openTestDB(ctx, fs.NewMem(), cesium.WithClockKeys(
				func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
					keys := make([]cesium.ChannelKey, n)
					for i := range keys {
						keys[i] = uint32(channel.NewKey(
							1,
							channel.LocalKey(1_000_000+leased.Add(1)),
						))
					}
					return keys, nil
				},
			))
			db.SetRecordedClocks(nil)
			src := channel.Key(GenerateChannelKey())
			data := channel.Key(GenerateChannelKey())
			for _, key := range []channel.Key{src, data} {
				Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
					Key:      uint32(key),
					DataType: telem.Int64T,
				})).To(Succeed())
			}
			open := func(
				name string,
				auth control.Authority,
				cfg writer.Config,
			) *writer.Writer {
				GinkgoHelper()
				cfg.ControlSubject = control.Subject{Key: name, Name: name}
				cfg.Authorities = []control.Authority{auth}
				cfg.Start = 10 * telem.SecondTS
				cfg.EnableAutoCommit = new(true)
				cfg.Sync = new(true)
				return MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
			}
			source := open("source", 100, writer.Config{Keys: channel.Keys{src}})
			clock := source.Clocks()[src]
			stamp := func(at ...telem.TimeStamp) {
				GinkgoHelper()
				Expect(source.Write(frame.NewMulti(
					channel.Keys{clock, src},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(at...),
						telem.NewSeries(make([]int64, len(at))),
					},
				))).To(BeTrue())
			}
			stamp(10, 11)
			w := open("follower", 100, writer.Config{
				Keys:   channel.Keys{data},
				TimeOf: src,
			})
			write := func(at []telem.TimeStamp, values ...int64) {
				GinkgoHelper()
				Expect(w.Write(timedFrame(
					w, at, channel.Keys{data}, telem.NewSeriesV(values...),
				))).To(BeTrue())
			}
			write([]telem.TimeStamp{10, 11}, 1, 2)
			var holder *writer.Writer
			if lacks {
				holder = open("holder", 200, writer.Config{
					Keys: channel.Keys{data},
					Mode: writer.ModeStreamOnly,
				})
			}
			Expect(w.EndDomain(channel.Keys{clock})).To(Equal(!lacks))
			if lacks {
				Expect(holder.Close()).To(Succeed())
			}
			stamp(12)
			write([]telem.TimeStamp{12}, 3)
			Expect(w.Close()).To(Succeed())
			Expect(source.Close()).To(Succeed())
			fr := MustSucceed(db.Read(
				ctx,
				telem.TimeRangeMax,
				uint32(src),
				uint32(data),
			))
			for _, key := range []channel.Key{src, data} {
				series := fr.Get(uint32(key)).Series
				Expect(series).ToNot(BeEmpty())
				for _, s := range series {
					Expect(s.Alignment.DomainIndex()).
						To(Equal(series[0].Alignment.DomainIndex()))
				}
			}
			for i := range 3 {
				second := telem.NewRangeSeconds(10+i, 11+i)
				got := MustSucceed(db.Read(ctx, second, uint32(data))).Get(uint32(data))
				Expect(DataOf(got)).
					To(Equal(telem.NewSeriesV(int64(i+1)).Data), "second %d", 10+i)
			}
		},
		Entry("when it does", false),
		Entry("when another session does", true),
	)
})
