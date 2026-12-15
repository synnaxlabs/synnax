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
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/testutil/opfs"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Log end check", func() {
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
			Expect(l.Close()).To(Succeed())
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

	It("Should refuse a skippable record whose body is not a multiple of 8 bytes",
		func() {
			var d log.Decoder
			_, err := d.Reset(rawEntry(raw{1<<15 | 40, []byte{1, 2, 3}}))
			if err == nil {
				_, _, err = d.Next()
			}
			Expect(err).To(MatchError(place.ErrCorrupt))
		},
	)
})
