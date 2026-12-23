// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metrics_test

import (
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/metrics"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Metrics of v0.62", func() {
	var (
		cfg    metrics.ServiceConfig
		ticks  chan time.Time
		names  []string
		idx    channel.Channel
		stored []channel.Channel
	)
	// v0.62 creates an index channel, and each metric on it.
	BeforeEach(func(ctx SpecContext) {
		cfg = openConfig(ctx)
		ticks = make(chan time.Time)
		cfg.NewTicker = func(time.Duration) (<-chan time.Time, func()) {
			return ticks, func() {}
		}
		names = getNames(cfg.HostKey)
		folder := MustSucceed(
			cfg.Group.CreateOrRetrieve(ctx, "Metrics", resource.TypeChannel),
		)
		idx = channel.Channel{
			Name:     "sy_node_1_metrics_time",
			DataType: telem.TimestampT,
			IsIndex:  true,
			Group:    &folder.Key,
		}
		stored = nil
		Expect(cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := cfg.Channel.NewWriter(tx)
			if err := w.Create(ctx, &idx); err != nil {
				return err
			}
			for _, name := range []string{names[0], names[1], names[3], names[4]} {
				stored = append(stored, channel.Channel{
					Name:       name,
					DataType:   telem.Float32T,
					LocalIndex: idx.LocalKey,
					Group:      &folder.Key,
				})
			}
			return w.CreateMany(ctx, &stored)
		})).To(Succeed())
	})
	// collect opens the service, and records count samples of each metric.
	collect := func(ctx SpecContext, count int) {
		GinkgoHelper()
		svc := MustSucceed(metrics.OpenService(ctx, cfg))
		errs := make(chan error, 1)
		go func() { errs <- svc.Run(ctx) }()
		for range count {
			ticks <- time.Time{}
		}
		Expect(svc.Close()).To(Succeed())
		Eventually(errs).Should(Receive(BeNil()))
	}
	// read returns the stored samples of key.
	read := func(ctx SpecContext, key channel.Key) telem.MultiSeries {
		GinkgoHelper()
		k := uint32(key)
		return MustSucceed(cfg.Storage.TS.Read(ctx, telem.TimeRangeMax, k)).Get(k)
	}
	// clocks returns the clock of each stored sample of key.
	clocks := func(ctx SpecContext, key channel.Key) []uint32 {
		GinkgoHelper()
		var out []uint32
		for _, s := range read(ctx, key).Series {
			for range s.Len() {
				out = append(out, s.Clock)
			}
		}
		return out
	}

	It("Should go on with each stored metric, and keep its samples of v0.62 at their "+
		"times", func(ctx SpecContext) {
		on, metric := uint32(idx.Key()), uint32(stored[0].Key())
		w := MustSucceed(cfg.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{on, metric},
			Clock:    on,
			Start:    telem.SecondTS,
			Types: map[cesium.ChannelKey]telem.DataType{
				on:     telem.TimestampT,
				metric: telem.Float32T,
			},
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{on, metric},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2),
				telem.NewSeriesV[float32](10, 20),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		collect(ctx, 3)

		of := clocks(ctx, stored[0].Key())
		Expect(of).To(HaveLen(5))
		Expect(of[:2]).To(Equal([]uint32{on, on}))
		// The new samples of all metrics share one clock.
		Expect(of[2]).ToNot(BeZero())
		for _, m := range stored {
			held := clocks(ctx, m.Key())
			Expect(held[len(held)-3:]).To(Equal([]uint32{of[2], of[2], of[2]}))
		}
		var stamps []telem.TimeStamp
		for _, clock := range slices.Compact(slices.Clone(of)) {
			for _, s := range read(ctx, channel.Key(clock)).Series {
				stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
			}
		}
		Expect(stamps).To(HaveLen(5))
		Expect(stamps[:2]).To(Equal([]telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS,
		}))
		Expect(slices.IsSorted(stamps)).To(BeTrue())
		Expect(cfg.Channel.NewRetrieve().
			Where(channel.MatchNames(names...)).
			Count(ctx, cfg.DB)).To(Equal(len(names)))
	})

	It("Should create a metric that a user deleted, and record it beside the others",
		func(ctx SpecContext) {
			Expect(cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return cfg.Channel.NewWriter(tx).Delete(ctx, stored[0].Key(), false)
			})).To(Succeed())
			collect(ctx, 3)
			var again channel.Channel
			Expect(cfg.Channel.NewRetrieve().
				Where(channel.MatchNames(names[0])).
				Entry(&again).
				Exec(ctx, cfg.DB)).To(Succeed())
			on := clocks(ctx, again.Key())
			Expect(on).To(SatisfyAll(HaveLen(3), HaveEach(Not(BeZero()))))
			Expect(clocks(ctx, stored[1].Key())).To(Equal(on))
		},
	)
})
