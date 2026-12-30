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

var _ = Describe("Check: values written while a stream reads its backlog", func() {
	// The stream reads one stamp of its backlog at a time. The server holds it in the
	// backlog while a session writes each late channel in one frame, over all the
	// stamps, so the stream has sent past the first stamps of that frame when it finds
	// the frame. The stream gets no live frame of a session that only persists.
	DescribeTable("Should send every value of a channel written over stamps that the "+
		"stream sent past", func(ctx SpecContext, mode framer.WriterMode, lates int) {
		const count = 3000
		server := MustOpen(fake.Open(fake.Config{}))
		server.PauseAt(20)
		conn := MustOpen(grpc.NewClient(
			server.Address(),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		))
		rec := &recorder{}
		other := createData(ctx, telem.Float64T)
		var (
			late   = make([]channel.Channel, lates)
			keys   = append(make(channel.Keys, 0, 1+lates), other.Key())
			stamps = make([]telem.TimeStamp, count)
			values = make([]float64, count)
		)
		for i := range late {
			late[i] = createData(ctx, telem.Float64T)
			keys = append(keys, late[i].Key())
		}
		for i := range stamps {
			stamps[i], values[i] = at(i+1), float64(i+1)
		}
		write(ctx, stamps, map[channel.Key]telem.Series{
			other.Key(): telem.NewSeries(values),
		})
		e := MustSucceed(ingest.New(ctx, ingest.Config{
			DB:                 db,
			Framer:             framerSvc,
			Channel:            channelSvc,
			Conn:               conn,
			Asset:              "stand",
			Keys:               keys,
			ChunkSize:          1,
			OnCheckpoint:       rec.onCheckpoint,
			OnRetry:            rec.onRetry,
			OnRunRetry:         rec.onRunRetry,
			CheckpointInterval: 10 * telem.Millisecond,
			Retry: breaker.Config{
				BaseInterval: 5 * time.Millisecond,
				MaxRetries:   breaker.InfiniteRetries,
			},
		}))
		from := make(ingest.Positions, len(keys))
		for _, key := range keys {
			from[key] = at(0)
		}
		done := make(chan error, 1)
		go func() { done <- e.Stream(ctx, from) }()
		sent := func(ch channel.Channel) func() int {
			return func() int { return len(server.Points("stand", ch.Name)) }
		}
		Eventually(server.Received).WithTimeout(10 * time.Second).
			Should(BeNumerically(">=", 20))
		for _, ch := range late {
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{ch.Key()},
				Start:          at(1),
				Mode:           mode,
				ControlSubject: testSubject,
			}))
			Expect(MustSucceed(w.Write(timed(w, stamps, map[channel.Key]telem.Series{
				ch.Key(): telem.NewSeries(values),
			})))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		Expect(sent(other)()).To(BeNumerically("<", count), "the backlog ended first")
		server.Resume()
		Eventually(sent(other)).WithTimeout(30 * time.Second).Should(Equal(count))
		total := func() (n int) {
			for _, ch := range late {
				n += sent(ch)()
			}
			return n
		}
		// The time that these reads of one stamp take depends on the load of the
		// machine, so each wait asks only for the next part of the values.
		for want := count; want <= lates*count; want += count {
			Eventually(total).WithTimeout(10*time.Second).
				WithPolling(100*time.Millisecond).
				Should(BeNumerically(">=", want), "values at Sift of the late channels")
		}
		for _, ch := range late {
			Expect(sent(ch)()).To(Equal(count))
		}
		e.Stop()
		Eventually(done).Should(Receive(Succeed()))
		Expect(server.Invalid()).To(BeEmpty())
	},
		Entry("by a session that only persists", framer.WriterModePersistOnly, 1),
		Entry("by a session that persists and streams", framer.WriterModePersistStream,
			12),
	)
})
