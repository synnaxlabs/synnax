// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package store_test

import (
	"context"
	"math/rand/v2"
	"path"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// logSize is the size of each log file of openEngine.
var logSize = log.MinFileSizeAt(log.MinDeleteReserve)

// openEngine opens an engine on the empty root fs with clock, runs it, and returns it
// with the function that stops it.
func openEngine(fs xfs.FS, clock xtime.Clock) (*store.Engine, func()) {
	GinkgoHelper()
	e, _ := MustSucceed2(store.OpenEngine(
		&store.EngineConfig{
			FS:               fs,
			Clock:            clock,
			Random:           rand.NewPCG(1, 2),
			Executor:         func(f func()) { go f() },
			IdentityStore:    func(uint64) error { return nil },
			LogFileSize:      logSize,
			LogDeleteReserve: log.MinDeleteReserve,
			ErrorHandler:     func(error) {},
			ClearHandler:     func(error) {},
		},
		nil,
	))
	stop := StartRun(func(ctx context.Context) error {
		return e.Run(ctx, store.Background{
			Segment:       func(channel.Key, state.Segment) {},
			Start:         func(context.Context) func() { return func() {} },
			RemoveDeleted: func(context.Context) {},
		})
	})
	Eventually(e.Ready).Should(BeClosed())
	return e, stop
}

var _ = Describe("Engine", func() {
	It("Should time the next try of a failed log file by its clock", func() {
		mem := xfs.NewMem()
		disk := fstestutil.Intercept(mem)
		full := disk.Add(func(c *fstestutil.Call) bool {
			return c.Op == fstestutil.OpWriteAt && path.Base(c.Path) == log.Name(2)
		}, func(*fstestutil.Call, func() error) error { return syscall.ENOSPC })
		clock := timetestutil.NewClock(time.Now())
		e, _ := openEngine(disk, clock)
		// entry returns an entry of size bytes that changes nothing.
		entry := func(size int64) *log.Entry {
			var out log.Entry
			for int64(len(out.Bytes())) < size {
				out.Add(&log.Restart{})
			}
			return &out
		}
		MustSucceed(e.Log.Append(entry(logSize / 2)).Wait())
		// The log holds an entry that does not fit until it learns that the file of
		// log 2 failed, so the clock moves only after the failed try.
		Expect(e.Log.Append(entry(logSize / 4 * 3)).Wait()).Error().
			To(MatchError(syscall.ENOSPC))
		full.Stop()
		clock.Advance(time.Second)
		e.Log.Switch()
		// The log asks for the file of log 3 once it switched to log 2.
		Eventually(func() bool { return MustSucceed(mem.Exists(log.Name(3))) }).
			Should(BeTrue())
	})
})
