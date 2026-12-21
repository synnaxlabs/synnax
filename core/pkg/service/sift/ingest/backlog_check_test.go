// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ingest_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// After an outage, the Driver opens a live writer at the current time, then stores the
// samples of the outage behind it with a persist only writer of the same subject.
var _ = Describe("Backlog check", func() {
	var (
		server  *fake.Server
		rec     *recorder
		idx, ch channel.Channel
		start   func(context.Context, ingest.Positions, ingest.ChannelPositions) func()
		write   func(*framer.Writer, ...int)
		live    *framer.Writer
	)

	open := func(
		ctx context.Context,
		s int,
		mode framer.WriterMode,
		autoCommit bool,
	) *framer.Writer {
		GinkgoHelper()
		// The context of a BeforeEach ends with it, and would close the live writer.
		return MustSucceed(framerSvc.OpenWriter(
			context.WithoutCancel(ctx),
			framer.WriterConfig{
				Keys:             channel.Keys{idx.Key(), ch.Key()},
				Start:            at(s),
				Mode:             mode,
				ControlSubject:   testSubject,
				EnableAutoCommit: new(autoCommit),
			},
		))
	}

	points := func(seconds ...int) []fake.Point {
		pts := make([]fake.Point, len(seconds))
		for i, s := range seconds {
			pts[i] = point(at(s), float64(s))
		}
		return pts
	}

	sent := func() []fake.Point { return server.Points("stand", ch.Name) }

	// storeOutage stores the samples at 5, 6, and 7 s behind the live writer.
	storeOutage := func(ctx context.Context) {
		GinkgoHelper()
		backlog := open(ctx, 5, framer.WriterModePersistOnly, false)
		for _, seconds := range [][]int{{5, 6}, {7}} {
			write(backlog, seconds...)
			_, authorized := MustSucceed2(backlog.Commit())
			Expect(authorized).To(BeTrue())
		}
		Expect(backlog.Close()).To(Succeed())
	}

	// expectStored asserts that storage holds the values, so only Sift can miss one.
	expectStored := func(ctx context.Context, want ...float64) {
		GinkgoHelper()
		it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   channel.Keys{ch.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		var stored []float64
		for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; ok = it.Next(
			framer.IteratorAutoSpan,
		) {
			for _, s := range it.Value().Get(ch.Key()).Series {
				stored = append(stored, s.Unmarshal[float64]()...)
			}
		}
		Expect(it.Close()).To(Succeed())
		GinkgoWriter.Printf("Storage holds: %v\n", stored)
		Expect(stored).To(Equal(want))
	}

	// expectOnce asserts that Sift gets each sample at seconds, and no sample twice.
	expectOnce := func(seconds ...int) {
		GinkgoHelper()
		defer func() {
			var got []any
			for _, p := range sent() {
				got = append(got, p.Value)
			}
			GinkgoWriter.Printf("Sift got: %v\n", got)
		}()
		Eventually(sent).WithTimeout(5 * time.Second).
			Should(ConsistOf(points(seconds...)))
		Consistently(sent, 200*time.Millisecond).Should(ConsistOf(points(seconds...)))
		Expect(server.Invalid()).To(BeEmpty())
	}

	BeforeEach(func(ctx SpecContext) {
		server = MustOpen(fake.Open(fake.Config{}))
		conn := MustOpen(grpc.NewClient(
			server.Address(),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		))
		rec = &recorder{}
		idx = createIndex(ctx)
		ch = createData(ctx, idx, telem.Float64T)
		write = func(w *framer.Writer, seconds ...int) {
			GinkgoHelper()
			var (
				stamps = make([]telem.TimeStamp, len(seconds))
				values = make([]float64, len(seconds))
			)
			for i, s := range seconds {
				stamps[i], values[i] = at(s), float64(s)
			}
			Expect(MustSucceed(w.Write(frame.NewMulti(
				channel.Keys{idx.Key(), ch.Key()},
				[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
			)))).To(BeTrue())
		}
		start = func(
			ctx context.Context,
			from ingest.Positions,
			behind ingest.ChannelPositions,
		) func() {
			GinkgoHelper()
			e := MustSucceed(ingest.New(ctx, ingest.Config{
				DB:                 db,
				Framer:             framerSvc,
				Channel:            channelSvc,
				Conn:               conn,
				Asset:              "stand",
				Keys:               channel.Keys{ch.Key()},
				OnCheckpoint:       rec.onCheckpoint,
				OnRetry:            rec.onRetry,
				OnRunRetry:         rec.onRunRetry,
				CheckpointInterval: 10 * telem.Millisecond,
				Retry: breaker.Config{
					BaseInterval: 5 * time.Millisecond,
					MaxRetries:   breaker.InfiniteRetries,
				},
			}))
			done := make(chan error, 1)
			go func() { done <- e.Stream(ctx, from, behind) }()
			return func() {
				GinkgoHelper()
				e.Stop()
				Eventually(done).Should(Receive(Succeed()))
			}
		}
		live = open(ctx, 10, framer.WriterModePersistStream, true)
		DeferCleanup(func() { Expect(live.Close()).To(Succeed()) })
	})

	// streamLive starts an engine and waits until Sift confirms the live samples.
	streamLive := func(ctx context.Context) (stop func()) {
		GinkgoHelper()
		opened := telem.Now()
		stop = start(ctx, ingest.Positions{idx.Key(): at(0)}, nil)
		Eventually(func() telem.TimeStamp { return rec.last().Through }).
			Should(BeNumerically(">", opened))
		write(live, 10, 11)
		Eventually(sent).Should(Equal(points(10, 11)))
		Eventually(func() telem.TimeStamp { return rec.last().Positions[idx.Key()] }).
			Should(Equal(at(11) + 1))
		return stop
	}

	It("Should send the samples of an outage stored behind the live writer",
		func(ctx SpecContext) {
			stop := streamLive(ctx)
			storeOutage(ctx)
			write(live, 12)
			Eventually(sent).Should(ContainElement(point(at(12), 12.0)))
			expectStored(ctx, 5, 6, 7, 10, 11, 12)
			expectOnce(5, 6, 7, 10, 11, 12)
			stop()
		})

	It("Should send the samples that a writer which also streams stores at an "+
		"earlier time", func(ctx SpecContext) {
		stop := streamLive(ctx)
		Expect(live.Close()).To(Succeed())
		handback := open(ctx, 5, framer.WriterModePersistStream, false)
		write(handback, 5, 6, 7)
		_, authorized := MustSucceed2(handback.Commit())
		Expect(authorized).To(BeTrue())
		Expect(handback.Close()).To(Succeed())
		live = open(ctx, 12, framer.WriterModePersistStream, true)
		write(live, 12)
		Eventually(sent).Should(ContainElement(point(at(12), 12.0)))
		expectStored(ctx, 5, 6, 7, 10, 11, 12)
		expectOnce(5, 6, 7, 10, 11, 12)
		stop()
	})

	It("Should send them once when the engine restarts after they are stored",
		func(ctx SpecContext) {
			stop := streamLive(ctx)
			storeOutage(ctx)
			write(live, 12)
			Eventually(sent).Should(ContainElement(point(at(12), 12.0)))
			stop()
			cp := rec.last()
			stop = start(ctx, cp.Positions, cp.Behind)
			write(live, 13)
			Eventually(sent).Should(ContainElement(point(at(13), 13.0)))
			expectStored(ctx, 5, 6, 7, 10, 11, 12, 13)
			expectOnce(5, 6, 7, 10, 11, 12, 13)
			stop()
		})

	It("Should send them once when they are stored while the engine is stopped",
		func(ctx SpecContext) {
			streamLive(ctx)()
			storeOutage(ctx)
			cp := rec.last()
			stop := start(ctx, cp.Positions, cp.Behind)
			write(live, 12)
			Eventually(sent).Should(ContainElement(point(at(12), 12.0)))
			expectStored(ctx, 5, 6, 7, 10, 11, 12)
			expectOnce(5, 6, 7, 10, 11, 12)
			stop()
		})
})
