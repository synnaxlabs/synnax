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

// dropMode is how the writers of the data channel write it and its index.
type dropMode int

const (
	// sameFrame writes the index and the data in one frame of one writer.
	sameFrame dropMode = iota
	// apartInStep writes the index, then the data, with one writer each.
	apartInStep
	// apartDataFirst writes the data, then the index, with one writer each.
	apartDataFirst
)

var _ = Describe("Drop default check", func() {
	DescribeTable("Should send every stored value of writers with default settings "+
		"when the live stream drops their frames", func(ctx SpecContext, mode dropMode) {
		server := MustOpen(fake.Open(fake.Config{}))
		conn := MustOpen(grpc.NewClient(
			server.Address(),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		))
		rec := &recorder{}
		idx := createIndex(ctx)
		ch := createData(ctx, idx, telem.Float64T)
		fillIdx := createIndex(ctx)
		fill := createData(ctx, fillIdx, telem.Float64T)
		keys := channel.Keys{ch.Key(), fill.Key()}
		newEngine := func() *ingest.Engine {
			return MustSucceed(ingest.New(ctx, ingest.Config{
				DB:                 db,
				Framer:             framerSvc,
				Channel:            channelSvc,
				Conn:               conn,
				Asset:              "stand",
				Keys:               keys,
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
		go func() { done <- e.Stream(ctx, ingest.Positions{idx.Key(): at(0), fillIdx.Key(): at(0)}, nil) }()
		start := telem.Now()
		Eventually(func() telem.TimeStamp { return rec.last().Through }).
			Should(BeNumerically(">", start))
		points := func(name string) func() []fake.Point {
			return func() []fake.Point { return server.Points("stand", name) }
		}
		const fillCount = 1100
		writeFill := func(i int) {
			GinkgoHelper()
			write(ctx, fillIdx, []telem.TimeStamp{at(i + 1)},
				map[channel.Key]telem.Series{fill.Key(): telem.NewSeriesV(float64(i))})
		}
		writeFill(0)
		writeFill(1)
		Eventually(points(fill.Name)).Should(HaveLen(2))
		// A paused Sift fills the live buffer, so the stream drops the next frames.
		server.Pause()
		writeFill(2)
		Consistently(points(fill.Name), 50*time.Millisecond).Should(HaveLen(2))
		for i := 3; i < fillCount; i++ {
			writeFill(i)
		}
		// The writers use the default settings, as every client does: auto-commit on.
		var writers []*framer.Writer
		openWriter := func(keys channel.Keys) *framer.Writer {
			GinkgoHelper()
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          at(1),
				ControlSubject: testSubject,
			}))
			writers = append(writers, w)
			return w
		}
		writeTo := func(w *framer.Writer, fr frame.Frame) {
			GinkgoHelper()
			Expect(MustSucceed(w.Write(fr))).To(BeTrue())
		}
		const count = 40
		var both, index, data *framer.Writer
		if mode == sameFrame {
			both = openWriter(channel.Keys{idx.Key(), ch.Key()})
		} else {
			index = openWriter(channel.Keys{idx.Key()})
			data = openWriter(channel.Keys{ch.Key()})
		}
		writeStep := func(i int) {
			GinkgoHelper()
			stamp := telem.NewSeriesV(at(i + 1))
			value := telem.NewSeriesV(float64(i))
			switch mode {
			case sameFrame:
				writeTo(both, frame.NewMulti(
					channel.Keys{idx.Key(), ch.Key()},
					[]telem.Series{stamp, value},
				))
			case apartInStep:
				writeTo(index, frame.NewUnary(idx.Key(), stamp))
				writeTo(data, frame.NewUnary(ch.Key(), value))
			case apartDataFirst:
				writeTo(data, frame.NewUnary(ch.Key(), value))
				writeTo(index, frame.NewUnary(idx.Key(), stamp))
			}
		}
		for i := range count / 2 {
			writeStep(i)
		}
		server.Resume()
		for i := count / 2; i < count; i++ {
			writeStep(i)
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
		settle := func() (int, int) {
			deadline := time.Now().Add(5 * time.Second)
			for {
				n, sent := stored(), len(server.Points("stand", ch.Name))
				if (n == count && sent == count) || time.Now().After(deadline) {
					return n, sent
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		openStored, openSent := settle()
		for _, w := range writers {
			Expect(w.Close()).To(Succeed())
		}
		closedStored, closedSent := settle()
		e.Stop()
		Eventually(done).Should(Receive(Succeed()))
		uploadSent := closedSent
		if closedSent < closedStored {
			Expect(newEngine().Upload(
				ctx,
				telem.TimeRange{Start: at(0), End: at(count + 1)},
				nil,
			)).To(Succeed())
			unique := make(map[time.Time]bool)
			for _, p := range server.Points("stand", ch.Name) {
				unique[p.Time] = true
			}
			uploadSent = len(unique)
		}
		GinkgoWriter.Printf(
			"RESULT mode=%d written=%d open: stored=%d sift=%d | closed: stored=%d "+
				"sift=%d | after upload: sift=%d\n",
			mode, count, openStored, openSent, closedStored, closedSent, uploadSent,
		)
		AddReportEntry("RESULT", mode, openStored, openSent, closedStored,
			closedSent, uploadSent)
		Expect(closedStored).To(Equal(count))
		Expect(closedSent).To(Equal(closedStored))
	},
		Entry("with the index in the same frame", sameFrame),
		Entry("with the index apart, written first", apartInStep),
		Entry("with the index apart, written after the data", apartDataFirst),
	)
})
