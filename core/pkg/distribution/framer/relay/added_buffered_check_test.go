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
	"slices"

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

var _ = Describe("Check: the time of an added channel in buffered frames", func() {
	const (
		// outlet is the number of frames that the outlet of a stream holds.
		outlet = 4
		// buffered is the number of frames that wait. The streamer takes the key change
		// between two of them.
		buffered = 40
		other    = channel.Key(41)
		data     = channel.Key(42)
		clock    = channel.Key(43)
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
	// timed returns a frame with a sample of data, its stamp, and more.
	timed := func(sample uint32, more ...telem.Series) relay.Response {
		value := telem.NewSeriesV[float32](1)
		stamp := telem.NewSeriesSecondsTSV(telem.TimeStamp(sample + 1))
		value.Clock, stamp.Clock = uint32(clock), uint32(clock)
		value.Alignment = telem.NewAlignment(1, sample)
		stamp.Alignment = value.Alignment
		keys, series := channel.Keys{data, clock}, []telem.Series{value, stamp}
		for _, s := range more {
			keys, series = append(keys, other), append(series, s)
		}
		return relay.Response{Frame: frame.NewMulti(keys, series)}
	}

	It("Should send each sample of the channel in one frame with its stamp", func() {
		req, res := stream(other)
		// The later streamer gets each frame after the first one buffered it, and keeps
		// the data channel in the relay.
		_, last := stream(data)
		for i := range uint32(buffered) {
			writes.Inlet() <- timed(i, telem.NewSeriesV[float32](1))
			Eventually(last.Outlet()).Should(Receive())
		}
		req.Inlet() <- relay.Request{
			Keys:         channel.Keys{other, data},
			AckRequested: true,
		}
		sent, acked := false, false
		var samples []telem.Alignment
		for end := telem.NewAlignment(1, buffered); !slices.Contains(samples, end); {
			var got relay.Response
			Eventually(res.Outlet()).Should(Receive(&got))
			var values, stamps []telem.Alignment
			for key, s := range got.Frame.Entries() {
				switch key {
				case data:
					values = append(values, s.Alignment)
				case clock:
					stamps = append(stamps, s.Alignment)
				}
			}
			Expect(stamps).To(Equal(values))
			samples = append(samples, values...)
			if acked = acked || got.Ack; acked && !sent {
				sent = true
				writes.Inlet() <- timed(buffered)
			}
		}
	})
})
