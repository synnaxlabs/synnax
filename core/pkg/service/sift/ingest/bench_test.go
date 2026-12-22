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
	"runtime"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distframer "github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// benchEnv is the services that an engine reads from, without Ginkgo.
type benchEnv struct {
	db      *gorp.DB
	channel *channel.Service
	framer  *framer.Service
	// dist opens writers that return the clocks that storage picks.
	dist *distframer.Service
	// close stops the services. Call it before the ctx of the benchmark ends.
	close func(b *testing.B)
}

func openBenchEnv(b *testing.B) benchEnv {
	b.Helper()
	gomega.RegisterTestingT(b)
	ctx := b.Context()
	layer := storagetestutil.OpenLayer(
		ctx,
		storage.LayerConfig{ClockKeys: newClockKeys()},
	)
	node := testutil.OpenNode(ctx, distribution.LayerConfig{Storage: layer.Layer})
	groups := MustSucceed(group.OpenService(ctx, group.ServiceConfig{
		DB:        node.DB,
		NameRules: channeltestutil.NameRules(),
	}))
	labels := MustSucceed(label.OpenService(ctx, label.ServiceConfig{DB: node.DB}))
	statuses := MustSucceed(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
	channels := MustSucceed(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statuses,
		Group:   groups,
	}))
	calcs := MustSucceed(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      node.DB,
		Channel: channels,
		Framer:  node.Framer,
	}))
	graph := MustSucceed(calcgraph.Open(ctx, calcgraph.Config{
		DB:          node.DB,
		Calculation: calcs,
		Channel:     channels,
		Status:      statuses,
		Group:       groups,
	}))
	framers := MustSucceed(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           node.DB,
		Framer:       node.Framer,
		Channel:      channels,
		Calculation:  calcs,
		ChannelGraph: graph,
	}))
	stop := GoRun(ctx, framers.Run)
	return benchEnv{
		db:      node.DB,
		channel: channels,
		framer:  framers,
		dist:    node.Framer,
		close: func(b *testing.B) {
			b.Helper()
			if err := errors.Join(stop(), io.MultiCloser{
				layer, node, groups, labels, statuses, channels, calcs, graph, framers,
			}.Close()); err != nil {
				b.Error(err)
			}
		},
	}
}

