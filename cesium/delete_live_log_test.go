// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"fmt"
	"strconv"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// liveSlow is the count of samples of the fast channel for each one of the slow ones.
const liveSlow = 4

// liveRecording is a writer of an index, an int64 channel with a sample each second,
// and a string and a JSON channel with one each liveSlow seconds. Each sample holds its
// second.
type liveRecording struct {
	db        *cesium.DB
	w         *cesium.Writer
	idx, fast cesium.ChannelKey
	text, doc cesium.ChannelKey
	types     map[cesium.ChannelKey]telem.DataType
	next      int
}

func newLiveRecording(db *cesium.DB) *liveRecording {
	r := &liveRecording{
		db:   db,
		idx:  GenerateChannelKey(),
		fast: GenerateChannelKey(),
		text: GenerateChannelKey(),
		doc:  GenerateChannelKey(),
	}
	r.types = testutil.Types(
		testutil.Channel{Key: r.idx, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{Key: r.fast, Index: r.idx, DataType: telem.Int64T},
		testutil.Channel{Key: r.text, Index: r.idx, DataType: telem.StringT},
		testutil.Channel{Key: r.doc, Index: r.idx, DataType: telem.JSONT},
	)
	return r
}

func (r *liveRecording) keys() []cesium.ChannelKey {
	return []cesium.ChannelKey{r.idx, r.fast, r.text, r.doc}
}

// open opens the writer from second start.
func (r *liveRecording) open(ctx context.Context, start int) {
	GinkgoHelper()
	r.next = start
	r.w = MustSucceed(r.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: r.keys(),
		Clock:    r.idx,
		Start:    telem.TimeStamp(start) * telem.SecondTS,
		Types:    r.types,
	}))
}

// write writes and commits the next n seconds.
func (r *liveRecording) write(ctx context.Context, n int) {
	GinkgoHelper()
	for range n {
		slow := r.next%liveSlow == 0
		MustSucceed2(r.w.Write(ctx, telem.MultiFrame(r.keys(), []telem.Series{
			telem.NewSeriesSecondsTSV(telem.TimeStamp(r.next)),
			telem.NewSeriesV(int64(r.next)),
			telem.NewSeriesV(strconv.Itoa(r.next)),
			MustSucceed(telem.NewJSONSeriesV(map[string]int{"at": r.next})),
		}), func(key cesium.ChannelKey) bool {
			return !slow && (key == r.text || key == r.doc)
		}))
		r.next++
	}
	mustCommit(ctx, r.w)
}

// read returns the seconds of the samples of each channel in tr, in the order of keys.
func (r *liveRecording) read(
	ctx context.Context,
	db *cesium.DB,
	tr telem.TimeRange,
) [4][]int {
	GinkgoHelper()
	var out [4][]int
	for i, key := range r.keys() {
		out[i] = []int{}
		for _, s := range MustSucceed(db.Read(ctx, tr, key)).Get(key).Series {
			switch key {
			case r.idx:
				for _, v := range s.Unmarshal[telem.TimeStamp]() {
					out[i] = append(out[i], int(v/telem.SecondTS))
				}
			case r.fast:
				for _, v := range s.Unmarshal[int64]() {
					out[i] = append(out[i], int(v))
				}
			case r.text:
				for _, v := range s.Unmarshal[string]() {
					out[i] = append(out[i], MustSucceed(strconv.Atoi(v)))
				}
			default:
				for j := range int(s.Len()) {
					var v struct{ At int }
					Expect(fmt.Sscanf(string(s.At(j)), `{"at":%d}`, &v.At)).
						To(Equal(1))
					out[i] = append(out[i], v.At)
				}
			}
		}
	}
	return out
}

// expectAligned expects each sample of all to be in db alone at its second.
func (r *liveRecording) expectAligned(
	ctx context.Context,
	db *cesium.DB,
	all [4][]int,
) {
	GinkgoHelper()
	for i, seconds := range all {
		for _, at := range seconds {
			tr := (telem.TimeStamp(at) * telem.SecondTS).SpanRange(telem.Second)
			Expect(r.read(ctx, db, tr)[i]).To(Equal([]int{at}), "channel %d", i)
		}
	}
}

