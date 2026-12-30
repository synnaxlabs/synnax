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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

// segmentFile returns the name in fs of the one segment file of key.
func segmentFile(fs xfs.FS, key cesium.ChannelKey) string {
	GinkgoHelper()
	dir := strconv.FormatUint(uint64(key), 10)
	var segs []string
	for _, e := range MustSucceed(fs.List(dir)) {
		if strings.HasSuffix(e.Name(), ".seg") {
			segs = append(segs, e.Name())
		}
	}
	Expect(segs).To(HaveLen(1))
	return dir + "/" + segs[0]
}

// openSegment opens the one segment file of key on fs for reads and writes.
func openSegment(fs xfs.FS, key cesium.ChannelKey) xfs.File {
	GinkgoHelper()
	return MustSucceed(fs.Open(segmentFile(fs, key), os.O_RDWR))
}

// flip flips the low bit of the byte at file offset off of the one segment of key.
func flip(fs xfs.FS, key cesium.ChannelKey, off int64) {
	GinkgoHelper()
	f := openSegment(fs, key)
	b := make([]byte, 1)
	MustSucceed(f.ReadAt(b, off))
	b[0] ^= 1
	MustSucceed(f.WriteAt(b, off))
	Expect(f.Close()).To(Succeed())
}

// openFS counts the open files of its tree, and refuses to remove or rename a file or
// directory that holds an open file, as Windows does.
type openFS struct {
	xfs.FS
	dir   string
	count *openCount
}

type openCount struct {
	mu    sync.Mutex
	files map[string]int
	// segments counts the open segment files, and peak is the most at once.
	segments, peak int
}

func newOpenFS(fs xfs.FS) *openFS {
	return &openFS{FS: fs, count: &openCount{files: map[string]int{}}}
}

func (f *openFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	full, c := path.Join(f.dir, name), f.count
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files[full]++
	if strings.HasSuffix(full, ".seg") {
		c.segments++
		c.peak = max(c.peak, c.segments)
	}
	return &openFile{File: file, name: full, count: c}, nil
}

func (f *openFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &openFS{FS: sub, dir: path.Join(f.dir, name), count: f.count}, nil
}

func (f *openFS) Remove(name string) error {
	if n := f.openUnder(path.Join(f.dir, name)); n != "" {
		return errors.Newf("remove of %s, which holds the open file %s", name, n)
	}
	return f.FS.Remove(name)
}

func (f *openFS) Rename(name, to string) error {
	if n := f.openUnder(path.Join(f.dir, name)); n != "" {
		return errors.Newf("rename of %s, which holds the open file %s", name, n)
	}
	return f.FS.Rename(name, to)
}

// openAll returns each open file.
func (f *openFS) openAll() []string {
	f.count.mu.Lock()
	defer f.count.mu.Unlock()
	return lo.Keys(lo.PickBy(f.count.files, func(_ string, open int) bool {
		return open != 0
	}))
}

// openUnder returns an open file at or under name, or "" when none is open.
func (f *openFS) openUnder(name string) string {
	f.count.mu.Lock()
	defer f.count.mu.Unlock()
	for n, open := range f.count.files {
		if open > 0 && (n == name || strings.HasPrefix(n, name+"/")) {
			return n
		}
	}
	return ""
}

// resetPeak makes the open segment files now the peak.
func (f *openFS) resetPeak() {
	f.count.mu.Lock()
	defer f.count.mu.Unlock()
	f.count.peak = f.count.segments
}

func (f *openFS) peak() int {
	f.count.mu.Lock()
	defer f.count.mu.Unlock()
	return f.count.peak
}

type openFile struct {
	xfs.File
	name  string
	count *openCount
}

func (f *openFile) Close() error {
	c := f.count
	c.mu.Lock()
	c.files[f.name]--
	if strings.HasSuffix(f.name, ".seg") {
		c.segments--
	}
	c.mu.Unlock()
	return f.File.Close()
}

// readGateFS counts the opens of each file of its tree, and holds the first ReadAt of a
// file under prefix, once armed, until release closes.
type readGateFS struct {
	xfs.FS
	dir string
	g   *readGate
}

type readGate struct {
	mu               sync.Mutex
	opens            map[string]int
	prefix           string
	armed            bool
	entered, release chan struct{}
}

