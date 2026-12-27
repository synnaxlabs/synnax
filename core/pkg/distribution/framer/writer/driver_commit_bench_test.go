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
	"math"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// driverCase is one load of BenchmarkDriverFast: writers that share a total of mb MB/s.
type driverCase struct{ writers, mb int }

const (
	// commitInterval and the unconfirmed bounds are those of confirm_due in the
	// forwarder of the Driver.
	commitInterval = time.Second
	maxUnconfirmed = 1024
	minUnconfirmed = 16
	// dataChannels is the count of float32 channels of a writer, next to its times.
	dataChannels = 8
	sampleBytes  = 8 + 4*dataChannels
	// maxFrame and maxPeriod make each writer send at 25 Hz, the default of a task, or
	// faster when a frame would pass 32 KiB. 16 frames then hold at most 512 KiB, so
	// the byte rule commits as often as it can.
	maxFrame  = 32 << 10
	maxPeriod = 40 * time.Millisecond
)

// maxLoneBytes is the byte bound of a writer while the writers together hold less than
// shareBytes, from FAST_BOUND_KIB when set. Past shareBytes, the bound is sharedBytes.
var maxLoneBytes = func() int {
	if kib, err := strconv.Atoi(os.Getenv("FAST_BOUND_KIB")); err == nil {
		return kib << 10
	}
	return 512 << 10
}()

const (
	sharedBytes = 512 << 10
	shareBytes  = 256 << 20 / 16
)

// heldSent counts the bytes that all writers sent and did not commit.
var heldSent atomic.Int64

// shape returns the time between two frames of a writer and the samples in each.
func (c driverCase) shape() (period time.Duration, samples int) {
	rate := float64(c.mb) * 1e6 / float64(c.writers)
	period = min(maxPeriod, time.Duration(maxFrame/rate*float64(time.Second)))
	return period, max(int(rate*period.Seconds()/sampleBytes), 1)
}

// BenchmarkDriverFast is a temporary bench. Each op is one second of writes of each
// writer. The writers start at even steps over one second.
func BenchmarkDriverFast(b *testing.B) {
	for _, writers := range []int{1, 10, 25} {
		for _, mb := range []int{1, 5, 20} {
			c := driverCase{writers: writers, mb: mb}
			b.Run(fmt.Sprintf("mb=%d,writers=%d", mb, writers), func(b *testing.B) {
				benchDriverFast(b, c)
			})
		}
	}
}

// openFastNode opens a node on the OS file system.
func openFastNode(b *testing.B) testutil.Node {
	b.Helper()
	gomega.RegisterTestingT(b)
	layer := xtestutil.MustSucceed(storage.OpenLayer(b.Context(), storage.LayerConfig{
		Dirname:   b.TempDir(),
		Version:   "0.0.0",
		ClockKeys: newClockKeys,
	}))
	stop := xtestutil.GoRun(b.Context(), layer.Run)
	layer.TS.SetRecordedClocks(nil)
	dist := testutil.OpenNode(b.Context(), distribution.LayerConfig{Storage: layer})
	b.Cleanup(func() {
		if err := errors.Join(
			dist.Close(),
			stop(),
			layer.Close(b.Context()),
		); err != nil {
			b.Error(err)
		}
	})
	return dist
}

// fastWriter is one writer of the bench. The first sample of the first channel of a
// frame is the place of the frame in due, sent, and received.
type fastWriter struct {
	*writer.Writer
	keys                channel.Keys
	period              time.Duration
	samples             int
	values              []float32
	due, sent, received []time.Time
	calls, took         []time.Duration
}

