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
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// frameHold lets the next write of log 1 through once armed, and then holds the write
// after it, which covers that frame, until let. It watches no other log, since the
// prepare of log 2 writes from a goroutine of its own.
type frameHold struct {
	armed         atomic.Bool
	held, release chan struct{}
	once          sync.Once
	// framed, name, off, and size locate the frame that the hold keeps uncovered. Only
	// the goroutine of the log writes them, before held closes.
	framed    bool
	name      string
	off, size int64
}

func newFrameHold() *frameHold {
	return &frameHold{held: make(chan struct{}), release: make(chan struct{})}
}

// let ends the hold.
func (h *frameHold) let() { h.once.Do(func() { close(h.release) }) }

// cut flips the bytes of the held frame in its first block of image, as the lasting
// corruption of fault 5d does before a later frame or mark is durable.
func (h *frameHold) cut(image xfs.FS) {
	GinkgoHelper()
	f := MustSucceed(image.Open(h.name, os.O_RDWR))
	b := make([]byte, min(h.size, (h.off|(log.BlockSize-1))+1-h.off))
	MustSucceed(f.ReadAt(b, h.off))
	for i := range b {
		b[i] ^= 0xFF
	}
	MustSucceed(f.WriteAt(b, h.off))
	Expect(f.Close()).To(Succeed())
}

// frameHoldFS writes log 1 through h.
type frameHoldFS struct {
	xfs.FS
	h *frameHold
}

// Sub keeps the hold on the root that Open gives the engine.
func (f frameHoldFS) Sub(name string) (xfs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f frameHoldFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != log.Name(1) {
		return file, err
	}
	return frameHoldFile{File: file, name: name, h: f.h}, nil
}

type frameHoldFile struct {
	xfs.File
	name string
	h    *frameHold
}

func (f frameHoldFile) WriteAt(p []byte, off int64) (int, error) {
	if f.h.armed.Load() {
		if !f.h.framed {
			f.h.framed, f.h.name, f.h.off, f.h.size = true, f.name, off, int64(len(p))
		} else {
			f.h.armed.Store(false)
			close(f.h.held)
			<-f.h.release
		}
	}
	return f.File.WriteAt(p, off)
}

const (
	coverSpare cesium.ChannelKey = 3
	coverIdle  cesium.ChannelKey = 4
)

