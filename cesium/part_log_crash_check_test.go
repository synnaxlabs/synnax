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
	"math/rand/v2"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// partedFaultWait bounds the wait for the head of a switch once a call of the disk
// failed, since the head may then never come. It sets only the pace of the commits.
const partedFaultWait = 2 * time.Second

// partedTimeout ends an entry whose switch never comes on a disk with no fault.
const partedTimeout = SpecTimeout(5 * time.Minute)

// partedFS passes each call to FS, the disk of a workload, and records in failed that a
// call failed with a fault of the profile.
type partedFS struct {
	xfs.FS
	failed *atomic.Bool
}

// partedFault records err in failed when it is a fault of the disk, and returns err.
func partedFault(failed *atomic.Bool, err error) error {
	if errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENOSPC) {
		failed.Store(true)
	}
	return err
}

func (f *partedFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, partedFault(f.failed, err)
	}
	return &partedFile{File: file, failed: f.failed}, nil
}

func (f *partedFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, partedFault(f.failed, err)
	}
	return &partedFS{FS: sub, failed: f.failed}, nil
}

func (f *partedFS) Remove(name string) error {
	return partedFault(f.failed, f.FS.Remove(name))
}

func (f *partedFS) Rename(oldPath, newPath string) error {
	return partedFault(f.failed, f.FS.Rename(oldPath, newPath))
}

func (f *partedFS) SyncDir(name string) error {
	return partedFault(f.failed, f.FS.SyncDir(name))
}

// partedFile is a file of a partedFS.
type partedFile struct {
	xfs.File
	failed *atomic.Bool
}

func (f *partedFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	return n, partedFault(f.failed, err)
}

func (f *partedFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	return n, partedFault(f.failed, err)
}

func (f *partedFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	return n, partedFault(f.failed, err)
}

func (f *partedFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	return n, partedFault(f.failed, err)
}

func (f *partedFile) Truncate(size int64) error {
	return partedFault(f.failed, f.File.Truncate(size))
}

func (f *partedFile) Sync() error { return partedFault(f.failed, f.File.Sync()) }

// partedEngine moves the clock of its database past the switch interval after each
// commit, and waits for the head of that switch. Each segment seals at its first write,
// and each switch moves the sealed segments to a part, so each commit reaches a part. A
// switch on a disk with no fault always ends in a head, so the wait has no bound of its
// own until a call of the disk fails.
type partedEngine struct {
	crash.Engine
	fs    *partedFS
	clock *timetestutil.Clock
	parts *atomic.Int64
	// ended reports that the entry of the engine ended.
	ended func() bool
	// counted is the generation of the newest head whose parts are in parts.
	counted uint64
}

func (e *partedEngine) Commit(
	ctx context.Context,
	r crash.Record,
	want crash.Ack,
) (crash.Ack, error) {
	ack, err := e.Engine.Commit(ctx, r, want)
	if err != nil {
		return ack, err
	}
	e.count()
	before := e.counted
	e.waitf(ctx, func() bool { return e.clock.Pending() > 0 },
		"timer for the switch after head %d", before)
	e.clock.Advance(25 * time.Hour)
	e.waitf(ctx, func() bool { e.count(); return e.counted > before },
		"head from the switch after head %d", before)
	return ack, nil
}

// Close closes the database, and counts the parts of a head that came after the last
// wait.
func (e *partedEngine) Close(ctx context.Context) error {
	err := e.Engine.Close(ctx)
	e.count()
	return err
}

