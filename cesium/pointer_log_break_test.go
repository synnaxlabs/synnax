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
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var errBrkSync = errors.New("segment sync failed")

// brkSegFS fails the Sync of every segment file while fail is set.
type brkSegFS struct {
	xfs.FS
	fail *atomic.Bool
}

func (f brkSegFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".seg") {
		return file, err
	}
	return brkSegFile{File: file, fail: f.fail}, nil
}

func (f brkSegFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return brkSegFS{FS: sub, fail: f.fail}, nil
}

type brkSegFile struct {
	xfs.File
	fail *atomic.Bool
}

func (f brkSegFile) Sync() error {
	if f.fail.Load() {
		return errBrkSync
	}
	return f.File.Sync()
}

// brkSuffixFS fails the Sync of every file whose name ends with suffix, and every
// SyncDir of a directory other than the root, while the matching flag is set.
type brkSuffixFS struct {
	xfs.FS
	suffix  string
	fail    *atomic.Bool
	dirFail *atomic.Bool
	root    bool
}

func (f brkSuffixFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, f.suffix) {
		return file, err
	}
	return brkSegFile{File: file, fail: f.fail}, nil
}

func (f brkSuffixFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return brkSuffixFS{
		FS:      sub,
		suffix:  f.suffix,
		fail:    f.fail,
		dirFail: f.dirFail,
		root:    f.root && (name == "" || name == "."),
	}, nil
}

func (f brkSuffixFS) SyncDir(name string) error {
	if f.dirFail.Load() && (!f.root || (name != "" && name != ".")) {
		return errBrkSync
	}
	return f.FS.SyncDir(name)
}

var _ = Describe("Pointer log storage fault breaker", func() {
	var (
		fail, dirFail atomic.Bool
		db            *cesium.DB
		// done closes once Run returns, and runErr then holds its error. stop ends Run.
		done      chan struct{}
		runErr    error
		stop      context.CancelFunc
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
		types     map[cesium.ChannelKey]telem.DataType
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { db, stop, done = nil, nil, nil }) })
	start := func(ctx context.Context, suffix string) {
		GinkgoHelper()
		fail.Store(false)
		dirFail.Store(false)
		fs := brkSuffixFS{
			FS:      xfs.NewMem(),
			suffix:  suffix,
			fail:    &fail,
			dirFail: &dirFail,
			root:    true,
		}
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		))
		runCtx, cancel := context.WithCancel(context.Background())
		stop = cancel
		done = make(chan struct{})
		go func() {
			runErr = db.Run(runCtx)
			close(done)
		}()
		DeferCleanup(func(ctx SpecContext) {
			cancel()
			Eventually(done).Should(BeClosed())
			// Close returns the failure that ended Run, if any.
			Expect(db.Close(ctx)).To(Or(Succeed(), MatchError(errBrkSync)))
		})
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		types = testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
	}
	// syncOnce writes, commits, and syncs one sample at the second at, and returns the
	// first error.
	syncOnce := func(ctx context.Context, at telem.TimeStamp) (err error) {
		GinkgoHelper()
		w, err := db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    at * telem.SecondTS,
			Types:    types,
		})
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, w.Close(ctx)) }()
		if _, _, err = w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(at),
			telem.NewSeriesV(int64(at)),
		}), nil); err != nil {
			return err
		}
		if _, _, err = w.Commit(ctx, nil); err != nil {
			return err
		}
		return w.Sync(ctx)
	}

	It("Should keep DB.Run after a failed sync of the log, fail each later Sync until "+
		"a restart, and return the failure from Run as it stops", func(
		ctx SpecContext,
	) {
		start(ctx, ".log")
		fail.Store(true)
		Expect(syncOnce(ctx, 10)).To(MatchError(errBrkSync))
		Consistently(done).WithTimeout(200 * time.Millisecond).ShouldNot(BeClosed())
		fail.Store(false)
		Expect(syncOnce(ctx, 20)).To(SatisfyAll(
			MatchError(log.ErrSyncFailed),
			MatchError(errBrkSync),
		))
		Consistently(done).WithTimeout(200 * time.Millisecond).ShouldNot(BeClosed())
		stop()
		Eventually(done).Should(BeClosed())
		Expect(runErr).To(MatchError(errBrkSync))
	})

	It("Should keep DB.Run after a failed sync of a new segment's directory, write "+
		"the next sample, and end Run with no error", func(ctx SpecContext) {
		start(ctx, ".log")
		dirFail.Store(true)
		Expect(syncOnce(ctx, 10)).To(MatchError(errBrkSync))
		Consistently(done).WithTimeout(200 * time.Millisecond).ShouldNot(BeClosed())
		dirFail.Store(false)
		Expect(syncOnce(ctx, 20)).To(Succeed())
		stop()
		Eventually(done).Should(BeClosed())
		Expect(runErr).ToNot(HaveOccurred())
	})
})

