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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// stall holds the first file system call that match accepts after armed turns true,
// until release.
type stall struct {
	match   func(op, name string) bool
	entered chan struct{}
	release func()
	free    chan struct{}
	armed   atomic.Bool
}

func newStall(match func(op, name string) bool) *stall {
	s := &stall{
		match:   match,
		entered: make(chan struct{}, 1),
		free:    make(chan struct{}),
	}
	s.release = sync.OnceFunc(func() { close(s.free) })
	return s
}

func (s *stall) wait(op, name string) {
	if !s.match(op, name) || !s.armed.CompareAndSwap(true, false) {
		return
	}
	s.entered <- struct{}{}
	<-s.free
}

// stallFS calls its stall before each Open and Rename, in each directory.
type stallFS struct {
	xfs.FS
	s *stall
}

func (f stallFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return stallFS{FS: sub, s: f.s}, nil
}

func (f stallFS) Open(name string, flag int) (xfs.File, error) {
	f.s.wait("open", name)
	return f.FS.Open(name, flag)
}

func (f stallFS) Rename(oldPath, newPath string) error {
	f.s.wait("rename", newPath)
	return f.FS.Rename(oldPath, newPath)
}

var domainFileName = regexp.MustCompile(`^\d+\.domain$`)

var _ = Describe("Drop races", func() {
	// dirsOf returns the directories of fs that hold key, under its name or a name of a
	// removal.
	dirsOf := func(fs xfs.FS, key cesium.ChannelKey) []string {
		GinkgoHelper()
		name := strconv.Itoa(int(key))
		var dirs []string
		for _, info := range MustSucceed(fs.List("")) {
			if info.Name() == name || strings.HasPrefix(info.Name(), name+"-DELETE-") {
				dirs = append(dirs, info.Name())
			}
		}
		return dirs
	}
	createIndex := func(ctx SpecContext, db *cesium.DB) cesium.ChannelKey {
		GinkgoHelper()
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      key,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		return key
	}

	It("Should keep the files of a channel that a delete takes during a writer open "+
		"until the writer closes", func(ctx SpecContext) {
		s := newStall(func(op, name string) bool {
			return op == "open" && domainFileName.MatchString(name)
		})
		DeferCleanup(s.release)
		fs := xfs.NewMem()
		db := openDBOnFS(ctx, stallFS{FS: fs, s: s})
		stop := GoRun(ctx, db.Run)
		key := createIndex(ctx, db)
		type opened struct {
			w   *cesium.Writer
			err error
		}
		opens := make(chan opened, 1)
		s.armed.Store(true)
		go func() {
			w, err := db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Start:    10 * telem.SecondTS,
			})
			opens <- opened{w: w, err: err}
		}()
		Eventually(s.entered).Should(Receive())
		deleted := make(chan error, 1)
		go func() { deleted <- db.Delete([]cesium.ChannelKey{key}) }()
		Eventually(deleted).Should(Receive(BeNil()))
		s.release()
		var o opened
		Eventually(opens).Should(Receive(&o))
		Expect(o.err).ToNot(HaveOccurred())
		MustSucceed2(o.w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{key},
			[]telem.Series{telem.NewSeriesSecondsTSV(10, 11)},
		), nil))
		MustSucceed2(o.w.Commit(ctx, nil))
		Expect(o.w.Close()).To(Succeed())
		Expect(stop()).To(Succeed())
		Expect(db.Close()).To(Succeed())
		Expect(dirsOf(fs, key)).To(BeEmpty())
		db = mustOpenDBOnFS(ctx, fs)
		Expect(db.RetrieveChannel(ctx, key)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
	})

	It("Should wait in Close for the removal that a last close starts as Close begins",
		func(ctx SpecContext) {
			s := newStall(func(op, name string) bool {
				return op == "rename" && strings.Contains(name, "-DELETE-")
			})
			DeferCleanup(s.release)
			fs := xfs.NewMem()
			db := openDBOnFS(ctx, stallFS{FS: fs, s: s})
			stop := GoRun(ctx, db.Run)
			key := createIndex(ctx, db)
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{key},
				Bounds:   telem.TimeRangeMax,
			}))
			Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
			Expect(dirsOf(fs, key)).To(HaveLen(1))
			s.armed.Store(true)
			iterClosed := make(chan error, 1)
			go func() { iterClosed <- iter.Close() }()
			Eventually(s.entered).Should(Receive())
			Expect(stop()).To(Succeed())
			dbClosed := make(chan error, 1)
			go func() { dbClosed <- db.Close() }()
			Consistently(dbClosed).ShouldNot(Receive())
			s.release()
			Eventually(iterClosed).Should(Receive(BeNil()))
			Eventually(dbClosed).Should(Receive(BeNil()))
			Expect(dirsOf(fs, key)).To(BeEmpty())
		})
})
