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
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: the clock of the free index of a calculated input", func() {
	var (
		node     disttestutil.Node
		channels *channel.Service
		svc      *calculation.Service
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
		svc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      node.DB,
			Channel: channels,
			Framer:  node.Framer,
		}))
	})

	start := 10 * telem.SecondTS
	unique := channeltestutil.UniqueChannelName
	createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// stored creates a channel whose index holds 17 stamps a second apart.
	stored := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		index := createChannel(ctx, channel.Channel{
			Name:     name + "_time",
			DataType: telem.TimestampT,
			IsIndex:  true,
		})
		stamps := make([]telem.TimeStamp, 17)
		for i := range stamps {
			stamps[i] = start.Add(telem.Second * telem.TimeSpan(i))
		}
		w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{index.Key()},
			Start:          start,
			Sync:           new(true),
			ControlSubject: control.Subject{Name: "clock_check"},
		}))
		Expect(w.Write(frame.NewUnary(index.Key(), telem.NewSeriesV(stamps...)))).
			To(BeTrue())
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		return createChannel(ctx, channel.Channel{
			Name:       name,
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		})
	}
	virtual := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		return createChannel(ctx, channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
		})
	}
	// calculate creates a calculation of expression with primary, and returns it and
	// its output.
	calculate := func(
		ctx SpecContext,
		name string,
		expression string,
		primary *channel.Key,
	) (calculation.Calculation, channel.Channel, error) {
		c := calculation.Calculation{Expression: expression, Primary: primary}
		var created []channel.Channel
		err := node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			var err error
			created, err = svc.NewWriter(tx).
				CreateOutput(ctx, &c, channel.Channel{Name: name})
			return err
		})
		if err != nil {
			return calculation.Calculation{}, channel.Channel{}, err
		}
		return c, created[0], nil
	}
	indexOf := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		var index channel.Channel
		Expect(channels.NewRetrieve().
			Where(channel.MatchKeys(ch.Index())).
			Entry(&index).
			Exec(ctx, node.DB)).To(Succeed())
		return index
	}
	// unclockedIndex creates a calculation that reads only a virtual channel, and
	// returns the free index of its output.
	unclockedIndex := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		v := virtual(ctx, unique())
		_, out := MustSucceed2(calculate(ctx, unique(), "return "+v.Name+" * 2", nil))
		Expect(out.Index()).ToNot(BeZero())
		Expect(MustSucceed(svc.Unclocked(ctx, node.DB, channel.Keys{out.Key()}))).
			To(HaveKey(out.Key()))
		index := indexOf(ctx, out)
		Expect(index.Virtual).To(BeTrue())
		return index
	}

	It("Should refuse the output of an unclocked calculation as the named primary "+
		"beside a stored input", func(ctx SpecContext) {
		v := virtual(ctx, unique())
		_, out := MustSucceed2(calculate(ctx, unique(), "return "+v.Name+" * 2", nil))
		s := stored(ctx, unique())
		Expect(calculate(
			ctx,
			unique(),
			"return "+s.Name+" + "+out.Name,
			new(out.Key()),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"channel "+out.Name+" has no stored timestamps",
			)),
		))
	})

	It("Should refuse the free index of an unclocked calculation as the named "+
		"primary beside a stored input", func(ctx SpecContext) {
		f := unclockedIndex(ctx)
		s := stored(ctx, unique())
		Expect(calculate(
			ctx,
			unique(),
			"return "+s.Name+" + f32("+f.Name+")",
			new(f.Key()),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"channel "+f.Name+" has no stored timestamps",
			)),
		))
	})

	It("Should pick the first input when neither it nor the free index of an "+
		"unclocked calculation has a clock", func(ctx SpecContext) {
		f := unclockedIndex(ctx)
		v := virtual(ctx, unique())
		c, _ := MustSucceed2(calculate(
			ctx,
			unique(),
			"return "+v.Name+" + f32("+f.Name+")",
			nil,
		))
		Expect(c.Primary).To(HaveValue(Equal(v.Key())))
	})

	It("Should keep the free index of a clocked calculation as the named primary",
		func(ctx SpecContext) {
			s := stored(ctx, unique())
			expr := "return " + s.Name + " * 2"
			_, out := MustSucceed2(calculate(ctx, unique(), expr, nil))
			f := indexOf(ctx, out)
			s2 := stored(ctx, unique())
			c, _ := MustSucceed2(calculate(
				ctx,
				unique(),
				"return "+s2.Name+" + f32("+f.Name+")",
				new(f.Key()),
			))
			Expect(c.Primary).To(HaveValue(Equal(f.Key())))
		})
})
