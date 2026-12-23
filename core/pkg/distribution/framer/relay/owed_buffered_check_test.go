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
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the owed stamps of buffered frames", func() {
	const (
		// outlet is the number of frames that the outlet of a stream holds.
		outlet = 4
		// ahead is the number of frames that hold a sample ahead of its stamp. The
		// streamer takes the key change between two of the frames that it buffered.
		ahead = 40
	)
	var (
		writes *confluence.Stream[relay.Response]
		r      *relay.Relay
	)
	BeforeEach(func() {
		writes = confluence.NewStream[relay.Response](10)
		r = MustSucceed(relay.Open(relay.Config{Writes: writes}))
		StartRun(r.Run)
	})

	stream := func(
		keys ...channel.Key,
	) (confluence.Inlet[relay.Request], confluence.Outlet[relay.Response]) {
		GinkgoHelper()
		s := MustSucceed(r.NewStreamer(relay.StreamerConfig{
			Keys:        keys,
			SendOpenAck: new(true),
		}))
		sCtx, cancel := signal.Isolated()
		req, res := confluencetestutil.Attach(s, outlet)
		s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			req.Close()
			cancel()
			confluence.Drain(res)
		})
		Eventually(res.Outlet()).Should(Receive())
		return req, res
	}
	onClock := func(s telem.Series, sample uint32) telem.Series {
		s.Clock, s.Alignment = uint32(owedClock), telem.NewAlignment(1, sample)
		return s
	}

	It(
		"Should send the stamp of each sample of a channel that a key change adds",
		func() {
			req, res := stream(owedOther)
			// The later streamer gets each frame after the first one buffered it, and
			// keeps
			// the data channel in the relay.
			_, last := stream(owedData)
			for i := range uint32(ahead) {
				writes.Inlet() <- relay.Response{Frame: frame.NewMulti(
					channel.Keys{owedOther, owedData},
					[]telem.Series{
						telem.NewSeriesV[float32](1),
						onClock(telem.NewSeriesV[float32](1), i),
					},
				)}
				Eventually(last.Outlet()).Should(Receive())
			}
			req.Inlet() <- relay.Request{
				Keys:         channel.Keys{owedOther, owedData},
				AckRequested: true,
			}

			// next adds the samples and the stamps of the next response to those before
			// it.
			var samples, stamps []telem.Alignment
			next := func() relay.Response {
				GinkgoHelper()
				var got relay.Response
				Eventually(res.Outlet()).Should(Receive(&got))
				for key, s := range got.Frame.Entries() {
					for i := range uint32(s.Len()) {
						switch key {
						case owedData:
							samples = append(samples, s.Alignment.AddSamples(i))
						case owedClock:
							stamps = append(stamps, s.Alignment.AddSamples(i))
						}
					}
				}
				return got
			}
			for acked := false; !acked; {
				acked = next().Ack
			}
			// The streamer can take the ack before the last frames that it buffered.
			// The
			// stamps come once it sent them all.
			seconds := make([]telem.TimeStamp, ahead)
			for i := range seconds {
				seconds[i] = telem.TimeStamp(i + 1)
			}
			writes.Inlet() <- relay.Response{Frame: frame.NewUnary(
				owedClock,
				onClock(telem.NewSeriesSecondsTSV(seconds...), 0),
			)}
			writes.Inlet() <- relay.Response{Frame: frame.NewMulti(
				channel.Keys{owedData, owedClock},
				[]telem.Series{
					onClock(telem.NewSeriesV[float32](1), ahead),
					onClock(telem.NewSeriesSecondsTSV(ahead+1), ahead),
				},
			)}
			end := telem.NewAlignment(1, ahead)
			for len(samples) == 0 || samples[len(samples)-1] != end {
				next()
			}
			Expect(stamps).To(ContainElements(samples))
		},
	)
})
