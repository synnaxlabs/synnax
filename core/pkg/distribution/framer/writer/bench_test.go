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
	"sync"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// openVirtual opens a node with n virtual channels, free ones when key is FreeKey.
func openVirtual(
	b *testing.B,
	key channel.Key,
	n int,
) (testutil.Node, channel.Keys) {
	b.Helper()
	gomega.RegisterTestingT(b)
	dist := testutil.OpenNode(b.Context())
	b.Cleanup(func() {
		if err := dist.Close(); err != nil {
			b.Error(err)
		}
	})
	channels := make([]channel.Channel, n)
	for i := range channels {
		channels[i] = channel.Channel{
			Name:     fmt.Sprintf("virtual_%d", i),
			DataType: telem.Int64T,
			RawKey:   key,
			Virtual:  true,
		}
	}
	channels = xtestutil.MustSucceed(dist.CreateChannels(b.Context(), channels))
	return dist, testutil.ChannelKeys(channels)
}

var paths = []struct {
	name string
	key  channel.Key
}{
	{name: "host"},
	{name: "free", key: channel.FreeKey},
}

func BenchmarkWrite(b *testing.B) {
	for _, path := range paths {
		for _, channels := range []int{1, 100, 500} {
			for _, samples := range []int{1, 1000} {
				name := fmt.Sprintf(
					"%s/channels=%d/samples=%d",
					path.name,
					channels,
					samples,
				)
				b.Run(name, func(b *testing.B) {
					dist, keys := openVirtual(b, path.key, channels)
					w := xtestutil.MustSucceed(dist.Framer.OpenWriter(
						b.Context(),
						writer.Config{
							Keys:           keys,
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						},
					))
					series := make([]telem.Series, channels)
					for i := range series {
						series[i] = telem.NewSeries(make([]int64, samples))
					}
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						// The writer stamps the series in place, so each write gets its
						// own slice.
						fr := frame.NewMulti(
							keys,
							append([]telem.Series(nil), series...),
						)
						if authorized, err := w.Write(fr); err != nil || !authorized {
							b.Fatalf(
								"write failed: authorized=%v, err=%v",
								authorized,
								err,
							)
						}
					}
					if err := w.Close(); err != nil {
						b.Fatal(err)
					}
				})
			}
		}
	}
}

func BenchmarkOpen(b *testing.B) {
	for _, path := range paths {
		for _, channels := range []int{1, 100} {
			b.Run(
				fmt.Sprintf("%s/channels=%d", path.name, channels),
				func(b *testing.B) {
					dist, keys := openVirtual(b, path.key, channels)
					cfg := writer.Config{
						Keys:           keys,
						Start:          10 * telem.SecondTS,
						ControlSubject: testSubject,
					}
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						w, err := dist.Framer.OpenWriter(b.Context(), cfg)
						if err != nil {
							b.Fatal(err)
						}
						if err = w.Close(); err != nil {
							b.Fatal(err)
						}
					}
				},
			)
		}
	}
}

// openStored opens a node with n stored channels, and returns their keys.
func openStored(b *testing.B, n int) (testutil.Node, channel.Keys) {
	b.Helper()
	gomega.RegisterTestingT(b)
	dist := testutil.OpenNode(b.Context())
	b.Cleanup(func() {
		if err := dist.Close(); err != nil {
			b.Error(err)
		}
	})
	data := make([]channel.Channel, n)
	for i := range data {
		data[i] = channel.Channel{
			Name:     fmt.Sprintf("data_%d", i),
			DataType: telem.Int64T,
		}
	}
	data = xtestutil.MustSucceed(dist.CreateChannels(b.Context(), data))
	return dist, testutil.ChannelKeys(data)
}

// storedFrame returns a frame for w of one sample at ts for each channel of keys, which
// share one clock.
func storedFrame(
	w *writer.Writer,
	keys channel.Keys,
	ts telem.TimeStamp,
) frame.Frame {
	series := make([]telem.Series, len(keys)+1)
	series[0] = telem.NewSeries([]telem.TimeStamp{ts})
	for i := range keys {
		series[i+1] = telem.NewSeries([]int64{int64(i)})
	}
	return frame.NewMulti(
		append(channel.Keys{w.Clocks()[keys[0]]}, keys...),
		series,
	)
}