var _ = Describe("Check: a record whose frame fault 5d cuts before the log covers it",
	func() {
		var (
			disk *fault.FS
			h    *frameHold
			db   *cesium.DB
			idle *cesium.Writer
		)
		BeforeEach(func(ctx SpecContext) {
			disk = MustSucceed(fault.New(fault.Config{}))
			h = newFrameHold()
			var closeDB func()
			db, closeDB = breakOpen(ctx, frameHoldFS{FS: disk, h: h})
			DeferCleanup(func() {
				h.let()
				closeDB()
			})
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{
					Key:      breakIdx,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key:      breakData,
					Index:    breakIdx,
					DataType: telem.Int64T,
				},
				cesium.Channel{
					Key:      coverSpare,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key:      coverIdle,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
			)).To(Succeed())
			breakWrite(ctx, db, 10, 11)
			breakWrite(ctx, db, 20, 21, 22)
			// The close of a writer reaps, so it takes dead segments while the log
			// waits.
			idle = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{coverIdle},
				Clock:    coverIdle,
				Start:    100 * telem.SecondTS,
			}))
			// Run logs the Drop of a deleted key before it removes the directory, so
			// no frame or mark is left to write when the hold arms.
			deleteKeys(db, coverSpare)
			h.armed.Store(true)
		})

		// durable reads a crash image of disk that keeps the held frame.
		durable := func(ctx context.Context) ([]int64, error) {
			GinkgoHelper()
			re, closeRe := breakOpen(ctx, MustSucceed(disk.Crash(fault.CrashConfig{})))
			defer closeRe()
			return breakRead(ctx, re)
		}

		// cutImages runs check on the reopen of each crash image of disk with the held
		// frame cut, and expects no failure in any image.
		cutImages := func(
			ctx context.Context,
			check func(g Gomega, image xfs.FS, re *cesium.DB),
		) {
			GinkgoHelper()
			var failures []string
			for runKey := range uint64(8) {
				image := MustSucceed(disk.Crash(fault.CrashConfig{
					RunKey:            runKey,
					EntrySurvivalRate: 0.5,
					DataSurvivalRate:  0.5,
				}))
				h.cut(image)
				re, closeRe := breakOpen(ctx, image)
				check(NewGomega(func(message string, _ ...int) {
					failures = append(
						failures,
						fmt.Sprintf("run key %d: %s", runKey, message),
					)
				}), image, re)
				closeRe()
			}
			Expect(failures).To(BeEmpty())
		}

		DescribeTable("Should keep the files of a Delete that it cuts", func(
			ctx SpecContext,
			keys ...cesium.ChannelKey,
		) {
			segments := breakSegments(disk)
			deleted := make(chan error, 1)
			go func() { deleted <- db.Delete(keys) }()
			Eventually(h.held).WithTimeout(time.Minute).Should(BeClosed())
			Eventually(deleted).Should(
				Receive(Succeed()),
				"a Delete once its frame is durable",
			)
			// Run removes the channel file of breakData, then waits for the log to take
			// its Drop.
			Eventually(disk.List).WithArguments(strconv.Itoa(int(breakData))).
				Should(HaveLen(len(segments)))
			Expect(idle.Close()).To(Succeed())
			kept := MustSucceed(disk.Crash(fault.CrashConfig{}))
			re, closeRe := breakOpen(ctx, kept)
			// The image holds the Delete, so the reopen keeps it and removes the files
			// of each key.
			for _, k := range keys {
				Expect(re.RetrieveChannel(ctx, k)).Error().To(SatisfyAll(
					MatchError(cesium.ErrChannelNotFound),
					MatchError(ContainSubstring("channel <%d>: channel not found", k)),
				))
				Eventually(kept.Exists).WithArguments(strconv.Itoa(int(k))).
					Should(BeFalse(), "key %d", k)
			}
			closeRe()
			// The cut takes the Delete. Open skips breakData, whose channel file is
			// gone, and keeps the files of each key, so a second Delete removes them.
			cutImages(ctx, func(g Gomega, image xfs.FS, re *cesium.DB) {
				g.Expect(re.RetrieveChannel(ctx, breakData)).Error().
					To(MatchError(cesium.ErrChannelNotFound))
				g.Expect(breakSegments(image)).To(Equal(segments))
				for _, k := range keys {
					g.Expect(re.Keys()).To(ContainElement(SatisfyAll(
						HaveField("Key", k),
						HaveField("Deleted", false),
					)), "key %d", k)
				}
				g.Expect(re.Delete(keys)).To(Succeed())
				for _, k := range keys {
					g.Eventually(image.Exists).WithArguments(strconv.Itoa(int(k))).
						Should(BeFalse(), "key %d", k)
				}
			})
			h.let()
		},
			Entry("of the key alone", breakData),
			Entry("of the key and its index", breakData, breakIdx),
		)

		It("Should keep the file of a segment that a burying Tombstone empties", func(
			ctx SpecContext,
		) {
			deleted := make(chan error, 1)
			go func() {
				deleted <- db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{breakData},
					(0 * telem.SecondTS).Range(15*telem.SecondTS),
				)
			}()
			Eventually(h.held).WithTimeout(time.Minute).Should(BeClosed())
			Eventually(deleted).Should(
				Receive(Succeed()),
				"a DeleteTimeRange once its frame is durable",
			)
			Expect(idle.Close()).To(Succeed())
			Expect(durable(ctx)).To(Equal([]int64{20, 21, 22}))
			cutImages(ctx, func(g Gomega, _ xfs.FS, re *cesium.DB) {
				g.Expect(breakRead(ctx, re)).To(Equal([]int64{10, 11, 20, 21, 22}))
			})
			h.let()
		})
	})
