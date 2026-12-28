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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Backlog writer", func() {
	var (
		db     *testDB
		svc    *writer.Service
		writes *confluence.Stream[relay.Response]
		data   = channel.NewKey(1, 1)
		task   = control.Subject{Key: "task", Name: "task"}
	)
	BeforeEach(func(ctx SpecContext) {
		db = &testDB{
			DB: MustOpenContext(cesium.Open(
				ctx,
				"db",
				cesium.WithFS(xfs.NewMem()),
				cesium.WithClockKeys(newClockKeys),
			)),
		}
		StartRun(db.Run)
		db.SetRecordedClocks(nil)
		Expect(db.CreateChannel(
			ctx,
			cesiumtestutil.Channel{Key: uint32(data), DataType: telem.Int64T},
		)).To(Succeed())
		writes = confluence.NewStream[relay.Response](100)
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db.DB,
			Writes:       writes,
			RelayStopped: make(chan struct{}),
			Clock:        xtime.Real,
		}))
		svc.SetChannelResolver(db)
	})
	config := func(start telem.TimeStamp, mode writer.Mode) writer.Config {
		return writer.Config{
			ControlSubject:    task,
			Keys:              channel.Keys{data},
			Start:             start,
			Mode:              mode,
			Authorities:       []control.Authority{200},
			EnableAutoCommit:  new(false),
			ErrOnUnauthorized: new(true),
			Sync:              new(true),
		}
	}
	samples := func(w *writer.Writer, seconds ...telem.TimeStamp) frame.Frame {
		GinkgoHelper()
		return clockedFrame(w, channel.Keys{data}, seconds...)
	}

	// storageCause returns the refusal of a channel with its secondary causes.
	storageCause := func(err error) string {
		GinkgoHelper()
		chErr := MustBeOK(errors.AsType[channel.Error](err))
		return fmt.Sprintf("%+v", chErr.Err)
	}

	commit := func(w *writer.Writer) {
		GinkgoHelper()
		_, ok := MustSucceed2(w.Commit())
		Expect(ok).To(BeTrue())
	}

	stored := func(ctx context.Context) []int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, cesium.ChannelKey(data)))
		var values []int64
		for s := range fr.Series() {
			values = append(values, s.Unmarshal[int64]()...)
		}
		return values
	}

	It("Should let a persist only writer of a task write its outage behind the live "+
		"writer of the task, with the same subject and authority", func(
		ctx SpecContext,
	) {
		live := MustSucceed(svc.Open(
			context.WithoutCancel(ctx),
			config(20*telem.SecondTS, writer.ModePersistStream),
		))
		backlog := MustSucceed(svc.Open(
			context.WithoutCancel(ctx),
			config(10*telem.SecondTS, writer.ModePersistOnly),
		))
		Expect(live.Write(samples(live, 20, 21))).To(BeTrue())
		Expect(backlog.Write(samples(backlog, 10, 11, 12))).To(BeTrue())
		commit(live)
		commit(backlog)
		Expect(live.Write(samples(live, 22))).To(BeTrue())
		Expect(backlog.Write(samples(backlog, 13, 14))).To(BeTrue())
		commit(live)
		commit(backlog)
		Expect(backlog.Close()).To(Succeed())
		Expect(live.Close()).To(Succeed())
		fr := MustSucceed(db.Read(
			ctx,
			telem.TimeRangeMax,
			cesium.ChannelKey(data),
		))
		var stored []int64
		for s := range fr.Series() {
			stored = append(stored, s.Unmarshal[int64]()...)
		}
		Expect(stored).To(Equal([]int64{10, 11, 12, 13, 14, 20, 21, 22}))
		var streamed []int64
		for len(writes.Outlet()) > 0 {
			var res relay.Response
			Expect(writes.Outlet()).To(Receive(&res))
			for _, s := range res.Frame.Get(data).Series {
				streamed = append(streamed, s.Unmarshal[int64]()...)
			}
		}
		Expect(streamed).To(Equal([]int64{20, 21, 22}))
	})

	DescribeTable("Should let a persist only writer fill the gaps that a live writer "+
		"leaves when it ends its domains and stays open",
		func(ctx SpecContext, autoCommit, skipsLate bool) {
			cfg := config(10*telem.SecondTS, writer.ModePersistStream)
			cfg.EnableAutoCommit, cfg.SkipsLate = new(autoCommit), new(skipsLate)
			live := MustSucceed(svc.Open(context.WithoutCancel(ctx), cfg))
			goOn := func(seconds ...telem.TimeStamp) {
				GinkgoHelper()
				Expect(live.Write(samples(live, seconds...))).To(BeTrue())
				if !autoCommit {
					commit(live)
				}
			}
			fill := func(seconds ...telem.TimeStamp) {
				GinkgoHelper()
				backlog := MustSucceed(svc.Open(
					context.WithoutCancel(ctx),
					config(seconds[0]*telem.SecondTS, writer.ModePersistOnly),
				))
				Expect(backlog.Write(samples(backlog, seconds...))).To(BeTrue())
				commit(backlog)
				Expect(backlog.Close()).To(Succeed())
			}
			goOn(10, 11)
			goOn(12)
			Expect(live.EndDomain(clocksOf(live, channel.Keys{data}))).To(BeTrue())
			goOn(16, 17)
			fill(13, 14, 15)
			goOn(18)
			Expect(live.EndDomain(clocksOf(live, channel.Keys{data}))).To(BeTrue())
			goOn(23)
			goOn(24)
			fill(19, 20)
			fill(21, 22)
			goOn(25)
			Expect(live.Close()).To(Succeed())
			Expect(stored(ctx)).To(Equal([]int64{
				10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25,
			}))
		},
		Entry("and commits on request", false, false),
		Entry("and commits each write", true, false),
		Entry("and skips late samples", true, true),
	)

	It("Should refuse a persist only writer in a gap of a domain, also after the live "+
		"writer closed", func(ctx SpecContext) {
		live := MustSucceed(svc.Open(
			context.WithoutCancel(ctx),
			config(10*telem.SecondTS, writer.ModePersistStream),
		))
		Expect(live.Write(samples(live, 10, 16))).To(BeTrue())
		commit(live)
		expectRefusal := func() {
			GinkgoHelper()
			Expect(svc.Open(ctx, config(13*telem.SecondTS, writer.ModePersistOnly))).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("overlaps with existing data")),
			))
		}
		expectRefusal()
		Expect(live.Close()).To(Succeed())
		expectRefusal()
	})

	DescribeTable("Should go on with the domain of the writer before when one sample "+
		"is missing between them, unless the new writer ends it first",
		func(ctx SpecContext, ends bool) {
			before := MustSucceed(svc.Open(
				context.WithoutCancel(ctx),
				config(10*telem.SecondTS, writer.ModePersistStream),
			))
			Expect(before.Write(samples(before, 10, 20, 30))).To(BeTrue())
			commit(before)
			Expect(before.Close()).To(Succeed())
			live := DeferClose(MustSucceed(svc.Open(
				context.WithoutCancel(ctx),
				config(31*telem.SecondTS, writer.ModePersistStream),
			)))
			if ends {
				Expect(live.EndDomain(clocksOf(live, channel.Keys{data}))).To(BeTrue())
			}
			Expect(live.Write(samples(live, 44))).To(BeTrue())
			commit(live)
			missing := config(37*telem.SecondTS, writer.ModePersistOnly)
			if !ends {
				Expect(svc.Open(ctx, missing)).Error().
					To(MatchError(validate.ErrValidation))
				return
			}
			backlog := MustSucceed(svc.Open(context.WithoutCancel(ctx), missing))
			Expect(backlog.Write(samples(backlog, 37))).To(BeTrue())
			commit(backlog)
			Expect(backlog.Close()).To(Succeed())
			Expect(stored(ctx)).To(Equal([]int64{10, 20, 30, 37, 44}))
		},
		Entry("when it does not end it", false),
		Entry("when it ends it", true),
	)

	DescribeTable("Should keep the newest sample of a live writer from a delete until "+
		"the writer closes",
		func(ctx SpecContext, closes bool, kept types.GomegaMatcher) {
			cfg := config(10*telem.SecondTS, writer.ModePersistStream)
			cfg.EnableAutoCommit = new(true)
			cfg.AutoIndexPersistInterval = writer.AlwaysIndexPersistOnAutoCommit
			live := MustSucceed(svc.Open(context.WithoutCancel(ctx), cfg))
			Expect(live.Write(samples(live, 10, 11, 12))).To(BeTrue())
			Expect(live.EndDomain(clocksOf(live, channel.Keys{data}))).To(BeTrue())
			if closes {
				Expect(live.Close()).To(Succeed())
			}
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{cesium.ChannelKey(data)},
				nil,
				(5 * telem.SecondTS).Range(20*telem.SecondTS),
			)).To(Succeed())
			Expect(stored(ctx)).To(kept)
			if !closes {
				Expect(live.Close()).To(Succeed())
			}
		},
		Entry("when it only ends its domain", false, Equal([]int64{12})),
		Entry("when it closes", true, BeEmpty()),
	)

	It("Should stream a new domain index after the end of a domain, and from the next "+
		"writer after a gap", func(ctx SpecContext) {
		domains := func() (indexes []uint32) {
			GinkgoHelper()
			for len(writes.Outlet()) > 0 {
				var res relay.Response
				Expect(writes.Outlet()).To(Receive(&res))
				for _, s := range res.Frame.Get(data).Series {
					indexes = append(indexes, s.Alignment.DomainIndex())
				}
			}
			return indexes
		}
		first := MustSucceed(svc.Open(
			context.WithoutCancel(ctx),
			config(10*telem.SecondTS, writer.ModePersistStream),
		))
		Expect(first.Write(samples(first, 10, 11))).To(BeTrue())
		Expect(first.Write(samples(first, 12))).To(BeTrue())
		Expect(first.EndDomain(clocksOf(first, channel.Keys{data}))).To(BeTrue())
		Expect(first.Write(samples(first, 16, 17))).To(BeTrue())
		commit(first)
		Expect(first.Close()).To(Succeed())
		second := DeferClose(MustSucceed(svc.Open(
			context.WithoutCancel(ctx),
			config(30*telem.SecondTS, writer.ModePersistStream),
		)))
		Expect(second.Write(samples(second, 30))).To(BeTrue())
		commit(second)
		indexes := domains()
		Expect(indexes).To(HaveLen(4))
		Expect(indexes[1]).To(Equal(indexes[0]))
		Expect(indexes[2]).ToNot(Equal(indexes[1]))
		Expect(indexes[3]).ToNot(Equal(indexes[2]))
	})

	It("Should let a persist only writer of a task write its outage between two live "+
		"writers of the task with no start", func(ctx SpecContext) {
		// A writer with no start opens at the time of the clock.
		base := telem.Now()/telem.SecondTS - 100
		store := func(cfg writer.Config, seconds ...telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(svc.Open(context.WithoutCancel(ctx), cfg))
			Expect(w.Write(samples(w, seconds...))).To(BeTrue())
			commit(w)
			Expect(w.Close()).To(Succeed())
		}
		store(config(0, writer.ModePersistStream), base+10, base+40)
		store(config(0, writer.ModePersistStream), base+70)
		store(
			config((base+50)*telem.SecondTS, writer.ModePersistOnly),
			base+50,
			base+60,
		)
		fr := MustSucceed(db.Read(
			ctx,
			telem.TimeRangeMax,
			cesium.ChannelKey(data),
		))
		var stored []int64
		for s := range fr.Series() {
			stored = append(stored, s.Unmarshal[int64]()...)
		}
		first := int64(base)
		Expect(stored).To(Equal(
			[]int64{first + 10, first + 40, first + 50, first + 60, first + 70},
		))
	})

	It("Should refuse a backlog commit that reaches the live writer's time range as "+
		"held, keeping the storage refusal as its cause", func(ctx SpecContext) {
		backlog := MustSucceed(svc.Open(
			context.WithoutCancel(ctx),
			config(10*telem.SecondTS, writer.ModePersistOnly),
		))
		live := MustSucceed(svc.Open(
			context.WithoutCancel(ctx),
			config(20*telem.SecondTS, writer.ModePersistStream),
		))
		Expect(backlog.Write(samples(backlog, 10, 21))).To(BeTrue())
		_, _, err := backlog.Commit()
		Expect(err).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"cannot write to time range 1970-01-01T00:00:20Z",
			)),
			MatchError(
				ContainSubstring(fmt.Sprintf("because writer %v holds it", task)),
			),
		))
		Expect(errors.Is(err, control.ErrHeld)).To(BeTrue())
		Expect(storageCause(err)).To(ContainSubstring("held by another writer"))
		Expect(errors.Is(backlog.Close(), control.ErrHeld)).To(BeTrue())
		Expect(live.Close()).To(Succeed())
	})

	It("Should refuse a backlog open in the live writer's time range as held",
		func(ctx SpecContext) {
			live := MustSucceed(svc.Open(
				context.WithoutCancel(ctx),
				config(20*telem.SecondTS, writer.ModePersistStream),
			))
			Expect(svc.Open(
				context.WithoutCancel(ctx),
				config(25*telem.SecondTS, writer.ModePersistOnly),
			)).Error().To(SatisfyAll(
				MatchError(control.ErrHeld),
				MatchError(control.ErrUnauthorized),
				MatchError(ContainSubstring(
					"cannot access time range 1970-01-01T00:00:25Z",
				)),
			))
			Expect(live.Close()).To(Succeed())
		})
	It("Should store the frames of a live writer from before its start, after the "+
		"range of a backlog writer", func(ctx SpecContext) {
		live := MustSucceed(svc.Open(
			context.WithoutCancel(ctx),
			config(20*telem.SecondTS, writer.ModePersistStream),
		))
		backlog := MustSucceed(svc.Open(
			context.WithoutCancel(ctx),
			config(10*telem.SecondTS, writer.ModePersistOnly),
		))
		Expect(backlog.Write(samples(backlog, 10, 11, 12))).To(BeTrue())
		commit(backlog)
		Expect(live.Write(samples(live, 15, 16))).To(BeTrue())
		commit(live)
		Expect(live.Write(samples(live, 21))).To(BeTrue())
		commit(live)
		Expect(backlog.Write(samples(backlog, 13, 14))).To(BeTrue())
		commit(backlog)
		Expect(backlog.Close()).To(Succeed())
		Expect(live.Close()).To(Succeed())
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, cesium.ChannelKey(data)))
		var stored []int64
		for s := range fr.Series() {
			stored = append(stored, s.Unmarshal[int64]()...)
		}
		Expect(stored).To(Equal([]int64{10, 11, 12, 13, 14, 15, 16, 21}))
	})
})
