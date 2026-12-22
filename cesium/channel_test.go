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
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channel", Ordered, func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var db *cesium.DB
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				db = mustOpenDBOnFS(ctx, openFS())
			})
			Describe("Variable Channel Lifecycle", func() {
				// writeWords writes two words to data on idx.
				writeWords := func(ctx SpecContext, idx, data cesium.ChannelKey) {
					GinkgoHelper()
					Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11),
							telem.NewSeriesV("a", "bb"),
						},
					), withIndex(idx, data, telem.StringT)...)).To(Succeed())
				}
				It(
					"Should write and read a variable channel",
					func(ctx SpecContext) {
						var (
							idx  = GenerateChannelKey()
							data = GenerateChannelKey()
						)
						writeWords(ctx, idx, data)
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
						Expect(f.Get(data).Series).To(HaveLen(1))
						s := f.Get(data).Series[0]
						Expect(s.DataType).To(Equal(telem.StringT))
						Expect(s.Data).To(Equal(telem.NewSeriesV("a", "bb").Data))
					},
				)
				It("Should delete a variable channel", func(ctx SpecContext) {
					var (
						idx  = GenerateChannelKey()
						data = GenerateChannelKey()
					)
					writeWords(ctx, idx, data)
					Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
					Expect(db.Keys()).ToNot(ContainElement(SatisfyAll(
						HaveField("Key", data),
						HaveField("Deleted", false),
					)))
				})
			})
		})
	}
})

// syncHold holds each file sync from its arm until its release. With dirs, it holds
// only the syncs of the files below a directory named in dirs.
type syncHold struct {
	armed   atomic.Bool
	once    sync.Once
	dirs    []string
	held    chan struct{}
	release chan struct{}
}

// holds reports whether h holds the syncs of the file at name.
func (h *syncHold) holds(name string) bool {
	return len(h.dirs) == 0 || slices.ContainsFunc(
		strings.Split(name, "/"),
		func(dir string) bool { return slices.Contains(h.dirs, dir) },
	)
}

func (h *syncHold) wait() {
	if !h.armed.Load() {
		return
	}
	h.once.Do(func() { close(h.held) })
	<-h.release
}

type holdSyncFile struct {
	fs.File
	h *syncHold
}

func (f holdSyncFile) Sync() error {
	f.h.wait()
	return f.File.Sync()
}

// holdSyncFS holds every file sync of the file system that it wraps with h.
type holdSyncFS struct {
	fs.FS
	h   *syncHold
	dir string
}

func (f holdSyncFS) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	return holdSyncFS{FS: sub, h: f.h, dir: path.Join(f.dir, name)}, err
}

func (f holdSyncFS) Open(name string, flag int) (fs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if !f.h.holds(path.Join(f.dir, name)) {
		return file, nil
	}
	return holdSyncFile{File: file, h: f.h}, nil
}
