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
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

const benchWindow = 32

// openFreeStreamer runs a relay and returns its write inlet and the outlet of a
// streamer on one free channel, past its open ack.
func openFreeStreamer(
	b *testing.B,
) (confluence.Inlet[relay.Response], confluence.Outlet[relay.Response]) {
	b.Helper()
	return openStreamer(b, channel.NewKey(node.KeyFree, 1))
}

// openStreamer runs a relay and returns its write inlet and the outlet of a streamer on
// key, past its open ack.
func openStreamer(
	b *testing.B,
	key channel.Key,
) (confluence.Inlet[relay.Response], confluence.Outlet[relay.Response]) {
	b.Helper()
	gomega.RegisterTestingT(b)
	writes := confluence.NewStream[relay.Response](benchWindow)
	r := xtestutil.MustSucceed(relay.Open(relay.Config{
		Writes:             writes,
		StreamerBufferSize: 2 * benchWindow,
	}))
	stopRelay := xtestutil.GoRun(b.Context(), r.Run)
	streamer := xtestutil.MustSucceed(r.NewStreamer(relay.StreamerConfig{
		Keys:        channel.Keys{key},
		SendOpenAck: new(true),
	}))
	sCtx, cancel := signal.WithCancel(b.Context())
	req, res := confluencetestutil.Attach(streamer, 2*benchWindow)
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	<-res.Outlet()
	b.Cleanup(func() {
		req.Close()
		cancel()
		confluence.Drain(res)
		if err := stopRelay(); err != nil {
			b.Error(err)
		}
	})
	return writes, res
}

func BenchmarkFreeWrite(b *testing.B) {
	write := relay.Response{
		Frame: frame.NewUnary(
			channel.NewKey(node.KeyFree, 1),
			telem.NewSeriesV[int64](1),
		),
	}
	b.Run("PingPong", func(b *testing.B) {
		in, out := openFreeStreamer(b)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			in.Inlet() <- write
			<-out.Outlet()
		}
	})
	b.Run("Window32", func(b *testing.B) {
		in, out := openFreeStreamer(b)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			for range benchWindow {
				in.Inlet() <- write
			}
			for range benchWindow {
				<-out.Outlet()
			}
		}
	})
}

// BenchmarkTimedWrite measures a write of data and the stamps of its clock to a
// streamer of the data. Plain streams the stamps with the writer of the clock, and
// Repeats with a writer of the data alone, which repeats stamps that the writer of the
// clock streams.
func BenchmarkTimedWrite(b *testing.B) {
	var (
		clock  = channel.NewKey(node.KeyFree, 1)
		data   = channel.NewKey(node.KeyFree, 2)
		values = telem.NewSeriesV[int64](1)
		stamps = telem.NewSeriesSecondsTSV(1)
	)
	values.Clock, stamps.Clock = uint32(clock), uint32(clock)
	fr := frame.NewMulti(channel.Keys{data, clock}, []telem.Series{values, stamps})
	for _, write := range []struct {
		name string
		res  relay.Response
	}{
		{name: "Plain", res: relay.Response{Frame: fr}},
		{name: "Repeats", res: relay.Response{Frame: fr, Repeats: channel.Keys{clock}}},
	} {
		b.Run(write.name, func(b *testing.B) {
			in, out := openStreamer(b, data)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				in.Inlet() <- write.res
				<-out.Outlet()
			}
		})
	}
}
