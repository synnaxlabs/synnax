// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("LastSamples", func() {
	var (
		node     disttestutil.Node
		channels *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = disttestutil.NewNode(ctx)
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
		groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        node.DB,
			NameRules: channeltestutil.NameRules(),
		}))
		channels = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
		}))
	})

	// stored returns a data channel and its index that hold n samples, the value i at
	// the stamp of i seconds.
	stored := func(ctx SpecContext, n int) (channel.Channel, channel.Channel) {
		GinkgoHelper()
		index := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &index)
		})).To(Succeed())
		data := channel.Channel{
			Name:       channeltestutil.UniqueChannelName(),
			DataType:   telem.Float64T,
			LocalIndex: index.LocalKey,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		var (
			stamps = make([]telem.TimeStamp, n)
			values = make([]float64, n)
		)
		for i := range n {
			stamps[i], values[i] = telem.TimeStamp(i+1)*telem.SecondTS, float64(i+1)
		}
		w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{index.Key(), data.Key()},
			Start:          stamps[0],
			Sync:           new(true),
			ControlSubject: control.Subject{Name: "last_samples"},
		}))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{index.Key(), data.Key()},
			[]telem.Series{telem.NewSeriesV(stamps...), telem.NewSeriesV(values...)},
		))).To(BeTrue())
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		return data, index
	}

	// samples returns the samples of key in fr, in order.
	samples := func(fr frame.Frame, key channel.Key) []float64 {
		var out []float64
		for _, s := range fr.Get(key).Series {
			out = append(out, s.Unmarshal[float64]()...)
		}
		return out
	}
	stamps := func(fr frame.Frame, key channel.Key) []telem.TimeStamp {
		var out []telem.TimeStamp
		for _, s := range fr.Get(key).Series {
			out = append(out, s.Unmarshal[telem.TimeStamp]()...)
		}
		return out
	}

	It("Should return the last 17 samples of a channel with the stamps of its index",
		func(ctx SpecContext) {
			data, index := stored(ctx, 20)
			fr := MustSucceed(
				calculation.LastSamples(ctx, node.Framer, channel.Keys{data.Key()}),
			)
			Expect(samples(fr, data.Key())).To(HaveLen(17))
			Expect(samples(fr, data.Key())[0]).To(Equal(4.0))
			Expect(samples(fr, data.Key())[16]).To(Equal(20.0))
			Expect(stamps(fr, index.Key())).To(HaveLen(17))
			Expect(stamps(fr, index.Key())[0]).To(Equal(4 * telem.SecondTS))
			Expect(stamps(fr, index.Key())[16]).To(Equal(20 * telem.SecondTS))
		})

	It("Should return every sample of a channel with fewer than 17", func(
		ctx SpecContext,
	) {
		data, index := stored(ctx, 5)
		fr := MustSucceed(
			calculation.LastSamples(ctx, node.Framer, channel.Keys{data.Key()}),
		)
		Expect(samples(fr, data.Key())).To(Equal([]float64{1, 2, 3, 4, 5}))
		Expect(stamps(fr, index.Key())).To(Equal([]telem.TimeStamp{
			1 * telem.SecondTS,
			2 * telem.SecondTS,
			3 * telem.SecondTS,
			4 * telem.SecondTS,
			5 * telem.SecondTS,
		}))
	})

	It("Should return the last 17 samples of an index read alone", func(
		ctx SpecContext,
	) {
		_, index := stored(ctx, 20)
		fr := MustSucceed(
			calculation.LastSamples(ctx, node.Framer, channel.Keys{index.Key()}),
		)
		Expect(stamps(fr, index.Key())).To(HaveLen(17))
		Expect(stamps(fr, index.Key())[0]).To(Equal(4 * telem.SecondTS))
	})
})
