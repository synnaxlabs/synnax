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

// driverCase is one load of BenchmarkDriverCommit: auto writers that only auto commit,
// and commit writers that also call Commit with the timing of the Driver.
type driverCase struct{ auto, commit int }

const (
	driverPeriod = 25 * time.Millisecond
	// commitInterval and maxUnconfirmed are the bounds of confirm_due in the forwarder
	// of the Driver.
	commitInterval = time.Second
	maxUnconfirmed = 1024
)

// BenchmarkDriverCommit is a temporary bench. Each op is one second of writes of each
// writer. The writers start at even steps over one second. With auto writers, the
// delays and the missed writes are of them alone.
func BenchmarkDriverCommit(b *testing.B) {
	for _, c := range []driverCase{
		{commit: 1},
		{commit: 10},
		{commit: 25},
		{commit: 50},
		{commit: 100},
		{commit: 200},
		{commit: 400},
	} {
		b.Run(fmt.Sprintf("auto=%d,commit=%d", c.auto, c.commit), func(b *testing.B) {
			benchDriverCommit(b, c)
		})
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

// relayWriter is one writer of the bench. The value of each sample is its place in due,
// sent, and received.
type relayWriter struct {
	*writer.Writer
	key                 channel.Key
	commits             bool
	due, sent, received []time.Time
	calls, took         []time.Duration
}

func (w *relayWriter) write(i int, at time.Time) error {
	fr := frame.NewMulti(
		channel.Keys{w.Clocks()[w.key], w.key},
		[]telem.Series{
			telem.NewSeriesV(telem.NewTimeStamp(at)),
			telem.NewSeriesV(int64(i)),
		},
	)
	w.sent[i] = time.Now()
	_, err := w.Write(fr)
	w.calls = append(w.calls, time.Since(w.sent[i]))
	return err
}

func (w *relayWriter) commit() error {
	start := time.Now()
	if _, authorized, err := w.Commit(); err != nil || !authorized {
		return errors.Newf("commit failed: authorized=%t, err=%v", authorized, err)
	}
	w.took = append(w.took, time.Since(start))
	return nil
}

// run writes a sample each driverPeriod from begin on. It takes every write that is due
// as one batch. A writer that commits does so as confirm_due of the Driver: once
// commitInterval passes since its last commit ended and the batch is empty, also while
// it waits for a write, or after maxUnconfirmed writes.
func (w *relayWriter) run(begin time.Time) error {
	at := func(i int) time.Time {
		return begin.Add(time.Duration(i) * driverPeriod)
	}
	confirmed, unconfirmed := begin, 0
	for i := 0; i < len(w.due); {
		next := confirmed.Add(commitInterval)
		if w.commits && unconfirmed > 0 && next.Before(at(i)) {
			time.Sleep(time.Until(next))
			if err := w.commit(); err != nil {
				return err
			}
			confirmed, unconfirmed = time.Now(), 0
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
			passed := j == end-1 && time.Since(confirmed) >= commitInterval
			if !w.commits || (unconfirmed < maxUnconfirmed && !passed) {
				continue
			}
			if err := w.commit(); err != nil {
				return err
			}
			confirmed, unconfirmed = time.Now(), 0
		}
		i = end
	}
	return nil
}

func benchDriverCommit(b *testing.B, c driverCase) {
	b.Helper()
	dist := openDiskNode(b)
	writers := c.auto + c.commit
	channels := make([]channel.Channel, writers)
	for i := range channels {
		channels[i] = channel.Channel{
			Name:     fmt.Sprintf("data_%d", i),
			DataType: telem.Int64T,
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

	const perSecond = int(time.Second / driverPeriod)
	n := b.N * perSecond
	ws := make([]*relayWriter, writers)
	byKey := make(map[channel.Key]*relayWriter, writers)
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
			commits:  i >= c.auto,
			due:      make([]time.Time, n),
			sent:     make([]time.Time, n),
			received: make([]time.Time, n),
		}
		byKey[key] = ws[i]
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
				for _, i := range series.Unmarshal[int64]() {
					w.received[i] = now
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
		timed := ws
		if c.auto > 0 {
			timed = ws[:c.auto]
		}
		reportDriverCommit(b, timed, ws)
	}
}

// reportDriverCommit reports the delays of timed and the commit times of all. The early
// and late metrics hold the due delays of the second and the last quarter of the
// writes, so a writer that falls behind has a late far above its early.
func reportDriverCommit(b *testing.B, timed, all []*relayWriter) {
	b.Helper()
	var due, early, late, write, call, commits []time.Duration
	missed := 0
	for _, w := range timed {
		n := len(w.received)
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
			write = append(write, at.Sub(w.sent[i]))
			if i >= n/4 && i < n/2 {
				early = append(early, d)
			} else if i >= n*3/4 {
				late = append(late, d)
			}
		}
		call = append(call, w.calls[1:]...)
	}
	for _, w := range all {
		commits = append(commits, w.took...)
	}
	b.ReportMetric(float64(missed), "missed")
	b.ReportMetric(float64(len(commits)), "commits")
	reportPercentiles(b, "due", due)
	reportPercentiles(b, "early", early)
	reportPercentiles(b, "late", late)
	reportPercentiles(b, "write", write)
	reportPercentiles(b, "call", call)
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