func (w *fastWriter) write(i int, at time.Time) error {
	stamps := make([]telem.TimeStamp, w.samples)
	step := telem.TimeSpan(w.period) / telem.TimeSpan(w.samples)
	for j := range stamps {
		stamps[j] = telem.NewTimeStamp(at).Add(telem.TimeSpan(j) * step)
	}
	keys := append(channel.Keys{w.Clocks()[w.keys[0]]}, w.keys...)
	series := make([]telem.Series, 0, len(keys))
	series = append(series, telem.NewSeriesV(stamps...))
	first := slices.Clone(w.values)
	first[0] = float32(i)
	series = append(series, telem.NewSeriesV(first...))
	for range w.keys[1:] {
		series = append(series, telem.NewSeriesV(w.values...))
	}
	fr := frame.NewMulti(keys, series)
	w.sent[i] = time.Now()
	_, err := w.Write(fr)
	w.calls = append(w.calls, time.Since(w.sent[i]))
	return err
}

func (w *fastWriter) commit() error {
	start := time.Now()
	if _, authorized, err := w.Commit(); err != nil || !authorized {
		return errors.Newf("commit failed: authorized=%t, err=%v", authorized, err)
	}
	w.took = append(w.took, time.Since(start))
	return nil
}

// run writes a frame each period from begin on. It takes every frame that is due as one
// batch, and commits as confirm_due of the Driver does: once the frames since the last
// commit reach a bound, or once commitInterval passes and the batch is empty.
func (w *fastWriter) run(begin time.Time) error {
	at := func(i int) time.Time { return begin.Add(time.Duration(i) * w.period) }
	confirmed, unconfirmed := begin, 0
	commit := func() error {
		err := w.commit()
		heldSent.Add(-int64(unconfirmed * w.samples * sampleBytes))
		confirmed, unconfirmed = time.Now(), 0
		return err
	}
	for i := 0; i < len(w.due); {
		next := confirmed.Add(commitInterval)
		if unconfirmed > 0 && next.Before(at(i)) {
			time.Sleep(time.Until(next))
			if err := commit(); err != nil {
				return err
			}
			continue
		}
		wait := time.Until(at(i))
		time.Sleep(wait)
		now, end := time.Now(), i+1
		for end < len(w.due) && !at(end).After(now) {
			end++
		}
		for j := i; j < end; j++ {
			w.due[j] = at(j)
			if j == i && wait > 0 {
				// A sleep ends late, which is no delay of the writer.
				w.due[j] = now
			}
			if err := w.write(j, at(j)); err != nil {
				return err
			}
			unconfirmed++
			heldSent.Add(int64(w.samples * sampleBytes))
			bytes := unconfirmed * w.samples * sampleBytes
			// The larger bound holds only while the last commit took 1 ms or more.
			lone := sharedBytes
			if len(w.took) > 0 && w.took[len(w.took)-1] >= time.Millisecond {
				lone = maxLoneBytes
			}
			full := unconfirmed >= maxUnconfirmed ||
				(bytes >= lone && unconfirmed >= minUnconfirmed) ||
				(bytes >= sharedBytes && heldSent.Load() >= shareBytes)
			if !full && (j < end-1 || time.Since(confirmed) < commitInterval) {
				continue
			}
			if err := commit(); err != nil {
				return err
			}
		}
		i = end
	}
	return nil
}

