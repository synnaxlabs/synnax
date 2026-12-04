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
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var errTakeBackSync = errors.New("sync failed for the take back check")

// takeBackFS fails each Sync of a file whose name ends with suffix while failing holds.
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
	return f.File.Sync()
}

var _ = Describe("Check: a writer that takes back samples after a failed sync", func() {
	var (
		failing   *atomic.Bool
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
	)
	// open opens db on fs. stopped matches the errors of Run and Close, which succeed
	// when it is empty.
	open := func(ctx context.Context, fs xfs.FS, stopped ...types.GomegaMatcher) {
		GinkgoHelper()
		d := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		))
		closed := Succeed()
		if len(stopped) > 0 {
			closed = SatisfyAll(stopped...)
		}
		DeferCleanup(func() { Expect(d.Close()).To(closed) })
		db, stop = d, StartRun(d.Run, stopped...)
	}
	create := func(ctx context.Context, dt telem.DataType) {
		GinkgoHelper()
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: dt},
		)).To(Succeed())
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
				open(ctx, fs, stopped...)
				create(ctx, telem.Int64T)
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
					Start:    10 * telem.SecondTS,
				}))
				MustSucceed2(w.Write(ctx, frame(10), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync()).To(Succeed())
				MustSucceed2(w.Write(ctx, frame(20, 21), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(values(ctx)).To(Equal([]int64{10, 20, 21}))
				Expect(got()).To(BeEmpty())
				failing.Store(true)
				Expect(w.Sync()).To(MatchError(errTakeBackSync))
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
				Expect(w.Close()).To(MatchError(errTakeBackSync))
			},
			Entry("when the sync of a segment fails", ".seg"),
			Entry("when the sync of the log fails", ".log",
				MatchError(errTakeBackSync)),
		)
	})

	Describe("A segment that a commit sealed full", func() {
		// big is the size of each sample of the full segment, and per is the number of
		// samples of each write to it.
		const (
			big = 4 << 10
			per = 1 << 14
		)
		// stamp is the stamp of sample i of the full segment, one millisecond apart
		// from 100 s.
		stamp := func(i int) telem.TimeStamp {
			return 100*telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
		}
		read := func(ctx context.Context, tr telem.TimeRange) []string {
			GinkgoHelper()
			fr := MustSucceed(db.Read(ctx, tr, data))
			got := make([]string, 0, fr.Get(data).Len())
			for _, s := range fr.Get(data).Series {
				for j := range int(s.Len()) {
					got = append(got, string(s.At(j)))
				}
			}
			return got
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

		It("Should take back the samples of the full segment that no sync made "+
			"durable, so no read sees them before or after the next Open", func(
			ctx SpecContext,
		) {
			// The full segment needs a gibibyte of samples, so its files go on the
			// disk.
			fs := takeBackFS{
				FS:      MustSucceed(xfs.Default.Sub(GinkgoT().TempDir())),
				suffix:  ".seg",
				failing: failing,
			}
			open(ctx, fs)
			create(ctx, telem.StringT)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Start:    telem.SecondTS,
			}))
			durable := []string{"a1", "a2", "a3"}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeries(durable),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync()).To(Succeed())
			sample := strings.Repeat("b", big)
			strs := make([]string, per)
			for i := range strs {
				strs[i] = sample
			}
			stamps := make([]telem.TimeStamp, per)
			// A commit seals the segment of data once its samples pass a gibibyte, and
			// the last write goes to a new segment.
			for n := 0; n*per*big <= 1<<30; n++ {
				for i := range stamps {
					stamps[i] = stamp(n*per + i)
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeries(stamps),
					telem.NewSeries(strs),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
			}
			Expect(segments(fs)).To(BeNumerically(">=", 2))
			failing.Store(true)
			Expect(w.Sync()).To(MatchError(errTakeBackSync))
			full := stamp(0).Range(stamp(10))
			Expect(read(ctx, full)).To(BeEmpty())
			Expect(read(ctx, telem.TimeRangeMax.Start.Range(stamp(0)))).
				To(Equal(durable))
			failing.Store(false)
			Expect(w.Close()).To(MatchError(errTakeBackSync))
			Expect(read(ctx, full)).To(BeEmpty())
			stop()
			Expect(db.Close()).To(Succeed())
			open(ctx, fs)
			Expect(read(ctx, full)).To(BeEmpty())
			Expect(read(ctx, telem.TimeRangeMax.Start.Range(stamp(0)))).
				To(Equal(durable))
		})
	})
})