// delete deletes the seconds from first to end of keys.
func (r *liveRecording) delete(
	ctx context.Context,
	first, end int,
	keys ...cesium.ChannelKey,
) error {
	return r.db.DeleteTimeRange(ctx, keys, nil, telem.NewRangeSeconds(first, end))
}

var _ = Describe("Delete on the channels of a live writer", func() {
	var (
		disk *fault.FS
		r    *liveRecording
	)
	seconds := func(first, end int) []int {
		out := []int{}
		for i := first; i < end; i++ {
			out = append(out, i)
		}
		return out
	}
	BeforeEach(func(ctx SpecContext) {
		disk = MustSucceed(fault.New(fault.Config{}))
		r = newLiveRecording(mustOpenDBOnFS(ctx, disk))
	})

	It("Should leave the newest saved sample of each channel with its stamp, and go on",
		func(ctx SpecContext) {
			r.open(ctx, 0)
			r.write(ctx, 11)
			Expect(r.w.Sync(ctx)).To(Succeed())
			Expect(r.delete(ctx, 0, 1000, r.keys()...)).To(Succeed())
			left := [4][]int{seconds(8, 11), {10}, {8}, {8}}
			Expect(r.read(ctx, r.db, telem.TimeRangeMax)).To(Equal(left))
			r.write(ctx, 3)
			left[0], left[1] = seconds(8, 14), seconds(10, 14)
			left[2], left[3] = []int{8, 12}, []int{8, 12}
			Expect(r.read(ctx, r.db, telem.TimeRangeMax)).To(Equal(left))
			r.expectAligned(ctx, r.db, left)
			Expect(r.w.Close(ctx)).To(Succeed())
			Expect(r.delete(ctx, 0, 1000, r.keys()...)).To(Succeed())
			Expect(r.read(ctx, r.db, telem.TimeRangeMax)).
				To(Equal([4][]int{{}, {}, {}, {}}))
		})

	It("Should keep the newest saved sample when the save of the later ones fails",
		func(ctx SpecContext) {
			r.open(ctx, 0)
			r.write(ctx, 3)
			Expect(r.w.Sync(ctx)).To(Succeed())
			r.write(ctx, 3)
			Expect(r.delete(ctx, 0, 1000, r.fast)).To(Succeed())
			Expect(r.read(ctx, r.db, telem.TimeRangeMax)[1]).To(Equal(seconds(2, 6)))
			Expect(disk.Arm(fault.Config{SyncErrorAt: 1})).To(Succeed())
			Expect(r.w.Sync(ctx)).To(MatchError(syscall.EIO))
			Expect(disk.Arm(fault.Config{})).To(Succeed())
			Expect(r.w.Close(ctx)).To(MatchError(syscall.EIO))
			Expect(r.read(ctx, r.db, telem.TimeRangeMax)[1]).To(Equal([]int{2}))
		})

	It("Should delete nothing when one channel also holds newer data", func(
		ctx SpecContext,
	) {
		r.open(ctx, 101)
		r.write(ctx, 3)
		Expect(r.w.Close(ctx)).To(Succeed())
		r.open(ctx, 0)
		r.write(ctx, 9)
		Expect(r.w.Sync(ctx)).To(Succeed())
		before := r.read(ctx, r.db, telem.TimeRangeMax)
		Expect(r.delete(ctx, 0, 102, r.text, r.fast)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", r.fast))),
			MatchError(ContainSubstring(
				"holds newer data from "+(101*telem.SecondTS).String(),
			)),
		))
		Expect(r.read(ctx, r.db, telem.TimeRangeMax)).To(Equal(before))
		Expect(r.delete(ctx, 0, 101, r.fast)).To(Succeed())
		Expect(r.delete(ctx, 101, 1000, r.fast)).To(Succeed())
		Expect(r.read(ctx, r.db, telem.TimeRangeMax)[1]).To(Equal([]int{8}))
		r.write(ctx, 2)
		Expect(r.read(ctx, r.db, telem.TimeRangeMax)[1]).To(Equal(seconds(8, 11)))
	})

	It("Should take the samples of a source that a writer timed by it did not reach, "+
		"which refuses a write at them alone", func(ctx SpecContext) {
		out := GenerateChannelKey()
		r.open(ctx, 0)
		r.write(ctx, 9)
		Expect(r.w.Sync(ctx)).To(Succeed())
		w := MustSucceed(r.db.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{TimeOf: r.fast, Keys: []cesium.ChannelKey{out}}},
			Types:  testutil.Types(testutil.Channel{Key: out, DataType: telem.Int64T}),
			Start:  telem.SecondTS,
		}))
		at := func(second int) cesium.Frame {
			return telem.MultiFrame(
				[]cesium.ChannelKey{w.Clocks()[0], out},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(telem.TimeStamp(second)),
					telem.NewSeriesV(int64(second)),
				},
			)
		}
		MustSucceed2(w.Write(ctx, at(1), nil))
		Expect(r.delete(ctx, 0, 1000, r.fast)).To(Succeed())
		Expect(w.Write(ctx, at(2), nil)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", r.fast))),
			MatchError(ContainSubstring("has no stored sample")),
		))
		MustSucceed2(w.Write(ctx, at(8), nil))
		mustCommit(ctx, w)
		Expect(w.Close(ctx)).To(Succeed())
		got := make([]int64, 0, 2)
		for _, s := range MustSucceed(r.db.Read(ctx, telem.TimeRangeMax, out)).
			Get(out).Series {
			got = append(got, s.Unmarshal[int64]()...)
		}
		Expect(got).To(Equal([]int64{1, 8}))
	})
})

