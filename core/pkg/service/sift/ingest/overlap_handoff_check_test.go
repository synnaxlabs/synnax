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
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

var _ = Describe("Overlap handoff check", func() {
	DescribeTable("Should store and send, or refuse with an error, the values of a "+
		"writer whose own stamps overlap the stretch that a Core-stamped writer sent",
		func(ctx SpecContext, firstStaysOpen bool) {
			server := MustOpen(fake.Open(fake.Config{}))
			conn := MustOpen(grpc.NewClient(
				server.Address(),
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			))
			rec := &recorder{}
			idx := createIndex(ctx)
			cmd := createData(ctx, idx, telem.Float64T)
			e := MustSucceed(ingest.New(ctx, ingest.Config{
				DB:                 db,
				Framer:             framerSvc,
				Channel:            channelSvc,
				Conn:               conn,
				Asset:              "stand",
				Keys:               channel.Keys{cmd.Key()},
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
			start := telem.Now()
			from0 := ingest.Positions{idx.Key(): start - telem.TimeStamp(telem.Minute)}
			go func() { done <- e.Stream(ctx, from0, nil) }()
			Eventually(func() telem.TimeStamp { return rec.last().Through }).
				Should(BeNumerically(">", start))
			points := func() []fake.Point { return server.Points("stand", cmd.Name) }
			// The first writer stamps on the Core, as the Console and Python do.
			console := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{cmd.Key()},
				Start:          telem.Now(),
				AutoIndex:      new(true),
				Authorities:    []control.Authority{100},
				ControlSubject: testSubject,
			}))
			const consoleCount = 5
			for i := range consoleCount {
				Expect(MustSucceed(console.Write(
					frame.NewUnary(cmd.Key(), telem.NewSeriesV(float64(i))),
				))).To(BeTrue())
				time.Sleep(20 * time.Millisecond)
			}
			Eventually(points).Should(HaveLen(consoleCount))
			var consoleErr error
			if !firstStaysOpen {
				consoleErr = console.Close()
			}
			stamps := func() []telem.TimeStamp {
				it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
					Keys:   channel.Keys{idx.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				var out []telem.TimeStamp
				for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; ok = it.Next(
					framer.IteratorAutoSpan,
				) {
					for _, s := range it.Value().Get(idx.Key()).Series {
						out = append(out, s.Unmarshal[telem.TimeStamp]()...)
					}
				}
				Expect(it.Close()).To(Succeed())
				return out
			}
			before := stamps()
			Expect(before).To(HaveLen(consoleCount))
			// The second writer stamps its own times on a host whose clock is 30ms
			// behind, so its stamps fall inside the stretch that the first one wrote.
			from := before[consoleCount-1] - 30*telem.MillisecondTS
			arc, openErr := framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{idx.Key(), cmd.Key()},
				Start:          from,
				Authorities:    []control.Authority{200, 200},
				ControlSubject: testSubject,
			})
			const arcCount = 3
			refused := 0
			var writeErr, arcErr error
			if openErr == nil {
				for i := range arcCount {
					ok, err := arc.Write(frame.NewMulti(
						channel.Keys{idx.Key(), cmd.Key()},
						[]telem.Series{
							telem.NewSeriesV(from + telem.TimeStamp(i)*telem.MillisecondTS),
							telem.NewSeriesV(float64(100 + i)),
						},
					))
					if err != nil || !ok {
						refused++
						if err != nil {
							writeErr = err
						}
					}
				}
				arcErr = arc.Close()
			}
			if firstStaysOpen {
				consoleErr = console.Close()
			}
			var stored int
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
				stored = len(stamps())
				time.Sleep(50 * time.Millisecond)
			}
			sent := len(points())
			for deadline := time.Now().Add(3 * time.Second); sent != stored &&
				time.Now().Before(deadline); sent = len(points()) {
				time.Sleep(50 * time.Millisecond)
			}
			GinkgoWriter.Printf(
				"RESULT firstStaysOpen=%t console=%d arcWrites=%d stored=%d sift=%d "+
					"arcOpen=%v refusedWrites=%d writeErr=%v arcClose=%v consoleClose=%v\n",
				firstStaysOpen, consoleCount, arcCount, stored, sent,
				openErr, refused, writeErr, arcErr, consoleErr,
			)
			e.Stop()
			Eventually(done).Should(Receive(Succeed()))
			Expect(sent).To(Equal(stored))
		},
		Entry("when the Core-stamped writer closes first", false),
		Entry("when the Core-stamped writer stays open", true),
	)
})
