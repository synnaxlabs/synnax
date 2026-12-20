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
	"path"
	"strconv"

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
		// data1b is a second data channel of idx1.
		data1b = channel.NewKey(1, 5)
		group1 = channel.Keys{idx1, data1}
		all    = channel.Keys{idx1, data1, idx2, data2}
		fs     xfs.FS
	)
	// setup opens db with opts and the writer service over it.
	setup := func(ctx SpecContext, opts ...cesium.Option) {
		GinkgoHelper()
		fs = xfs.NewMem()
		db = MustOpenContext(cesium.Open(ctx, "db", append(opts, cesium.WithFS(fs))...))
		StartRun(db.Run)
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       confluence.NewStream[relay.Response](1000),
			RelayStopped: make(chan struct{}),
			Clock:        xtime.Real,
		}))
		tdb := &testDB{DB: db}
		Expect(tdb.CreateChannel(
			ctx,
			indexChannel(idx1),
			dataChannel(data1, idx1),
			indexChannel(idx2),
			dataChannel(data2, idx2),
			dataChannel(data1b, idx1),
		)).To(Succeed())
		svc.SetChannelResolver(tdb)
	}
	BeforeEach(func(ctx SpecContext) { setup(ctx) })
	open := func(
		ctx SpecContext,
		name string,
		keys channel.Keys,
		auth control.Authority,
	) *writer.Writer {
		GinkgoHelper()
		w := MustSucceed(
			svc.Open(context.WithoutCancel(ctx), controlConfig(name, auth, keys...)),
		)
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
	// frameOf returns a frame with the stamp s on the index, the first of keys, and the
	// value s on each of its data channels.
	frameOf := func(keys channel.Keys, s telem.TimeStamp) frame.Frame {
		series := make([]telem.Series, len(keys))
		series[0] = telem.NewSeriesSecondsTSV(s)
		for i := range keys[1:] {
			series[i+1] = telem.NewSeriesV(int64(s))
		}
		return frame.NewMulti(keys, series)
	}
	// domainFiles returns the names of the files of key.
	domainFiles := func(fs xfs.FS, key channel.Key) []string {
		GinkgoHelper()
		infos := MustSucceed(fs.List(path.Join("db", strconv.Itoa(int(key)))))
		names := make([]string, 0, len(infos))
		for _, info := range infos {
			names = append(names, info.Name())
		}
		return names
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

	It("Should commit the index sample of a refused write of a data channel, and "+
		"store the earlier data of the refused channel through its own last stamp "+
		"at the next commit with control",
		func(ctx SpecContext) {
			// storedRange returns the time range of the stored samples of key.
			storedRange := func(key channel.Key) telem.TimeRange {
				GinkgoHelper()
				series := MustSucceed(
					db.Read(ctx, telem.TimeRangeMax, uint32(key)),
				).Get(uint32(key)).Series
				Expect(series).ToNot(BeEmpty())
				return telem.TimeRange{
					Start: series[0].TimeRange.Start,
					End:   series[len(series)-1].TimeRange.End,
				}
			}
			w := open(ctx, "w", group1, 5)
			Expect(w.Write(write(10, group1))).To(BeTrue())
			y := open(ctx, "y", channel.Keys{data1}, 6)
			Expect(w.Write(write(11, group1))).To(BeFalse())
			Expect(y.Close()).To(Succeed())
			end, authorized := commit(w)
			Expect(end).To(Equal(at(11) + 1))
			Expect(authorized).To(BeFalse())
			Expect(stored(ctx, idx1)).To(BeEquivalentTo(2))
			Expect(stored(ctx, data1)).To(BeEquivalentTo(1))
			Expect(storedRange(data1)).To(Equal(at(10).Range(at(10) + 1)))
			end, authorized = commit(w)
			Expect(end).To(Equal(at(11) + 1))
			Expect(authorized).To(BeTrue())
			Expect(stored(ctx, idx1)).To(BeEquivalentTo(2))
			Expect(stored(ctx, data1)).To(BeEquivalentTo(1))
			Expect(storedRange(data1)).To(Equal(at(10).Range(at(10) + 1)))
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
		fr := frame.NewUnary(data1, telem.NewSeriesV[int64](11))
		// Error also expects the write to answer false.
		Expect(w.Write(fr)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("received no data for index channel")),
		))
		Expect(w.Close()).To(MatchError(validate.ErrValidation))
	})

	It("Should read each sample of a data channel at its own stamp after a refused "+
		"write of the channel", func(ctx SpecContext) {
		// valuesAt returns the samples of data1 that a read of the second that starts
		// at second s returns.
		valuesAt := func(s int) []int64 {
			GinkgoHelper()
			series := MustSucceed(
				db.Read(ctx, telem.NewRangeSeconds(s, s+1), uint32(data1)),
			).Get(uint32(data1))
			out := make([]int64, 0, series.Len())
			for _, sr := range series.Series {
				out = append(out, sr.Unmarshal[int64]()...)
			}
			return out
		}
		w := open(ctx, "w", group1, 5)
		Expect(w.Write(write(10, group1))).To(BeTrue())
		y := open(ctx, "y", channel.Keys{data1}, 6)
		Expect(w.Write(write(11, group1))).To(BeFalse())
		Expect(y.Close()).To(Succeed())
		commit(w)
		commit(w)
		Expect(w.Write(write(12, group1))).To(BeTrue())
		end, authorized := commit(w)
		Expect(end).To(Equal(at(12) + 1))
		Expect(authorized).To(BeTrue())
		Expect(valuesAt(10)).To(Equal([]int64{10}))
		Expect(valuesAt(11)).To(BeEmpty())
		Expect(valuesAt(12)).To(Equal([]int64{12}))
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
		// The handoff to b committed the held data, so the commits answer the end of
		// that commit.
		end, authorized = commit(a)
		Expect(end).To(Equal(at(10) + 1))
		Expect(authorized).To(BeFalse())
		end, authorized = commit(a)
		Expect(end).To(Equal(at(10) + 1))
		Expect(authorized).To(BeTrue())
		Expect(stored(ctx, idx1)).To(BeEquivalentTo(2))
		Expect(a.Write(write(13, group1))).To(BeTrue())
		end, authorized = commit(a)
		Expect(end).To(Equal(at(13) + 1))
		Expect(authorized).To(BeTrue())
		Expect(stored(ctx, idx1)).To(BeEquivalentTo(3))
	})
	Describe("Held data that another holder stored", func() {
		// hold opens a, which holds data at 10 behind a refused write, and b, which
		// controls bKeys.
		hold := func(
			ctx SpecContext,
			aKeys channel.Keys,
			bKeys channel.Keys,
		) (a, b *writer.Writer) {
			GinkgoHelper()
			a = open(ctx, "a", aKeys, 5)
			b = open(ctx, "b", bKeys, 4)
			Expect(a.Write(frameOf(aKeys, 10))).To(BeTrue())
			Expect(a.SetAuthority(writer.Config{
				Authorities: []control.Authority{3},
			})).To(Succeed())
			Expect(a.Write(frameOf(aKeys, 11))).To(BeFalse())
			return a, b
		}
		// regain gives a control back, commits twice, and expects the commits to answer
		// as after a refused write.
		regain := func(a *writer.Writer) {
			GinkgoHelper()
			Expect(a.SetAuthority(writer.Config{
				Authorities: []control.Authority{5},
			})).To(Succeed())
			_, authorized := commit(a)
			Expect(authorized).To(BeFalse())
			_, authorized = commit(a)
			Expect(authorized).To(BeTrue())
		}

		It("Should leave held data that another holder's commit stored before it "+
			"rolled the file over, and the samples it wrote after", func(ctx SpecContext) {
			setup(ctx, cesium.WithFileSizeCap(8*telem.Byte))
			a, b := hold(ctx, group1, group1)
			Expect(b.Write(write(12, group1))).To(BeTrue())
			MustSucceed2(b.Commit())
			Expect(b.Write(write(14, group1))).To(BeTrue())
			Expect(domainFiles(fs, data1)).To(
				ContainElements(HaveSuffix(".seg"), HaveSuffix(".seg")),
				"the file did not roll over",
			)
			Expect(stored(ctx, data1)).To(BeEquivalentTo(2))
			regain(a)
			Expect(stored(ctx, idx1)).To(BeEquivalentTo(2))
			Expect(stored(ctx, data1)).To(BeEquivalentTo(2))
			Expect(a.Write(write(15, group1))).To(BeTrue())
			end, authorized := commit(a)
			Expect(end).To(Equal(at(15) + 1))
			Expect(authorized).To(BeTrue())
			Expect(stored(ctx, data1)).To(BeEquivalentTo(4))
		})

		It("Should commit held data of a data channel that the other holder does "+
			"not write, and leave the one that it stored", func(ctx SpecContext) {
			three := channel.Keys{idx1, data1, data1b}
			a, b := hold(ctx, three, group1)
			Expect(b.Write(write(12, group1))).To(BeTrue())
			MustSucceed2(b.Commit())
			// The handoff to b committed the whole held group of a, data1b included.
			Expect(stored(ctx, data1)).To(BeEquivalentTo(2))
			Expect(stored(ctx, data1b)).To(BeEquivalentTo(1))
			regain(a)
			Expect(stored(ctx, data1)).To(BeEquivalentTo(2))
			Expect(stored(ctx, data1b)).To(BeEquivalentTo(1))
			Expect(a.Write(frameOf(three, 13))).To(BeTrue())
			end, authorized := commit(a)
			Expect(end).To(Equal(at(13) + 1))
			Expect(authorized).To(BeTrue())
			Expect(stored(ctx, data1)).To(BeEquivalentTo(3))
			Expect(stored(ctx, data1b)).To(BeEquivalentTo(2))
		})

		It("Should leave held data that another holder stored before it ended the "+
			"domain", func(ctx SpecContext) {
			a, b := hold(ctx, group1, group1)
			Expect(b.Write(write(12, group1))).To(BeTrue())
			Expect(b.EndDomain(channel.Keys{idx1})).To(BeTrue())
			Expect(stored(ctx, data1)).To(BeEquivalentTo(2))
			regain(a)
			Expect(stored(ctx, data1)).To(BeEquivalentTo(2))
			Expect(a.Write(write(13, group1))).To(BeTrue())
			end, authorized := commit(a)
			Expect(end).To(Equal(at(13) + 1))
			Expect(authorized).To(BeTrue())
			Expect(stored(ctx, data1)).To(BeEquivalentTo(3))
		})

		// The end of the domain stores no sample of another session. The held sample
		// stays with its writer, which stores it on its next authorized commit.
		It("Should keep the held data that its index stamps, and the writer usable, "+
			"after another holder with no data of its own ends the domain",
			func(ctx SpecContext) {
				a, b := hold(ctx, group1, group1)
				Expect(b.EndDomain(channel.Keys{idx1})).To(BeTrue())
				Expect(stored(ctx, idx1)).To(BeZero())
				Expect(stored(ctx, data1)).To(BeZero())
				Expect(a.SetAuthority(writer.Config{
					Authorities: []control.Authority{5},
				})).To(Succeed())
				Expect(stored(ctx, idx1)).To(BeZero())
				Expect(stored(ctx, data1)).To(BeZero())
				_, authorized := commit(a)
				Expect(authorized).To(BeFalse())
				_, authorized = commit(a)
				Expect(authorized).To(BeTrue())
				Expect(stored(ctx, idx1)).To(BeEquivalentTo(1))
				Expect(stored(ctx, data1)).To(BeEquivalentTo(1))
				Expect(a.Write(write(13, group1))).To(BeTrue())
				end, authorized := commit(a)
				Expect(end).To(Equal(at(13) + 1))
				Expect(authorized).To(BeTrue())
				Expect(stored(ctx, idx1)).To(BeEquivalentTo(2))
				Expect(stored(ctx, data1)).To(BeEquivalentTo(2))
			})
	})
})
