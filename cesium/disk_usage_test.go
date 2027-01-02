// Copyright 2027 Synnax Labs, Inc.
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
	"encoding/binary"
	"math/rand/v2"
	"path"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

// The channels of a usageRoot: index 1 times the channels from 2 to 4, and the writer
// picks the clock of channels 5 and 6.
const (
	usageIndex cesium.ChannelKey = iota + 1
	usageInt
	usageString
	usageVideo
	usageAlone
	usageAlone2
)

// blockSamples is the number of samples of 8 bytes in a block of a segment.
const blockSamples = 1 << 13

var usageTypes = map[cesium.ChannelKey]telem.DataType{
	usageIndex:  telem.TimestampT,
	usageInt:    telem.Int64T,
	usageString: telem.StringT,
	usageVideo:  telem.VideoT,
	usageAlone:  telem.Int64T,
	usageAlone2: telem.Int64T,
}

// usageRoot is a database whose samples are one second apart.
type usageRoot struct {
	fs   xfs.FS
	db   *cesium.DB
	stop func()
	errs *errorLog
}

func createUsageRoot(
	ctx context.Context,
	fs xfs.FS,
	opts ...cesium.Option,
) *usageRoot {
	GinkgoHelper()
	r := &usageRoot{fs: fs, errs: &errorLog{}}
	r.db = DeferCloseContext(openDBOnFS(ctx, fs, append([]cesium.Option{
		cesium.WithClockKeys((&clockLease{}).take),
		r.errs.handler(),
	}, opts...)...))
	r.db.SetRecordedClocks([]cesium.ChannelKey{usageIndex})
	r.stop = StartRun(r.db.Run)
	return r
}

func (r *usageRoot) close(ctx context.Context) {
	GinkgoHelper()
	r.stop()
	Expect(r.db.Close(ctx)).To(Succeed())
}

// open opens a writer of keys from second first on.
func (r *usageRoot) open(
	ctx context.Context,
	first int,
	keys ...cesium.ChannelKey,
) *cesium.Writer {
	GinkgoHelper()
	cfg := cesium.WriterConfig{
		Types: usageTypes,
		Start: telem.TimeStamp(first) * telem.SecondTS,
	}
	if keys[0] >= usageAlone {
		cfg.Groups = []cesium.Group{{Keys: keys}}
	} else {
		cfg.Channels, cfg.Clock = keys, usageIndex
	}
	return MustSucceed(r.db.OpenWriter(ctx, cfg))
}

// commit commits n samples from second first on to each of keys through w.
func (r *usageRoot) commit(
	ctx context.Context,
	w *cesium.Writer,
	first, n int,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	if keys[0] >= usageAlone {
		keys = append([]cesium.ChannelKey{w.Clocks()[0]}, keys...)
	}
	series := make([]telem.Series, len(keys))
	for i, key := range keys {
		switch key {
		case usageString:
			var data []byte
			for range n {
				data = binary.LittleEndian.AppendUint32(data, 4)
				data = append(data, "text"...)
			}
			series[i] = telem.Series{DataType: telem.StringT, Data: data}
		case usageVideo:
			frames := make([]videoFrame, n)
			for j := range frames {
				frames[j] = videoFrame{n: first + j, key: true}
			}
			series[i] = telem.Series{
				DataType: telem.VideoT,
				Data:     encodeVideo(1_000, frames...),
			}
		case usageInt, usageAlone, usageAlone2:
			// No method shrinks random samples.
			random := rand.New(rand.NewPCG(uint64(first), uint64(n)))
			samples := make([]int64, n)
			for j := range samples {
				samples[j] = int64(random.Uint64())
			}
			series[i] = telem.NewSeries(samples)
		default:
			stamps := make([]telem.TimeStamp, n)
			for j := range stamps {
				stamps[j] = telem.TimeStamp(first+j) * telem.SecondTS
			}
			series[i] = telem.NewSeries(stamps)
		}
	}
	mustWrite(ctx, w, telem.MultiFrame(keys, series))
	mustCommit(ctx, w)
}

// write writes n samples from second first on to each of keys.
func (r *usageRoot) write(
	ctx context.Context,
	first, n int,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	w := r.open(ctx, first, keys...)
	r.commit(ctx, w, first, n, keys...)
	Expect(w.Close(ctx)).To(Succeed())
}

