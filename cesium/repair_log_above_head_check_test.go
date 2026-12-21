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
	"bytes"
	"os"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// headGateFS holds each create of a head in the root until release closes, once armed,
// as a slow disk holds the write of a head that a power cut then stops.
type headGateFS struct {
	xfs.FS
	armed   *atomic.Bool
	waiting *atomic.Bool
	release chan struct{}
}

func (f headGateFS) Open(name string, flag int) (xfs.File, error) {
	if f.armed.Load() && strings.HasSuffix(name, ".head") && flag&os.O_CREATE != 0 {
		f.waiting.Store(true)
		<-f.release
	}
	return f.FS.Open(name, flag)
}

func (f headGateFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

var _ = Describe("Repair check of a log above the newest head", func() {
	It("Should keep the bytes of a damaged log above the newest head, and open after "+
		"the repair", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		gate := headGateFS{
			FS:      disk,
			armed:   &atomic.Bool{},
			waiting: &atomic.Bool{},
			release: make(chan struct{}),
		}
		released := false
		release := func() {
			if !released {
				released = true
				close(gate.release)
			}
		}
		DeferCleanup(release)
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(gate),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithClock(clock),
			heldIdentity(gate),
		))
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		commit := func(sec int) {
			GinkgoHelper()
			at := telem.TimeStamp(sec) * telem.SecondTS
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    at,
				Types:    types,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesV(at),
				telem.NewSeriesV(int64(sec)),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		commit(10)
		// The switch moves the log to generation 2, and its head waits at the gate.
		awaitSwitchArmed(clock)
		gate.armed.Store(true)
		clock.Advance(25 * time.Hour)
		Eventually(gate.waiting.Load).Should(BeTrue())
		commit(20)
		commit(21)
		commit(22)
		// A power cut while the head waits: every synced write survives.
		image := MustSucceed(disk.Crash(
			fault.CrashConfig{EntrySurvivalRate: 1, DataSurvivalRate: 1},
		))
		release()
		stop()
		Expect(db.Close(ctx)).To(Succeed())

		Expect(image.Exists(checkpoint.Name(1))).To(BeTrue())
		Expect(image.Exists(checkpoint.Name(2))).To(BeFalse())
		// Damage the first entry frame of log 2, the log above the newest head.
		f := MustSucceed(image.Open(log.Name(2), os.O_RDWR))
		b := make([]byte, MustSucceed(f.Stat()).Size())
		MustSucceed(f.ReadAt(b, 0))
		logDB, ok := log.HeaderDB(b)
		Expect(ok).To(BeTrue())
		var entryOffsets []int64
		for off := int64(log.FramesStart); off < int64(len(b)); {
			fr, err := log.DecodeFrame(b[off:], logDB, 2, uint64(off))
			if err != nil {
				break
			}
			if fr.Count > 0 {
				entryOffsets = append(entryOffsets, off)
			}
			off += int64(fr.Size())
		}
		Expect(entryOffsets).ToNot(BeEmpty())
		b[entryOffsets[0]+log.FrameHeaderSize-1] ^= 0xFF
		MustSucceed(f.WriteAt(b, 0))
		Expect(f.Sync()).To(Succeed())
		Expect(f.Close()).To(Succeed())

		opts := []cesium.Option{
			cesium.WithFS(image),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			heldIdentity(image),
		}
		rep := MustSucceed(
			cesium.Repair(ctx, "", func(cesium.Report) bool { return true }, opts...),
		)
		Expect(rep.Repaired).To(BeTrue())
		Expect(rep.BadFrames).ToNot(BeEmpty())
		Expect(rep.BadFrames).To(HaveEach(HaveField("Generation", uint64(2))))
		var aside []string
		for _, name := range entryNames(image, "") {
			if strings.HasPrefix(name, log.Name(2)) && name != log.Name(2) {
				aside = append(aside, name)
			}
		}
		Expect(aside).To(HaveLen(1))
		Expect(bytes.Equal(MustSucceed(xfs.ReadFile(image, aside[0])), b)).To(
			BeTrue(),
			"the set-aside log 2 must hold every byte of the damaged log",
		)
		repaired := MustSucceed(cesium.Open(ctx, "", opts...))
		Expect(repaired.Close(ctx)).To(Succeed())
	})
})
