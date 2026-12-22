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
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var errTakeBackSync = errors.New("sync failed for the take back check")

// takeBackFS fails each Sync of a file whose name ends with suffix while failing holds,
// and skips the Sync of the file to the disk while it does not. No spec here stops the
// machine, so a sync to the disk only costs time.
type takeBackFS struct {
	xfs.FS
	suffix  string
	failing *atomic.Bool
}

func (f takeBackFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, f.suffix) {
		return file, err
	}
	return takeBackFile{File: file, failing: f.failing}, nil
}

func (f takeBackFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return takeBackFS{FS: sub, suffix: f.suffix, failing: f.failing}, nil
}

type takeBackFile struct {
	xfs.File
	failing *atomic.Bool
}

func (f takeBackFile) Sync() error {
	if f.failing.Load() {
		return errTakeBackSync
	}
	return nil
}

// syncHoldFS holds the first failed Sync of a file until resume closes, and closes
// failed once it holds it.
type syncHoldFS struct {
	xfs.FS
	once           *sync.Once
	failed, resume chan struct{}
}

func (f syncHoldFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return syncHoldFile{File: file, fs: f}, nil
}

func (f syncHoldFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return syncHoldFS{FS: sub, once: f.once, failed: f.failed, resume: f.resume}, nil
}

type syncHoldFile struct {
	xfs.File
	fs syncHoldFS
}

func (f syncHoldFile) Sync() error {
	err := f.File.Sync()
	if err != nil {
		f.fs.once.Do(func() {
			close(f.fs.failed)
			<-f.fs.resume
		})
	}
	return err
}

