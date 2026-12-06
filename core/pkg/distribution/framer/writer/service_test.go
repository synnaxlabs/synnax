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
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		db        *testDB
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
		live      = control.Subject{Key: "live", Name: "Live"}
		backfill  = control.Subject{Key: "backfill", Name: "Backfill"}
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	})
	frame := func(seconds ...telem.TimeStamp) cesium.Frame {
		return telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(seconds...),
			telem.NewSeries(make([]int64, len(seconds))),
		})
	}
	open := func(
		ctx SpecContext,
		subject control.Subject,
		start telem.TimeStamp,
		mode cesium.WriterMode,
	) *storageWriter {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: subject,
			Channels:       keys,
			Start:          start,
			Mode:           mode,
		}))
	}
	// refusal matches the refusal of a delete of tr that names holder.
	refusal := func(tr telem.TimeRange, holder string) OmegaMatcher {
		return SatisfyAll(
			MatchError(control.ErrUnauthorized),
			MatchError(ContainSubstring(fmt.Sprintf(
				"cannot access time range %v because %s holds it",
				tr,
				holder,
			))),
		)
	}
	// ofChannel matches an error that the framer raises as the distribution channel
	// error of the channel with key.
	ofChannel := func(key cesium.ChannelKey) OmegaMatcher {
		return MatchError(func(err error) bool {
			chErr, ok := errors.AsType[channel.Error](err)
			return ok && chErr.Key == channel.Key(key)
		}, fmt.Sprintf("a channel error of channel %d", key))
	}
	// deleteRange deletes tr from idx and names the holder in a refusal.
	deleteRange := func(ctx SpecContext, tr telem.TimeRange) error {
		return db.svc.NameHolder(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, tr))
	}

	Describe("Open", func() {
		It(
			"Should name the live writer that holds the nanosecond at the start of a "+
				"refused persist only open",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, cesium.WriterModePersistStream)
				start := 15 * telem.SecondTS
				Expect(db.OpenWriter(ctx, storageConfig{
					ControlSubject: backfill,
					Channels:       keys,
					Start:          start,
					Mode:           cesium.WriterModePersistOnly,
				})).Error().To(SatisfyAll(
					refusal(start.SpanRange(telem.Nanosecond), "writer "+live.String()),
					ofChannel(idx),
				))
				Expect(l.Close()).To(Succeed())
			},
		)

		It(
			"Should name the nanosecond at the time of a refused persist only open "+
				"with no start",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, cesium.WriterModePersistStream)
				Expect(db.OpenWriter(ctx, storageConfig{
					ControlSubject: backfill,
					Channels:       keys,
					Mode:           cesium.WriterModePersistOnly,
				})).Error().To(SatisfyAll(
					MatchError(control.ErrUnauthorized),
					MatchError(ContainSubstring(
						"(1ns) because writer "+live.String()+" holds it",
					)),
					ofChannel(idx),
				))
				Expect(l.Close()).To(Succeed())
			},
		)
	})

	Describe("Open", func() {
		It(
			"Should release its hold on the context when the open fails",
			func(ctx SpecContext) {
				parent := &afterFuncContext{
					Context: context.WithoutCancel(ctx),
					done:    make(chan struct{}),
				}
				Expect(db.svc.Open(parent, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{channel.Key(GenerateChannelKey())},
				})).Error().To(MatchError(cesium.ErrChannelNotFound))
				Expect(parent.active.Load()).To(BeZero())
			},
		)
	})

	Describe("NameHolder", func() {
		It(
			"Should name the persist only writer that holds the time range, not a "+
				"live writer that opened before it",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, cesium.WriterModePersistStream)
				MustSucceed(l.Write(ctx, frame(100, 101)))
				b := open(
					ctx,
					backfill,
					20*telem.SecondTS,
					cesium.WriterModePersistOnly,
				)
				MustSucceed(b.Write(ctx, frame(20, 25, 30)))
				MustSucceed(b.Commit(ctx))
				tr := (20 * telem.SecondTS).Range(30 * telem.SecondTS)
				Expect(deleteRange(ctx, tr)).To(SatisfyAll(
					refusal(tr, "writer "+backfill.String()),
					ofChannel(idx),
				))
				Expect(b.Close()).To(Succeed())
				Expect(l.Close()).To(Succeed())
			},
		)

		It(
			"Should name a live writer whose domain starts before its open",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, cesium.WriterModePersistStream)
				MustSucceed(l.Write(ctx, frame(5, 6)))
				tr := (5 * telem.SecondTS).Range(6 * telem.SecondTS)
				Expect(deleteRange(ctx, tr)).To(SatisfyAll(
					refusal(tr, "writer "+live.String()),
					ofChannel(idx),
				))
				Expect(l.Close()).To(Succeed())
			},
		)

		It(
			"Should name the part of the time range that the holder holds",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, cesium.WriterModePersistStream)
				tr := (5 * telem.SecondTS).Range(30 * telem.SecondTS)
				Expect(deleteRange(ctx, tr)).To(refusal(
					(10 * telem.SecondTS).Range(30*telem.SecondTS),
					"writer "+live.String(),
				))
				Expect(l.Close()).To(Succeed())
			},
		)

		It("Should name a writer with no holder as a writer", func(ctx SpecContext) {
			w := MustSucceed(db.DB.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Start:    10 * telem.SecondTS,
			}))
			tr := (10 * telem.SecondTS).Range(20 * telem.SecondTS)
			Expect(deleteRange(ctx, tr)).To(refusal(tr, "a writer"))
			Expect(w.Close()).To(Succeed())
		})

		It(
			"Should keep a refused commit a validation error",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, cesium.WriterModePersistStream)
				w := MustSucceed(db.DB.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Start:    1 * telem.SecondTS,
					Mode:     cesium.WriterModePersistOnly,
				}))
				MustSucceed2(w.Write(ctx, frame(1, 30), nil))
				named := func(err error) error { return db.svc.NameHolder(err) }
				Expect(w.Commit(ctx, nil)).Error().To(WithTransform(named, SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(fmt.Sprintf(
						"cannot write to time range %v because writer %v holds it",
						(10*telem.SecondTS).Range(30*telem.SecondTS+1),
						live,
					))),
				)))
				Expect(w.Close()).To(MatchError(validate.ErrValidation))
				Expect(l.Close()).To(Succeed())
			},
		)

		It("Should return an error that no writer holds unchanged", func() {
			err := errors.New("cat")
			Expect(db.svc.NameHolder(err)).To(BeIdenticalTo(err))
		})

		It("Should return nil for nil", func() {
			Expect(db.svc.NameHolder(nil)).To(Succeed())
		})
	})
})

// afterFuncContext is a context that never ends. It counts the functions that derived
// contexts register with AfterFunc and do not yet stop.
type afterFuncContext struct {
	context.Context
	done   chan struct{}
	active atomic.Int32
}

func (c *afterFuncContext) Done() <-chan struct{} { return c.done }

func (c *afterFuncContext) AfterFunc(func()) func() bool {
	c.active.Add(1)
	return func() bool { return c.active.Add(-1) >= 0 }
}