var _ = Describe("Pointer log breaker", func() {
	// logSize is the smallest log file at the smallest delete reserve, so that a few
	// hundred commits switch logs.
	logSize := log.MinFileSizeAt(log.MinDeleteReserve)
	// commitsOver returns a number of commits of an index and 100 Uint8 channels whose
	// log records hold more than size bytes. Each such commit logs a 16-byte slot per
	// channel, so more than 1,500 bytes.
	commitsOver := func(size int64) int { return int(size/1_500) + 1 }
	var (
		fail      atomic.Bool
		fs        xfs.FS
		db        *cesium.DB
		closeDB   func()
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
		types     map[cesium.ChannelKey]telem.DataType
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { fs, db, closeDB = nil, nil, nil }) })
	// open opens and runs a DB on fs. closeDB stops it once, checks that Run returned
	// no error, and closes it. The cleanup of the spec calls it for a DB still open.
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithLogDeleteReserve(log.MinDeleteReserve),
			cesium.WithLogFileSize(telem.Size(logSize)),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		))
		opened, run, closed := db, GoRun(GinkgoT().Context(), db.Run), false
		stopAndClose := func() {
			GinkgoHelper()
			if closed {
				return
			}
			closed = true
			Expect(run()).To(Succeed())
			Expect(opened.Close(ctx)).To(Succeed())
		}
		closeDB = stopAndClose
		DeferCleanup(stopAndClose)
	}
	// newestLog returns the generation of the newest log file in fs.
	newestLog := func() uint64 {
		GinkgoHelper()
		var newest uint64
		for _, info := range MustSucceed(fs.List("")) {
			name, ok := strings.CutSuffix(info.Name(), ".log")
			if !ok {
				continue
			}
			newest = max(newest, MustSucceed(strconv.ParseUint(name, 16, 64)))
		}
		return newest
	}
	BeforeEach(func(ctx SpecContext) {
		fail.Store(false)
		fs = brkSegFS{FS: xfs.NewMem(), fail: &fail}
		open(ctx)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		types = testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
	})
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
	read := func(ctx context.Context) telem.MultiSeries {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
	}
	write := func(ctx context.Context, w *cesium.Writer, s ...telem.TimeStamp) {
		GinkgoHelper()
		MustSucceed2(w.Write(ctx, frame(s...), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}

	Describe("A clock write whose segment sync fails", func() {
		It("Should keep the first commit of a writer out of the state after a reopen",
			func(ctx SpecContext) {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    10 * telem.SecondTS,
					Types:    types,
				}))
				write(ctx, w, 10, 11)
				fail.Store(true)
				Expect(w.Sync(ctx)).To(MatchError(errBrkSync))
				fail.Store(false)
				Expect(w.Close(ctx)).To(MatchError(errBrkSync))
				Expect(read(ctx).Series).To(BeEmpty())
				closeDB()
				open(ctx)
				Expect(read(ctx).Series).To(BeEmpty())
			})

		It("Should let the database go on and reopen after a later commit fails",
			func(ctx SpecContext) {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    10 * telem.SecondTS,
					Types:    types,
				}))
				write(ctx, w, 10, 11)
				Expect(w.Sync(ctx)).To(Succeed())
				write(ctx, w, 12)
				fail.Store(true)
				Expect(w.Sync(ctx)).To(MatchError(errBrkSync))
				fail.Store(false)
				Expect(w.Close(ctx)).To(MatchError(errBrkSync))
				next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    20 * telem.SecondTS,
					Types:    types,
				}))
				write(ctx, next, 20)
				Expect(next.Close(ctx)).To(Succeed())
				closeDB()
				open(ctx)
				values := read(ctx)
				Expect(values.Series).To(HaveLen(2))
				Expect(values.Series[0]).To(MatchSeriesDataV[int64](10, 11))
				Expect(values.Series[1]).To(MatchSeriesDataV[int64](20))
			})

		It("Should reopen after a later commit of a writer fails its segment sync",
			func(ctx SpecContext) {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    10 * telem.SecondTS,
					Types:    types,
				}))
				write(ctx, w, 10, 11)
				Expect(w.Sync(ctx)).To(Succeed())
				write(ctx, w, 12)
				fail.Store(true)
				Expect(w.Sync(ctx)).To(MatchError(errBrkSync))
				fail.Store(false)
				Expect(w.Close(ctx)).To(MatchError(errBrkSync))
				closeDB()
				open(ctx)
				Expect(read(ctx).Series[0]).To(MatchSeriesDataV[int64](10, 11))
			})
	})

	Describe("Delete", func() {
		It("Should delete an index and its data channel in one call, remove the files "+
			"of both, and reopen without them", func(ctx SpecContext) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
				Types:    types,
			}))
			write(ctx, w, 10, 11)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(db.Delete([]cesium.ChannelKey{idx, data})).To(Succeed())
			Expect(db.Keys()).ToNot(ContainElement(SatisfyAll(
				HaveField("Key", idx),
				HaveField("Deleted", false),
			)))
			// The index waits for its data channel, so one pass that skips it at first
			// leaves its files.
			Eventually(db.Keys).Should(BeEmpty())
			closeDB()
			open(ctx)
			for _, key := range keys {
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
				Expect(fr.Get(key).Series).To(BeEmpty(), "key %d", key)
			}
			Expect(db.Keys()).To(BeEmpty())
		})
	})

	Describe("A writer that stores nothing", func() {
		It("Should stamp its series with an alignment number of unstored data",
			func(ctx SpecContext) {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    10 * telem.SecondTS,
					Unstored: true,
					Types:    types,
				}))
				written, _ := MustSucceed2(w.Write(ctx, frame(10, 11), nil))
				Expect(written.Get(data).Series[0].Alignment.DomainIndex()).To(
					BeNumerically(">=", telem.LeadingDomain),
				)
				Expect(w.Close(ctx)).To(Succeed())
			})
	})

	// createWide creates 100 data channels on idx. It returns their keys after idx, and
	// series of one sample for each data channel, with room for the stamps first.
	createWide := func() ([]cesium.ChannelKey, []telem.Series) {
		GinkgoHelper()
		wide := make([]cesium.ChannelKey, 0, 101)
		wide = append(wide, idx)
		for range 100 {
			k := GenerateChannelKey()
			types[k] = telem.Uint8T
			wide = append(wide, k)
		}
		series := make([]telem.Series, len(wide))
		for i := range 100 {
			series[i+1] = telem.NewSeriesV[uint8](1)
		}
		return wide, series
	}

	// expectKept expects idx to hold the stamps of second 1 and of each second from first
	// to last, and the first data channel of wide to hold a sample for each. The failed
	// Sync of the writer before first takes back all but its first commit.
	expectKept := func(
		ctx context.Context,
		wide []cesium.ChannelKey,
		first, last telem.TimeStamp,
	) {
		GinkgoHelper()
		want := []telem.TimeStamp{1 * telem.SecondTS}
		for s := first; s <= last; s++ {
			want = append(want, s*telem.SecondTS)
		}
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, wide[1]))
		got := make([]telem.TimeStamp, 0, len(want))
		for _, s := range fr.Get(idx).Series {
			got = append(got, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(got).To(Equal(want))
		Expect(fr.Get(wide[1]).Len()).To(Equal(int64(len(want))))
	}

	Describe("A writer with many commits before a Sync", func() {
		It("Should sync its commits on a log with room", func(ctx SpecContext) {
			wide, series := createWide()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: wide,
				Clock:    idx,
				Start:    1 * telem.SecondTS,
				Types:    types,
			}))
			for i := range commitsOver(2 * logSize) {
				series[0] = telem.NewSeries([]telem.TimeStamp{
					telem.TimeStamp(i+1) * telem.SecondTS,
				})
				MustSucceed2(w.Write(ctx, telem.MultiFrame(wide, series), nil))
				MustSucceed2(w.Commit(ctx, nil))
			}
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should switch logs and reopen after a writer whose last Sync failed",
			func(ctx SpecContext) {
				wide, series := createWide()
				second := telem.TimeStamp(0)
				commits := func(w *cesium.Writer, n int) {
					GinkgoHelper()
					for range n {
						second++
						series[0] = telem.NewSeries([]telem.TimeStamp{
							second * telem.SecondTS,
						})
						MustSucceed2(w.Write(ctx, telem.MultiFrame(wide, series), nil))
						MustSucceed2(w.Commit(ctx, nil))
					}
				}
				failed := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: wide,
					Clock:    idx,
					Start:    1 * telem.SecondTS,
					Types:    types,
				}))
				commits(failed, 1)
				Expect(failed.Sync(ctx)).To(Succeed())
				commits(failed, commitsOver(2*logSize))
				fail.Store(true)
				Expect(failed.Sync(ctx)).To(MatchError(errBrkSync))
				fail.Store(false)
				Expect(failed.Close(ctx)).To(MatchError(errBrkSync))
				before, from := newestLog(), second+1
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: wide,
					Clock:    idx,
					Start:    from * telem.SecondTS,
					Types:    types,
				}))
				for range Sweep(2, 5) {
					commits(w, commitsOver(int64(Sweep(1, 2))*logSize))
					Expect(w.Sync(ctx)).To(Succeed())
				}
				Expect(w.Close(ctx)).To(Succeed())
				Expect(newestLog()).To(BeNumerically(">", before))
				closeDB()
				open(ctx)
				expectKept(ctx, wide, from, second)
			})

		It("Should reopen after a switch that follows a writer whose last Sync failed",
			func(ctx SpecContext) {
				wide, series := createWide()
				second := telem.TimeStamp(0)
				commits := func(w *cesium.Writer, n int) error {
					for range n {
						second++
						series[0] = telem.NewSeries([]telem.TimeStamp{
							second * telem.SecondTS,
						})
						if _, _, err := w.Write(
							ctx,
							telem.MultiFrame(wide, series),
							nil,
						); err != nil {
							return err
						}
						if _, _, err := w.Commit(ctx, nil); err != nil {
							return err
						}
					}
					return w.Sync(ctx)
				}
				failed := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: wide,
					Clock:    idx,
					Start:    1 * telem.SecondTS,
					Types:    types,
				}))
				Expect(commits(failed, 1)).To(Succeed())
				fail.Store(true)
				Expect(commits(failed, commitsOver(2*logSize))).
					To(MatchError(errBrkSync))
				fail.Store(false)
				Expect(failed.Close(ctx)).To(MatchError(errBrkSync))
				before, from := newestLog(), second+1
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: wide,
					Clock:    idx,
					Start:    from * telem.SecondTS,
					Types:    types,
				}))
				for range Sweep(2, 5) {
					Expect(commits(w, commitsOver(int64(Sweep(1, 2))*logSize))).
						To(Succeed())
				}
				Expect(w.Close(ctx)).To(Succeed())
				Expect(newestLog()).To(BeNumerically(">", before))
				closeDB()
				open(ctx)
				expectKept(ctx, wide, from, second)
			})
	})
})
