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
	"os"
	"strconv"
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

var _ = DescribeTableSubtree("Service", func(pointerLog bool) {
	var (
		db        *testDB
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
		live      = control.Subject{Key: "live", Name: "Live"}
		backfill  = control.Subject{Key: "backfill", Name: "Backfill"}
	)
	BeforeEach(func(ctx SpecContext) {
		db = openTestDB(ctx, xfs.NewMem(), pointerLog)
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
		mode writer.Mode,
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
		return db.svc.NameHolder(
			db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, tr),
		)
	}

	Describe("Open", func() {
		It("Should refuse a persist only writer open that a live writer holds in the "+
			"words of a control region, with no time range", func(ctx SpecContext) {
			DeferClose(open(ctx, live, 10*telem.SecondTS, writer.ModePersistStream))
			Expect(db.OpenWriter(ctx, storageConfig{
				ControlSubject: backfill,
				Channels:       keys,
				Start:          15 * telem.SecondTS,
				Mode:           writer.ModePersistOnly,
			})).Error().To(SatisfyAll(
				MatchError(control.ErrUnauthorized),
				MatchError(control.ErrHeld),
				MatchError(fmt.Sprintf(
					"channel <%d>: [Backfill]<backfill> has no control authority - "+
						"it is currently held by [Live]<live>: held: unauthorized: control",
					idx,
				)),
				ofChannel(idx),
			))
		})

		It(
			"Should name the live writer that refuses a persist only writer with no "+
				"start",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, writer.ModePersistStream)
				holds := MatchError(ContainSubstring(
					"(1ns) because writer " + live.String() + " holds it",
				))
				w := open(ctx, backfill, 0, writer.ModePersistOnly)
				refused := SatisfyAll(
					MatchError(validate.ErrValidation), holds, ofChannel(idx),
				)
				if pointerLog {
					// The log refuses the commit of the write.
					MustSucceed(w.Write(ctx, frame(20)))
					Expect(w.Commit(ctx)).Error().To(refused)
				} else {
					Expect(w.Write(ctx, frame(20))).Error().To(refused)
				}
				Expect(w.Close()).To(refused)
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
				l := open(ctx, live, 10*telem.SecondTS, writer.ModePersistStream)
				MustSucceed(l.Write(ctx, frame(100, 101)))
				if pointerLog {
					// The log moves the claim of a live writer at a commit.
					MustSucceed(l.Commit(ctx))
				}
				b := open(
					ctx,
					backfill,
					20*telem.SecondTS,
					writer.ModePersistOnly,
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

		if pointerLog {
			It(
				"Should delete under the samples that a live writer has not committed "+
					"before its open, and name it once it commits them",
				func(ctx SpecContext) {
					l := open(ctx, live, 10*telem.SecondTS, writer.ModePersistStream)
					MustSucceed(l.Write(ctx, frame(5, 6)))
					tr := (5 * telem.SecondTS).Range(6 * telem.SecondTS)
					Expect(deleteRange(ctx, tr)).To(Succeed())
					MustSucceed(l.Commit(ctx))
					Expect(deleteRange(ctx, tr)).To(SatisfyAll(
						refusal(tr, "writer "+live.String()),
						ofChannel(idx),
					))
					f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
					Expect(f.Get(idx).Series[0].Data).
						To(Equal(telem.NewSeriesSecondsTSV(5, 6).Data))
					Expect(l.Close()).To(Succeed())
				},
			)
		} else {
			It(
				"Should name a live writer whose domain starts before its open",
				func(ctx SpecContext) {
					l := open(ctx, live, 10*telem.SecondTS, writer.ModePersistStream)
					MustSucceed(l.Write(ctx, frame(5, 6)))
					tr := (5 * telem.SecondTS).Range(6 * telem.SecondTS)
					Expect(deleteRange(ctx, tr)).To(SatisfyAll(
						refusal(tr, "writer "+live.String()),
						ofChannel(idx),
					))
					Expect(l.Close()).To(Succeed())
				},
			)
		}

		It(
			"Should name the part of the time range that the holder holds",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, writer.ModePersistStream)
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
				Clock:    idx,
				Start:    10 * telem.SecondTS,
			}))
			tr := (10 * telem.SecondTS).Range(20 * telem.SecondTS)
			Expect(deleteRange(ctx, tr)).To(refusal(tr, "a writer"))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It(
			"Should keep a refused commit a validation error",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, writer.ModePersistStream)
				w := MustSucceed(db.DB.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    1 * telem.SecondTS,
					Bounded:  true,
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
				Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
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

	It("Should close a session while a delete of one of its channels races it", func(
		ctx SpecContext,
	) {
		for i := range 20 {
			d := GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: d, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			start := telem.TimeStamp(10*(i+1)) * telem.SecondTS
			w := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: live,
				Channels:       []cesium.ChannelKey{idx, d},
				Start:          start,
				Mode:           writer.ModePersistStream,
			}))
			MustSucceed(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx, d},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(
						start/telem.SecondTS,
						start/telem.SecondTS+1,
					),
					telem.NewSeriesV[int64](1, 2),
				},
			)))
			closed := make(chan error, 1)
			go func() { closed <- w.Close() }()
			Eventually(ctx, func() error {
				release, err := db.svc.ClaimDelete(channel.Keys{channel.Key(d)})
				if err != nil {
					return err
				}
				defer release()
				return db.Delete([]cesium.ChannelKey{d})
			}).Should(Succeed())
			Eventually(ctx, closed).Should(Receive(BeNil()))
		}
	})
},
	Entry("on the pointer log layout", true),
)

var _ = Describe("Service on a skipped directory", func() {
	var (
		db  *testDB
		key cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		key = GenerateChannelKey()
		fsys := xfs.NewMem()
		dir := MustSucceed(fsys.Sub(strconv.Itoa(int(key))))
		meta := MustSucceed(dir.Open("meta.json", os.O_CREATE|os.O_WRONLY))
		MustSucceed(meta.Write([]byte("{")))
		Expect(meta.Close()).To(Succeed())
		db = mustOpenDBOnFS(ctx, fsys)
	})
	open := func(ctx SpecContext) (*writer.Writer, error) {
		return db.svc.Open(ctx, writer.Config{
			ControlSubject: testSubject,
			Keys:           channel.Keys{channel.Key(key)},
			Start:          10 * telem.SecondTS,
		})
	}

	It("Should open a writer on a leased virtual channel", func(ctx SpecContext) {
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      key,
			Virtual:  true,
			DataType: telem.Int64T,
		})).To(Succeed())
		Expect(MustSucceed(open(ctx)).Close()).To(Succeed())
	})

	It("Should refuse a writer on a stored channel that storage skipped", func(
		ctx SpecContext,
	) {
		Expect(open(ctx)).Error().To(SatisfyAll(
			MatchError(cesium.ErrMetaInvalid),
			Not(MatchError(cesium.ErrChannelNotFound)),
		))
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
