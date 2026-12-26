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
	"encoding/binary"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// oldDataBytes returns the bytes of the old data files of keys on fs.
func oldDataBytes(fs xfs.FS, keys ...cesium.ChannelKey) int64 {
	GinkgoHelper()
	var n int64
	for _, key := range keys {
		for _, info := range MustSucceed(fs.List(strconv.FormatUint(uint64(key), 10))) {
			name := info.Name()
			if strings.HasSuffix(name, ".domain") && name != "index.domain" &&
				name != "counter.domain" {
				n += info.Size()
			}
		}
	}
	return n
}

// passReadFS counts the bytes that reads of the files whose names end with suffix
// return, from the time count turns true.
type passReadFS struct {
	xfs.FS
	suffix string
	count  atomic.Bool
	n      atomic.Int64
}

func (f *passReadFS) Sub(name string) (xfs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *passReadFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, f.suffix) {
		return file, err
	}
	return passReadFile{File: file, fs: f}, nil
}

type passReadFile struct {
	xfs.File
	fs *passReadFS
}

func (f passReadFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	if f.fs.count.Load() {
		f.fs.n.Add(int64(n))
	}
	return n, err
}

var _ = Describe("Check pass reads on the pointer log", func() {
	Describe("Rate", func() {
		var (
			keys = []cesium.ChannelKey{passIdx, passI32, passStr}
			disk *fault.FS
			flip *flipFS
			gate *opGateFS
			fake *timetestutil.Clock
			logs *observer.ObservedLogs
			db   *cesium.DB
			stop func()
			base int
		)
		BeforeEach(func() {
			DeferCleanup(func() {
				disk, flip, gate, fake = nil, nil, nil, nil
				logs, db, stop = nil, nil, nil
			})
			disk = MustSucceed(fault.New(fault.Config{}))
		})
		// start opens disk at rate with the pass at its first read.
		start := func(ctx context.Context, rate telem.Size) {
			GinkgoHelper()
			disk.Writeback()
			var ins alamos.Instrumentation
			ins, logs = ObservedInstrumentation(zapcore.DebugLevel)
			fake = timetestutil.NewClock(time.Unix(0, 0))
			flip = &flipFS{FS: disk}
			gate = newOpGateFS(flip)
			db, stop = startPass(
				ctx,
				gate,
				func() { gate.arm("read", ".domain") },
				cesium.WithInstrumentation(ins),
				cesium.WithClock(fake),
				cesium.WithGCConfig(cesium.GCConfig{Rate: rate}),
			)
			Eventually(gate.waiting).Should(Receive())
			awaitSwitchArmed(fake)
			// The other timers of the clock start with the DB, before the pass.
			base = fake.Pending()
		}
		// elapsed advances the clock while background work waits for it, until done
		// returns true, and returns the time that this took on the clock.
		elapsed := func(done func() bool) (took time.Duration) {
			GinkgoHelper()
			const step = 10 * time.Millisecond
			Eventually(func() bool {
				if done() {
					return true
				}
				if fake.Pending() > base {
					fake.Advance(step)
					took += step
				}
				return false
			}).WithTimeout(time.Minute).WithPolling(time.Millisecond).Should(BeTrue())
			return took
		}
		// expectTime expects the round to take want of the clock.
		expectTime := func(want time.Duration) {
			GinkgoHelper()
			Expect(elapsed(func() bool { return counted(logs, roundDone)() == 1 })).
				To(And(
					BeNumerically(">=", want),
					BeNumerically("<", want+time.Second/2),
				))
		}

		It("Should read each block of an old file twice, at the rate of the "+
			"background reads", func(ctx SpecContext) {
			const n = 3 * segment.BlockSize / 8
			stamps := make([]telem.TimeStamp, n)
			for i := range stamps {
				stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			}
			data := telem.NewSeries(stamps).Data
			Expect(oldlayout.Write(disk, oldlayout.Key{
				Channel: oldlayout.Channel{
					Name:     "time",
					DataType: telem.TimestampT,
					Key:      passIdx,
					Index:    passIdx,
					IsIndex:  true,
					Version:  3,
				},
				Counter: 1,
				Pointers: []oldlayout.Pointer{{
					Start: stamps[0],
					End:   stamps[n-1] + 1,
					File:  1,
					Size:  uint32(len(data)),
				}},
				Files: map[uint16][]byte{1: data},
			})).To(Succeed())
			// At half the old bytes a second, one read of each block takes two seconds.
			start(ctx, telem.Size(len(data)/2))
			close(gate.release)
			expectTime(4 * time.Second)
			Expect(checkFiles(disk, passIdx)).
				To(Equal(map[cesium.ChannelKey]int{passIdx: 1}))
		})

		It("Should make a check file for each 4 MiB of the rate", func(
			ctx SpecContext,
		) {
			writePassRoot(disk)
			start(ctx, 4<<20)
			close(gate.release)
			n := lo.Sum(slices.Collect(maps.Values(segmentCounts(disk, keys...))))
			Expect(n).To(BeNumerically(">", 2))
			expectTime(time.Duration(n-1) * time.Second)
			Expect(checkFiles(disk, keys...)).To(Equal(segmentCounts(disk, keys...)))
		})

		It("Should read only the unchecked segments after a restart in the middle of "+
			"the pass", func(ctx SpecContext) {
			writePassRoot(disk)
			start(ctx, 4<<20)
			close(gate.release)
			checked := func() int {
				GinkgoHelper()
				return lo.Sum(slices.Collect(maps.Values(
					MustSucceed(checkFiles(disk, keys...)),
				)))
			}
			elapsed(func() bool { return checked() == 2 })
			// The pass waits for the clock before the next check file.
			Eventually(fake.Pending).Should(Equal(base + 1))
			stop()
			n := lo.Sum(slices.Collect(maps.Values(segmentCounts(disk, keys...))))
			disk.Writeback()
			start(ctx, 4<<20)
			close(gate.release)
			expectTime(time.Duration(n-2-1) * time.Second)
			Expect(checkFiles(disk, keys...)).To(Equal(segmentCounts(disk, keys...)))
		})

		It("Should give back the space of a delete with no wait for the check files",
			func(ctx SpecContext) {
				writePassRoot(disk)
				start(ctx, 4<<20)
				close(gate.release)
				const (
					index, data cesium.ChannelKey = 100, 101
					// The samples fill 4 blocks, and their stamps less than 2, which
					// no rewrite encodes.
					n = 16_000
				)
				stamp := func(i int) telem.TimeStamp {
					return telem.TimeStamp(i+1) * telem.SecondTS
				}
				// Each write far past the span bound seals the segment before it.
				const segments, far = 3, 1 << 22
				for i := range segments + 1 {
					stamps := make([]telem.TimeStamp, n)
					for j := range stamps {
						stamps[j] = stamp(i*far + j)
					}
					Expect(commitOn(
						ctx,
						db,
						index,
						stamps[0],
						map[cesium.ChannelKey]telem.DataType{
							index: telem.TimestampT,
							data:  telem.UUIDT,
						},
						telem.MultiFrame(
							[]cesium.ChannelKey{index, data},
							[]telem.Series{
								telem.NewSeries(stamps),
								telem.MakeSeries(telem.UUIDT, n),
							},
						),
					)).To(Succeed())
				}
				before := segmentFiles(disk, data)
				Expect(before).To(HaveLen(segments + 1))
				for i := range segments {
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{data},
						nil,
						stamp(i*far+2).Range(stamp(i*far+n/2+2)),
					)).To(Succeed())
				}
				Expect(elapsed(func() bool {
					now := segmentFiles(disk, data)
					kept := lo.CountBy(
						slices.Collect(maps.Keys(now)),
						func(f string) bool {
							_, ok := before[f]
							return ok
						},
					)
					return kept == 1 && len(now) == segments+1
				})).To(BeNumerically("<", time.Second))
				Expect(counted(logs, roundDone)()).To(BeZero())
			})

		It("Should count the three reads of each block of which no two agree", func(
			ctx SpecContext,
		) {
			writePassRoot(disk)
			// At half the old bytes a second, one read of each block takes two seconds.
			start(ctx, telem.Size(oldDataBytes(disk, keys...)/2))
			flip.arm(".domain", 1, 2, 3)
			close(gate.release)
			expectTime(6 * time.Second)
			Expect(counted(logs, failedRead)()).To(BeNumerically(">", 1))
		})
	})

	It("Should read an old file that the conversion cuts into several segments about "+
		"twice, not once a segment", func(ctx SpecContext) {
		const (
			key      cesium.ChannelKey = 1
			pointers                   = 3*4096 + 100
			stamps                     = 3
		)
		data := make([]byte, 0, pointers*stamps*8)
		ptrs := make([]oldlayout.Pointer, pointers)
		for i := range pointers {
			first := telem.TimeStamp(i*stamps+1) * telem.SecondTS
			for j := range stamps {
				stamp := first + telem.TimeStamp(j)*telem.SecondTS
				data = binary.LittleEndian.AppendUint64(data, uint64(stamp))
			}
			ptrs[i] = oldlayout.Pointer{
				Start:  first,
				End:    first + (stamps-1)*telem.SecondTS + 1,
				File:   1,
				Offset: uint32(i * stamps * 8),
				Size:   stamps * 8,
			}
		}
		disk := &passReadFS{FS: xfs.NewMem(), suffix: "/1.domain"}
		Expect(oldlayout.Write(disk, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "time",
				DataType: telem.TimestampT,
				Key:      key,
				Index:    key,
				IsIndex:  true,
				Version:  3,
			},
			Counter:  1,
			Pointers: ptrs,
			Files:    map[uint16][]byte{1: data},
		})).To(Succeed())
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		startPass(
			ctx,
			disk,
			func() { disk.count.Store(true) },
			cesium.WithInstrumentation(ins),
		)
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(checkFiles(disk, key)).To(Equal(map[cesium.ChannelKey]int{key: 4}))
		size := int64(len(data))
		// Each segment after the first can read again the block that it shares with
		// the one before it.
		Expect(disk.n.Load()).To(SatisfyAll(
			BeNumerically(">=", 2*size),
			BeNumerically("<=", 2*size+2*3*segment.BlockSize),
		))
	})
})
