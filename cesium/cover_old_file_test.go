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
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// logFirst is an executor that runs each function on a goroutine. It holds the orphan
// pass of Run until the first step of the log ends, and holds each unlink until the
// orphan pass ends.
type logFirst struct {
	steppedOnce, endedOnce sync.Once
	stepped, ended         chan struct{}
	// held is whether an unlink waited for the orphan pass.
	held atomic.Bool
}

func (o *logFirst) exec(f func()) {
	name := runtime.FuncForPC(reflect.ValueOf(f).Pointer()).Name()
	switch {
	case strings.HasSuffix(name, "internal/log.(*Log).run-fm"):
		go func() {
			f()
			o.steppedOnce.Do(func() { close(o.stepped) })
		}()
	case strings.Contains(name, "(*Engine).unlinkLater."):
		o.held.Store(true)
		go func() {
			<-o.ended
			f()
		}()
	// The orphan pass is the first job that the engine waits for.
	case strings.Contains(name, "(*Engine).ExecWait."):
		go func() {
			<-o.stepped
			f()
			o.endedOnce.Do(func() { close(o.ended) })
		}()
	default:
		go f()
	}
}

var _ = Describe("Old data files at a restart", func() {
	It("Should keep an old data file that a live segment names when the unlink of a "+
		"replayed delete is covered before the orphan pass", func(ctx SpecContext) {
		const (
			bound = 4096
			n     = bound + 1
		)
		var (
			keys   = []cesium.ChannelKey{1}
			disk   = xfs.NewMem()
			stamps = writeOldIndex(disk, n)
		)
		db, closeDB := openConverted(ctx, disk)
		Expect(db.DeleteTimeRange(
			ctx,
			keys,
			nil,
			stamps[0].Range(stamps[bound]),
		)).To(Succeed())
		closeDB()
		Expect(disk.Exists("1/1.domain")).To(BeTrue())
		exec := &logFirst{stepped: make(chan struct{}), ended: make(chan struct{})}
		// The part size of 1 byte makes the head too large, so the open logs a Restart
		// that covers the replayed delete before the orphan pass.
		_, closeDB = openConverted(
			ctx,
			disk,
			cesium.WithExecutor(exec.exec),
			cesium.WithPartSize(1),
		)
		Eventually(exec.ended).Should(BeClosed())
		closeDB()
		Expect(exec.held.Load()).To(BeTrue())
		Expect(disk.Exists("1/1.domain")).To(BeTrue())
		db, closeDB = openConverted(ctx, disk)
		Expect(bytesOf(ctx, db, keys)).To(Equal(map[cesium.ChannelKey][]byte{
			1: telem.NewSeriesV(stamps[bound:]...).Data,
		}))
		closeDB()
	})
})

// writeOldIndex writes to disk, in the old layout, the index channel 1 with n samples
// at the seconds from 1 to n, each in a pointer of its own in file 1, and returns the
// stamps.
func writeOldIndex(disk xfs.FS, n int) []telem.TimeStamp {
	GinkgoHelper()
	stamps := make([]telem.TimeStamp, n)
	ptrs := make([]oldlayout.Pointer, n)
	for i := range n {
		stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
		ptrs[i] = oldlayout.Pointer{
			Start:  stamps[i],
			End:    stamps[i] + 1,
			File:   1,
			Offset: uint32(8 * i),
			Size:   8,
		}
	}
	Expect(oldlayout.Write(disk, oldlayout.Key{
		Channel: oldlayout.Channel{
			Name:     "time",
			Key:      1,
			IsIndex:  true,
			DataType: telem.TimestampT,
			Version:  3,
		},
		Counter:  1,
		Pointers: ptrs,
		Files:    map[uint16][]byte{1: telem.NewSeriesV(stamps...).Data},
	})).To(Succeed())
	return stamps
}
