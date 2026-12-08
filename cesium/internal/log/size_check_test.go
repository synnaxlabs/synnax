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
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Log size check", func() {
	config := func(fs xfs.FS, deleteReserve int64) log.Config {
		return log.Config{
			FS:            fs,
			Executor:      goExec,
			OnDurable:     noDurable,
			OnRefused:     func([]log.Record, error) {},
			Prepare:       func(uint64) {},
			OnSwitched:    func(uint64) {},
			DB:            db,
			Generation:    generation,
			Sequence:      1,
			DeleteReserve: deleteReserve,
		}
	}
	// run runs l, and closes it, or returns err.
	run := func(l *log.Log, err error) error {
		if err != nil {
			return err
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ran := make(chan error, 1)
		go func() { ran <- l.Run(ctx) }()
		return errors.Join(l.Close(), <-ran)
	}
	// startWith starts a log of size bytes at deleteReserve, runs it, and closes it.
	startWith := func(size, deleteReserve int64) error {
		fs := xfs.NewMem()
		Expect(log.Prepare(fs, generation, size)).To(Succeed())
		return run(log.Start(config(fs, deleteReserve)))
	}
	start := func(size int64) error { return startWith(size, 0) }
	// resume resumes a log of size bytes at deleteReserve, runs it, and closes it.
	resume := func(size, deleteReserve int64) error {
		fs := xfs.NewMem()
		Expect(log.Prepare(fs, generation, size)).To(Succeed())
		return run(log.Resume(
			config(fs, deleteReserve),
			log.Position{End: log.FramesStart, Sequence: 1},
		))
	}
	tooSmall := func(size int64) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(fmt.Sprintf(
				"log file of %d bytes is not a whole number of blocks of at least",
				size,
			))),
		)
	}

	DescribeTable("Should refuse to start a log under 8 MiB", func(size int64) {
		Expect(start(size)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(fmt.Sprintf(
				"log file of %d bytes is not a whole number of blocks of at least "+
					"8388608",
				size,
			))),
		))
	},
		Entry("of 3 MiB", int64(3<<20)),
		Entry("of 4 MiB, the smallest before", int64(4<<20)),
		Entry("of one block under 8 MiB", int64(8<<20-log.BlockSize)),
	)

	It("Should start a log of 8 MiB", func() {
		Expect(start(8 << 20)).To(Succeed())
	})

	It("Should keep a delete reserve of 1 MiB, a smallest log of 8 MiB, and an entry "+
		"limit of 4 MiB by default, and a smallest delete reserve of 64 KiB", func() {
		Expect(log.DeleteReserve).To(Equal(1 << 20))
		Expect(log.MinDeleteReserve).To(Equal(64 << 10))
		Expect(log.MaxDeleteReserve).To(Equal(1 << 30))
		Expect(log.MinFileSizeAt(log.DeleteReserve)).To(Equal(int64(8 << 20)))
		Expect(log.EntryLimitAt(log.DeleteReserve)).To(Equal(int64(4 << 20)))
	})

	It("Should scale the smallest log and the entry limit with the delete reserve, "+
		"up to a quarter of the largest frame", func() {
		Expect(log.MinFileSizeAt(64 << 10)).To(Equal(int64(512 << 10)))
		Expect(log.EntryLimitAt(64 << 10)).To(Equal(int64(256 << 10)))
		Expect(log.EntryLimitAt(8 << 20)).To(Equal(int64(log.MaxFrame / 4)))
	})

	It("Should take a log of 8 times a delete reserve that is set, at start and "+
		"at resume", func() {
		Expect(startWith(512<<10, 64<<10)).To(Succeed())
		Expect(resume(512<<10, 64<<10)).To(Succeed())
	})

	It("Should refuse a log under 8 times a delete reserve that is set, at start "+
		"and at resume", func() {
		const size = 512<<10 - log.BlockSize
		Expect(startWith(size, 64<<10)).To(tooSmall(size))
		Expect(resume(size, 64<<10)).To(tooSmall(size))
	})

	It("Should refuse a log of 8 MiB at resume under a larger delete reserve", func() {
		Expect(resume(8<<20, 2<<20)).To(tooSmall(8 << 20))
	})
})