func benchDriverFast(b *testing.B, c driverCase) {
	b.Helper()
	heldSent.Store(0)
	dist := openFastNode(b)
	writers := c.writers
	period, samples := c.shape()
	channels := make([]channel.Channel, writers*dataChannels)
	for i := range channels {
		channels[i] = channel.Channel{
			Name:     fmt.Sprintf("data_%d", i),
			DataType: telem.Float32T,
		}
	}
	channels = xtestutil.MustSucceed(dist.CreateChannels(b.Context(), channels))
	keys := testutil.ChannelKeys(channels)
	streamer := xtestutil.MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
		Keys:        keys,
		SendOpenAck: new(true),
	}))
	_, out := confluencetestutil.Attach(streamer, 1)
	sCtx, cancel := signal.WithCancel(b.Context())
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	closer := signal.NewHardShutdown(sCtx, cancel)
	<-out.Outlet()

	n := int(time.Duration(b.N) * time.Second / period)
	ws := make([]*fastWriter, writers)
	byKey := make(map[channel.Key]*fastWriter, writers)
	for i := range ws {
		own := keys[i*dataChannels : (i+1)*dataChannels]
		ws[i] = &fastWriter{
			Writer: xtestutil.MustSucceed(dist.Framer.OpenWriter(
				b.Context(),
				writer.Config{
					Keys:           own,
					Start:          telem.Now(),
					ControlSubject: testSubject,
				},
			)),
			keys:     own,
			period:   period,
			samples:  samples,
			values:   make([]float32, samples),
			due:      make([]time.Time, n),
			sent:     make([]time.Time, n),
			received: make([]time.Time, n),
		}
		byKey[own[0]] = ws[i]
	}

	b.ResetTimer()
	left, received := n*writers, make(chan struct{})
	go func() {
		defer close(received)
		for res := range out.Outlet() {
			now := time.Now()
			for key, series := range res.Frame.Entries() {
				w, ok := byKey[key]
				if !ok {
					continue
				}
				// The relay can join frames, so each frame starts a stretch of samples.
				values := series.Unmarshal[float32]()
				for k := 0; k < len(values); k += w.samples {
					w.received[int(values[k])] = now
					left--
				}
			}
			if left == 0 {
				return
			}
		}
	}()
	var wg sync.WaitGroup
	begin := time.Now()
	for i, w := range ws {
		at := begin.Add(time.Duration(i) * time.Second / time.Duration(writers))
		wg.Go(func() {
			if err := w.run(at); err != nil {
				b.Error(err)
			}
		})
	}
	wg.Wait()
	b.StopTimer()
	for _, w := range ws {
		if err := w.Close(); err != nil {
			b.Error(err)
		}
	}
	// The frames of closed writers are in the relay, so the rest comes at once.
	select {
	case <-received:
	case <-time.After(time.Second):
	}
	if err := closer.Close(); err != nil {
		b.Error(err)
	}
	<-received
	if !b.Failed() {
		reportDriverFast(b, ws)
	}
}

// lateAfter is the delay past which a frame counts as late.
const lateAfter = 50 * time.Millisecond

// reportDriverFast reports the delays and the commit times of ws. The tail metric holds
// the due delays of the last quarter of the writes, so a writer that falls behind has a
// tail far above its due.
func reportDriverFast(b *testing.B, ws []*fastWriter) {
	b.Helper()
	var due, tail, call, commits []time.Duration
	missed, late, frames := 0, 0, 0
	for _, w := range ws {
		frames += len(w.received)
		for i, at := range w.received {
			if at.IsZero() {
				missed++
				continue
			}
			if i == 0 {
				continue
			}
			d := at.Sub(w.due[i])
			due = append(due, d)
			if d > lateAfter {
				late++
			}
			if i >= len(w.received)*3/4 {
				tail = append(tail, d)
			}
		}
		call = append(call, w.calls[1:]...)
		commits = append(commits, w.took...)
	}
	b.ReportMetric(float64(frames), "frames")
	b.ReportMetric(float64(missed), "missed")
	b.ReportMetric(float64(late), "late")
	b.ReportMetric(float64(len(commits))/float64(b.N), "commits/s")
	reportFastPercentiles(b, "due", due)
	reportFastPercentiles(b, "tail", tail)
	reportFastPercentiles(b, "call", call)
	reportFastPercentiles(b, "commit", commits)
}

// reportFastPercentiles reports the p50, p99, and p100 of took, or nothing when took is
// empty.
func reportFastPercentiles(b *testing.B, name string, took []time.Duration) {
	b.Helper()
	if len(took) == 0 {
		return
	}
	slices.Sort(took)
	for _, p := range []int{50, 99, 100} {
		i := int(math.Ceil(float64(p)/100*float64(len(took)))) - 1
		b.ReportMetric(
			float64(took[i].Microseconds()),
			fmt.Sprintf("%s-p%d-µs", name, p),
		)
	}
}
