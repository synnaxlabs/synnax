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
	"io"
	"math"
	"slices"
	"sync"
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

// relayCase is one load of BenchmarkRelayDelay.
type relayCase struct {
	writers int
	period  time.Duration
	// commits makes each writer call Commit after each second of writes, about as the
	// live writer of the Driver does. The Driver counts the second from its last
	// Commit, so it falls less far behind when a Commit takes longer than that.
	commits bool
	// spread starts the writers at even steps over one second. They otherwise start at
	// even steps over one period, so their commits come at once.
	spread bool
}

// perSecond returns the count of writes of each writer in one second.
func (c relayCase) perSecond() int { return int(time.Second / c.period) }

func (c relayCase) name() string {
	return fmt.Sprintf(
		"commits=%t/period=%s/writers=%d/spread=%t",
		c.commits, c.period, c.writers, c.spread,
	)
}

// BenchmarkRelayDelay times how long a streamer waits for the frames of auto commit
// writers on the OS file system. Each op is one second of writes of each writer. A
// writer that a Commit holds sends the writes that came due meanwhile right after it.
// The due metrics count from the time a write was due, so they hold that wait, and the
// write metrics from the call to Write. Neither holds the first write of a writer. The
// relay drops frames for a streamer that falls behind, and missed counts those writes.
func BenchmarkRelayDelay(b *testing.B) {
	const driver = 25 * time.Millisecond
	for _, c := range []relayCase{
		{writers: 1, period: driver},
		{writers: 100, period: driver},
		{writers: 1, period: driver, commits: true},
		{writers: 1, period: time.Millisecond, commits: true},
		{writers: 10, period: driver, commits: true},
		{writers: 100, period: driver, commits: true},
		{writers: 100, period: driver, commits: true, spread: true},
	} {
		b.Run(c.name(), func(b *testing.B) { benchRelayDelay(b, c) })
	}
}

// openDiskNode opens a node on the OS file system.
func openDiskNode(b *testing.B) testutil.Node {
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

// relayWriter is one writer of BenchmarkRelayDelay. The value of each sample is its
// place in due, sent, and received.
type relayWriter struct {
	*writer.Writer
	key                 channel.Key
	due, sent, received []time.Time
	commits             []time.Duration
}

// run writes a sample each period from begin on, and commits after each perCommit
// writes when perCommit is not zero.
func (w *relayWriter) run(begin time.Time, period time.Duration, perCommit int) error {
	for i := range w.due {
		at := begin.Add(time.Duration(i) * period)
		w.due[i] = at
		if wait := time.Until(at); wait > 0 {
			time.Sleep(wait)
			// A sleep ends late, which is no delay of the writer.
			w.due[i] = time.Now()
		}
		fr := frame.NewMulti(
			channel.Keys{w.Clocks()[w.key], w.key},
			[]telem.Series{
				telem.NewSeriesV(telem.NewTimeStamp(at)),
				telem.NewSeriesV(int64(i)),
			},
		)
		w.sent[i] = time.Now()
		if _, err := w.Write(fr); err != nil {
			return err
		}
		if perCommit == 0 || (i+1)%perCommit != 0 {
			continue
		}
		start := time.Now()
		if _, authorized, err := w.Commit(); err != nil {
			return err
		} else if !authorized {
			return errors.New("commit was not authorized")
		}
		w.commits = append(w.commits, time.Since(start))
	}
	return nil
}

func createDataChannels(
	b *testing.B,
	dist testutil.Node,
	count int,
) channel.Keys {
	b.Helper()
	channels := make([]channel.Channel, count)
	for i := range channels {
		channels[i] = channel.Channel{
			Name:     fmt.Sprintf("data_%d", i),
			DataType: telem.Int64T,
		}
	}
	return testutil.ChannelKeys(
		xtestutil.MustSucceed(dist.CreateChannels(b.Context(), channels)),
	)
}

// openRelayStreamer opens a streamer of keys. The outlet closes once closer closes.
func openRelayStreamer(
	b *testing.B,
	dist testutil.Node,
	keys channel.Keys,
) (responses <-chan framer.StreamerResponse, closer io.Closer) {
	b.Helper()
	streamer := xtestutil.MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
		Keys:        keys,
		SendOpenAck: new(true),
	}))
	_, out := confluencetestutil.Attach(streamer, 1)
	sCtx, cancel := signal.WithCancel(b.Context())
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	<-out.Outlet()
	return out.Outlet(), signal.NewHardShutdown(sCtx, cancel)
}