// BenchmarkWriteClocks writes stored channels on many clocks: each clock times one
// channel, and each write holds every channel. Its channels count the clocks too.
func BenchmarkWriteClocks(b *testing.B) {
	for _, channels := range []int{10, 1000, 10_000} {
		b.Run(fmt.Sprintf("channels=%d", channels), func(b *testing.B) {
			benchWriteClocks(b, channels/2)
		})
	}
}

func benchWriteClocks(b *testing.B, clocks int) {
	b.Helper()
	dist, data := openStored(b, clocks)
	groups := make([]channel.Keys, clocks)
	for i := range groups {
		groups[i] = data[i : i+1]
	}
	w := xtestutil.MustSucceed(dist.Framer.OpenWriter(b.Context(), writer.Config{
		Keys:           data,
		TimeGroups:     groups,
		Start:          10 * telem.SecondTS,
		ControlSubject: testSubject,
	}))
	keys := make(channel.Keys, 0, 2*clocks)
	for _, key := range data {
		keys = append(keys, w.Clocks()[key], key)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		ts := telem.TimeStamp(i+10) * telem.SecondTS
		series := make([]telem.Series, len(keys))
		for j := range clocks {
			series[2*j] = telem.NewSeries([]telem.TimeStamp{ts})
			series[2*j+1] = telem.NewSeries([]int64{int64(j)})
		}
		if authorized, err := w.Write(frame.NewMulti(keys, series)); err != nil ||
			!authorized {
			b.Fatalf("write failed: authorized=%v, err=%v", authorized, err)
		}
	}
	b.StopTimer()
	if err := w.Close(); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkWriteStored writes stored channels through the skip predicate. With
// contended set, a writer with less authority writes the same channels once before each
// write of the holder, and Cesium skips its every write. The steps are in turn, so the
// allocations of an op do not move with scheduling. Each writer has a
// clock of its own.
func BenchmarkWriteStored(b *testing.B) {
	for _, contended := range []bool{false, true} {
		for _, channels := range []int{1, 100, 500} {
			name := fmt.Sprintf("channels=%d", channels)
			if contended {
				name += "/contended"
			}
			b.Run(name, func(b *testing.B) {
				benchWriteStored(b, channels, contended)
			})
		}
	}
}

func benchWriteStored(b *testing.B, channels int, contended bool) {
	b.Helper()
	dist, keys := openStored(b, channels)
	open := func(subject string, auth control.Authority) *writer.Writer {
		return xtestutil.MustSucceed(dist.Framer.OpenWriter(
			b.Context(),
			writer.Config{
				ControlSubject: control.Subject{Key: subject, Name: subject},
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{auth},
			},
		))
	}
	w := open("holder", control.AuthorityAbsolute)
	var (
		lw    *writer.Writer
		lower frame.Frame
	)
	if contended {
		lw = open("contender", 1)
		lower = storedFrame(lw, keys, 10*telem.SecondTS)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if lw != nil {
			if _, err := lw.Write(lower); err != nil {
				b.Fatal(err)
			}
		}
		fr := storedFrame(w, keys, telem.TimeStamp(i+10)*telem.SecondTS)
		if authorized, err := w.Write(fr); err != nil || !authorized {
			b.Fatalf("write failed: authorized=%v, err=%v", authorized, err)
		}
	}
	b.StopTimer()
	if lw != nil {
		if err := lw.Close(); err != nil {
			b.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkCommitStored writes a frame of stored channels and commits it by hand. The
// commits of old samples are late, and the others are not.
func BenchmarkCommitStored(b *testing.B) {
	for _, old := range []bool{false, true} {
		for _, channels := range []int{1, 100, 500} {
			b.Run(fmt.Sprintf("old=%t/channels=%d", old, channels), func(b *testing.B) {
				dist, keys := openStored(b, channels)
				start := 10 * telem.SecondTS
				if !old {
					start = telem.Now().Add(telem.Hour)
				}
				w := xtestutil.MustSucceed(dist.Framer.OpenWriter(
					b.Context(),
					writer.Config{
						ControlSubject:   testSubject,
						Keys:             keys,
						Start:            start,
						EnableAutoCommit: new(false),
					},
				))
				b.ReportAllocs()
				b.ResetTimer()
				for i := range b.N {
					at := start.Add(telem.TimeSpan(i) * telem.Second)
					if _, err := w.Write(storedFrame(w, keys, at)); err != nil {
						b.Fatal(err)
					}
					if _, _, err := w.Commit(); err != nil {
						b.Fatal(err)
					}
				}
				b.StopTimer()
				if err := w.Close(); err != nil {
					b.Fatal(err)
				}
			})
		}
	}
}

// BenchmarkTakeover times a takeover of virtual channels, the first write of the new
// holder, and the return of control. With contended set, the old holder writes in a
// loop meanwhile, so a takeover can land while its write is in progress, and the new
// holder's first write then waits for it.
func BenchmarkTakeover(b *testing.B) {
	for _, contended := range []bool{false, true} {
		for _, channels := range []int{1, 100} {
			name := fmt.Sprintf("channels=%d", channels)
			if contended {
				name += "/contended"
			}
			b.Run(name, func(b *testing.B) { benchTakeover(b, channels, contended) })
		}
	}
}

// virtualFrame returns a frame of one sample for each channel of keys.
func virtualFrame(keys channel.Keys) frame.Frame {
	series := make([]telem.Series, len(keys))
	for i := range series {
		series[i] = telem.NewSeries([]int64{int64(i)})
	}
	return frame.NewMulti(keys, series)
}

func benchTakeover(b *testing.B, channels int, contended bool) {
	b.Helper()
	dist, keys := openVirtual(b, 0, channels)
	open := func(subject string, auth control.Authority) *writer.Writer {
		return xtestutil.MustSucceed(dist.Framer.OpenWriter(
			b.Context(),
			writer.Config{
				ControlSubject: control.Subject{Key: subject, Name: subject},
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{auth},
				Sync:           new(true),
			},
		))
	}
	low, high := open("low", 2), open("high", 1)
	var (
		done = make(chan struct{})
		wg   sync.WaitGroup
	)
	if contended {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				if _, err := low.Write(virtualFrame(keys)); err != nil {
					b.Error(err)
					return
				}
			}
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := high.SetAuthority(writer.Config{
			Authorities: []control.Authority{3},
		}); err != nil {
			b.Fatal(err)
		}
		authorized, err := high.Write(virtualFrame(keys))
		if err != nil || !authorized {
			b.Fatalf("write failed: authorized=%v, err=%v", authorized, err)
		}
		if err := high.SetAuthority(writer.Config{
			Authorities: []control.Authority{1},
		}); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	close(done)
	wg.Wait()
	for _, w := range []*writer.Writer{low, high} {
		if err := w.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkHandoff times two handoffs of stored channels on the pointer log. In each
// op, the high writer takes the channels, writes, commits, and gives them back, and the
// low writer then writes and commits. Each writer commits before it gives the channels
// up, so no handoff carries uncommitted samples.
func BenchmarkHandoff(b *testing.B) {
	for _, channels := range []int{1, 100} {
		b.Run(fmt.Sprintf("channels=%d", channels), func(b *testing.B) {
			benchHandoff(b, channels)
		})
	}
}

func benchHandoff(b *testing.B, channels int) {
	b.Helper()
	dist, keys := openStored(b, channels)
	open := func(subject string, auth control.Authority) *writer.Writer {
		return xtestutil.MustSucceed(dist.Framer.OpenWriter(
			b.Context(),
			writer.Config{
				ControlSubject:   control.Subject{Key: subject, Name: subject},
				Keys:             keys,
				Start:            10 * telem.SecondTS,
				Authorities:      []control.Authority{auth},
				EnableAutoCommit: new(false),
				Sync:             new(true),
			},
		))
	}
	low, high := open("low", 2), open("high", 1)
	ts := 10 * telem.SecondTS
	turn := func(w *writer.Writer) {
		authorized, err := w.Write(storedFrame(w, keys, ts))
		if err != nil || !authorized {
			b.Fatalf("write failed: authorized=%v, err=%v", authorized, err)
		}
		if _, authorized, err = w.Commit(); err != nil || !authorized {
			b.Fatalf("commit failed: authorized=%v, err=%v", authorized, err)
		}
		ts += telem.SecondTS
	}
	setAuthority := func(auth control.Authority) {
		if err := high.SetAuthority(writer.Config{
			Authorities: []control.Authority{auth},
		}); err != nil {
			b.Fatal(err)
		}
	}
	turn(low)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		setAuthority(3)
		turn(high)
		setAuthority(1)
		turn(low)
	}
	b.StopTimer()
	for _, w := range []*writer.Writer{high, low} {
		if err := w.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
