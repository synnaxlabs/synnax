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
	"github.com/synnaxlabs/cesium"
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
		db     *cesium.DB
		svc    *writer.Service
		writes *confluence.Stream[relay.Response]
		idx    = channel.NewKey(1, 1)
		data   = channel.NewKey(1, 2)
		task   = control.Subject{Key: "task", Name: "task"}
	)
	BeforeEach(func(ctx SpecContext) {
		db = MustOpen(cesium.Open(ctx, "db", cesium.WithFS(xfs.NewMem())))
		StartRun(db.Run)
		Expect(db.CreateChannel(ctx, indexChannel(idx))).To(Succeed())
		Expect(db.CreateChannel(ctx, dataChannel(data, idx))).To(Succeed())
		writes = confluence.NewStream[relay.Response](100)
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       writes,
			RelayStopped: make(chan struct{}),
			Clock:        xtime.Real,
		}))
	})
	config := func(start telem.TimeStamp, mode writer.Mode) writer.Config {
		return writer.Config{
			ControlSubject:    task,
			Keys:              channel.Keys{idx, data},
			Start:             start,
			Mode:              mode,
			Authorities:       []control.Authority{200},
			EnableAutoCommit:  new(false),
			ErrOnUnauthorized: new(true),
			Sync:              new(true),
		}
	}
	samples := func(seconds ...telem.TimeStamp) frame.Frame {
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			values[i] = int64(s)
		}
		return frame.NewMulti(
			channel.Keys{idx, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeries(values),
			},
		)
	}

	// storageCause returns the refusal of a channel with its secondary causes.
	storageCause := func(err error) string {
		GinkgoHelper()
		chErr, ok := errors.AsType[channel.Error](err)
		Expect(ok).To(BeTrue())
		return fmt.Sprintf("%+v", chErr.Err)
	}

	commit := func(w *writer.Writer) {
		GinkgoHelper()
		_, ok := MustSucceed2(w.Commit())
		Expect(ok).To(BeTrue())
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
		Expect(live.Write(samples(20, 21))).To(BeTrue())
		Expect(backlog.Write(samples(10, 11, 12))).To(BeTrue())
		commit(live)
		commit(backlog)
		Expect(live.Write(samples(22))).To(BeTrue())
		Expect(backlog.Write(samples(13, 14))).To(BeTrue())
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
		Expect(backlog.Write(samples(10, 21))).To(BeTrue())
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
			_, err := svc.Open(
				context.WithoutCancel(ctx),
				config(25*telem.SecondTS, writer.ModePersistOnly),
			)
			Expect(err).To(SatisfyAll(
				MatchError(control.ErrHeld),
				MatchError(control.ErrUnauthorized),
				MatchError(ContainSubstring(
					"cannot access time range 1970-01-01T00:00:25Z",
				)),
			))
			Expect(storageCause(err)).To(ContainSubstring("held by another writer"))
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
		Expect(backlog.Write(samples(10, 11, 12))).To(BeTrue())
		commit(backlog)
		Expect(live.Write(samples(15, 16))).To(BeTrue())
		commit(live)
		Expect(live.Write(samples(21))).To(BeTrue())
		commit(live)
		Expect(backlog.Write(samples(13, 14))).To(BeTrue())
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

	DescribeTable("Should let a task write its outage behind its live writer when the "+
		"live writer of another task opens from before that outage",
		func(ctx SpecContext, otherFirst bool) {
			other := config(10*telem.SecondTS+1, writer.ModePersistStream)
			other.ControlSubject = control.Subject{Key: "other", Name: "other"}
			other.Authorities = []control.Authority{0}
			other.ErrOnUnauthorized = new(false)
			var otherLive *writer.Writer
			if otherFirst {
				otherLive = MustSucceed(svc.Open(context.WithoutCancel(ctx), other))
			}
			live := MustSucceed(svc.Open(
				context.WithoutCancel(ctx),
				config(20*telem.SecondTS, writer.ModePersistStream),
			))
			Expect(live.Write(samples(20, 21))).To(BeTrue())
			commit(live)
			if !otherFirst {
				otherLive = MustSucceed(svc.Open(context.WithoutCancel(ctx), other))
			}
			backlog := MustSucceed(svc.Open(
				context.WithoutCancel(ctx),
				config(11*telem.SecondTS, writer.ModePersistOnly),
			))
			Expect(backlog.Write(samples(11, 12))).To(BeTrue())
			commit(backlog)
			Expect(backlog.Close()).To(Succeed())
			Expect(live.Write(samples(22))).To(BeTrue())
			commit(live)
			Expect(otherLive.Close()).To(Succeed())
			Expect(live.Close()).To(Succeed())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, cesium.ChannelKey(data)))
			var stored []int64
			for s := range fr.Series() {
				stored = append(stored, s.Unmarshal[int64]()...)
			}
			Expect(stored).To(Equal([]int64{11, 12, 20, 21, 22}))
		},
		Entry("before the first live write of the task", true),
		Entry("after the first live write of the task", false),
	)
})
