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
	"os"
	"path"
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// crashPoint copies the disk at the first write to a log file after a segment sync
// once it is armed, as a crash just before that write leaves the disk, and keeps the
// path of that segment file. The log owner writes and syncs idle marks in the
// background, so a log write or sync before the segment sync is not the crash point.
type crashPoint struct {
	mu         sync.Mutex
	root       xfs.FS
	armed      bool
	segSynced  bool
	image      xfs.FS
	err        error
	lastSynced string
	synced     string
}

func (c *crashPoint) arm() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.armed = true
}

func (c *crashPoint) take() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.segSynced || c.image != nil {
		return
	}
	c.image = xfs.NewMem()
	c.err = xfs.CopyDir(c.root, c.image, "")
	c.synced = c.lastSynced
}

var _ = Describe("A crash that zeroes a synced block", func() {
	// crashImage writes and commits in one session, or in two, and returns the disk at
	// the first log write after the last commit, with the segment file that the newest
	// sync before it wrote.
	crashImage := func(ctx SpecContext, oneSession bool) (xfs.FS, string) {
		GinkgoHelper()
		mem := xfs.NewMem()
		c := &crashPoint{root: mem}
		disk := fstestutil.Intercept(mem)
		disk.Add(logWrite, func(_ *fstestutil.Call, next func() error) error {
			c.take()
			return next()
		})
		disk.Add(segmentSync, func(call *fstestutil.Call, next func() error) error {
			err := next()
			if err == nil {
				c.mu.Lock()
				defer c.mu.Unlock()
				c.lastSynced, c.segSynced = call.Path, c.armed
			}
			return err
		})
		db := openDBOnFS(ctx, disk)
		stop := StartRun(db.Run)
		clock, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{clock, data}
		// session writes and commits seconds, and arms c before its writer closes.
		// The close syncs the segment files, then logs the commit.
		session := func(arm bool, seconds ...telem.TimeStamp) {
			GinkgoHelper()
			values := make([]int64, len(seconds))
			for i, s := range seconds {
				values[i] = int64(s)
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    clock,
				Types:    testutil.Types(withIndex(clock, data, telem.Int64T)...),
				Start:    seconds[0] * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeries(values),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			if arm {
				c.arm()
			}
			Expect(w.Close(ctx)).To(Succeed())
		}
		if oneSession {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    clock,
				Types:    testutil.Types(withIndex(clock, data, telem.Int64T)...),
				Start:    telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[int64](1, 2, 3),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10),
				telem.NewSeriesV[int64](10),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			c.arm()
			Expect(w.Close(ctx)).To(Succeed())
		} else {
			session(false, 1, 2, 3)
			session(true, 10)
		}
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		c.mu.Lock()
		image, synced, err := c.image, c.synced, c.err
		c.mu.Unlock()
		Expect(err).ToNot(HaveOccurred())
		Expect(image).ToNot(BeNil())
		Expect(synced).To(HaveSuffix(".seg"))
		return image, synced
	}

	DescribeTable("Should open and report the segment, when a crash zeroes the block "+
		"that a later write synced into it",
		func(ctx SpecContext, oneSession bool) {
			image, synced := crashImage(ctx, oneSession)
			// The newest sync before the crash wrote block 0 of synced. The disk never
			// wrote that block, so it reads as zeros.
			dir := MustSucceed(image.Sub(path.Dir(synced)))
			f := MustSucceed(dir.Open(path.Base(synced), os.O_RDWR))
			size := MustSucceed(f.Stat()).Size()
			MustSucceed(f.WriteAt(make([]byte, min(size, 4096)), 0))
			Expect(f.Close()).To(Succeed())

			reported := make(chan error, 4)
			re := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(image), heldIdentity(image),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithErrorHandler(func(err error) { reported <- err }),
			))
			DeferCloseContext(re)
			id := MustSucceed(strconv.ParseUint(
				strings.TrimSuffix(path.Base(synced), ".seg"),
				16,
				64,
			))
			named := fmt.Sprintf(
				"segment %d of channel %s",
				id,
				path.Base(path.Dir(synced)),
			)
			Expect(reported).To(Receive(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(named)),
			)))
			Expect(reported).ToNot(Receive())
		},
		Entry("in a later session that took over the segment", false),
		Entry("in a later commit of the same session", true),
	)

	It("Should open and report the cause of a tail that cannot be read after an "+
		"unclean stop", func(ctx SpecContext) {
		image, synced := crashImage(ctx, true)
		fault := errors.New("read fault")
		reported := make(chan error, 4)
		unreadable := fstestutil.Intercept(image)
		failEach(unreadable, func(c *fstestutil.Call) bool {
			return c.Op == fstestutil.OpReadAt && strings.HasSuffix(c.Path, ".seg")
		}, fault)
		re := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(unreadable), heldIdentity(image),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithErrorHandler(func(err error) { reported <- err }),
		))
		DeferCloseContext(re)
		id := MustSucceed(strconv.ParseUint(
			strings.TrimSuffix(path.Base(synced), ".seg"),
			16,
			64,
		))
		named := fmt.Sprintf(
			"segment %d of channel %s",
			id,
			path.Base(path.Dir(synced)),
		)
		var err error
		Expect(reported).To(Receive(&err))
		Expect(err).To(SatisfyAll(
			MatchError(fault),
			MatchError(ContainSubstring(named)),
			Not(beMarked(place.ErrCorrupt)),
		))
		Expect(reported).ToNot(Receive())
	})
})
