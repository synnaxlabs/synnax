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
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: the clock of a calculated input", func() {
	var (
		node     disttestutil.Node
		channels *channel.Service
		svc      *calculation.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node, channels, svc = openService(ctx)
	})

	start := 10 * telem.SecondTS
	unique := channeltestutil.UniqueChannelName
	createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		channeltestutil.Create(ctx, node.DB, channels, &ch)
		return ch
	}
	// stored creates a channel that holds 17 samples a second apart.
	stored := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		data := createChannel(
			ctx,
			channel.Channel{Handle: name, DataType: telem.Float32T},
		)
		stamps := make([]telem.TimeStamp, 17)
		for i := range stamps {
			stamps[i] = start.Add(telem.Second * telem.TimeSpan(i))
		}
		w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{data.Key()},
			Start:          start,
			Sync:           new(true),
			ControlSubject: control.Subject{Name: "clock_check"},
		}))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[data.Key()], data.Key()},
			[]telem.Series{
				telem.NewSeriesV(stamps...),
				telem.MakeSeries(telem.Float32T, len(stamps)),
			},
		))).To(BeTrue())
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		return data
	}
	virtual := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		return createChannel(ctx, channel.Channel{
			Handle:     name,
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
				CreateOutput(ctx, &c, channel.Channel{Handle: name})
			return err
		})
		if err != nil {
			return calculation.Calculation{}, channel.Channel{}, err
		}
		return c, created[0], nil
	}
	clockOf := func(ctx SpecContext, ch channel.Channel) channel.Key {
		GinkgoHelper()
		clocks := MustSucceed(svc.Clocks(ctx, node.DB, channel.Keys{ch.Key()}))
		Expect(clocks).To(HaveKey(ch.Key()))
		return clocks[ch.Key()]
	}
	// unclocked creates a calculation that reads only a virtual channel, and returns
	// its output.
	unclocked := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		v := virtual(ctx, unique())
		_, out := MustSucceed2(calculate(ctx, unique(), "return "+v.Handle+" * 2", nil))
		Expect(clockOf(ctx, out)).To(BeZero())
		return out
	}

	It("Should refuse the output of an unclocked calculation as the named primary "+
		"beside a stored input", func(ctx SpecContext) {
		out := unclocked(ctx)
		s := stored(ctx, unique())
		Expect(calculate(
			ctx,
			unique(),
			"return "+s.Handle+" + "+out.Handle,
			new(out.Key()),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"channel "+out.Handle+" has no stored timestamps",
			)),
		))
	})

	It("Should store no primary and give no clock when no input has a clock", func(
		ctx SpecContext,
	) {
		out := unclocked(ctx)
		v := virtual(ctx, unique())
		c, next := MustSucceed2(calculate(
			ctx,
			unique(),
			"return "+v.Handle+" + "+out.Handle,
			nil,
		))
		Expect(c.Primary).To(BeNil())
		Expect(clockOf(ctx, next)).To(BeZero())
	})

	It("Should time a calculation on the clock of the stored input at the end of "+
		"its chain of primaries", func(ctx SpecContext) {
		s := stored(ctx, unique())
		_, out := MustSucceed2(calculate(ctx, unique(), "return "+s.Handle+" * 2", nil))
		Expect(clockOf(ctx, out)).To(Equal(compiler.PickedClock))
		s2 := stored(ctx, unique())
		c, next := MustSucceed2(calculate(
			ctx,
			unique(),
			"return "+s2.Handle+" + "+out.Handle,
			new(out.Key()),
		))
		Expect(c.Primary).To(HaveValue(Equal(out.Key())))
		Expect(clockOf(ctx, next)).To(Equal(compiler.PickedClock))
	})
})
