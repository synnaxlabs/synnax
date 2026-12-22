// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculator_test

import (
	"fmt"
	"math"
	"testing"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/calculator"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkGroup_LargeSource steps a group on a source frame of many entries, and keeps
// the channels that the group writes, as a live calculation does. A raw input gives the
// group each entry. A relayed input is cut to the group's inputs first, as the relay
// does for each frame.
func BenchmarkGroup_LargeSource(b *testing.B) {
	for _, relayed := range []bool{false, true} {
		for _, entries := range []int{100, 200, 2000} {
			for _, size := range []int{1, 10} {
				name := fmt.Sprintf("relayed=%t/entries=%d/group=%d", relayed, entries, size)
				b.Run(name, func(b *testing.B) { benchLargeSource(b, entries, size, relayed) })
			}
		}
	}
}

func benchLargeSource(b *testing.B, entries, size int, relayed bool) {
	b.Helper()
	ctx := b.Context()
	env := newBenchEnv(b)
	defer env.close(b)
	index := []channel.Channel{{Name: "time", DataType: telem.TimestampT, IsIndex: true}}
	if err := env.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return env.channelSvc.NewWriter(tx).CreateMany(ctx, &index)
	}); err != nil {
		b.Fatal(err)
	}
	base := []channel.Channel{{
		Name: "base", DataType: telem.Float32T, LocalIndex: index[0].LocalKey,
	}}
	group := make(calculator.Group, size)
	for i := range size {
		var bases []channel.Channel
		if i == 0 {
			bases = base
		}
		group[i] = env.openCalculator(b, bases, calctestutil.Calculation{
			Name:       fmt.Sprintf("out_%d", i),
			DataType:   telem.Float32T,
			Expression: "return base + 1",
		})
	}
	defer closeBench(b, group)
	clock := uint32(index[0].Key())
	var input frame.Frame
	add := func(key channel.Key, s telem.Series) {
		s.Clock = clock
		input = input.Append(key, s)
	}
	stamps := telem.NewSeriesSecondsTSV(1, 2, 3)
	values := telem.NewSeriesV[float32](10, 20, 30)
	values.TimeRange = stamps.TimeRange
	add(index[0].Key(), stamps)
	add(base[0].Key(), values)
	for i := range uint32(entries - 2) {
		add(channel.Key(math.MaxUint32-i), values)
	}
	inputs := set.New(index[0].Key(), base[0].Key())
	writeTo := set.New(group.WriteTo()...)
	kept := 0
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		// The group reads the first two entries only.
		for i := range 2 {
			s := input.RawSeriesAt(i)
			s.Alignment = s.AlignmentBounds().Upper
			input.SetRawSeriesAt(i, s)
		}
		in := input
		if relayed {
			in = input.KeepKeys(inputs)
		}
		out, changed := group.Next(ctx, in, saveReport)
		if !changed {
			b.Fatal("the group gave no output")
		}
		kept += out.KeepKeys(writeTo).Count()
	}
	b.StopTimer()
	if kept == 0 {
		b.Fatal("the group gave no kept output")
	}
}
