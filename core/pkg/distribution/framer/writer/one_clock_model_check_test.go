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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func writerConfig(
	keys []cesium.ChannelKey,
	auth control.Authority,
	subject string,
) writer.Config {
	groups := make([]channel.Keys, len(keys))
	for i, key := range keys {
		groups[i] = channel.Keys{channel.Key(key)}
	}
	return writer.Config{
		TimeGroups:       groups,
		ControlSubject:   control.Subject{Key: subject, Name: subject},
		Keys:             channel.KeysFromUint32(keys),
		Start:            10 * telem.SecondTS,
		Authorities:      []control.Authority{auth},
		EnableAutoCommit: new(false),
		Sync:             new(true),
	}
}

func frameOf(f cesium.Frame) frame.Frame { return frame.NewFromStorage(f) }

var _ = Describe("One clock model check", func() {
	var (
		db     *testDB
		d1, d2 cesium.ChannelKey
		all    []cesium.ChannelKey
		// groups gives each channel a clock of its own.
		groups [][]cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, FileSystems["memFS"]())
		d1, d2 = db.createStored(ctx, telem.Int64T), db.createStored(ctx, telem.Int64T)
		all = []cesium.ChannelKey{d1, d2}
		groups = [][]cesium.ChannelKey{{d1}, {d2}}
	})
	ts := func(s ...int64) telem.Series {
		out := make([]telem.TimeStamp, len(s))
		for i, v := range s {
			out[i] = telem.TimeStamp(v) * telem.SecondTS
		}
		return telem.NewSeries(out)
	}
	// both returns a frame for w that holds v1 on d1 at a1, and v2 on d2 at a2.
	both := func(w *writer.Writer, a1, a2, v1, v2 []int64) cesium.Frame {
		GinkgoHelper()
		clocks := clocksOf(w, channel.KeysFromUint32(all))
		Expect(clocks).To(HaveLen(2))
		return telem.MultiFrame(
			[]cesium.ChannelKey{uint32(clocks[0]), d1, uint32(clocks[1]), d2},
			[]telem.Series{
				ts(a1...), telem.NewSeries(v1), ts(a2...), telem.NewSeries(v2),
			},
		)
	}
	read := func(ctx SpecContext, key cesium.ChannelKey) telem.MultiSeries {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
	}

	It(
		"Should thread a frame of two clocks through both writers",
		func(ctx SpecContext) {
			s := db.mustOpenWriter(
				ctx,
				storageConfig{
					ControlSubject: testSubject,
					Channels:       all,
					TimeGroups:     groups,
					Start:          10 * telem.SecondTS,
				},
			)
			written := MustSucceed(s.Write(ctx, both(s.w,
				[]int64{10, 11}, []int64{10, 11, 12}, []int64{1, 2}, []int64{5, 6, 7},
			)))
			Expect(written.KeysSlice()).To(ConsistOf(s.clock(d1), d1, s.clock(d2), d2))
			g := func(k cesium.ChannelKey) telem.Series { return written.Get(k).Series[0] }
			Expect(g(d1).Alignment).To(Equal(g(s.clock(d1)).Alignment))
			Expect(g(d2).Alignment).To(Equal(g(s.clock(d2)).Alignment))
			Expect(
				g(d1).TimeRange,
			).To(Equal((10 * telem.SecondTS).Range(11*telem.SecondTS + 1)))
			Expect(
				g(d2).TimeRange,
			).To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
			Expect(MustSucceed(s.Commit(ctx))).To(Equal(12*telem.SecondTS + 1))
			Expect(read(ctx, d1).Len()).To(Equal(int64(2)))
			Expect(read(ctx, d2).Len()).To(Equal(int64(3)))
		},
	)

	It("Should write a frame that leaves one clock out", func(ctx SpecContext) {
		s := db.mustOpenWriter(
			ctx,
			storageConfig{
				ControlSubject: testSubject,
				Channels:       all,
				TimeGroups:     groups,
				Start:          10 * telem.SecondTS,
			},
		)
		written := MustSucceed(s.Write(ctx, s.frame(all[1:], 10, 11)))
		Expect(written.KeysSlice()).To(ConsistOf(s.clock(d2), d2))
		Expect(MustSucceed(s.Commit(ctx))).To(Equal(11*telem.SecondTS + 1))
		Expect(read(ctx, d1).Len()).To(BeZero())
		Expect(read(ctx, d2).Len()).To(Equal(int64(2)))
	})

	It(
		"Should commit one clock when the other is refused at commit",
		func(ctx SpecContext) {
			s := MustSucceed(db.svc.Open(ctx, writerConfig(all, 100, "s")))
			DeferCleanup(func() { Expect(s.Close()).To(Succeed()) })
			Expect(s.Write(frameOf(both(s,
				[]int64{10, 11}, []int64{10, 11, 12}, []int64{1, 2}, []int64{5, 6, 7},
			)))).To(BeTrue())
			Eventually(db.writes.Outlet()).Should(Receive())
			db.mustOpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "h", Name: "h"},
				Channels:       all[:1],
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{200},
			})
			end, authorized := MustSucceed2(s.Commit())
			Expect(authorized).To(BeFalse())
			Expect(end).To(BeZero())
			Expect(read(ctx, d1).Len()).To(BeZero())
			Expect(read(ctx, d2).Len()).To(Equal(int64(3)))
		},
	)

	It(
		"Should write one clock when the other is refused at write",
		func(ctx SpecContext) {
			db.mustOpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "h", Name: "h"},
				Channels:       all[:1],
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{200},
			})
			s := MustSucceed(db.svc.Open(ctx, writerConfig(all, 100, "s")))
			DeferCleanup(func() { Expect(s.Close()).To(Succeed()) })
			Expect(s.Write(frameOf(both(s,
				[]int64{10, 11}, []int64{10, 11, 12}, []int64{1, 2}, []int64{5, 6, 7},
			)))).To(BeFalse())
			var res relay.Response
			Eventually(db.writes.Outlet()).Should(Receive(&res))
			Expect(
				res.Frame.ToStorage().KeysSlice(),
			).To(ConsistOf(uint32(s.Clocks()[channel.Key(d2)]), d2))
			end, authorized := MustSucceed2(s.Commit())
			Expect(authorized).To(BeFalse())
			Expect(end).To(Equal(12*telem.SecondTS + 1))
			Expect(read(ctx, d2).Len()).To(Equal(int64(3)))
		},
	)

	It("Should end the session on the error of one clock", func(ctx SpecContext) {
		s := db.mustOpenWriter(
			ctx,
			storageConfig{
				ControlSubject: testSubject,
				Channels:       all,
				TimeGroups:     groups,
				Start:          10 * telem.SecondTS,
			},
		)
		Expect(s.Write(ctx, both(s.w,
			[]int64{10, 11}, []int64{12, 11}, []int64{1, 2}, []int64{5, 6},
		))).Error().To(MatchError(ContainSubstring("time out of order")))
		Expect(read(ctx, d1).Len()).To(BeZero())
		Expect(read(ctx, d2).Len()).To(BeZero())
	})

	It("Should end the domain of one clock of two", func(ctx SpecContext) {
		s := db.mustOpenWriter(
			ctx,
			storageConfig{
				ControlSubject: testSubject,
				Channels:       all,
				TimeGroups:     groups,
				Start:          10 * telem.SecondTS,
			},
		)
		MustSucceed(s.Write(ctx, both(s.w,
			[]int64{10, 11}, []int64{10, 11}, []int64{1, 2}, []int64{5, 6},
		)))
		Expect(s.EndDomain(ctx, s.clock(d1))).To(Succeed())
		Expect(read(ctx, d1).Len()).To(Equal(int64(2)))
		Expect(read(ctx, d2).Len()).To(BeZero())
		MustSucceed(s.Write(ctx, both(s.w,
			[]int64{12}, []int64{12}, []int64{3}, []int64{7},
		)))
		Expect(MustSucceed(s.Commit(ctx))).To(Equal(12*telem.SecondTS + 1))
		Expect(read(ctx, d1).Series).To(HaveLen(2))
		Expect(read(ctx, d2).Series).To(HaveLen(1))
		Expect(read(ctx, d2).Len()).To(Equal(int64(3)))
	})

	It("Should hand off one clock while the other clock writes", func(ctx SpecContext) {
		s := MustSucceed(db.svc.Open(ctx, writerConfig(all, 100, "s")))
		DeferCleanup(func() { Expect(s.Close()).To(Succeed()) })
		write := func(a1, a2, v1, v2 []int64) bool {
			GinkgoHelper()
			ok := MustSucceed(s.Write(frameOf(both(s, a1, a2, v1, v2))))
			Eventually(db.writes.Outlet()).Should(Receive())
			return ok
		}
		Expect(write([]int64{10}, []int64{10}, []int64{1}, []int64{1})).To(BeTrue())
		end, authorized := MustSucceed2(s.Commit())
		Expect(authorized).To(BeTrue())
		Expect(end).To(Equal(10*telem.SecondTS + 1))
		h := db.mustOpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: "h", Name: "h"},
			Channels:       all[:1],
			Start:          11 * telem.SecondTS,
			Authorities:    []control.Authority{200},
		})
		Expect(write([]int64{11}, []int64{11}, []int64{2}, []int64{2})).To(BeFalse())
		MustSucceed(
			h.Write(ctx, h.frame(all[:1], 12)),
		)
		Expect(MustSucceed(h.Commit(ctx))).To(Equal(12*telem.SecondTS + 1))
		end, authorized = MustSucceed2(s.Commit())
		Expect(authorized).To(BeFalse())
		Expect(end).To(Equal(11*telem.SecondTS + 1))
		Expect(h.Close()).To(Succeed())
		Expect(write([]int64{13}, []int64{13}, []int64{3}, []int64{3})).To(BeTrue())
		end, authorized = MustSucceed2(s.Commit())
		Expect(authorized).To(BeTrue())
		Expect(end).To(Equal(13*telem.SecondTS + 1))
		Expect(read(ctx, d1).Len()).To(Equal(int64(3)))
		Expect(read(ctx, d2).Len()).To(Equal(int64(3)))
	})

	It(
		"Should release the clocks it opened when another clock fails to open",
		func(ctx SpecContext) {
			h := db.mustOpenWriter(
				ctx,
				storageConfig{
					ControlSubject: testSubject,
					Channels:       all[1:],
					Start:          10 * telem.SecondTS,
				},
			)
			MustSucceed(
				h.Write(ctx, h.frame(all[1:], 10, 11, 12)),
			)
			MustSucceed(h.Commit(ctx))
			Expect(h.Close()).To(Succeed())
			Expect(db.OpenWriter(
				ctx,
				storageConfig{
					ControlSubject: testSubject,
					Channels:       all,
					TimeGroups:     groups,
					Start:          11 * telem.SecondTS,
				},
			)).Error().To(MatchError(validate.ErrValidation))
			fill := db.mustOpenWriter(ctx, storageConfig{
				ControlSubject: testSubject,
				Channels:       all[:1],
				Start:          11 * telem.SecondTS,
				Mode:           writer.ModePersistOnly,
			})
			MustSucceed(
				fill.Write(ctx, fill.frame(all[:1], 11, 12)),
			)
			Expect(MustSucceed(fill.Commit(ctx))).To(Equal(12*telem.SecondTS + 1))
		},
	)
})
