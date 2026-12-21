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

var _ = Describe("Hold check", func() {
	DescribeTable("Should send the second frame of a writer that commits the first "+
		"frame, then the second", func(ctx SpecContext, drop bool) {
		server := MustOpen(fake.Open(fake.Config{}))
		conn := MustOpen(grpc.NewClient(
			server.Address(),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		))
		rec := &recorder{}
		idx := createIndex(ctx)
		ch := createData(ctx, idx, telem.Float64T)
		other := createData(ctx, idx, telem.Float64T)
		e := MustSucceed(ingest.New(ctx, ingest.Config{
			DB:                 db,
			Framer:             framerSvc,
			Channel:            channelSvc,
			Conn:               conn,
			Asset:              "stand",
			Keys:               channel.Keys{ch.Key(), other.Key()},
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
		go func() { done <- e.Stream(ctx, ingest.Positions{idx.Key(): at(0)}, nil) }()
		start := telem.Now()
		Eventually(func() telem.TimeStamp { return rec.last().Through }).
			Should(BeNumerically(">", start))
		points := func(name string) func() []fake.Point {
			return func() []fake.Point { return server.Points("stand", name) }
		}
		const count = 1100
		writeOther := func(i int) {
			GinkgoHelper()
			write(ctx, idx, []telem.TimeStamp{at(i + 1)},
				map[channel.Key]telem.Series{other.Key(): telem.NewSeriesV(float64(i))})
		}
		writeOther(0)
		writeOther(1)
		Eventually(points(other.Name)).Should(HaveLen(2))
		if drop {
			// A paused Sift fills the live buffer, so the stream drops the next frames.
			server.Pause()
			writeOther(2)
			Consistently(points(other.Name), 50*time.Millisecond).Should(HaveLen(2))
		} else {
			writeOther(2)
		}
		for i := 3; i < count; i++ {
			writeOther(i)
		}
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:             channel.Keys{ch.Key()},
			Start:            at(1),
			ControlSubject:   testSubject,
			EnableAutoCommit: new(false),
		}))
		Expect(
			MustSucceed(w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV(1.0, 2.0)))),
		).
			To(BeTrue())
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(
			MustSucceed(w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV(3.0, 4.0)))),
		).
			To(BeTrue())
		if drop {
			server.Resume()
		}
		Eventually(points(ch.Name)).WithTimeout(10 * time.Second).
			Should(Equal([]fake.Point{point(at(1), 1.0), point(at(2), 2.0)}))
		behind := func() ingest.ChannelPositions { return rec.last().Behind }
		_, authorized = MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		// Synnax stores all four values, so only Sift can miss the last two.
		it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   channel.Keys{ch.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		var stored []float64
		for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; ok = it.Next(
			framer.IteratorAutoSpan,
		) {
			for _, sr := range it.Value().Get(ch.Key()).Series {
				for i := range int(sr.Len()) {
					stored = append(stored, MustSucceed(telem.ValueAs[float64](sr, i)))
				}
			}
		}
		Expect(it.Close()).To(Succeed())
		Expect(stored).To(Equal([]float64{1, 2, 3, 4}))
		Eventually(
			points(ch.Name),
		).WithTimeout(5 * time.Second).
			Should(Equal([]fake.Point{
				point(at(1), 1.0),
				point(at(2), 2.0),
				point(at(3), 3.0),
				point(at(4), 4.0),
			}))
		Eventually(behind).ShouldNot(HaveKey(ch.Key()))
		e.Stop()
		Eventually(done).Should(Receive(Succeed()))
		Expect(server.Points("stand", other.Name)).To(HaveLen(count))
		Expect(server.Invalid()).To(BeEmpty())
	},
		Entry("when the live stream drops both frames", true),
		Entry("when the live stream carries both frames", false),
	)
})