// farAhead is a number of seconds that no segment spans, so a write that far after the
// samples of a channel seals their file.
const farAhead = 1 << 22

// delete deletes the samples of keys from second first to before second end, with the
// clocks that Clocks returns for them.
func (r *usageRoot) delete(
	ctx context.Context,
	first, end int,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	tr := secondsRange(first, end)
	clocks := MustSucceed(r.db.Clocks(ctx, keys, tr))
	Expect(r.db.DeleteTimeRange(ctx, keys, clocks, tr)).To(Succeed())
}

// fileSize returns the size of the files with samples of keys, or of all channels
// when there is none.
func (r *usageRoot) fileSize(keys ...cesium.ChannelKey) (size telem.Size) {
	GinkgoHelper()
	if len(keys) == 0 {
		for _, key := range MustSucceed(r.db.Keys()) {
			keys = append(keys, key.Key)
		}
	}
	for _, key := range keys {
		for _, info := range MustSucceed(listDir(r.fs, channelKeyToPath(key))) {
			name := info.Name()
			if path.Ext(name) == ".seg" ||
				path.Ext(name) == ".domain" && name[0] >= '0' && name[0] <= '9' {
				size += telem.Size(info.Size())
			}
		}
	}
	return size
}

func (r *usageRoot) usage(
	ctx context.Context,
	keys []cesium.ChannelKey,
	timeRanges ...telem.TimeRange,
) cesium.DiskUsage {
	GinkgoHelper()
	return MustSucceed(r.db.DiskUsage(ctx, keys, timeRanges...))
}

// secondsRange returns the time range from second first to before second end.
func secondsRange(first, end int) telem.TimeRange {
	return (telem.TimeStamp(first) * telem.SecondTS).
		Range(telem.TimeStamp(end) * telem.SecondTS)
}

// writeOldFile writes to fs, in the old layout, the index channel 1 with a file of
// samples from second 1 on, which has a record for each of counts.
func writeOldFile(fs xfs.FS, counts ...int) {
	GinkgoHelper()
	var (
		data []byte
		ptrs = make([]oldlayout.Pointer, 0, len(counts))
		at   = telem.SecondTS
	)
	for _, n := range counts {
		ptrs = append(ptrs, oldlayout.Pointer{
			Start:  at,
			End:    at + telem.TimeStamp(n-1)*telem.SecondTS + 1,
			File:   1,
			Offset: uint32(len(data)),
			Size:   uint32(8 * n),
		})
		for range n {
			data = binary.LittleEndian.AppendUint64(data, uint64(at))
			at += telem.SecondTS
		}
		at += 1_000 * telem.SecondTS
	}
	Expect(oldlayout.Write(fs, oldlayout.Key{
		Channel: oldlayout.Channel{
			Name:     "time",
			Key:      usageIndex,
			IsIndex:  true,
			DataType: telem.TimestampT,
			Version:  3,
		},
		Counter:  1,
		Pointers: ptrs,
		Files:    map[uint16][]byte{1: data},
	})).To(Succeed())
}