var _ = Describe("Check: a crash at each disk call of a delete beside a live writer",
	func() {
		It(
			"Should read all or none of the deleted samples, each other saved sample at "+
				"its stamp, and take new samples",
			func(ctx SpecContext) {
				disk := MustSucceed(fault.New(fault.Config{}))
				im := &partDelImages{disk: disk}
				r := newLiveRecording(mustOpenDBOnFS(ctx, &partDelFS{FS: disk, im: im}))
				r.open(ctx, 0)
				r.write(ctx, 11)
				Expect(r.w.Sync(ctx)).To(Succeed())
				im.set(true, false)
				Expect(r.delete(ctx, 0, 1000, r.keys()...)).To(Succeed())
				im.set(true, true)
				r.write(ctx, 3)
				Expect(r.w.Sync(ctx)).To(Succeed())
				r.write(ctx, 3)
				Expect(r.w.Close(ctx)).To(Succeed())
				im.set(false, true)
				Expect(im.err).ToNot(HaveOccurred())
				Expect(len(im.list)).To(BeNumerically(">", 10))

				// from returns the samples up to last of a recording whose index starts
				// at
				// idx and whose fast channel starts at fast.
				from := func(idx, fast, last int) [4][]int {
					out := [4][]int{{}, {}, {}, {}}
					for at := idx; at <= last; at++ {
						out[0] = append(out[0], at)
						if at >= fast {
							out[1] = append(out[1], at)
						}
						if at%liveSlow == 0 {
							out[2], out[3] = append(out[2], at), append(out[3], at)
						}
					}
					return out
				}
				for i, image := range im.list {
					for _, crashed := range []*fault.FS{image.strict, image.lossy} {
						By(fmt.Sprintf("image %d, lossy %t", i, crashed == image.lossy))
						db := openDBOnFS(ctx, crashed)
						stop := StartRun(db.Run)
						got := r.read(ctx, db, telem.TimeRangeMax)
						Expect(got[1]).ToNot(BeEmpty())
						last := got[1][len(got[1])-1]
						Expect(last).To(BeNumerically(">=", 10))
						cut := from(8, 10, last)
						if image.acked {
							Expect(got).To(Equal(cut))
						} else {
							Expect(got).To(BeElementOf(cut, from(0, 0, last)))
						}
						r.expectAligned(ctx, db, got)

						again := &liveRecording{
							db: db, types: r.types,
							idx: r.idx, fast: r.fast, text: r.text, doc: r.doc,
						}
						again.open(ctx, last+1)
						again.write(ctx, 2)
						Expect(again.w.Close(ctx)).To(Succeed())
						Expect(r.read(ctx, db, telem.TimeRangeMax)).To(BeElementOf(
							from(8, 10, last+2), from(0, 0, last+2),
						))
						stop()
						Expect(db.Close(ctx)).To(Succeed())
					}
					im.list[i] = partDelImage{}
				}
			},
		)
	})
