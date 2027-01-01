// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/testutil/opfs"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete near the end of a log", func() {
	// drops returns the count of Drop records of an entry whose frame, the first of a
	// log of logSize, ends gap bytes before the end of the file: the frame header, the
	// entry header, and 16 bytes per record.
	drops := func(gap int64) int {
		return int((logSize - gap - log.FramesStart - log.FrameHeaderSize - 8) / 16)
	}

	DescribeTable(
		"Should keep the log file at its size, with a clean last frame, after a delete "+
			"near the end",
		func(gap int64, full bool) {
			n := drops(gap)
			var inner xfs.FS = xfs.NewMem()
			if full {
				inner = MustSucceed(fault.New(fault.Config{Capacity: logSize}))
			}
			fs := opfs.New(inner, "write", "sync", "syncdir")
			Expect(log.Prepare(fs, generation, logSize)).To(Succeed())
			// No next file is ready, as on a full disk, so every frame stays in this
			// log under its end limits.
			var l *log.Log
			l = MustSucceed(log.Start(log.Config{
				FS:       fs,
				Executor: goExec,
				Prepare: func(next uint64) {
					go l.Prepared(next, errors.New("no space for the next log"))
				},
				OnDurable:     noDurable,
				OnRefused:     func([]log.Record, error) {},
				OnSwitched:    func(uint64) {},
				DB:            db,
				Generation:    generation,
				Sequence:      5,
				DeleteReserve: reserve,
			}))
			ctx, cancel := context.WithCancel(context.Background())
			DeferCleanup(cancel)
			ran := make(chan error, 1)
			go func() { ran <- l.Run(ctx) }()
			var e log.Entry
			for i := range n {
				e.Add(&log.Drop{Key: uint32(i + 1)})
			}
			if _, err := l.Append(&e).Wait(); err == nil {
				// The idle mark after the frame.
				Eventually(func() int { return len(walk(fileBytes(fs))) }).
					Should(Equal(2))
			} else {
				// The error of the next log follows when it came before the entry.
				Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf(
					"an entry of %d bytes does not fit in log %d: log file is full",
					8+16*n,
					generation,
				))))
			}
			cancel()
			Eventually(ran).Should(Receive(BeNil()))
			Expect(MustSucceed(fs.Stat(logName)).Size()).To(Equal(int64(logSize)))
			frames := walk(fileBytes(fs))
			Expect(frames[len(frames)-1].Clean).To(BeTrue())
		},
		func(gap int64, full bool) string {
			return fmt.Sprintf("frame end %d bytes before the file end, full disk %t",
				gap, full)
		},
		// Each gap leaves the frame on the 16-byte record grid.
		Entry(nil, int64(12_296), false),
		Entry(nil, int64(8_200), false),
		Entry(nil, int64(8_184), false),
		Entry(nil, int64(4_104), false),
		Entry(nil, int64(8_200), true),
		Entry(nil, int64(4_104), true),
	)

	It("Should take a delete that fits in the last bytes of a log that cannot "+
		"switch, after another entry of its batch", func() {
		fs := opfs.New(xfs.NewMem(), "write", "sync", "syncdir")
		Expect(log.Prepare(fs, generation, logSize)).To(Succeed())
		var l *log.Log
		l = MustSucceed(log.Start(log.Config{
			FS:        fs,
			Executor:  goExec,
			OnDurable: noDurable,
			Prepare: func(next uint64) {
				l.Prepared(next, errors.New("no space left on device"))
			},
			OnRefused:     func([]log.Record, error) {},
			OnSwitched:    func(uint64) {},
			DB:            db,
			Generation:    generation,
			Sequence:      5,
			DeleteReserve: reserve,
		}))
		ran := make(chan error, 1)
		ctx, cancel := context.WithCancel(context.Background())
		go func() { ran <- l.Run(ctx) }()
		DeferCleanup(func() {
			fs.Free()
			cancel()
			Eventually(ran).Should(Receive(BeNil()))
		})
		const (
			limit = logSize - 2*log.BlockSize
			x     = 12_504
		)
		// A ends past three quarters, so that X ends 1,000 bytes before the limit of a
		// delete entry. Both are delete entries, which may use the delete reserve.
		a := limit - 1_000 - (32 + x) - (log.FramesStart + 32)
		fs.Hold()
		first := l.Append(deleteEntry(a))
		Eventually(fs.Held()).Should(Receive())
		second := l.Append(deleteEntry(x))
		del := l.Append(of(&log.Drop{Key: 1}))
		fs.Free()
		MustSucceed(first.Wait())
		MustSucceed(second.Wait())
		frames := walk(fileBytes(fs))
		Expect(len(frames)).To(BeNumerically(">=", 2))
		end := int64(log.FramesStart) + int64(frames[0].Size()+frames[1].Size())
		Expect(end+32+int64(len(entryOf(&log.Drop{Key: 1})))).
			To(BeNumerically("<=", limit), "the delete fits after X")
		Expect(del.Wait()).To(Equal(uint64(7)))
	})
})
