// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package relay_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/units"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Units", func() {
	const (
		kPa uint16 = 1
		bar uint16 = 2
	)
	var (
		pt1 = channel.NewKey(node.KeyFree, 1)
		pt2 = channel.NewKey(node.KeyFree, 2)
		// channels changes only between a response and the next request or write, which
		// order it with the streamers.
		channels records
		writes   *confluence.Stream[relay.Response]
		r        *relay.Relay
	)
	// give gives pt1 the current unit.
	give := func(current uint16) {
		channels[pt1] = channel.Channel{
			RawKey: pt1,
			Name:   "pt_1",
			Unit:   current,
			Units:  map[uint16]string{kPa: "kPa", bar: "bar"},
		}
	}
	BeforeEach(func() {
		channels = records{pt2: {RawKey: pt2, Name: "pt_2"}}
		give(kPa)
		writes = confluence.NewStream[relay.Response](1)
		r = MustSucceed(relay.Open(relay.Config{Writes: writes}))
		r.SetChannelResolver(channels)
		StartRun(r.Run)
	})

	receive := func(out confluence.Outlet[relay.Response]) relay.Response {
		GinkgoHelper()
		var res relay.Response
		Eventually(out.Outlet()).Should(Receive(&res))
		return res
	}
	flow := func(s units.Selection) (
		confluence.Inlet[relay.Request],
		confluence.Outlet[relay.Response],
		signal.Context,
	) {
		GinkgoHelper()
		streamer := MustSucceed(r.NewStreamer(relay.StreamerConfig{
			Keys:        channel.Keys{pt1},
			Units:       s,
			SendOpenAck: new(true),
		}))
		sCtx, cancel := signal.Isolated()
		req, res := confluencetestutil.Attach(streamer, 10)
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			req.Close()
			cancel()
			confluence.Drain(res)
		})
		return req, res, sCtx
	}
	// open opens a streamer of pt1, and returns the units of its open ack.
	open := func(s units.Selection) (
		confluence.Inlet[relay.Request],
		confluence.Outlet[relay.Response],
		units.Selection,
	) {
		GinkgoHelper()
		req, res, _ := flow(s)
		return req, res, receive(res).Units
	}
	// write writes a sample of 1 bar to pt1.
	write := func() {
		s := telem.NewSeriesV(1.0)
		s.Unit = bar
		writes.Inlet() <- relay.Response{Frame: frame.NewUnary(pt1, s)}
	}
	// sample returns the value and the unit of the next sample of pt1.
	sample := func(out confluence.Outlet[relay.Response]) (float64, uint16) {
		GinkgoHelper()
		series := receive(out).Frame.Get(pt1).Series
		Expect(series).To(HaveLen(1))
		Expect(series[0].Len()).To(BeEquivalentTo(1))
		return series[0].Unmarshal[float64]()[0], series[0].Unit
	}
	expectSample := func(
		out confluence.Outlet[relay.Response],
		value float64,
		unit uint16,
	) {
		GinkgoHelper()
		got, gotUnit := sample(out)
		Expect(got).To(BeNumerically("~", value, 1e-9))
		Expect(gotUnit).To(Equal(unit))
	}

	DescribeTable("Should send each channel in the unit of the streamer",
		func(s units.Selection, value float64, unit uint16) {
			_, out, _ := open(s)
			write()
			expectSample(out, value, unit)
		},
		Entry("the unit of the channel at the open", units.Selection{}, 100.0, kPa),
		Entry("the unit of each sample", units.Selection{Stored: true}, 1.0, bar),
		Entry(
			"a unit by key",
			units.Selection{Keys: map[channel.Key]uint16{pt1: bar}},
			1.0,
			bar,
		),
		Entry(
			"a unit that the channel never had",
			units.Selection{Texts: map[channel.Key]string{pt1: "Pa"}},
			1e5,
			telem.NamedUnit,
		),
	)

	It("Should give another streamer the same numbers from the units of the open ack",
		func() {
			_, first, named := open(units.Selection{})
			Expect(named).To(Equal(units.Selection{
				Texts: map[channel.Key]string{},
				Keys:  map[channel.Key]uint16{pt1: kPa},
			}))
			give(bar)
			_, second, _ := open(named)
			_, third, _ := open(units.Selection{})
			write()
			expectSample(first, 100, kPa)
			expectSample(second, 100, kPa)
			expectSample(third, 1, bar)
		})

	It("Should keep the unit of a channel over a change of the keys", func() {
		in, out, _ := open(units.Selection{})
		give(bar)
		in.Inlet() <- relay.Request{Keys: channel.Keys{pt1, pt2}, AckRequested: true}
		ack := receive(out)
		Expect(ack.Ack).To(BeTrue())
		Expect(ack.Units.Keys).To(Equal(map[channel.Key]uint16{pt1: kPa, pt2: 0}))
		write()
		expectSample(out, 100, kPa)
	})

	It("Should change the unit of a channel that a request names", func() {
		in, out, _ := open(units.Selection{})
		in.Inlet() <- relay.Request{
			Keys:         channel.Keys{pt1},
			Units:        units.Selection{Texts: map[channel.Key]string{pt1: "bar"}},
			AckRequested: true,
		}
		Expect(receive(out).Units.Keys).To(Equal(map[channel.Key]uint16{pt1: bar}))
		write()
		expectSample(out, 1, bar)
	})

	It("Should send a channel that a request adds again in the unit that it has then",
		func() {
			in, out, _ := open(units.Selection{})
			in.Inlet() <- relay.Request{Keys: channel.Keys{pt2}, AckRequested: true}
			receive(out)
			give(bar)
			in.Inlet() <- relay.Request{Keys: channel.Keys{pt1}, AckRequested: true}
			Expect(receive(out).Units.Keys).To(Equal(map[channel.Key]uint16{pt1: bar}))
			write()
			expectSample(out, 1, bar)
		})

	It(
		"Should end with an error at a request for a unit that the channel does not have",
		func() {
			in, out, sCtx := flow(units.Selection{})
			receive(out)
			in.Inlet() <- relay.Request{
				Keys:  channel.Keys{pt1},
				Units: units.Selection{Keys: map[channel.Key]uint16{pt1: 9}},
			}
			Eventually(sCtx.Stopped()).Should(BeClosed())
			Expect(sCtx.Wait()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`channel "pt_1" has no unit 9`)),
			))
		},
	)

	It("Should not open a streamer with a unit that has no text", func() {
		Expect(r.NewStreamer(relay.StreamerConfig{
			Units: units.Selection{Texts: map[channel.Key]string{pt1: " "}},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("units.texts.")),
		))
	})

	It("Should fail the streamers of a relay with no channel resolver", func() {
		r = MustSucceed(relay.Open(relay.Config{
			Writes: confluence.NewStream[relay.Response](1),
		}))
		StartRun(r.Run)
		_, _, sCtx := flow(units.Selection{})
		Expect(sCtx.Wait()).To(MatchError(ContainSubstring(
			"cannot open a streamer: no channel resolver configured",
		)))
	})
})
