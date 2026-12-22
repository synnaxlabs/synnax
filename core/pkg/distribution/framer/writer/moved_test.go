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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("The moved samples of a writer", func() {
	var (
		host testutil.Node
		logs *observer.ObservedLogs
		base telem.TimeStamp
	)
	BeforeEach(func(ctx SpecContext) {
		base = telem.Now()
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		host = testutil.NewNode(ctx, distribution.LayerConfig{
			Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
		})
	})
	// createPair creates an index and an int64 channel on it.
	createPair := func(ctx SpecContext, name string) channel.Keys {
		GinkgoHelper()
		idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
			Name:        name + "_time",
			IsIndex:     true,
			DataType:    telem.TimestampT,
			Leaseholder: 1,
		}}))[0]
		data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
			Name:        name,
			DataType:    telem.Int64T,
			LocalIndex:  idx.LocalKey,
			Leaseholder: 1,
		}}))[0]
		return channel.Keys{idx.Key(), data.Key()}
	}
	config := func(
		name string,
		auth control.Authority,
		keys channel.Keys,
	) writer.Config {
		return writer.Config{
			ControlSubject:   control.Subject{Key: name, Name: name},
			Keys:             keys,
			Start:            1 * telem.SecondTS,
			Authorities:      []control.Authority{auth},
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}
	}
	// frameOf returns a sample of each of keys, pairs of an index and its data channel,
	// s seconds after base.
	frameOf := func(s int64, keys channel.Keys) frame.Frame {
		series := make([]telem.Series, 0, len(keys))
		for range len(keys) / 2 {
			series = append(
				series,
				telem.NewSeriesV(base.Add(telem.TimeSpan(s)*telem.Second)),
				telem.NewSeriesV(s),
			)
		}
		return frame.NewMulti(keys, series)
	}
	// start starts a stream writer of cfg, and returns a function that sends it a
	// request and returns the response, and one that closes it.
	start := func(ctx SpecContext, cfg writer.Config) (
		do func(writer.Request) writer.Response,
		stop func(),
	) {
		GinkgoHelper()
		stream := MustSucceed(host.Framer.NewStreamWriter(ctx, cfg))
		requests, responses := confluencetestutil.Attach(stream, 1)
		sCtx, cancel := signal.Isolated()
		DeferCleanup(cancel)
		stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		do = func(req writer.Request) (res writer.Response) {
			GinkgoHelper()
			requests.Inlet() <- req
			Eventually(ctx, responses.Outlet()).Should(Receive(&res))
			Expect(res.Err).ToNot(HaveOccurred())
			return res
		}
		stop = func() {
			GinkgoHelper()
			requests.Close()
			confluence.Drain(responses)
			Expect(sCtx.Wait()).To(Succeed())
		}
		return do, stop
	}
	commit := writer.Request{Command: writer.CommandCommit}
	writeOf := func(fr frame.Frame) writer.Request {
		return writer.Request{Command: writer.CommandWrite, Frame: fr}
	}
	// ahead opens a writer of keys that stores a sample at 10 seconds and closes once
	// open returns.
	ahead := func(ctx SpecContext, keys channel.Keys, open func()) {
		GinkgoHelper()
		w := MustSucceed(host.Framer.OpenWriter(ctx, config("ahead", 100, keys)))
		open()
		Expect(MustSucceed(w.Write(frameOf(10, keys)))).To(BeTrue())
		MustCommit(w)
		Expect(w.SetAuthority(writer.Config{Authorities: []control.Authority{1}})).
			To(Succeed())
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
	}

	It("Should be in the reply to the next commit only, and in the log at the start "+
		"and at the end", func(ctx SpecContext) {
		keys := createPair(ctx, "moved")
		var (
			do   func(writer.Request) writer.Response
			stop func()
		)
		ahead(ctx, keys, func() { do, stop = start(ctx, config("behind", 50, keys)) })
		Expect(do(writeOf(frameOf(8, keys))).Moved).To(BeEmpty())
		Expect(do(commit).Moved).To(Equal([]writer.MovedSamples{{
			Key:     keys[1],
			Count:   1,
			Largest: 2*telem.Second + 1,
		}}))
		Expect(logs.FilterField(zap.String("subject", "behind")).Len()).To(Equal(1))
		do(writeOf(frameOf(11, keys)))
		Expect(do(commit).Moved).To(BeEmpty())
		stop()
		entries := logs.FilterField(zap.String("subject", "behind")).All()
		Expect(entries).To(HaveLen(2))
		Expect(entries[1].ContextMap()).To(And(
			HaveKeyWithValue("channel", BeEquivalentTo(keys[1])),
			HaveKeyWithValue("samples", BeEquivalentTo(1)),
		))
	})

	It("Should be in the reply to a commit after writes that commit themselves", func(
		ctx SpecContext,
	) {
		keys := createPair(ctx, "moved_auto")
		cfg := config("behind", 50, keys)
		cfg.EnableAutoCommit = new(true)
		var (
			do   func(writer.Request) writer.Response
			stop func()
		)
		ahead(ctx, keys, func() { do, stop = start(ctx, cfg) })
		do(writeOf(frameOf(8, keys)))
		do(writeOf(frameOf(9, keys)))
		Expect(do(commit).Moved).To(Equal([]writer.MovedSamples{{
			Key:     keys[1],
			Count:   2,
			Largest: 2*telem.Second + 1,
		}}))
		stop()
		Expect(logs.FilterField(zap.String("subject", "behind")).Len()).To(Equal(2))
	})

	It("Should be in the reply to a commit that lacks control of another clock", func(
		ctx SpecContext,
	) {
		held, lost := createPair(ctx, "moved_held"), createPair(ctx, "moved_lost")
		keys := append(held, lost...)
		var (
			do   func(writer.Request) writer.Response
			stop func()
		)
		ahead(ctx, keys, func() { do, stop = start(ctx, config("behind", 50, keys)) })
		do(writeOf(frameOf(8, keys)))
		taker := MustSucceed(host.Framer.OpenWriter(ctx, config("taker", 200, lost)))
		res := do(commit)
		Expect(res.Authorized).To(BeFalse())
		Expect(res.Moved).To(HaveLen(1))
		Expect(res.Moved[0].Key).To(Equal(keys[1]))
		Expect(taker.Close()).To(Succeed())
		stop()
	})

	It("Should name the channels of each clock in one reply", func(ctx SpecContext) {
		first, second := createPair(ctx, "moved_first"), createPair(ctx, "moved_second")
		keys := append(first, second...)
		var (
			do   func(writer.Request) writer.Response
			stop func()
		)
		ahead(ctx, keys, func() { do, stop = start(ctx, config("behind", 50, keys)) })
		do(writeOf(frameOf(8, keys)))
		moved := writer.MovedSamples{Count: 1, Largest: 2*telem.Second + 1}
		inFirst, inSecond := moved, moved
		inFirst.Key, inSecond.Key = first[1], second[1]
		Expect(do(commit).Moved).To(ConsistOf(inFirst, inSecond))
		stop()
	})

	It("Should be in the reply of a writer whose samples the Core stamps on arrival",
		func(ctx SpecContext) {
			keys := createPair(ctx, "moved_arrival")
			holder := MustSucceed(
				host.Framer.OpenWriter(ctx, config("ahead", 100, keys)),
			)
			cfg := config("behind", 50, keys[1:])
			cfg.Start, cfg.ArrivalTimed = telem.Now(), new(true)
			do, stop := start(ctx, cfg)
			later := telem.Now().Add(telem.Hour)
			Expect(MustSucceed(holder.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesV(later),
				telem.NewSeriesV[int64](1),
			})))).To(BeTrue())
			MustCommit(holder)
			Expect(holder.Close()).To(Succeed())
			do(writeOf(frame.NewUnary(keys[1], telem.NewSeriesV[int64](2))))
			res := do(commit)
			Expect(res.Moved).To(HaveLen(1))
			Expect(res.Moved[0].Key).To(Equal(keys[1]))
			Expect(res.Moved[0].Count).To(Equal(uint64(1)))
			Expect(
				res.Moved[0].Largest,
			).To(BeNumerically("~", telem.Hour, telem.Minute))
			stop()
		})

	It("Should be in the reply of a writer that also writes a free channel", func(
		ctx SpecContext,
	) {
		keys := createPair(ctx, "moved_free")
		free := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
			Name:        "free",
			Virtual:     true,
			Leaseholder: node.KeyFree,
			DataType:    telem.Int64T,
		}}))[0].Key()
		var (
			do   func(writer.Request) writer.Response
			stop func()
		)
		ahead(ctx, keys, func() {
			do, stop = start(ctx, config("behind", 50, append(keys, free)))
		})
		do(writeOf(frameOf(8, keys).Append(free, telem.NewSeriesV[int64](8))))
		Expect(do(commit).Moved).To(HaveLen(1))
		stop()
	})
})

