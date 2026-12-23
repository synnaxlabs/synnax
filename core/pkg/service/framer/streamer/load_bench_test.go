// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package streamer_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/streamer"
	"github.com/synnaxlabs/x/telem"
)

// store writes count samples to a channel of its own index, one each step from 1 s on,
// and returns the channel.
func (e *benchStreamerEnv) store(
	b *testing.B,
	prefix string,
	count int,
	step telem.TimeSpan,
) *channel.Channel {
	b.Helper()
	index, data := e.createIndexedChannels(b, prefix, 1)
	keys := []channel.Key{index.Key(), data[0].Key()}
	w, err := e.node.Framer.OpenWriter(b.Context(), framer.WriterConfig{
		Start:            telem.SecondTS,
		Keys:             keys,
		EnableAutoCommit: new(true),
		ControlSubject:   testSubject,
	})
	if err != nil {
		b.Fatalf("failed to open writer: %v", err)
	}
	const chunk = 10_000
	for start := 0; start < count; start += chunk {
		stamps := make([]telem.TimeStamp, min(chunk, count-start))
		values := make([]float32, len(stamps))
		for i := range stamps {
			stamps[i] = telem.SecondTS.Add(telem.TimeSpan(start+i) * step)
			values[i] = float32(start + i)
		}
		if _, err := w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		})); err != nil {
			b.Fatalf("failed to write: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		b.Fatalf("failed to close writer: %v", err)
	}
	return data[0]
}

// writeFirst writes fr and waits for the first output of the calculation at key, which
// must be want.
func (p *benchPipeline) writeFirst(
	b *testing.B,
	fr frame.Frame,
	key channel.Key,
	want float32,
) {
	b.Helper()
	if _, err := p.w.Write(fr); err != nil {
		b.Fatalf("failed to write: %v", err)
	}
	timeout := time.After(10 * time.Second)
	for {
		select {
		case res := <-p.outlet.Outlet():
			for _, s := range res.Frame.Get(key).Series {
				if s.Len() == 0 {
					continue
				}
				if got := s.ValueAt[float32](0); got != want {
					b.Fatalf(
						"got a first output of %v at %v, want %v",
						got, res.Frame.TimeOf(key).Series, want,
					)
				}
				return
			}
		case <-timeout:
			b.Fatal("got no output")
		}
	}
}

// createInput returns the name of an input: the stored channel first, a calculation of
// first and second, or a calculation of that one.
func (e *benchStreamerEnv) createInput(
	b *testing.B,
	input, first, second string,
) string {
	b.Helper()
	if input == "stored" {
		return first
	}
	sum := e.createCalculation(b, "sum", "return "+first+" + "+second).Name
	if input == "computed" {
		return sum
	}
	return e.createCalculation(b, "outer", "return "+sum+" - "+second).Name
}

// firstOutput opens calculation i of a new live channel and the input name, writes one
// live sample at at, and times the wait for the output want.
func (e *benchStreamerEnv) firstOutput(
	b *testing.B,
	i int,
	name string,
	at telem.TimeStamp,
	want float32,
) {
	b.Helper()
	b.StopTimer()
	prefix := fmt.Sprintf("live_%d", i)
	index, live := e.createIndexedChannels(b, prefix, 1)
	keys := []channel.Key{index.Key(), live[0].Key()}
	out, err := e.creator.Create(
		b.Context(),
		calctestutil.Calculation{
			Name:       prefix + "_out",
			DataType:   telem.Float32T,
			Expression: "return " + live[0].Name + " + " + name,
			Primary:    new(live[0].Key()),
		},
	)
	if err != nil {
		b.Fatalf("failed to create calculation: %v", err)
	}
	p := e.openPipeline(b, keys, streamer.Config{
		Keys: []channel.Key{out.Key()},
	}, 0)
	sample := telem.NewSeriesV[float32](1)
	// The service's writer sets the clock of each series.
	sample.Clock = uint32(index.Key())
	fr := frame.NewMulti(keys, []telem.Series{
		telem.NewSeriesV(at), sample,
	})
	b.StartTimer()
	p.writeFirst(b, fr, out.Key(), want)
	b.StopTimer()
	p.inlet.Close()
	p.close(b)
	b.StartTimer()
}

// BenchmarkStreamerCalc_FirstOutput measures the time from the first live frame of a
// calculation to its first output. The other input of the calculation sends no live
// sample, so the output waits for the load of its stored ones. The input is a stored
// channel, a calculation of two of them, or a calculation of that one. The live sample
// comes after all of the stored ones, or 60,000 samples before the last.
func BenchmarkStreamerCalc_FirstOutput(b *testing.B) {
	for _, rate := range []struct {
		name  string
		step  telem.TimeSpan
		count int
	}{
		{"1Hz", telem.Second, 86_400},
		{"1kHz", telem.Millisecond, 600_000},
	} {
		for _, input := range []string{"stored", "computed", "chain"} {
			for _, behind := range []int{0, 60_000} {
				b.Run(fmt.Sprintf(
					"%s/%s/behind=%d", rate.name, input, behind,
				), func(b *testing.B) {
					env := newBenchStreamerEnv(b)
					defer env.close(b)
					first := env.store(b, "first", rate.count, rate.step)
					second := env.store(b, "second", rate.count, rate.step)
					name := env.createInput(b, input, first.Name, second.Name)
					// The two stored channels hold equal values at each stamp: the
					// number of the sample.
					last := float32(min(rate.count-behind, rate.count-1))
					want := 1 + last
					if input == "computed" {
						want = 1 + 2*last
					}
					at := telem.SecondTS.Add(
						telem.TimeSpan(rate.count-behind)*rate.step + rate.step/2,
					)
					b.ReportAllocs()
					b.ResetTimer()
					for i := range b.N {
						env.firstOutput(b, i, name, at, want)
					}
				})
			}
		}
	}
}