func newReadGateFS(fs xfs.FS) *readGateFS {
	return &readGateFS{FS: fs, g: &readGate{
		opens:   map[string]int{},
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}}
}

func (f *readGateFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	full := path.Join(f.dir, name)
	f.g.mu.Lock()
	f.g.opens[full]++
	f.g.mu.Unlock()
	return &readGateFile{File: file, name: full, g: f.g}, nil
}

func (f *readGateFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &readGateFS{FS: sub, dir: path.Join(f.dir, name), g: f.g}, nil
}

// arm makes the next ReadAt of a file under prefix wait for release, and counts opens
// from zero.
func (f *readGateFS) arm(prefix string) {
	f.g.mu.Lock()
	defer f.g.mu.Unlock()
	f.g.prefix, f.g.armed = prefix, true
	clear(f.g.opens)
}

// segmentOpensUnder returns the opens of the segment files under prefix since arm.
func (f *readGateFS) segmentOpensUnder(prefix string) int {
	f.g.mu.Lock()
	defer f.g.mu.Unlock()
	n := 0
	for name, opens := range f.g.opens {
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".seg") {
			n += opens
		}
	}
	return n
}

type readGateFile struct {
	xfs.File
	name string
	g    *readGate
}

func (f *readGateFile) ReadAt(p []byte, off int64) (int, error) {
	g := f.g
	g.mu.Lock()
	hold := g.armed && strings.HasPrefix(f.name, g.prefix)
	if hold {
		g.armed = false
	}
	g.mu.Unlock()
	if hold {
		close(g.entered)
		<-g.release
	}
	return f.File.ReadAt(p, off)
}

// errRemoveRefused is the error of a remove that refuseFS refuses.
var errRemoveRefused = errors.New("remove refused")

// refuseFS refuses each remove of a file under its prefix, once one is set.
type refuseFS struct {
	xfs.FS
	dir    string
	prefix *atomic.Pointer[string]
}

func newRefuseFS(fs xfs.FS) *refuseFS {
	return &refuseFS{FS: fs, prefix: &atomic.Pointer[string]{}}
}

func (f *refuseFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &refuseFS{FS: sub, dir: path.Join(f.dir, name), prefix: f.prefix}, nil
}

func (f *refuseFS) Remove(name string) error {
	if p := f.prefix.Load(); p != nil && strings.HasPrefix(path.Join(f.dir, name), *p) {
		return errRemoveRefused
	}
	return f.FS.Remove(name)
}

// unreadFS fails each read of a file whose name ends with failing, unless that is
// empty.
type unreadFS struct {
	xfs.FS
	mu      sync.Mutex
	failing string
	// left is the count of reads that still fail, or zero when each read fails.
	left int
	// opening names the file whose next opens fail, and opens counts them.
	opening string
	opens   int
}

func (f *unreadFS) Sub(name string) (xfs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *unreadFS) Open(name string, flag int) (xfs.File, error) {
	f.mu.Lock()
	fails := f.opens > 0 && strings.HasSuffix(name, f.opening)
	if fails {
		f.opens--
	}
	f.mu.Unlock()
	if fails {
		return nil, errPartOpen
	}
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".part") {
		return file, err
	}
	return &unreadFile{File: file, fs: f, name: name}, nil
}

func (f *unreadFS) fail(failing string) { f.failReads(failing, 0) }

// failReads fails the next n reads of a file whose name ends with failing, or each one
// when n is zero.
func (f *unreadFS) failReads(failing string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failing, f.left = failing, n
}

// failOpens fails the next n opens of a file whose name ends with opening.
func (f *unreadFS) failOpens(opening string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opening, f.opens = opening, n
}

// opensLeft returns the count of opens that still fail.
func (f *unreadFS) opensLeft() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opens
}

// readsLeft returns the count of reads that still fail.
func (f *unreadFS) readsLeft() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.left
}

type unreadFile struct {
	xfs.File
	fs   *unreadFS
	name string
}

func (f *unreadFile) ReadAt(p []byte, off int64) (int, error) {
	f.fs.mu.Lock()
	fails := f.fs.failing != "" && strings.HasSuffix(f.name, f.fs.failing)
	if fails && f.fs.left > 0 {
		if f.fs.left--; f.fs.left == 0 {
			f.fs.failing = ""
		}
	}
	f.fs.mu.Unlock()
	if fails {
		return 0, errPartRead
	}
	return f.File.ReadAt(p, off)
}
