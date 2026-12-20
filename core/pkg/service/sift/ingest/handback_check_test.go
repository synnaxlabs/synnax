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

var _ = Describe("Handback check", func() {
	DescribeTable("Should send the earlier values that a writer writes after a "+
		"writer with a higher authority sent later values", func(ctx SpecContext, reopen bool) {
		server := MustOpen(fake.Open(fake.Config{}))
		conn := MustOpen(grpc.NewClient(
			server.Address(),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		))
		rec := &recorder{}
		idx := createIndex(ctx)
		ch := createData(ctx, idx, telem.Float64T)
		newEngine := func() *ingest.Engine {
			return MustSucceed(ingest.New(ctx, ingest.Config{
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
		}
		e := newEngine()
		done := make(chan error, 1)
		go func() { done <- e.Stream(ctx, ingest.Positions{idx.Key(): at(0)}, nil) }()
		start := telem.Now()
		Eventually(func() telem.TimeStamp { return rec.last().Through }).
			Should(BeNumerically(">", start))
		keys := channel.Keys{idx.Key(), ch.Key()}
		open := func(from telem.TimeStamp, authority control.Authority) *framer.Writer {
			GinkgoHelper()
			return MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          from,
				Authorities:    []control.Authority{authority, authority},
				ControlSubject: testSubject,
			}))
		}
		refused := 0
		var writeErr error
		writeAt := func(w *framer.Writer, i int) {
			ok, err := w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesV(at(i)),
				telem.NewSeriesV(float64(i)),
			}))
			if err != nil || !ok {
				refused++
				writeErr = err
			}
		}
		points := func() []fake.Point { return server.Points("stand", ch.Name) }
		var (
			a              *framer.Writer
			openErr, aErr  error
		)
		if !reopen {
			a = open(at(1), 100)
		}
		b := open(at(10), 200)
		writeAt(b, 10)
		writeAt(b, 11)
		Eventually(points).Should(HaveLen(2))
		Expect(b.Close()).To(Succeed())
		if reopen {
			a, openErr = framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          at(1),
				Authorities:    []control.Authority{100, 100},
				ControlSubject: testSubject,
			})
		}
		if a != nil {
			writeAt(a, 1)
			writeAt(a, 2)
			aErr = a.Close()
		}
		stored := func() int {
			it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   channel.Keys{ch.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			n := 0
			for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; ok = it.Next(
				framer.IteratorAutoSpan,
			) {
				for _, s := range it.Value().Get(ch.Key()).Series {
					n += int(s.Len())
				}
			}
			Expect(it.Close()).To(Succeed())
			return n
		}
		n := stored()
		for deadline := time.Now().Add(2 * time.Second); n < 4 &&
			time.Now().Before(deadline); n = stored() {
			time.Sleep(50 * time.Millisecond)
		}
		live := len(points())
		for deadline := time.Now().Add(3 * time.Second); live < n &&
			time.Now().Before(deadline); live = len(points()) {
			time.Sleep(50 * time.Millisecond)
		}
		e.Stop()
		Eventually(done).Should(Receive(Succeed()))
		Expect(newEngine().Upload(
			ctx,
			telem.TimeRange{Start: at(0), End: at(12)},
			nil,
		)).To(Succeed())
		unique := make(map[time.Time]bool)
		for _, p := range points() {
			unique[p.Time] = true
		}
		GinkgoWriter.Printf(
			"RESULT reopen=%t stored=%d siftLive=%d afterUpload=%d "+
				"lateOpen=%v lateRefused=%d lateWrite=%v lateClose=%v\n",
			reopen, n, live, len(unique), openErr, refused, writeErr, aErr,
		)
		Expect(live).To(Equal(n))
	},
		Entry("when the first writer stays open and gets control back", false),
		Entry("when a new writer opens after the later writer closes", true),
	)
})
