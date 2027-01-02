// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// BenchmarkArrival times how long one value takes from the call to Write to a streamer
// of its channel, on the OS file system. The writer holds one or more channels, each
// with its own time, and writes one value to one of them each millisecond. The ns/op
// holds the wait for the next write, so read the arrival metrics. They leave out the
// first write of the writer.
func BenchmarkArrival(b *testing.B) {
	for _, virtual := range []bool{false, true} {
		for _, sync := range []bool{false, true} {
			for _, channels := range []int{1, 100, 1000} {
				b.Run(
					fmt.Sprintf(
						"virtual=%t/sync=%t/channels=%d", virtual, sync, channels,
					),
					func(b *testing.B) { benchArrival(b, virtual, sync, channels) },
				)
			}
		}
	}
}

func benchArrival(b *testing.B, virtual, sync bool, channels int) {
	b.Helper()
	const period = time.Millisecond
	dist := openDiskNode(b)
	cfg := writer.Config{ControlSubject: testSubject, Sync: &sync}
	if virtual {
		cfg.Keys = createVirtualChannels(b, dist, channels)
	} else {
		cfg.Keys = createDataChannels(b, dist, channels)
		cfg.ArrivalTimed = new(true)
		for i := range cfg.Keys {
			cfg.TimeGroups = append(cfg.TimeGroups, cfg.Keys[i:i+1])
		}
	}
	key := cfg.Keys[channels/2]
	responses, closer := openRelayStreamer(b, dist, channel.Keys{key})
	w := xtestutil.MustSucceed(dist.Framer.OpenWriter(b.Context(), cfg))
	arrive := func(value int) time.Duration {
		start := time.Now()
		fr := frame.NewUnary(key, telem.NewSeriesV(int64(value)))
		if authorized, err := w.Write(fr); err != nil || !authorized {
			b.Fatalf("write failed: authorized=%v, err=%v", authorized, err)
		}
		select {
		case res := <-responses:
			if res.Frame.Empty() {
				b.Fatal("the streamer got no value")
			}
		case <-time.After(5 * time.Second):
			// A write with no Sync reports its error at the next call.
			b.Fatalf("no value arrived: %v", w.Close())
		}
		return time.Since(start)
	}
	// The first write of a stored channel also opens its storage.
	arrive(-1)
	took := make([]time.Duration, b.N)
	b.ResetTimer()
	for i := range took {
		took[i] = arrive(i)
		time.Sleep(period - took[i])
	}
	b.StopTimer()
	if err := w.Close(); err != nil {
		b.Error(err)
	}
	if err := closer.Close(); err != nil {
		b.Error(err)
	}
	reportPercentiles(b, "arrival", took)
}

func createVirtualChannels(b *testing.B, dist testutil.Node, count int) channel.Keys {
	b.Helper()
	channels := make([]channel.Channel, count)
	for i := range channels {
		channels[i] = channel.Channel{
			Name:     fmt.Sprintf("virtual_%d", i),
			DataType: telem.Int64T,
			Virtual:  true,
		}
	}
	return testutil.ChannelKeys(
		xtestutil.MustSucceed(dist.CreateChannels(b.Context(), channels)),
	)
}
