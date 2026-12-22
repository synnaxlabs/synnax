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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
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

	It("Should go on with each stored metric on its index, with the stamps of "+
		"the index", func(ctx SpecContext) {
		w := MustSucceed(cfg.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:          telem.SecondTS,
			Keys:           channel.Keys{idx.Key(), stored[0].Key()},
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{idx.Key(), stored[0].Key()},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2),
				telem.NewSeriesV[float32](10, 20),
			},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		collect(ctx, 3)
		on := uint32(idx.Key())
		Expect(clocks(ctx, stored[0].Key())).To(Equal([]uint32{on, on, on, on, on}))
		for _, m := range stored[1:] {
			Expect(clocks(ctx, m.Key())).To(Equal([]uint32{on, on, on}))
		}
		// The index holds one stamp for each sample, old and new.
		index := read(ctx, idx.Key())
		stamps := make([]telem.TimeStamp, 0, index.Len())
		for _, s := range index.Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(stamps).To(HaveLen(5))
		Expect(stamps[:2]).To(Equal([]telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS,
		}))
		Expect(slices.IsSorted(stamps)).To(BeTrue())
		Expect(read(ctx, stored[0].Key()).AlignmentBounds()).
			To(Equal(index.AlignmentBounds()))
		for _, m := range stored[1:] {
			Expect(read(ctx, m.Key()).AlignmentBounds().Upper).
				To(Equal(index.AlignmentBounds().Upper))
		}
		Expect(cfg.Channel.NewRetrieve().
			Where(channel.MatchNames(names...)).
			Count(ctx, cfg.DB)).To(Equal(len(names)))
	})

	It("Should create a metric that a user deleted with no index, and record it "+
		"beside the others", func(ctx SpecContext) {
		Expect(cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return cfg.Channel.NewWriter(tx).Delete(ctx, stored[0].Key(), false)
		})).To(Succeed())
		collect(ctx, 3)
		var again channel.Channel
		Expect(cfg.Channel.NewRetrieve().
			Where(channel.MatchNames(names[0])).
			Entry(&again).
			Exec(ctx, cfg.DB)).To(Succeed())
		Expect(again.Index()).To(BeZero())
		on := uint32(idx.Key())
		Expect(clocks(ctx, again.Key())).To(SatisfyAll(
			HaveLen(3),
			HaveEach(SatisfyAll(Not(BeZero()), Not(Equal(on)))),
		))
		Expect(clocks(ctx, stored[1].Key())).To(Equal([]uint32{on, on, on}))
	})
})
