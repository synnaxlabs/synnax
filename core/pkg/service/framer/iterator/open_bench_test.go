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
	"strings"
	"testing"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkOpen measures an open and a close of an iterator over 1,000 and 10,000
// stored channels that hold no data. The open reads the channels by key.
func BenchmarkOpen(b *testing.B) {
	ctx := b.Context()
	env := newBenchIterEnv(b)
	defer env.close(b)
	idx := channel.Channel{Name: "open_time", DataType: telem.TimestampT, IsIndex: true}
	if err := env.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return env.channelSvc.NewWriter(tx).Create(ctx, &idx)
	}); err != nil {
		b.Fatalf("failed to create the index channel: %v", err)
	}
	channels := make([]channel.Channel, 10_000)
	for i := range channels {
		channels[i] = channel.Channel{
			Name:       fmt.Sprintf("open_%d", i),
			DataType:   telem.Float32T,
			LocalIndex: idx.LocalKey,
		}
	}
	if err := env.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return env.channelSvc.NewWriter(tx).CreateMany(ctx, &channels)
	}); err != nil {
		b.Fatalf("failed to create the channels: %v", err)
	}
	keys := channel.KeysFromChannels(channels)
	for _, n := range []int{1_000, 10_000} {
		b.Run(fmt.Sprintf("keys=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				iter, err := env.iteratorSvc.Open(ctx, iterator.Config{
					Keys:   keys[:n],
					Bounds: telem.TimeRangeMax,
				})
				if err != nil {
					b.Fatalf("failed to open the iterator: %v", err)
				}
				if err = iter.Close(); err != nil {
					b.Fatalf("failed to close the iterator: %v", err)
				}
			}
		})
	}
}

// BenchmarkOpenCalculation measures an open and a close of an iterator over a
// calculation that sums 10 and 2,000 stored channels of one index.
func BenchmarkOpenCalculation(b *testing.B) {
	ctx := b.Context()
	env := newBenchIterEnv(b)
	defer env.close(b)
	for _, n := range []int{10, 2_000} {
		prefix := fmt.Sprintf("open_calc%d", n)
		index, data := env.createChannels(b, prefix, n)
		env.writeData(b, index, data, 1)
		terms := make([]string, 0, n)
		for _, ch := range data {
			terms = append(terms, ch.Name)
		}
		calc := env.createCalculation(
			b,
			prefix+"_sum",
			"return "+strings.Join(terms, " + "),
		)
		b.Run(fmt.Sprintf("inputs=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				iter, err := env.iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc.Key(), calc.Index()},
					Bounds: telem.TimeRangeMax,
				})
				if err != nil {
					b.Fatalf("failed to open the iterator: %v", err)
				}
				if err = iter.Close(); err != nil {
					b.Fatalf("failed to close the iterator: %v", err)
				}
			}
		})
	}
}
