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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Refused writes across index groups", func() {
	var (
		db  *cesium.DB
		svc *writer.Service
		// Each group is an index and one data channel of it.
		idx1, data1 = channel.NewKey(1, 1), channel.NewKey(1, 2)
		idx2, data2 = channel.NewKey(1, 3), channel.NewKey(1, 4)
		group1      = channel.Keys{idx1, data1}
		all         = channel.Keys{idx1, data1, idx2, data2}
	)
	BeforeEach(func(ctx SpecContext) {
		db = MustOpen(cesium.Open(ctx, "db", cesium.WithFS(xfs.NewMem())))
		StartRun(db.Run)
		Expect(db.CreateChannel(
			ctx,
			indexChannel(idx1),
			dataChannel(data1, idx1),
			indexChannel(idx2),
			dataChannel(data2, idx2),
		)).To(Succeed())
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       confluence.NewStream[relay.Response](1000),
			RelayStopped: make(chan struct{}),
			Clock:        xtime.Real,
		}))
	})
	open := func(
		ctx SpecContext,
		name string,
		keys channel.Keys,
		auth control.Authority,
	) *writer.Writer {
		GinkgoHelper()
		w := MustSucceed(svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject:   control.Subject{Key: name, Name: name},
			Keys:             keys,
			Start:            10 * telem.SecondTS,
			Authorities:      []control.Authority{auth},
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		return w
	}
	// write returns a frame with the stamp s on the index and the value s on the data
	// channel of each group.
	write := func(s telem.TimeStamp, groups ...channel.Keys) frame.Frame {
		keys := make(channel.Keys, 0, 2*len(groups))
		series := make([]telem.Series, 0, 2*len(groups))
		for _, g := range groups {
			keys = append(keys, g...)
			series = append(
				series,
				telem.NewSeriesSecondsTSV(s),
				telem.NewSeriesV(int64(s)),
			)
		}
		return frame.NewMulti(keys, series)
	}
	group2 := channel.Keys{idx2, data2}
	// stored returns the number of samples that a read of key finds.
	stored := func(ctx SpecContext, key channel.Key) int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(key)))
		return fr.Get(uint32(key)).Len()
	}
	commit := func(w *writer.Writer) (telem.TimeStamp, bool) {
		GinkgoHelper()
		return MustSucceed2(w.Commit())
	}
	at := func(s telem.TimeStamp) telem.TimeStamp { return s * telem.SecondTS }

	It("Should commit nothing on the commit after a refused write of an index, and "+
		"the data written before it on the next commit", func(ctx SpecContext) {
		w := open(ctx, "w", group1, 5)
		Expect(w.Write(write(10, group1))).To(BeTrue())
		x := open(ctx, "x", group1, 6)
		Expect(w.Write(write(11, group1))).To(BeFalse())
		Expect(x.Close()).To(Succeed())
		end, authorized := commit(w)
		Expect(end).To(Equal(at(10)))
		Expect(authorized).To(BeFalse())
		Expect(stored(ctx, idx1)).To(BeZero())
		end, authorized = commit(w)
		Expect(end).To(Equal(at(10) + 1))
		Expect(authorized).To(BeTrue())
		Expect(stored(ctx, idx1)).To(BeEquivalentTo(1))
		Expect(stored(ctx, data1)).To(BeEquivalentTo(1))
	})

	It("Should commit the groups that a partly refused write reached in control, and "+
		"the refused group on the next commit", func(ctx SpecContext) {
		w := open(ctx, "w", all, 5)
		Expect(w.Write(write(10, group1, group2))).To(BeTrue())
		x := open(ctx, "x", group1, 6)
		Expect(w.Write(write(11, group1, group2))).To(BeFalse())
		Expect(x.Close()).To(Succeed())
		end, authorized := commit(w)
		Expect(end).To(Equal(at(11) + 1))
		Expect(authorized).To(BeFalse())
		Expect(stored(ctx, idx1)).To(BeZero())
		Expect(stored(ctx, idx2)).To(BeEquivalentTo(2))
		Expect(stored(ctx, data2)).To(BeEquivalentTo(2))
		end, authorized = commit(w)
		Expect(end).To(Equal(at(11) + 1))
		Expect(authorized).To(BeTrue())
		Expect(stored(ctx, idx1)).To(BeEquivalentTo(1))
		Expect(stored(ctx, data1)).To(BeEquivalentTo(1))
	})

	It("Should commit the data before a refused write with a write that lands after "+
		"it", func(ctx SpecContext) {
		w := open(ctx, "w", group1, 5)
		Expect(w.Write(write(10, group1))).To(BeTrue())
		x := open(ctx, "x", group1, 6)
		Expect(w.Write(write(11, group1))).To(BeFalse())
		Expect(x.Close()).To(Succeed())
		Expect(w.Write(write(12, group1))).To(BeTrue())
		end, authorized := commit(w)
		Expect(end).To(Equal(at(12) + 1))
		Expect(authorized).To(BeFalse())
		Expect(stored(ctx, idx1)).To(BeEquivalentTo(2))
		Expect(stored(ctx, data1)).To(BeEquivalentTo(2))
	})

	It("Should commit the data before a refused write when the writer ends the "+
		"domain in control", func(ctx SpecContext) {
		w := open(ctx, "w", group1, 5)
		Expect(w.Write(write(10, group1))).To(BeTrue())
		x := open(ctx, "x", group1, 6)
		Expect(w.Write(write(11, group1))).To(BeFalse())
		Expect(x.Close()).To(Succeed())
		Expect(w.EndDomain(channel.Keys{idx1})).To(BeTrue())
		Expect(stored(ctx, idx1)).To(BeEquivalentTo(1))
		Expect(stored(ctx, data1)).To(BeEquivalentTo(1))
	})

	// A refused end of the domain uses up the flag of the refused write, so the next
	// commit stores the data while it answers unauthorized. v0.62.0 stored nothing at
	// that commit or the next one; the change keeps the data.
	It("Should commit the data before a refused write at the commit after a refused "+
		"end of the domain", func(ctx SpecContext) {
		w := open(ctx, "w", group1, 5)
		Expect(w.Write(write(10, group1))).To(BeTrue())
		x := open(ctx, "x", group1, 6)
		Expect(w.Write(write(11, group1))).To(BeFalse())
		Expect(w.EndDomain(channel.Keys{idx1})).To(BeFalse())
		Expect(stored(ctx, idx1)).To(BeZero())
		Expect(x.Close()).To(Succeed())
		end, authorized := commit(w)
		Expect(end).To(Equal(at(10) + 1))
		Expect(authorized).To(BeFalse())
		Expect(stored(ctx, idx1)).To(BeEquivalentTo(1))
		end, authorized = commit(w)
		Expect(end).To(Equal(at(10) + 1))
		Expect(authorized).To(BeTrue())
	})

	It("Should commit nothing after a refused write of a data channel until a write "+
		"lands, though the index sample of the refused write landed",
		func(ctx SpecContext) {
			w := open(ctx, "w", group1, 5)
			Expect(w.Write(write(10, group1))).To(BeTrue())
			y := open(ctx, "y", channel.Keys{data1}, 6)
			Expect(w.Write(write(11, group1))).To(BeFalse())
			Expect(y.Close()).To(Succeed())
			end, authorized := commit(w)
			Expect(end).To(Equal(at(10)))
			Expect(authorized).To(BeFalse())
			end, authorized = commit(w)
			Expect(end).To(Equal(at(10)))
			Expect(authorized).To(BeTrue())
			Expect(stored(ctx, idx1)).To(BeZero())
			Expect(w.Write(write(12, group1))).To(BeTrue())
			end, authorized = commit(w)
			Expect(end).To(Equal(at(12) + 1))
			Expect(authorized).To(BeTrue())
			Expect(stored(ctx, idx1)).To(BeEquivalentTo(3))
			Expect(stored(ctx, data1)).To(BeEquivalentTo(2))
		})

	It("Should fail a frame that holds a data channel without the index that the "+
		"writer writes", func(ctx SpecContext) {
		w := MustSucceed(svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject:   control.Subject{Key: "w", Name: "w"},
			Keys:             group1,
			Start:            10 * telem.SecondTS,
			Authorities:      []control.Authority{5},
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}))
		_, err := w.Write(frame.NewUnary(data1, telem.NewSeriesV[int64](11)))
		Expect(err).To(MatchError(validate.ErrValidation))
		Expect(
			err,
		).To(MatchError(ContainSubstring("received no data for index channel")))
		Expect(w.Close()).To(MatchError(validate.ErrValidation))
	})

	It("Should keep a writer that held data before a refused write usable after "+
		"another writer commits later samples of the channel", func(ctx SpecContext) {
		a := open(ctx, "a", group1, 5)
		b := open(ctx, "b", group1, 4)
		Expect(a.Write(write(10, group1))).To(BeTrue())
		Expect(a.SetAuthority(writer.Config{
			Authorities: []control.Authority{3},
		})).To(Succeed())
		Expect(a.Write(write(11, group1))).To(BeFalse())
		Expect(b.Write(write(12, group1))).To(BeTrue())
		end, authorized := commit(b)
		Expect(end).To(Equal(at(12) + 1))
		Expect(authorized).To(BeTrue())
		Expect(stored(ctx, idx1)).To(BeEquivalentTo(2))
		Expect(a.SetAuthority(writer.Config{
			Authorities: []control.Authority{5},
		})).To(Succeed())
		_, authorized = commit(a)
		Expect(authorized).To(BeFalse())
		_, authorized = commit(a)
		Expect(authorized).To(BeTrue())
		Expect(stored(ctx, idx1)).To(BeEquivalentTo(2))
		Expect(a.Write(write(13, group1))).To(BeTrue())
		end, authorized = commit(a)
		Expect(end).To(Equal(at(13) + 1))
		Expect(authorized).To(BeTrue())
		Expect(stored(ctx, idx1)).To(BeEquivalentTo(3))
	})
})
