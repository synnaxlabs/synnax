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
	"fmt"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var errPartRead = errors.New("part read failed")

// unreadFS fails each read of a part file while failing is set.
type unreadFS struct {
	fs.FS
	mu      sync.Mutex
	failing bool
}

func (f *unreadFS) Sub(name string) (fs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *unreadFS) Open(name string, flag int) (fs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".part") {
		return file, err
	}
	return &unreadFile{File: file, fs: f}, nil
}

func (f *unreadFS) fail(failing bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failing = failing
}

type unreadFile struct {
	fs.File
	fs *unreadFS
}

func (f *unreadFile) ReadAt(p []byte, off int64) (int, error) {
	f.fs.mu.Lock()
	failing := f.fs.failing
	f.fs.mu.Unlock()
	if failing {
		return 0, errPartRead
	}
	return f.File.ReadAt(p, off)
}

var _ = Describe("Unread parts", func() {
	It("Should commit each switch while a part fails its reads, and keep a record "+
		"that a delete cuts in the part dead in a read and after a reopen",
		func(ctx SpecContext) {
			gate := &gateFS{FS: fs.NewMem()}
			root := &unreadFS{FS: gate}
			clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			var (
				mu     sync.Mutex
				failed []error
			)
			open := func() *cesium.DB {
				GinkgoHelper()
				db := MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(root),
					cesium.WithPointerLog(),
					cesium.WithClock(clock),
					cesium.WithLogFileSize(minLogFileSize),
					cesium.WithPartSize(telem.Byte),
					cesium.WithErrorHandler(func(err error) {
						mu.Lock()
						defer mu.Unlock()
						failed = append(failed, err)
					}),
				))
				return db
			}
			failures := func() []error {
				mu.Lock()
				defer mu.Unlock()
				return append([]error(nil), failed...)
			}
			// commit advances the clock past the age of a log until the head of
			// generation exists.
			commit := func(generation uint64) {
				GinkgoHelper()
				clock.Advance(25 * time.Hour)
				Eventually(func() (bool, error) {
					return root.Exists(fmt.Sprintf("%016x.head", generation))
				}).Should(BeTrue())
			}
			// readsLive checks that a read of every sample of key 1 gives the samples
			// at 10 s and 20 s, and not the sample at 1 s that the delete cut.
			readsLive := func(db *cesium.DB) {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
				Expect(fr.Get(1).Series).To(ConsistOf(
					MatchSeriesDataV(10*telem.SecondTS),
					MatchSeriesDataV(20*telem.SecondTS),
				))
			}
			db := open()
			stop := StartRun(db.Run)
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      1,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			for _, ts := range []telem.TimeStamp{telem.SecondTS, 10 * telem.SecondTS} {
				Expect(write(ctx, db, ts, telem.UnaryFrame(
					cesium.ChannelKey(1),
					telem.NewSeries([]telem.TimeStamp{ts}),
				))).To(Succeed())
			}
			commit(2)
			// Cut the record after the snapshot and before the delete needs the part.
			resume := gate.arm(".part")
			clock.Advance(25 * time.Hour)
			Eventually(gate.waiting).Should(BeClosed())
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{1},
				telem.TimeRange{Start: telem.SecondTS, End: 2 * telem.SecondTS},
			)).To(Succeed())
			root.fail(true)
			resume()
			Eventually(func() (bool, error) {
				return root.Exists("0000000000000003.head")
			}).Should(BeTrue())
			Expect(root.Exists("0000000000000001.part")).To(BeTrue())
			commit(4)
			Expect(write(ctx, db, 20*telem.SecondTS, telem.UnaryFrame(
				cesium.ChannelKey(1),
				telem.NewSeries([]telem.TimeStamp{20 * telem.SecondTS}),
			))).To(Succeed())
			commit(5)
			Eventually(func() (bool, error) {
				return root.Exists("0000000000000003.log")
			}).Should(BeFalse())
			unread := SatisfyAll(
				MatchError(cesium.ErrPartReadFailed),
				MatchError(errPartRead),
				MatchError(ContainSubstring("part 1")),
			)
			Eventually(failures).Should(ConsistOf(unread, unread))
			Expect(root.Exists("0000000000000001.part")).To(BeTrue())
			root.fail(false)
			readsLive(db)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			db = open()
			stop = StartRun(db.Run)
			DeferCleanup(func(ctx SpecContext) {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			})
			readsLive(db)
			Expect(failures()).To(HaveLen(2))
		})
})