// waitf returns once done reports true, or partedFaultWait after it finds that a call
// of
// the disk failed. When the entry ends first, it fails the spec with format and args,
// the name of what never came. It also returns once ctx ends, since the harness ends it
// for a break that it reports itself.
func (e *partedEngine) waitf(
	ctx context.Context,
	done func() bool,
	format string,
	args ...any,
) {
	GinkgoHelper()
	var faulted time.Time
	for !done() {
		if e.ended() {
			Fail("no " + fmt.Sprintf(format, args...) + " before the entry ended")
		}
		if ctx.Err() != nil {
			return
		}
		if e.fs.failed.Load() {
			if faulted.IsZero() {
				faulted = time.Now()
			}
			if time.Since(faulted) > partedFaultWait {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
}

// count adds the parts of the newest head to parts, once for each head.
func (e *partedEngine) count() {
	if g, parts := partedNewest(e.fs.FS); g > e.counted {
		e.counted = g
		e.parts.Add(int64(parts))
	}
}

// partedNewest returns the generation of the newest head in fs that reads, and the
// number of part files in fs.
func partedNewest(fs xfs.FS) (uint64, int) {
	entries, err := fs.List("")
	if err != nil {
		return 0, 0
	}
	var newest uint64
	parts := 0
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".part") {
			parts++
		}
		hex, ok := strings.CutSuffix(name, ".head")
		if !ok {
			continue
		}
		g, err := strconv.ParseUint(hex, 16, 64)
		if err != nil || g <= newest {
			continue
		}
		if _, _, err = checkpoint.Read(fs, g); err == nil {
			newest = g
		}
	}
	return newest, parts
}

// partedRunKeys are the run keys of each entry.
var partedRunKeys = []uint64{0, 1, 4, 5, 12, 25}

// partedOptions returns the options of a DB on clock with a part at each switch. It
// reads each write back under a profile with read faults.
func partedOptions(
	clock *timetestutil.Clock,
	profile crash.Profile,
) []func() cesium.Option {
	opts := []func() cesium.Option{
		func() cesium.Option { return cesium.WithRandom(rand.NewPCG(5, 6)) },
		func() cesium.Option {
			return cesium.WithLogDeleteReserve(log.MinDeleteReserve)
		},
		func() cesium.Option {
			return cesium.WithLogFileSize(8 * log.MinDeleteReserve)
		},
		func() cesium.Option { return cesium.WithPartSize(1) },
		func() cesium.Option { return cesium.WithFileSizeCap(1) },
		func() cesium.Option { return cesium.WithClock(clock) },
	}
	if faultsReads(profile) {
		opts = append(opts, cesium.WithReadsChecked)
	}
	return opts
}

// crashFaulted returns the image of fs, a fault.FS with more than one read fault, after
// a crash.
func crashFaulted(fs xfs.FS, runKey uint64) xfs.FS {
	GinkgoHelper()
	disk, ok := fs.(*fault.FS)
	Expect(ok).To(BeTrue(), "%T", fs)
	Expect(len(disk.ReadFaults())).To(BeNumerically(">", 1))
	return MustSucceed(disk.Crash(fault.CrashConfig{RunKey: runKey}))
}

// partedCorrupt reports whether err tells of corrupt data in a run of profile.
func partedCorrupt(profile crash.Profile, err error) bool {
	if profile == crash.NewCorruption && errors.Is(err, errOpenRefused) {
		return false
	}
	return errors.Is(err, place.ErrCorrupt) || skipped(err)
}

// runParted runs the harness on the pointer log with a part at each switch, and returns
// its counts and the number of part files that the heads of the workload named.
func runParted(
	ctx context.Context,
	runKey uint64,
	ack crash.Ack,
	profile crash.Profile,
	ordered bool,
) (crash.Result, int64) {
	GinkgoHelper()
	var (
		parts, skips atomic.Int64
		workload     atomic.Bool
		held         crashIdentity
	)
	ended := func() bool { return ctx.Err() != nil }
	open := func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
		GinkgoHelper()
		// The first call opens the workload. Its disk calls open the recoveries of
		// their images before it returns.
		first := workload.CompareAndSwap(false, true)
		clock := timetestutil.NewClock(time.Unix(1_000_000, 0))
		opts := append(
			partedOptions(clock, profile),
			held.option,
		)
		disk := &partedFS{FS: fs, failed: &atomic.Bool{}}
		if first {
			fs = disk
		}
		eng, err := openCrashEngine(ack, opts...)(ctx, fs)
		if profile == crash.RepeatedReadFaults && err != nil &&
			strings.Contains(err.Error(), "Open skipped a directory with its key") {
			// Both reads of a channel file failed, so the open skipped the channel and
			// keeps its files. An open after a crash, with no read fault, must have the
			// channel whole.
			skips.Add(1)
			fs = crashFaulted(fs, runKey)
			eng, err = openCrashEngine(ack, opts...)(ctx, fs)
		}
		if err != nil || !first {
			return eng, err
		}
		return &partedEngine{
			Engine: eng,
			fs:     disk,
			clock:  clock,
			parts:  &parts,
			ended:  ended,
		}, nil
	}
	res := MustSucceed(crash.Run(ctx, crash.Config{
		Open:           open,
		RunKey:         runKey,
		Commits:        8,
		Stride:         1,
		Profile:        profile,
		EntriesOrdered: ordered,
		// A failed sync can fail each later write. The first commit ends once its
		// switch made a part, so each workload names one.
		SyncErrorsAfter: 1,
		Corrupt:         func(err error) bool { return partedCorrupt(profile, err) },
	}))
	if n := skips.Load(); n > 0 {
		AddReportEntry("opens that skipped a channel", n)
	}
	return res, parts.Load()
}

var _ = Describe("Check: the crash harness on the pointer log with a part at each "+
	"switch", func() {
	DescribeTable(
		"Should keep each acked commit that parts hold",
		func(ctx SpecContext, ack crash.Ack, profile crash.Profile) {
			var parts int64
			for _, key := range partedRunKeys {
				_, n := runParted(ctx, key, ack, profile, false)
				parts += n
			}
			Expect(parts).To(BeNumerically(">", 0), "parts that the workloads named")
		},
		Entry("Durable, Strict", partedTimeout, crash.Durable, crash.Strict),
		Entry("Durable, Partial", partedTimeout, crash.Durable, crash.Partial),
		Entry("Durable, SyncErrors", partedTimeout, crash.Durable, crash.SyncErrors),
		Entry("Durable, FullDisk", partedTimeout, crash.Durable, crash.FullDisk),
		Entry(
			"Durable, OneTimeReadFaults",
			partedTimeout,
			crash.Durable,
			crash.OneTimeReadFaults,
		),
		Entry(
			"Durable, OldCorruption",
			partedTimeout,
			crash.Durable,
			crash.OldCorruption,
		),
		Entry(
			"Durable, NewCorruption",
			partedTimeout,
			crash.Durable,
			crash.NewCorruption,
		),
		Entry(
			"Durable, RepeatedReadFaults",
			partedTimeout,
			crash.Durable,
			crash.RepeatedReadFaults,
		),
		Entry("Visible, Partial", partedTimeout, crash.Visible, crash.Partial),
	)

	DescribeTable("Should keep each acked commit that parts hold under Mixed",
		func(ctx SpecContext, ack crash.Ack, ordered bool) {
			var parts, unsynced, readFaults int64
			for _, key := range partedRunKeys {
				res, n := runParted(ctx, key, ack, crash.Mixed, ordered)
				parts += n
				unsynced += int64(res.Unsynced)
				readFaults += int64(res.ReadFaults)
			}
			Expect(parts).To(BeNumerically(">", 0), "parts that the workloads named")
			Expect(unsynced).To(BeNumerically(">", 0), "unsynced images")
			Expect(readFaults).To(BeNumerically(">", 0), "read faults")
		},
		Entry("Durable", partedTimeout, crash.Durable, false),
		Entry("Durable, ordered", partedTimeout, crash.Durable, true),
	)
})