// openRelayWriters opens a writer of each key that sends the given count of writes.
func openRelayWriters(
	b *testing.B,
	dist testutil.Node,
	keys channel.Keys,
	writes int,
) []*relayWriter {
	b.Helper()
	ws := make([]*relayWriter, len(keys))
	for i, key := range keys {
		ws[i] = &relayWriter{
			Writer: xtestutil.MustSucceed(dist.Framer.OpenWriter(
				b.Context(),
				writer.Config{
					Keys:           channel.Keys{key},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				},
			)),
			key:      key,
			due:      make([]time.Time, writes),
			sent:     make([]time.Time, writes),
			received: make([]time.Time, writes),
		}
	}
	return ws
}

// receiveRelayed sets the time that each sample of ws arrives, until all of them have
// or responses closes. It returns the count of samples that did not arrive.
func receiveRelayed(
	responses <-chan framer.StreamerResponse,
	ws []*relayWriter,
) (missed int) {
	byKey := make(map[channel.Key]*relayWriter, len(ws))
	for _, w := range ws {
		byKey[w.key] = w
		missed += len(w.received)
	}
	for res := range responses {
		now := time.Now()
		for key, series := range res.Frame.Entries() {
			w, ok := byKey[key]
			if !ok {
				continue
			}
			for _, i := range series.Unmarshal[int64]() {
				w.received[i] = now
				missed--
			}
		}
		if missed == 0 {
			return 0
		}
	}
	return missed
}

// runRelayWriters runs the writes of ws, and returns when all of them are done.
func runRelayWriters(b *testing.B, ws []*relayWriter, c relayCase) {
	b.Helper()
	var perCommit int
	if c.commits {
		perCommit = c.perSecond()
	}
	begin, over := time.Now(), c.period
	if c.spread {
		over = time.Second
	}
	var wg sync.WaitGroup
	for i, w := range ws {
		at := begin.Add(time.Duration(i) * over / time.Duration(len(ws)))
		wg.Go(func() {
			if err := w.run(at, c.period, perCommit); err != nil {
				b.Error(err)
			}
		})
	}
	wg.Wait()
}

func benchRelayDelay(b *testing.B, c relayCase) {
	b.Helper()
	dist := openDiskNode(b)
	keys := createDataChannels(b, dist, c.writers)
	responses, closer := openRelayStreamer(b, dist, keys)
	ws := openRelayWriters(b, dist, keys, b.N*c.perSecond())

	b.ResetTimer()
	var missed int
	received := make(chan struct{})
	go func() {
		defer close(received)
		missed = receiveRelayed(responses, ws)
	}()
	runRelayWriters(b, ws, c)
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
		b.ReportMetric(float64(missed), "missed")
		reportRelayDelay(b, ws)
	}
}

func reportRelayDelay(b *testing.B, ws []*relayWriter) {
	b.Helper()
	var first, due, write, commits []time.Duration
	for _, w := range ws {
		for i, at := range w.received {
			switch {
			case at.IsZero():
			case i == 0:
				first = append(first, at.Sub(w.sent[i]))
			default:
				due = append(due, at.Sub(w.due[i]))
				write = append(write, at.Sub(w.sent[i]))
			}
		}
		commits = append(commits, w.commits...)
	}
	reportPercentiles(b, "first", first)
	reportPercentiles(b, "due", due)
	reportPercentiles(b, "write", write)
	reportPercentiles(b, "commit", commits)
}

// reportPercentiles reports the p50, p99, and p100 of took, or nothing when took is
// empty.
func reportPercentiles(b *testing.B, name string, took []time.Duration) {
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
