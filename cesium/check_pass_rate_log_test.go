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
	"encoding/binary"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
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
			keys  = []cesium.ChannelKey{passIdx, passI32, passStr}
			disk  *fault.FS
			flip  *flipFS
			gate  *opGateFS
			fake  *timetestutil.Clock
			logs  *observer.ObservedLogs
			total int64
			base  int
		)
		// Each spec starts with the pass at its first read. At a rate of half the old
		// bytes a second, one read of each block takes two seconds of the clock.
		BeforeEach(func(ctx SpecContext) {
			disk = MustSucceed(fault.New(fault.Config{}))
			writePassRoot(ctx, disk)
			disk.Writeback()
			total = oldDataBytes(disk, keys...)
			var ins alamos.Instrumentation
			ins, logs = ObservedInstrumentation(zapcore.DebugLevel)
			fake = timetestutil.NewClock(time.Unix(0, 0))
			flip = &flipFS{FS: disk}
			gate = newOpGateFS(flip)
			startPass(
				ctx,
				gate,
				func() { gate.arm("read", ".domain") },
				cesium.WithInstrumentation(ins),
				cesium.WithClock(fake),
				cesium.WithGCConfig(cesium.GCConfig{Rate: telem.Size(total / 2)}),
			)
			Eventually(gate.waiting).Should(Receive())
			awaitSwitchArmed(fake)
			// The other timers of the clock start with the DB, before the pass.
			base = fake.Pending()
		})
		// expectTime advances the clock while a background read waits for it, until the
		// round ends, and expects the round to take want of the clock.
		expectTime := func(want time.Duration) {
			GinkgoHelper()
			const step = 10 * time.Millisecond
			var elapsed time.Duration
			Eventually(func() int {
				if fake.Pending() > base {
					fake.Advance(step)
					elapsed += step
				}
				return counted(logs, roundDone)()
			}).WithTimeout(time.Minute).WithPolling(time.Millisecond).Should(Equal(1))
			Expect(elapsed).To(BeNumerically(">=", want))
			Expect(elapsed).To(BeNumerically("<", want+time.Second/2))
		}

		It("Should read each block of an old file twice, at the rate of the "+
			"background reads", func() {
			close(gate.release)
			expectTime(4 * time.Second)
			Expect(checkFiles(disk, keys...)).To(Equal(segmentCounts(disk, keys...)))
		})

		It("Should count the three reads of each block of which no two agree", func() {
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
