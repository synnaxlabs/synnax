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
	"os"
	"path"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// crashPoint copies the disk at the first write to a log file once it is armed, as a
// crash just before that write leaves the disk, and keeps the path of the file that was
// synced last before it.
type crashPoint struct {
	mu         sync.Mutex
	root       xfs.FS
	armed      bool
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
	if !c.armed || c.image != nil {
		return
	}
	c.image = xfs.NewMem()
	c.err = xfs.CopyDir(c.root, c.image, "")
	c.synced = c.lastSynced
}

type crashPointFS struct {
	xfs.FS
	dir string
	c   *crashPoint
}

func (f crashPointFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return crashPointFS{FS: sub, dir: path.Join(f.dir, name), c: f.c}, nil
}

func (f crashPointFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return crashPointFile{File: file, path: path.Join(f.dir, name), c: f.c}, nil
}

type crashPointFile struct {
	xfs.File
	path string
	c    *crashPoint
}

func (f crashPointFile) WriteAt(p []byte, off int64) (int, error) {
	if strings.HasSuffix(f.path, ".log") {
		f.c.take()
	}
	return f.File.WriteAt(p, off)
}

func (f crashPointFile) Sync() error {
	err := f.File.Sync()
	if err == nil {
		f.c.mu.Lock()
		f.c.lastSynced = f.path
		f.c.mu.Unlock()
	}
	return err
}

var _ = Describe("A crash that zeroes a synced block", func() {
	DescribeTable("Should lose or refuse an earlier commit, never return it with "+
		"zeros, when a crash zeroes the block that a later write synced into its segment",
		func(ctx SpecContext, oneSession bool) {
			mem := xfs.NewMem()
			c := &crashPoint{root: mem}
			db := openDBOnFS(ctx, crashPointFS{FS: mem, c: c}, cesium.WithPointerLog())
			stop := StartRun(db.Run)
			clock, data := GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{clock, data}
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: clock, DataType: telem.Int64T},
			)).To(Succeed())
			// session writes and commits seconds, and arms c before its writer closes.
			// The
			// close syncs the segment files, then logs the commit.
			session := func(arm bool, seconds ...telem.TimeStamp) {
				GinkgoHelper()
				values := make([]int64, len(seconds))
				for i, s := range seconds {
					values[i] = int64(s)
				}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    clock,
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
				Expect(w.Close()).To(Succeed())
			}
			if oneSession {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    clock,
					Start:    telem.SecondTS,
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV[int64](1, 2, 3),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync()).To(Succeed())
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[int64](10),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				c.arm()
				Expect(w.Close()).To(Succeed())
			} else {
				session(false, 1, 2, 3)
				session(true, 10)
			}
			stop()
			Expect(db.Close()).To(Succeed())
			c.mu.Lock()
			image, synced, err := c.image, c.synced, c.err
			c.mu.Unlock()
			Expect(err).ToNot(HaveOccurred())
			Expect(image).ToNot(BeNil())
			Expect(synced).To(HaveSuffix(".seg"))
			// The newest sync before the crash wrote block 0 of synced. The disk never
			// wrote that block, so it reads as zeros.
			dir := MustSucceed(image.Sub(path.Dir(synced)))
			f := MustSucceed(dir.Open(path.Base(synced), os.O_RDWR))
			size := MustSucceed(f.Stat()).Size()
			MustSucceed(f.WriteAt(make([]byte, min(size, 4096)), 0))
			Expect(f.Close()).To(Succeed())

			re, err := cesium.Open(
				ctx,
				"",
				cesium.WithFS(image),
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(telem.Size(log.MinFileSize)),
			)
			if err != nil {
				Expect(err).To(beMarked(place.ErrCorrupt))
				return
			}
			DeferClose(re)
			StartRun(re.Run)
			fr, err := re.Read(ctx, telem.TimeRangeMax, clock, data)
			if err != nil {
				Expect(err).To(beMarked(place.ErrCorrupt))
				return
			}
			var (
				stamps []telem.TimeStamp
				values []int64
			)
			for _, s := range fr.Get(clock).Series {
				stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
			}
			for _, s := range fr.Get(data).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			// The commit of the second session is not durable. The first sync that
			// changed block 0 was the one of the first commit, so the engine can lose
			// that commit, but must not return it with the bytes that the disk lost.
			Expect(values).To(Or(BeEmpty(), Equal([]int64{1, 2, 3})))
			Expect(stamps).To(Or(BeEmpty(), Equal([]telem.TimeStamp{
				telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
			})))
		},
		Entry("in a later session that took over the segment", false),
		Entry("in a later commit of the same session", true),
	)
})