// createChannels creates an index and n float64 channels on it.
func (e benchEnv) createChannels(b *testing.B, n int) channel.Keys {
	b.Helper()
	ctx := b.Context()
	idx := channel.Channel{Name: "time", DataType: telem.TimestampT, IsIndex: true}
	keys := make(channel.Keys, 0, n+1)
	if err := e.db.WithTx(ctx, func(tx gorp.Tx) error {
		w := e.channel.NewWriter(tx)
		if err := w.Create(ctx, &idx); err != nil {
			return err
		}
		keys = append(keys, idx.Key())
		for i := range n {
			ch := channel.Channel{
				Name:       fmt.Sprintf("data_%d", i),
				DataType:   telem.Float64T,
				LocalIndex: idx.LocalKey,
			}
			if err := w.Create(ctx, &ch); err != nil {
				return err
			}
			keys = append(keys, ch.Key())
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	return keys
}

// writeFree creates n float64 channels with no index, each on its own clock, and stores
// count samples of each, 1 us apart from start. No two channels share a stamp.
func (e benchEnv) writeFree(
	b *testing.B,
	n int,
	start telem.TimeStamp,
	count int,
) channel.Keys {
	b.Helper()
	ctx := b.Context()
	keys, groups := make(channel.Keys, n), make([]channel.Keys, n)
	if err := e.db.WithTx(ctx, func(tx gorp.Tx) error {
		w := e.channel.NewWriter(tx)
		for i := range n {
			ch := channel.Channel{
				Name:     fmt.Sprintf("free_%d", i),
				DataType: telem.Float64T,
			}
			if err := w.Create(ctx, &ch); err != nil {
				return err
			}
			keys[i], groups[i] = ch.Key(), channel.Keys{ch.Key()}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	w := MustSucceed(e.dist.OpenWriter(ctx, framer.WriterConfig{
		Keys:           keys,
		TimeGroups:     groups,
		Start:          start,
		ControlSubject: testSubject,
	}))
	for i, key := range keys {
		clock := w.Clocks()[key]
		first := start + telem.TimeStamp(i)*telem.NanosecondTS
		fr := benchFrame(channel.Keys{clock, key}, first, count)
		for j, s := range fr.RawSeries() {
			s.Clock = uint32(clock)
			fr.SetRawSeriesAt(j, s)
		}
		MustSucceed(w.Write(fr))
	}
	if err := w.Close(); err != nil {
		b.Fatal(err)
	}
	return keys
}

// benchFrame returns count samples of every channel in keys, 1 us apart from start.
func benchFrame(keys channel.Keys, start telem.TimeStamp, count int) framer.Frame {
	stamps, values := make([]telem.TimeStamp, count), make([]float64, count)
	for i := range count {
		stamps[i] = start + telem.TimeStamp(i)*telem.MicrosecondTS
		values[i] = float64(i)
	}
	series := make([]telem.Series, len(keys))
	series[0] = telem.NewSeries(stamps)
	for i := range len(keys) - 1 {
		series[i+1] = telem.NewSeries(values)
	}
	return frame.NewMulti(keys, series)
}

// openBenchEngine returns an engine that sends the data channels in keys to a new fake
// Sift server. The caller must call the returned close.
func (e benchEnv) openBenchEngine(
	b *testing.B,
	keys channel.Keys,
) (engine *ingest.Engine, server *fake.Server, closeAll func()) {
	b.Helper()
	server = MustSucceed(fake.Open(fake.Config{}))
	conn := MustSucceed(grpc.NewClient(
		server.Address(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	))
	engine = MustSucceed(ingest.New(b.Context(), ingest.Config{
		DB:           e.db,
		Framer:       e.framer,
		Channel:      e.channel,
		Conn:         conn,
		Asset:        "stand",
		Keys:         keys,
		OnCheckpoint: func(context.Context, ingest.Checkpoint) error { return nil },
	}))
	return engine, server, func() {
		if err := errors.Join(conn.Close(), server.Close()); err != nil {
			b.Error(err)
		}
	}
}

// BenchmarkUpload measures the send of stored samples, until Sift confirms them.
func BenchmarkUpload(b *testing.B) {
	const count = 50_000
	// writeIndexed stores count samples of n channels on one index.
	writeIndexed := func(b *testing.B, env benchEnv, n int) channel.Keys {
		b.Helper()
		keys := env.createChannels(b, n)
		w := MustSucceed(env.framer.OpenWriter(b.Context(), framer.WriterConfig{
			Keys:           keys,
			Start:          telem.SecondTS,
			ControlSubject: testSubject,
		}))
		MustSucceed(w.Write(benchFrame(keys, telem.SecondTS, count)))
		if err := w.Close(); err != nil {
			b.Fatal(err)
		}
		return keys[1:]
	}
	writeFree := func(b *testing.B, env benchEnv, n int) channel.Keys {
		b.Helper()
		return env.writeFree(b, n, telem.SecondTS, count)
	}
	for _, bc := range []struct {
		name     string
		channels int
		write    func(*testing.B, benchEnv, int) channel.Keys
	}{
		{name: "channels=1", channels: 1, write: writeIndexed},
		{name: "channels=10", channels: 10, write: writeIndexed},
		{name: "channels=10/clocks=10", channels: 10, write: writeFree},
	} {
		b.Run(bc.name, func(b *testing.B) {
			env := openBenchEnv(b)
			defer env.close(b)
			keys := bc.write(b, env, bc.channels)
			tr := telem.TimeRange{Start: 0, End: 2 * telem.SecondTS}
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				engine, _, closeAll := env.openBenchEngine(b, keys)
				b.StartTimer()
				if err := engine.Upload(b.Context(), tr, nil); err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
				closeAll()
				b.StartTimer()
			}
			b.ReportMetric(
				float64(b.Elapsed().Nanoseconds())/float64(b.N*count),
				"ns/sample",
			)
		})
	}
}

// BenchmarkStream measures the time from the write of one live sample until Sift
// receives it.
func BenchmarkStream(b *testing.B) {
	for _, channels := range []int{1, 10, 1_000} {
		b.Run(fmt.Sprintf("channels=%d", channels), func(b *testing.B) {
			env := openBenchEnv(b)
			defer env.close(b)
			keys := env.createChannels(b, channels)
			engine, server, closeAll := env.openBenchEngine(b, keys[1:])
			defer closeAll()
			stop := GoRun(b.Context(), func(ctx context.Context) error {
				from := ingest.Positions{keys[0]: 0}
				return errors.Skip(engine.Stream(ctx, from, nil), context.Canceled)
			})
			w := MustSucceed(env.framer.OpenWriter(b.Context(), framer.WriterConfig{
				Keys:             keys,
				Start:            telem.SecondTS,
				ControlSubject:   testSubject,
				EnableAutoCommit: new(true),
			}))
			sent := 0
			send := func() {
				start := telem.SecondTS + telem.TimeStamp(sent)*telem.MillisecondTS
				MustSucceed(w.Write(benchFrame(keys, start, 1)))
				sent++
				for server.Received() < sent {
					runtime.Gosched()
				}
			}
			// The first samples can arrive through the catch-up from storage.
			for range 100 {
				send()
			}
			b.ReportAllocs()
			for b.Loop() {
				send()
			}
			b.StopTimer()
			if err := errors.Join(w.Close(), stop()); err != nil {
				b.Error(err)
			}
		})
	}
}

// BenchmarkBacklog measures the time a stream takes to send a long backlog of many
// sessions. In "alternating", each session writes half of the channels, and in
// "rotating" one of them, so each channel has gaps between its sessions.
func BenchmarkBacklog(b *testing.B) {
	const (
		channels = 10
		sessions = 200
		count    = 1_000
		total    = sessions * count
	)
	for _, bc := range []struct {
		name string
		// every is how many sessions apart the sessions of one channel are.
		every int
	}{
		{name: "dense", every: 1},
		{name: "alternating", every: 2},
		{name: "rotating", every: channels},
	} {
		b.Run(bc.name, func(b *testing.B) {
			env := openBenchEnv(b)
			defer env.close(b)
			keys := env.createChannels(b, channels)
			for i := range sessions {
				written := channel.Keys{keys[0]}
				for j, key := range keys[1:] {
					if (i+j)%bc.every == 0 {
						written = append(written, key)
					}
				}
				start := telem.SecondTS + telem.TimeStamp(i*count)*telem.MicrosecondTS
				w := MustSucceed(env.framer.OpenWriter(b.Context(), framer.WriterConfig{
					Keys:           written,
					Start:          start,
					ControlSubject: testSubject,
				}))
				MustSucceed(w.Write(benchFrame(written, start, count)))
				if err := w.Close(); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				engine, server, closeAll := env.openBenchEngine(b, keys[1:])
				b.StartTimer()
				stop := GoRun(b.Context(), func(ctx context.Context) error {
					from := ingest.Positions{keys[0]: 0}
					return errors.Skip(engine.Stream(ctx, from, nil), context.Canceled)
				})
				for server.Received() < total {
					runtime.Gosched()
				}
				b.StopTimer()
				if err := stop(); err != nil {
					b.Fatal(err)
				}
				closeAll()
				b.StartTimer()
			}
			b.ReportMetric(
				float64(b.Elapsed().Nanoseconds())/float64(b.N*total),
				"ns/stamp",
			)
		})
	}
}