var _ = Describe("Check: a writer that takes back samples after a failed sync", func() {
	var (
		failing   *atomic.Bool
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
		dataTypes map[cesium.ChannelKey]telem.DataType
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { db, stop, failing = nil, nil, nil }) })
	// open opens db on fs with opts. stopped matches the errors of Run and Close, which
	// succeed when it is empty.
	open := func(
		ctx context.Context,
		fs xfs.FS,
		opts []cesium.Option,
		stopped ...types.GomegaMatcher,
	) {
		GinkgoHelper()
		d := MustSucceed(cesium.Open(ctx, "", append([]cesium.Option{
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		}, opts...)...))
		closed := Succeed()
		if len(stopped) > 0 {
			closed = SatisfyAll(stopped...)
		}
		DeferCleanup(func(ctx SpecContext) { Expect(d.Close(ctx)).To(closed) })
		db, stop = d, StartRun(d.Run, stopped...)
	}
	create := func(dt telem.DataType) {
		GinkgoHelper()
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		dataTypes = testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: dt},
		)
	}
	BeforeEach(func() { failing = &atomic.Bool{} })

	Describe("History", func() {
		// frame holds the samples at seconds, each with its second as its value.
		frame := func(seconds ...telem.TimeStamp) cesium.Frame {
			values := make([]int64, len(seconds))
			for i, s := range seconds {
				values[i] = int64(s)
			}
			return telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeries(values),
			})
		}
		values := func(ctx context.Context) []int64 {
			GinkgoHelper()
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			vs := make([]int64, 0, fr.Get(data).Len())
			for _, s := range fr.Get(data).Series {
				vs = append(vs, s.Unmarshal[int64]()...)
			}
			return vs
		}

		DescribeTable("Should send a history change of each key for the samples that "+
			"it takes back from the view of readers",
			func(ctx SpecContext, suffix string, stopped ...types.GomegaMatcher) {
				fs := takeBackFS{FS: xfs.NewMem(), suffix: suffix, failing: failing}
				open(ctx, fs, nil, stopped...)
				create(telem.Int64T)
				var (
					mu      sync.Mutex
					changes []cesium.HistoryChange
				)
				disconnect := db.OnHistoryChange(
					func(_ context.Context, c cesium.HistoryChange) {
						mu.Lock()
						defer mu.Unlock()
						changes = append(changes, c)
					},
				)
				DeferCleanup(disconnect)
				got := func() []cesium.HistoryChange {
					mu.Lock()
					defer mu.Unlock()
					return slices.Clone(changes)
				}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    10 * telem.SecondTS,
					Types:    dataTypes,
				}))
				MustSucceed2(w.Write(ctx, frame(10), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync(ctx)).To(Succeed())
				MustSucceed2(w.Write(ctx, frame(20, 21), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(values(ctx)).To(Equal([]int64{10, 20, 21}))
				Expect(got()).To(BeEmpty())
				failing.Store(true)
				Expect(w.Sync(ctx)).To(MatchError(errTakeBackSync))
				Expect(values(ctx)).To(Equal([]int64{10}))
				// Each change holds every sample that it takes back: those at 20 s and
				// 21 s.
				taken := func(key cesium.ChannelKey) types.GomegaMatcher {
					return ContainElement(Satisfy(func(c cesium.HistoryChange) bool {
						return c.Key == key &&
							c.TimeRange.Start <= 20*telem.SecondTS &&
							c.TimeRange.End > 21*telem.SecondTS
					}))
				}
				Eventually(got).Should(SatisfyAll(taken(idx), taken(data)))
				// A failed file is never synced again, and the close reports it.
				failing.Store(false)
				Expect(w.Close(ctx)).To(MatchError(errTakeBackSync))
			},
			Entry("when the sync of a segment fails", ".seg"),
			Entry("when the sync of the log fails", ".log",
				MatchError(errTakeBackSync)),
		)

		It("Should take back and report the samples of a write beside a failed sync, "+
			"refuse the writer once the sync returned, and show none of them after "+
			"the next Open", func(ctx SpecContext) {
			fs := syncHoldFS{
				FS:     takeBackFS{FS: xfs.NewMem(), suffix: ".seg", failing: failing},
				once:   &sync.Once{},
				failed: make(chan struct{}),
				resume: make(chan struct{}),
			}
			resume := sync.OnceFunc(func() { close(fs.resume) })
			DeferCleanup(resume)
			taken := make(chan error, 8)
			open(ctx, fs, []cesium.Option{cesium.WithErrorHandler(func(err error) {
				if errors.Is(err, cesium.ErrSamplesTakenBack) {
					taken <- err
				}
			})})
			create(telem.Int64T)
			var (
				mu      sync.Mutex
				changes []cesium.HistoryChange
			)
			DeferCleanup(db.OnHistoryChange(
				func(_ context.Context, c cesium.HistoryChange) {
					mu.Lock()
					defer mu.Unlock()
					changes = append(changes, c)
				},
			))
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
				Types:    dataTypes,
			}))
			MustSucceed2(w.Write(ctx, frame(10), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			MustSucceed2(w.Write(ctx, frame(20), nil))
			MustSucceed2(w.Commit(ctx, nil))
			failing.Store(true)
			synced := make(chan error, 1)
			go func() { synced <- w.Sync(ctx) }()
			Eventually(fs.failed).Should(BeClosed())
			// The write beside the failed sync may pass or fail.
			wrote := make(chan error, 1)
			go func() {
				_, _, err := w.Write(ctx, frame(30), nil)
				if err == nil {
					_, _, err = w.Commit(ctx, nil)
				}
				wrote <- err
			}()
			var besideErr error
			Eventually(wrote).Should(Receive(&besideErr))
			failing.Store(false)
			resume()
			Eventually(synced).Should(Receive(MatchError(errTakeBackSync)))
			// A later Sync and a later Write get the error of the failed sync, also
			// with the disk working again.
			Expect(w.Sync(ctx)).To(MatchError(errTakeBackSync))
			Expect(w.Write(ctx, frame(40), nil)).Error().
				To(MatchError(errTakeBackSync))
			Expect(w.Close(ctx)).To(MatchError(errTakeBackSync))
			var report error
			Eventually(taken).Should(Receive(&report))
			Expect(report).To(MatchError(errTakeBackSync))
			for _, key := range keys {
				Expect(report).To(MatchError(ContainSubstring(
					"channel <" + strconv.Itoa(int(key)) + ">",
				)))
			}
			if besideErr == nil {
				// The history change of each key covers the samples at 30 s.
				covers := func(key cesium.ChannelKey) types.GomegaMatcher {
					return ContainElement(Satisfy(func(c cesium.HistoryChange) bool {
						return c.Key == key &&
							c.TimeRange.ContainsStamp(30*telem.SecondTS)
					}))
				}
				Eventually(func() []cesium.HistoryChange {
					mu.Lock()
					defer mu.Unlock()
					return slices.Clone(changes)
				}).Should(SatisfyAll(covers(idx), covers(data)))
			}
			Expect(values(ctx)).To(Equal([]int64{10}))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			open(ctx, fs, nil)
			Expect(values(ctx)).To(Equal([]int64{10}))
		})
	})

	Describe("A segment that a commit sealed full", func() {
		// big is the size of each sample of the full segment, and per is the number of
		// samples of each write to it. The file size cap seals the segment after a few
		// writes.
		const (
			big = 4 << 10
			per = 1 << 8
		)
		capped := []cesium.Option{cesium.WithFileSizeCap(4 * telem.Megabyte)}
		durable := []string{"a1", "a2", "a3"}
		// stamp is the stamp of sample i of the full segment, one millisecond apart
		// from 100 s.
		stamp := func(i int) telem.TimeStamp {
			return 100*telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
		}
		tail := strings.Repeat("b", big-8)
		// prefix is the first eight bytes of sample i of the full segment: i in digits.
		prefix := func(i int) string {
			n := strconv.Itoa(i)
			return strings.Repeat("0", 8-len(n)) + n
		}
		// values returns the samples of the full segment from i to below j.
		values := func(i, j int) []string {
			vs := make([]string, 0, j-i)
			for k := i; k < j; k++ {
				vs = append(vs, prefix(k)+tail)
			}
			return vs
		}
		read := func(ctx context.Context, tr telem.TimeRange) []string {
			GinkgoHelper()
			fr := MustSucceed(db.Read(ctx, tr, data))
			got := make([]string, 0, fr.Get(data).Len())
			for _, s := range fr.Get(data).Series {
				for b := range s.Samples() {
					got = append(got, string(b))
				}
			}
			return got
		}
		// scan reads data from the first sample of the full segment, per samples at a
		// time, and returns the number of samples and the index of the first that is
		// not the sample of its index, or -1.
		scan := func(ctx context.Context) (int, int) {
			GinkgoHelper()
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:        stamp(0).Range(telem.TimeStampMax),
				Channels:      []cesium.ChannelKey{data},
				AutoChunkSize: per,
			}))
			n, wrong := 0, -1
			for ok := iter.SeekFirst(ctx); ok; ok = iter.Next(ctx, cesium.AutoSpan) {
				for _, s := range iter.Value().Get(data).Series {
					for b := range s.Samples() {
						if wrong < 0 && (len(b) != big ||
							string(b[:8]) != prefix(n) || string(b[8:]) != tail) {
							wrong = n
						}
						n++
					}
				}
			}
			Expect(iter.Close()).To(Succeed())
			return n, wrong
		}
		// check fails unless data holds the durable samples and the samples of the full
		// segment below sealed, and none after them.
		check := func(ctx context.Context, sealed int) {
			GinkgoHelper()
			Expect(read(ctx, telem.TimeRangeMax.Start.Range(stamp(0)))).
				To(Equal(durable))
			Expect(read(ctx, stamp(0).Range(stamp(10)))).To(Equal(values(0, 10)))
			Expect(read(ctx, stamp(sealed-5).Range(stamp(sealed+5)))).
				To(Equal(values(sealed-5, sealed)))
			n, wrong := scan(ctx)
			Expect(wrong).To(Equal(-1))
			Expect(n).To(Equal(sealed))
		}
		segments := func(fs xfs.FS) int {
			GinkgoHelper()
			n := 0
			for _, info := range MustSucceed(fs.List(strconv.Itoa(int(data)))) {
				if strings.HasSuffix(info.Name(), ".seg") {
					n++
				}
			}
			return n
		}

		It("Should keep in view only the samples that the log holds after a failed "+
			"sync that follows a full seal, and read each sample of the sealed "+
			"segment after the next Open", func(ctx SpecContext) {
			fs := takeBackFS{FS: xfs.NewMem(), suffix: ".seg", failing: failing}
			open(ctx, fs, capped)
			create(telem.StringT)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    telem.SecondTS,
				Types:    dataTypes,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeries(durable),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			stamps := make([]telem.TimeStamp, per)
			// A commit seals the segment of data once its samples pass the cap, and the
			// next write creates a new segment. sealed is the number of samples of
			// the full segment before that write. The commit that seals asks for a
			// Sync before it returns, and the Sync makes the full segment durable.
			sealed, synced := 0, 0
			for n := 0; segments(fs) < 2; n++ {
				Expect(n).To(BeNumerically("<", 32))
				sealed = n * per
				for i := range stamps {
					stamps[i] = stamp(sealed + i)
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeries(stamps),
					telem.NewSeries(values(sealed, sealed+per)),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				select {
				case <-w.SyncDue():
					Expect(w.Sync(ctx)).To(Succeed())
					synced++
				default:
				}
			}
			Expect(segments(fs)).To(Equal(2))
			Expect(synced).To(BeNumerically(">=", 1))
			Expect(read(ctx, stamp(sealed).Range(stamp(sealed+5)))).
				To(Equal(values(sealed, sealed+5)))
			failing.Store(true)
			Expect(w.Sync(ctx)).To(MatchError(errTakeBackSync))
			check(ctx, sealed)
			failing.Store(false)
			Expect(w.Close(ctx)).To(MatchError(errTakeBackSync))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			open(ctx, fs, capped)
			check(ctx, sealed)
		})
	})
})