var _ = Describe("The oldest sample that moves", func() {
	DescribeTable("Should be 90 minutes behind its arrival", func(
		ctx SpecContext,
		behind telem.TimeSpan,
		moves bool,
	) {
		var (
			db        = mustOpenDBOnFS(ctx, fs.NewMem())
			idx, data = channel.NewKey(1, 1), channel.NewKey(1, 2)
			now       = 1000 * telem.HourTS
			first     = now.Add(-3 * telem.Hour)
		)
		Expect(db.CreateChannel(ctx, indexChannel(idx))).To(Succeed())
		Expect(db.CreateChannel(ctx, dataChannel(data, idx))).To(Succeed())
		svc := MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db.DB,
			Writes:       db.writes,
			RelayStopped: make(chan struct{}),
			Clock:        timetestutil.NewClock(now.Time()),
		}))
		svc.SetChannelResolver(db)
		open := func(name string, auth control.Authority) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject:   control.Subject{Key: name, Name: name},
				Keys:             channel.Keys{idx, data},
				Start:            first,
				Authorities:      []control.Authority{auth},
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
		}
		frameOf := func(stamps ...telem.TimeStamp) frame.Frame {
			return frame.NewMulti(channel.Keys{idx, data}, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(make([]int64, len(stamps))),
			})
		}
		ahead, late := open("ahead", 100), open("late", 50)
		Expect(MustSucceed(ahead.Write(frameOf(first, now)))).To(BeTrue())
		MustCommit(ahead)
		Expect(ahead.Close()).To(Succeed())
		_, err := late.Write(frameOf(now.Add(-behind)))
		if err == nil {
			_, _, err = late.Commit()
		}
		err = errors.Join(err, late.Close())
		want := []telem.TimeStamp{first, now}
		if moves {
			want = append(want, now+1)
			Expect(err).ToNot(HaveOccurred())
		} else {
			Expect(err).To(MatchError(validate.ErrValidation))
		}
		stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, cesium.ChannelKey(idx)))
		var stamps []telem.TimeStamp
		for s := range stored.Series() {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(stamps).To(Equal(want))
	},
		Entry("at 89 minutes", 89*telem.Minute, true),
		Entry("at 90 minutes", 90*telem.Minute, true),
		Entry("at 90 minutes and 1 nanosecond", 90*telem.Minute+1, false),
		Entry("at 91 minutes", 91*telem.Minute, false),
	)
})
