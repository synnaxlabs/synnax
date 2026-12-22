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
	"fmt"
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

// A stream reads its backlog 100,000 stamps at a time. Each late channel is written in
// one frame over all stamps, on their stored index, while the stream reads them.
var _ = Describe("Check: values written while a stream reads its backlog", func() {
	DescribeTable("Should send every value of the late channels",
		func(
			ctx SpecContext,
			count, lates int,
			mode framer.WriterMode,
			pause, live bool,
		) {
			server := MustOpen(fake.Open(fake.Config{}))
			conn := MustOpen(grpc.NewClient(
				server.Address(),
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			))
			rec := &recorder{}
			idx := createIndex(ctx)
			other := createData(ctx, idx, telem.Float64T)
			late := make([]channel.Channel, lates)
			keys := channel.Keys{other.Key()}
			for i := range late {
				late[i] = createData(ctx, idx, telem.Float64T)
				keys = append(keys, late[i].Key())
			}
			stamps := make([]telem.TimeStamp, count)
			values := make([]float64, count)
			for i := range stamps {
				stamps[i] = at(1) + telem.TimeStamp(i)*telem.MicrosecondTS
				values[i] = float64(i)
			}
			end := stamps[count-1] + 1
			write(ctx, idx, stamps, map[channel.Key]telem.Series{
				other.Key(): telem.NewSeries(values),
			})
			open := func() *ingest.Engine {
				return MustSucceed(ingest.New(ctx, ingest.Config{
					DB:                 db,
					Framer:             framerSvc,
					Channel:            channelSvc,
					Conn:               conn,
					Asset:              "stand",
					Keys:               keys,
					CheckpointInterval: 20 * telem.Millisecond,
					OnCheckpoint:       rec.onCheckpoint,
					OnRetry:            rec.onRetry,
					OnRunRetry:         rec.onRunRetry,
					Retry: breaker.Config{
						BaseInterval: 5 * time.Millisecond,
						MaxRetries:   breaker.InfiniteRetries,
					},
				}))
			}
			position := func() telem.TimeStamp {
				return rec.last().Positions[idx.Key()]
			}
			writers := make([]*framer.Writer, lates)
			for i, ch := range late {
				writers[i] = MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:  channel.Keys{ch.Key()},
					Start: at(1),
					Mode:  mode,
				}))
			}
			if pause {
				server.Pause()
				DeferCleanup(server.Resume)
			}
			sCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 1)
			e, start := open(), time.Now()
			go func() { done <- e.Stream(sCtx, ingest.Positions{idx.Key(): at(0)}, nil) }()
			Eventually(server.Streams).Should(Equal(1))
			if pause {
				// Gives the sends time to fill the stream that Sift does not read.
				Consistently(done, 500*time.Millisecond).ShouldNot(Receive())
			}
			var early, after int
			for i, w := range writers {
				if !pause {
					due := at(1) + telem.TimeStamp(count*(i+1)/(lates+1))*telem.MicrosecondTS
					Eventually(position).WithTimeout(time.Minute).
						WithPolling(time.Millisecond).Should(BeNumerically(">=", due))
				}
				Expect(MustSucceed(w.Write(frame.NewMulti(
					channel.Keys{late[i].Key()},
					[]telem.Series{telem.NewSeries(values)},
				)))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				if position() < end {
					early++
				} else {
					after++
				}
			}
			if pause {
				server.Resume()
			}
			Eventually(position).WithTimeout(time.Minute).
				Should(BeNumerically(">=", end))
			caught := time.Since(start)
			if live {
				// A later live frame of every channel.
				data := map[channel.Key]telem.Series{}
				for _, key := range keys {
					data[key] = telem.NewSeriesV(1.0)
				}
				write(ctx, idx, []telem.TimeStamp{at(100)}, data)
			}
			missing := func() []int {
				out := make([]int, 0, lates)
				for _, ch := range late {
					held := 0
					for _, p := range server.Points("stand", ch.Name) {
						if p.Time.UnixNano() < int64(at(100)) {
							held++
						}
					}
					if held != count {
						out = append(out, count-held)
					}
				}
				return out
			}
			// Many checkpoints pass before the count is final.
			for range 20 {
				if len(missing()) == 0 {
					break
				}
				time.Sleep(250 * time.Millisecond)
			}
			lost := missing()
			cancel()
			Eventually(done).WithTimeout(10 * time.Second).Should(Receive(Succeed()))
			Expect(open().Upload(
				ctx, telem.TimeRange{Start: at(0), End: end}, nil,
			)).To(Succeed())
			fmt.Printf(
				"PROOF count %d lates %d pause %v later-frame %v: written during the "+
					"backlog %d, after it %d, backlog %v, retries %d, channels that lack "+
					"values %d, values missed %v, missed after an upload of the range %v\n",
				count, lates, pause, live, early, after, caught.Round(time.Millisecond),
				len(rec.retryErrors()), len(lost), lost, missing(),
			)
			Expect(server.Invalid()).To(BeEmpty())
			Expect(lost).To(BeEmpty())
		},
		Entry("forced, persist only", 250_000, 1, framer.WriterModePersistOnly, true,
			false),
		Entry("forced, persist only, then a later live frame", 250_000, 1,
			framer.WriterModePersistOnly, true, true),
		Entry("natural, normal mode", 1_000_000, 4, framer.WriterModePersistStream,
			false, false),
	)
})
