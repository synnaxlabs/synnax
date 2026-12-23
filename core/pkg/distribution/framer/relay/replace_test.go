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
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Replaces", func() {
	const samples = 4000
	var (
		first  = channel.NewKey(node.KeyFree, 10)
		second = channel.NewKey(node.KeyFree, 11)
		clock  = channel.NewKey(node.KeyFree, 12)
		writes *confluence.Stream[relay.Response]
		r      *relay.Relay
	)
	BeforeEach(func() {
		writes = confluence.NewStream[relay.Response](10)
		// The buffer of each streamer holds every frame, so the relay drops none.
		r = MustSucceed(relay.Open(relay.Config{
			Writes: writes, StreamerBufferSize: samples,
		}))
		StartRun(r.Run)
	})
	type stream struct {
		streamer relay.Streamer
		ctx      signal.Context
		outlet   confluence.Outlet[relay.Response]
	}
	newStreamer := func(keys channel.Keys, replaces ...stream) relay.Streamer {
		GinkgoHelper()
		old := make([]relay.Streamer, len(replaces))
		for i, s := range replaces {
			old[i] = s.streamer
		}
		return MustSucceed(r.NewStreamer(relay.StreamerConfig{
			Keys: keys, SendOpenAck: new(true), Replaces: old,
		}))
	}
	flow := func(s relay.Streamer) stream {
		GinkgoHelper()
		sCtx, cancel := signal.Isolated()
		req, res := confluencetestutil.Attach(s, samples)
		s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			req.Close()
			cancel()
			confluence.Drain(res)
		})
		Eventually(res.Outlet()).Should(Receive())
		return stream{streamer: s, ctx: sCtx, outlet: res}
	}
	// read adds the samples of key in the responses that s holds to got.
	read := func(s stream, key channel.Key, got []int64) []int64 {
		for {
			select {
			case res, ok := <-s.outlet.Outlet():
				if !ok {
					return got
				}
				for _, series := range res.Frame.Get(key).Series {
					got = append(got, series.Unmarshal[int64]()...)
				}
			default:
				return got
			}
		}
	}

	It("Should give each frame to the replaced streamers or to the new one", func() {
		// The first frames reach the replaced streamers before the change, and the last
		// ones come after it. The rest come while the new streamer connects.
		const before, after = 100, 100
		a := flow(newStreamer(channel.Keys{first}))
		b := flow(newStreamer(channel.Keys{second}))
		write := func(from, to int64) {
			for i := from; i < to; i++ {
				writes.Inlet() <- relay.Response{Frame: frame.NewMulti(
					channel.Keys{first, second},
					[]telem.Series{telem.NewSeriesV(i), telem.NewSeriesV(i)},
				)}
			}
		}
		var ofA, ofB, later []int64
		write(0, before)
		Eventually(func() []int64 {
			ofA = read(a, first, ofA)
			return ofA
		}).Should(HaveLen(before))
		written := make(chan struct{})
		go func() {
			defer close(written)
			write(before, samples-after)
		}()
		joined := flow(newStreamer(channel.Keys{first, second}, a, b))
		Eventually(written).Should(BeClosed())
		write(samples-after, samples)
		Expect(a.ctx.Wait()).To(Succeed())
		Expect(b.ctx.Wait()).To(Succeed())
		ofA, ofB = read(a, first, ofA), read(b, second, ofB)
		Expect(ofB).To(Equal(ofA))
		Eventually(func() []int64 {
			later = read(joined, first, later)
			return later
		}).Should(HaveLen(samples - len(ofA)))
		Expect(len(later)).To(BeNumerically(">=", after))
		want := make([]int64, samples)
		for i := range want {
			want[i] = int64(i)
		}
		Expect(append(ofA, later...)).To(Equal(want))
	})

	It("Should end a streamer replaced before it connects", func() {
		old := newStreamer(channel.Keys{first})
		flow(newStreamer(channel.Keys{first}, stream{streamer: old}))
		late := flow(old)
		Expect(late.ctx.Wait()).To(Succeed())
		Eventually(late.outlet.Outlet()).Should(BeClosed())
	})

	It("Should send the stamps that a replaced streamer was owed", func() {
		old := flow(newStreamer(channel.Keys{first}))
		data := telem.NewSeriesV[int64](1, 2)
		data.Clock, data.Alignment = uint32(clock), telem.NewAlignment(1, 0)
		writes.Inlet() <- relay.Response{Frame: frame.NewUnary(first, data)}
		Eventually(old.outlet.Outlet()).Should(Receive())
		joined := flow(newStreamer(channel.Keys{first, second}, old))
		stamps := telem.NewSeriesSecondsTSV(1, 2)
		stamps.Clock, stamps.Alignment = uint32(clock), data.Alignment
		writes.Inlet() <- relay.Response{Frame: frame.NewUnary(clock, stamps)}
		var res relay.Response
		Eventually(joined.outlet.Outlet()).Should(Receive(&res))
		Expect(res.Frame.Get(clock).Series).To(HaveLen(1))
		Expect(res.Frame.Get(clock).Series[0].Data).To(Equal(stamps.Data))
	})

	It("Should refuse to replace a streamer of another relay", func() {
		other := MustSucceed(relay.Open(relay.Config{
			Writes: confluence.NewStream[relay.Response](1),
		}))
		DeferCleanup(other.Close)
		old := MustSucceed(other.NewStreamer(relay.StreamerConfig{}))
		Expect(r.NewStreamer(relay.StreamerConfig{Replaces: []relay.Streamer{old}})).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("replaces: must hold only streamers")),
		))
	})
})
