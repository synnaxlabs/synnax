// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// openStreamData opens a node with data float32 channels on one clock, writes samples
// zeros a millisecond apart to each channel, and returns the node, the keys, the clock,
// and the time range written.
func openStreamData(
	b *testing.B,
	data, samples int,
) (testutil.Node, channel.Keys, channel.Key, telem.TimeRange) {
	b.Helper()
	gomega.RegisterTestingT(b)
	dist := testutil.OpenNode(b.Context())
	b.Cleanup(func() {
		if err := dist.Close(); err != nil {
			b.Error(err)
		}
	})
	channels := make([]channel.Channel, data)
	for i := range channels {
		channels[i] = channel.Channel{
			Name:     fmt.Sprintf("stream_data_%d", i),
			DataType: telem.Float32T,
		}
	}
	keys := channel.KeysFromChannels(
		xtestutil.MustSucceed(dist.CreateChannels(b.Context(), channels)),
	)
	start := telem.SecondTS
	w := xtestutil.MustSucceed(dist.Framer.OpenWriter(b.Context(), writer.Config{
		Keys:           keys,
		Start:          start,
		Sync:           new(true),
		ControlSubject: testSubject,
	}))
	clock := w.Clocks[keys[0]]
	const batch = 100_000
	for written := 0; written < samples; written += batch {
		n := min(batch, samples-written)
		stamps := make([]telem.TimeStamp, n)
		for i := range stamps {
			stamps[i] = start + telem.TimeStamp(written+i)*telem.MillisecondTS
		}
		fr := frame.NewUnary(clock, telem.NewSeries(stamps))
		for _, key := range keys {
			fr = fr.Append(key, telem.NewSeries(make([]float32, n)))
		}
		if authorized, err := w.Write(fr); err != nil || !authorized {
			b.Fatalf("write failed: authorized=%v, err=%v", authorized, err)
		}
	}
	if _, authorized, err := w.Commit(); err != nil || !authorized {
		b.Fatalf("commit failed: authorized=%v, err=%v", authorized, err)
	}
	if err := w.Close(); err != nil {
		b.Fatal(err)
	}
	end := start + telem.TimeStamp(samples)*telem.MillisecondTS
	return dist, keys, clock, start.Range(end)
}

// readAll reads every sample and stamp of keys in tr through one iterator and returns
// the count.
func readAll(
	b *testing.B,
	dist testutil.Node,
	keys channel.Keys,
	tr telem.TimeRange,
) int64 {
	b.Helper()
	iter, err := dist.Framer.OpenIterator(b.Context(), iterator.Config{
		Keys:   keys,
		Bounds: tr,
	})
	if err != nil {
		b.Error(err)
		return 0
	}
	var n int64
	if iter.SeekFirst() && iter.Next(tr.Span()) {
		for s := range iter.Value().Series() {
			n += s.Len()
		}
	}
	if err = iter.Close(); err != nil {
		b.Error(err)
	}
	return n
}

// BenchmarkStream reads channels on one clock through the framer's iterator with one
// Next of the whole range, with one reader or eight at once.
func BenchmarkStream(b *testing.B) {
	for _, samples := range []int{1_000_000, 4_000_000} {
		for _, data := range []int{1, 8} {
			for _, readers := range []int{1, 8} {
				name := fmt.Sprintf(
					"samples=%d/channels=%d/readers=%d",
					samples,
					data,
					readers,
				)
				b.Run(name, func(b *testing.B) {
					dist, keys, _, tr := openStreamData(b, data, samples)
					want := int64(samples * (len(keys) + 1))
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						var wg sync.WaitGroup
						for range readers {
							wg.Go(func() {
								if n := readAll(b, dist, keys, tr); n != want {
									b.Errorf("read %d samples, want %d", n, want)
								}
							})
						}
						wg.Wait()
					}
				})
			}
		}
	}
}

// readTimed reads cfg through one iterator with one Next of its bounds, and returns the
// samples of clock and the samples of the channels.
func readTimed(
	b *testing.B,
	dist testutil.Node,
	cfg iterator.Config,
	clock channel.Key,
) (stamps, held int64) {
	b.Helper()
	iter, err := dist.Framer.OpenIterator(b.Context(), cfg)
	if err != nil {
		b.Fatal(err)
	}
	if iter.SeekFirst() && iter.Next(cfg.Bounds.Span()) {
		for key, s := range iter.Value().Entries() {
			if key == clock {
				stamps += s.Len()
			} else {
				held += s.Len()
			}
		}
	}
	if err = iter.Close(); err != nil {
		b.Fatal(err)
	}
	return stamps, held
}

// BenchmarkTimed reads channels on one clock through the framer's iterator, with one
// Next of the whole range, so each frame holds the stamps of its series. A limited read
// reduces the stamps as it reduces the data.
func BenchmarkTimed(b *testing.B) {
	const samples = 1_000_000
	for _, data := range []int{1, 16} {
		for _, limit := range []uint32{0, 1000} {
			name := fmt.Sprintf("samples=%d/channels=%d/limit=%d", samples, data, limit)
			b.Run(name, func(b *testing.B) {
				dist, keys, clock, tr := openStreamData(b, data, samples)
				cfg := iterator.Config{Keys: keys, Bounds: tr}
				if limit > 0 {
					cfg.Reduction = telem.Reduction{Variant: telem.LimitReduction{
						PointLimit:  limit,
						Aggregation: telem.AggregationAverage,
					}}
				}
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					stamps, held := readTimed(b, dist, cfg, clock)
					if stamps == 0 || stamps*int64(data) != held {
						b.Fatalf(
							"read %d stamps for %d samples of %d channels",
							stamps,
							held,
							data,
						)
					}
				}
			})
		}
	}
}