var _ = Describe("Disk usage", func() {
	var (
		r   *usageRoot
		all = []cesium.ChannelKey{
			usageIndex, usageInt, usageString, usageVideo, usageAlone, usageAlone2,
		}
	)
	BeforeEach(func(ctx SpecContext) { r = createUsageRoot(ctx, xfs.NewMem()) })

	// total returns the disk space of u, deleted samples included.
	total := func(u cesium.DiskUsage) telem.Size {
		size := u.Clocks.Size + u.Clocks.Deleted
		for _, c := range u.Channels {
			size += c.Size + c.Deleted
		}
		return size
	}

	Describe("DiskUsage", func() {
		It("Should return the size of the files and the time range of each channel",
			func(ctx SpecContext) {
				r.write(ctx, 10, 100, usageIndex, usageInt, usageString, usageVideo)
				r.write(ctx, 200, 2*blockSamples+5, usageIndex, usageInt)
				stored := func(last int) telem.TimeRange {
					tr := secondsRange(10, last)
					tr.End++
					return tr
				}
				last := 200 + 2*blockSamples + 4
				Expect(r.usage(ctx, all)).To(Equal(cesium.DiskUsage{
					Channels: map[cesium.ChannelKey]cesium.Usage{
						usageIndex: {
							Size: r.fileSize(usageIndex), Stored: stored(last),
						},
						usageInt: {
							Size: r.fileSize(usageInt), Stored: stored(last),
						},
						usageString: {
							Size: r.fileSize(usageString), Stored: stored(109),
						},
						usageVideo: {
							Size: r.fileSize(usageVideo), Stored: stored(109),
						},
						usageAlone:  {},
						usageAlone2: {},
					},
					Unread: []cesium.ChannelKey{},
				}))
			})

		It("Should count only the channels that it gets, and each one once", func(
			ctx SpecContext,
		) {
			r.write(ctx, 10, 100, usageIndex, usageInt)
			Expect(r.usage(ctx, nil)).To(Equal(cesium.DiskUsage{
				Channels: map[cesium.ChannelKey]cesium.Usage{},
				Unread:   []cesium.ChannelKey{},
			}))
			u := r.usage(ctx, []cesium.ChannelKey{usageInt, usageInt})
			Expect(u.Channels).To(HaveLen(1))
			Expect(u.Channels[usageInt].Size).To(Equal(r.fileSize(usageInt)))
			Expect(u.Clocks).To(BeZero())
		})

		It("Should count a clock with no channel once, apart from the channels", func(
			ctx SpecContext,
		) {
			r.write(ctx, 10, 100, usageAlone, usageAlone2)
			clock := MustSucceed(r.db.Clocks(
				ctx,
				[]cesium.ChannelKey{usageAlone, usageAlone2},
				telem.TimeRange{},
			))[0]
			both := r.usage(ctx, []cesium.ChannelKey{usageAlone, usageAlone2})
			Expect(both.Channels).To(HaveLen(2))
			Expect(both.Clocks.Size).To(Equal(r.fileSize(clock)))
			Expect(both.Clocks.Stored).To(Equal(both.Channels[usageAlone].Stored))
			one := r.usage(ctx, []cesium.ChannelKey{usageAlone})
			Expect(one.Clocks).To(Equal(both.Clocks))
			asked := r.usage(ctx, []cesium.ChannelKey{usageAlone, clock})
			Expect(asked.Clocks).To(BeZero())
			Expect(asked.Channels[clock]).To(Equal(both.Clocks))
		})

		It("Should split the size among time ranges, and count an overlap once in a "+
			"channel", func(ctx SpecContext) {
			r.write(ctx, 0, 1_000, usageIndex, usageInt, usageString)
			whole := r.usage(ctx, all)
			u := r.usage(
				ctx,
				all,
				secondsRange(0, 250),
				secondsRange(250, 1_000),
				secondsRange(200, 300),
				secondsRange(2_000, 3_000),
				telem.TimeRange{},
			)
			Expect(u.Channels).To(Equal(whole.Channels))
			Expect(u.TimeRanges).To(HaveLen(5))
			Expect(u.TimeRanges[0] + u.TimeRanges[1]).To(Equal(r.fileSize()))
			Expect(u.TimeRanges[0]).To(BeNumerically("~", 250*24, 24))
			Expect(u.TimeRanges[2]).To(BeNumerically("~", 100*24, 24))
			Expect(u.TimeRanges[3:]).To(HaveEach(BeZero()))
			part := r.usage(ctx, all, secondsRange(200, 300), secondsRange(250, 400))
			Expect(part.Channels[usageInt].Size).To(BeNumerically("~", 200*8, 8))
			Expect(part.Channels[usageInt].Stored).
				To(Equal(whole.Channels[usageInt].Stored))
		})

		It("Should count the deleted samples that a file still holds", func(
			ctx SpecContext,
		) {
			// A rewrite takes a file only when a fifth of it is free.
			r.write(ctx, 0, 10*blockSamples, usageIndex, usageInt)
			file := r.fileSize(usageInt)
			r.delete(ctx, 0, blockSamples, usageInt)
			for _, trs := range [][]telem.TimeRange{
				nil, {secondsRange(0, 20*blockSamples)},
			} {
				u := r.usage(ctx, []cesium.ChannelKey{usageInt}, trs...)
				got := u.Channels[usageInt]
				Expect(got.Deleted).To(BeNumerically("~", file/10, 16))
				Expect(got.Size + got.Deleted).To(Equal(file))
				Expect(got.Stored.Start).
					To(Equal(telem.TimeStamp(blockSamples) * telem.SecondTS))
			}
			r.delete(ctx, 0, 20*blockSamples, usageInt)
			Eventually(func() telem.Size { return r.fileSize(usageInt) }).
				Should(BeZero())
			Expect(r.usage(ctx, []cesium.ChannelKey{usageInt}).Channels).
				To(HaveKeyWithValue(usageInt, cesium.Usage{}))
		})

		It("Should count the packed file of a regular clock", func(ctx SpecContext) {
			r.write(ctx, 0, 4*blockSamples, usageIndex, usageInt)
			r.write(ctx, farAhead, 1, usageIndex)
			raw := telem.Size(8 * 4 * blockSamples)
			Eventually(func() telem.Size { return r.fileSize(usageIndex) }).
				Should(BeNumerically("<", raw/2))
			keys := []cesium.ChannelKey{usageIndex}
			Expect(r.usage(ctx, keys).Channels[usageIndex].Size).
				To(Equal(r.fileSize(usageIndex)))
			r.delete(ctx, 0, blockSamples, usageIndex, usageInt)
			got := r.usage(ctx, keys).Channels[usageIndex]
			Expect(got.Size).To(Equal(r.fileSize(usageIndex)))
			Expect(got.Deleted).To(BeZero())
		})

		It("Should count the samples that an open writer committed", func(
			ctx SpecContext,
		) {
			w := r.open(ctx, 0, usageIndex, usageInt)
			r.commit(ctx, w, 0, 100, usageIndex, usageInt)
			Expect(r.usage(ctx, []cesium.ChannelKey{usageInt}).Channels[usageInt].Size).
				To(Equal(telem.Size(800)))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should count each old data file once", func(ctx SpecContext) {
			fs := xfs.NewMem()
			writeOldFile(fs, 100, 50)
			r = createUsageRoot(ctx, fs)
			keys := []cesium.ChannelKey{usageIndex}
			Expect(r.usage(ctx, keys).Channels[usageIndex]).To(Equal(cesium.Usage{
				Size: 1_200,
				Stored: telem.TimeRange{
					Start: telem.SecondTS, End: 1_150*telem.SecondTS + 1,
				},
			}))
			r.delete(ctx, 0, 500, usageIndex)
			Expect(r.usage(ctx, keys).Channels[usageIndex]).To(Equal(cesium.Usage{
				Size:    400,
				Deleted: 800,
				Stored: telem.TimeRange{
					Start: 1_101 * telem.SecondTS, End: 1_150*telem.SecondTS + 1,
				},
			}))
		})

		It("Should return for many channels what it returns for each of them", func(
			ctx SpecContext,
		) {
			r.write(ctx, 0, 1_000, usageIndex, usageInt, usageString, usageVideo)
			r.write(ctx, 0, 500, usageAlone, usageAlone2)
			r.delete(ctx, 100, 200, usageInt, usageAlone)
			many := append([]cesium.ChannelKey(nil), all...)
			for key := range cesium.ChannelKey(100) {
				many = append(many, 1_000+key)
			}
			tr := secondsRange(50, 600)
			u := r.usage(ctx, many, tr)
			Expect(u.Channels).To(HaveLen(len(many)))
			var in telem.Size
			for _, key := range all {
				one := r.usage(ctx, []cesium.ChannelKey{key}, tr)
				Expect(u.Channels[key]).To(Equal(one.Channels[key]))
				in += one.Channels[key].Size
			}
			Expect(u.TimeRanges).To(Equal([]telem.Size{in + u.Clocks.Size}))
			whole := r.usage(ctx, many)
			Expect(total(whole)).To(Equal(r.fileSize()))
		})

		It("Should give a folder that Open skipped the size of its files, and no "+
			"size in a time range", func(ctx SpecContext) {
			fs := xfs.NewMem()
			bad := MustSucceed(fs.Sub("999999"))
			Expect(xfs.WriteFile(bad, "meta.json", nil)).To(Succeed())
			Expect(xfs.WriteFile(bad, "1.domain", make([]byte, 100))).To(Succeed())
			r = createUsageRoot(ctx, fs)
			keys := []cesium.ChannelKey{999999}
			Expect(r.usage(ctx, keys)).To(Equal(cesium.DiskUsage{
				Channels: map[cesium.ChannelKey]cesium.Usage{999999: {Size: 100}},
				Unread:   []cesium.ChannelKey{},
			}))
			Expect(r.usage(ctx, keys, secondsRange(0, 10))).To(Equal(cesium.DiskUsage{
				Channels:   map[cesium.ChannelKey]cesium.Usage{999999: {}},
				TimeRanges: []telem.Size{0},
				Unread:     keys,
			}))
		})

		It("Should read the records of a part, and name the channels of one that it "+
			"cannot read", func(ctx SpecContext) {
			p := createPartRoot(ctx)
			p.reopen(ctx)
			keys := []cesium.ChannelKey{1, 2, 3, 4}
			many := append([]cesium.ChannelKey(nil), keys...)
			for key := range cesium.ChannelKey(100) {
				many = append(many, 1_000+key)
			}
			want := MustSucceed(p.db.DiskUsage(ctx, keys))
			Expect(want.Channels[2].Size).To(Equal(telem.Size(24)))
			Expect(want.Channels[3].Size).To(Equal(telem.Size(8)))
			Expect(want.Unread).To(BeEmpty())
			p.reopen(ctx)
			p.fail(".part")
			for _, asked := range [][]cesium.ChannelKey{keys, many} {
				got := MustSucceed(p.db.DiskUsage(ctx, asked))
				Expect(got.Unread).To(Equal([]cesium.ChannelKey{1, 2, 3}))
			}
			Expect(p.failures()).To(HaveEach(MatchError(cesium.ErrPartReadFailed)))
			p.fail("")
			Expect(MustSucceed(p.db.DiskUsage(ctx, many)).Channels[2]).
				To(Equal(want.Channels[2]))
		})

		It("Should scan whole parts for one call at a time", func(ctx SpecContext) {
			p := createPartRoot(ctx)
			p.close(ctx)
			disk := fstestutil.Intercept(p.FS)
			p.FS = disk
			p.open(ctx)
			many := make([]cesium.ChannelKey, 100)
			for i := range many {
				many[i] = cesium.ChannelKey(i + 1)
			}
			gate := disk.Hold(nth(1, at(".part", fstestutil.OpReadAt)))
			first := make(chan error, 1)
			go func() {
				_, err := p.db.DiskUsage(ctx, many)
				first <- err
			}()
			Eventually(gate.Held).Should(BeClosed())
			short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			Expect(p.db.DiskUsage(short, many)).Error().
				To(MatchError(context.DeadlineExceeded))
			gate.Release()
			Eventually(first).Should(Receive(BeNil()))
			Expect(p.db.DiskUsage(ctx, many)).To(HaveField("Unread", BeEmpty()))
		})

		It("Should name a channel whose clock is in a part that it cannot read", func(
			ctx SpecContext,
		) {
			var (
				disk  = &unreadFS{FS: xfs.NewMem()}
				start = time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
				clock = timetestutil.NewClock(start)
			)
			watch, head := watchHeads()
			r = createUsageRoot(
				ctx,
				disk,
				watch,
				cesium.WithClock(clock),
				cesium.WithPartSize(telem.Byte),
				cesium.WithChunkSize(1),
			)
			// The part holds samples of the clock that only the first channel uses.
			r.write(ctx, 0, 10, usageAlone)
			r.write(ctx, farAhead, 10, usageAlone)
			switchTwice(clock, head)
			r.write(ctx, 2*farAhead, 10, usageAlone, usageAlone2)
			disk.fail(".part")
			asked := []cesium.ChannelKey{usageAlone2}
			Expect(r.usage(ctx, asked).Unread).To(Equal(asked))
			Expect(r.errs.sent()).To(ContainElement(
				MatchError(cesium.ErrPartReadFailed),
			))
			disk.fail("")
			u := r.usage(ctx, asked)
			Expect(u.Unread).To(BeEmpty())
			Expect(u.Clocks.Size).To(Equal(telem.Size(240)))
		})

		It("Should return an error for a time range that starts after its end, an "+
			"ended context, and a closed DB", func(ctx SpecContext) {
			keys := []cesium.ChannelKey{usageInt}
			Expect(
				r.db.DiskUsage(ctx, keys, telem.TimeRange{Start: 2, End: 1}),
			).Error().
				To(MatchError(validate.ErrValidation))
			ended, cancel := context.WithCancel(ctx)
			cancel()
			Expect(r.db.DiskUsage(ended, keys)).Error().
				To(MatchError(context.Canceled))
			r.close(ctx)
			Expect(r.db.DiskUsage(ctx, keys)).Error().To(MatchError(cesium.ErrDBClosed))
		})
	})

	Describe("DeletableUsage", func() {
		deletable := func(
			ctx SpecContext,
			keys []cesium.ChannelKey,
			timeRanges ...telem.TimeRange,
		) cesium.DiskUsage {
			GinkgoHelper()
			clocks := MustSucceed(r.db.Clocks(ctx, keys, telem.TimeRangeMax))
			return MustSucceed(r.db.DeletableUsage(ctx, keys, clocks, timeRanges...))
		}

		It("Should count the stamps that no other channel uses, and change only the "+
			"sizes in time ranges", func(ctx SpecContext) {
			trs := []telem.TimeRange{secondsRange(0, 10), secondsRange(0, 5)}
			one := []cesium.ChannelKey{usageAlone}
			both := []cesium.ChannelKey{usageAlone2, usageAlone}
			r.write(ctx, 0, 10, both...)
			want := r.usage(ctx, one, trs...)
			Expect(want.TimeRanges).To(Equal([]telem.Size{160, 80}))
			want.TimeRanges = []telem.Size{80, 40}
			Expect(deletable(ctx, one, trs...)).To(Equal(want))
			Expect(deletable(ctx, both, trs...)).To(Equal(r.usage(ctx, both, trs...)))
			r.delete(ctx, 0, 5, usageAlone2)
			Expect(deletable(ctx, one, trs...).TimeRanges).
				To(Equal([]telem.Size{120, 80}))
		})

		It("Should return the usage of all time with no time range", func(
			ctx SpecContext,
		) {
			r.write(ctx, 0, 10, usageAlone)
			keys := []cesium.ChannelKey{usageAlone}
			Expect(deletable(ctx, keys)).To(Equal(r.usage(ctx, keys)))
		})

		It("Should name a channel whose folder Open skipped, and measure the others",
			func(ctx SpecContext) {
				fs := xfs.NewMem()
				bad := MustSucceed(fs.Sub("999999"))
				Expect(xfs.WriteFile(bad, "meta.json", nil)).To(Succeed())
				r = createUsageRoot(ctx, fs)
				r.write(ctx, 0, 10, usageAlone)
				u := deletable(
					ctx,
					[]cesium.ChannelKey{999999, usageAlone},
					secondsRange(0, 10),
				)
				Expect(u.Unread).To(Equal([]cesium.ChannelKey{999999}))
				Expect(u.TimeRanges).To(Equal([]telem.Size{160}))
			})

		It("Should name the channels of a part that it cannot read, and measure the "+
			"others", func(ctx SpecContext) {
			p := createPartRoot(ctx)
			p.reopen(ctx)
			p.fail(".part")
			keys := []cesium.ChannelKey{2, 4}
			u := MustSucceed(
				p.db.DeletableUsage(ctx, keys, nil, telem.TimeRangeMax),
			)
			Expect(u.Unread).To(Equal([]cesium.ChannelKey{2}))
			Expect(u.TimeRanges).To(Equal([]telem.Size{0}))
			p.fail("")
			Expect(MustSucceed(
				p.db.DeletableUsage(ctx, keys, nil, telem.TimeRangeMax),
			).TimeRanges).To(Equal([]telem.Size{24}))
		})

		It("Should leave out the stamps, and name their channels, when it cannot read "+
			"the samples of another channel", func(ctx SpecContext) {
			var (
				disk  = &unreadFS{FS: xfs.NewMem()}
				start = time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
				clock = timetestutil.NewClock(start)
			)
			watch, head := watchHeads()
			r = createUsageRoot(
				ctx,
				disk,
				watch,
				cesium.WithClock(clock),
				cesium.WithPartSize(telem.Byte),
				cesium.WithChunkSize(1),
			)
			// The part holds samples only of channels that are not asked for.
			r.write(ctx, 0, 10, usageIndex, usageInt)
			r.write(ctx, farAhead, 10, usageIndex, usageInt)
			switchTwice(clock, head)
			r.write(ctx, 2*farAhead, 10, usageAlone)
			disk.fail(".part")
			asked := []cesium.ChannelKey{usageAlone, usageVideo}
			Expect(r.usage(ctx, asked, telem.TimeRangeMax).Unread).To(BeEmpty())
			u := deletable(ctx, asked, telem.TimeRangeMax)
			Expect(u.Unread).To(Equal([]cesium.ChannelKey{usageAlone}))
			Expect(u.TimeRanges).To(Equal([]telem.Size{80}))
			disk.fail("")
			u = deletable(ctx, asked, telem.TimeRangeMax)
			Expect(u.Unread).To(BeEmpty())
			Expect(u.TimeRanges).To(Equal([]telem.Size{160}))
		})

		It("Should return no sizes when ctx ends after it read the usage", func(
			ctx SpecContext,
		) {
			var (
				disk  = fstestutil.Intercept(xfs.NewMem())
				start = time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
				clock = timetestutil.NewClock(start)
			)
			watch, head := watchHeads()
			r = createUsageRoot(
				ctx,
				disk,
				watch,
				cesium.WithClock(clock),
				cesium.WithPartSize(telem.Byte),
				cesium.WithChunkSize(1),
			)
			r.write(ctx, 0, 10, usageIndex, usageInt)
			r.write(ctx, farAhead, 10, usageIndex, usageInt)
			switchTwice(clock, head)
			r.write(ctx, 2*farAhead, 10, usageAlone)
			clocks := MustSucceed(r.db.Clocks(
				ctx, []cesium.ChannelKey{usageAlone}, telem.TimeRangeMax,
			))
			Expect(clocks).To(HaveLen(1))
			// The usage of many channels scans whole parts, which does not stop when
			// ctx ends. The count after it reads the few stored channels one at a time.
			asked := make([]cesium.ChannelKey, 100)
			for i := range asked {
				asked[i] = 1_000 + cesium.ChannelKey(i)
			}
			asked[0], asked[1] = usageIndex, usageInt
			ended, cancel := context.WithCancel(ctx)
			defer cancel()
			disk.Add(
				at(".part", fstestutil.OpReadAt),
				func(_ *fstestutil.Call, next func() error) error {
					cancel()
					return next()
				},
			)
			Expect(r.db.DiskUsage(ended, asked, telem.TimeRangeMax)).
				To(HaveField("TimeRanges", HaveLen(1)))
			ended, cancel = context.WithCancel(ctx)
			defer cancel()
			Expect(r.db.DeletableUsage(
				ended, asked, clocks, telem.TimeRangeMax,
			)).Error().To(MatchError(context.Canceled))
		})

		It("Should return the errors of DiskUsage", func(ctx SpecContext) {
			keys := []cesium.ChannelKey{usageInt}
			Expect(r.db.DeletableUsage(
				ctx, keys, nil, telem.TimeRange{Start: 2, End: 1},
			)).Error().To(MatchError(validate.ErrValidation))
			r.close(ctx)
			Expect(r.db.DeletableUsage(ctx, keys, nil, telem.TimeRangeMax)).Error().
				To(MatchError(cesium.ErrDBClosed))
		})
	})

	Describe("DiskSize", func() {
		It("Should return the size of the files of all channels", func(
			ctx SpecContext,
		) {
			Expect(r.db.DiskSize(ctx)).To(BeZero())
			r.write(ctx, 0, 1_000, usageIndex, usageInt)
			r.write(ctx, 0, 1_000, usageAlone)
			Expect(r.db.DiskSize(ctx)).To(Equal(r.fileSize()))
			other := MustSucceed(r.fs.Sub("other"))
			Expect(xfs.WriteFile(other, "1.seg", make([]byte, 100))).To(Succeed())
			// A file is no directory of a channel, also with a key as its name.
			Expect(xfs.WriteFile(r.fs, "77", make([]byte, 100))).To(Succeed())
			Expect(r.db.DiskSize(ctx)).To(Equal(r.fileSize()))
		})

		It("Should return an error for an ended context and a closed DB", func(
			ctx SpecContext,
		) {
			r.write(ctx, 0, 10, usageIndex)
			ended, cancel := context.WithCancel(ctx)
			cancel()
			Expect(r.db.DiskSize(ended)).Error().To(MatchError(context.Canceled))
			r.close(ctx)
			Expect(r.db.DiskSize(ctx)).Error().To(MatchError(cesium.ErrDBClosed))
		})
	})
})
