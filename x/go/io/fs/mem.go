// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs/internal/invariants"
)

const sep = "/"

// NewMem returns a new memory-backed FS implementation.
func NewMem() *MemFS { return &MemFS{root: newRootMemNode()} }

// MemFS implements FS.
type MemFS struct {
	root *memNode
	mu   sync.Mutex
}

var _ FS = &MemFS{}

// Open implements FS.Open.
func (y *MemFS) Open(fullName string, flag int) (File, error) {
	var ret *memFile
	if err := y.walk(fullName, func(dir *memNode, frag string, final bool) error {
		if !final {
			return nil
		}
		if frag == "" {
			return errors.New("memfs: empty filename")
		}
		if n := dir.children[frag]; n != nil {
			// file exists
			if flag&os.O_CREATE != 0 && flag&os.O_EXCL != 0 {
				return &os.PathError{Op: "open", Path: fullName, Err: syscall.EEXIST}
			}
			if n.isDir && flag&(os.O_WRONLY|os.O_RDWR) != 0 {
				return &os.PathError{Op: "open", Path: fullName, Err: syscall.EISDIR}
			}

			if flag&os.O_TRUNC != 0 {
				n.mu.Lock()
				n.truncate(0)
				n.touch()
				n.mu.Unlock()
			}

			ret = &memFile{
				fs:        y,
				n:         n,
				read:      flag&os.O_WRONLY == 0,
				write:     flag&os.O_WRONLY != 0 || flag&os.O_RDWR != 0,
				appending: flag&os.O_APPEND != 0,
			}
			return nil
		}
		// file does not exist
		if flag&os.O_CREATE == 0 {
			return &os.PathError{Op: "open", Path: fullName, Err: os.ErrNotExist}
		}

		node := &memNode{name: frag}
		dir.children[frag] = node
		ret = &memFile{
			fs:        y,
			n:         node,
			read:      flag&os.O_WRONLY == 0,
			write:     flag&os.O_WRONLY != 0 || flag&os.O_RDWR != 0,
			appending: flag&os.O_APPEND != 0,
		}
		return nil
	}); err != nil {
		return nil, err
	}
	ret.n.refs.Add(1)
	return ret, nil
}

// Sub implements FS.Sub.
func (y *MemFS) Sub(name string) (FS, error) {
	if err := y.walk(name, func(dir *memNode, frag string, final bool) error {
		if frag == "" {
			if final {
				return nil
			}
			return errors.New("memfs: empty filename")
		}
		child := dir.children[frag]
		if child == nil {
			dir.children[frag] = &memNode{
				name:     frag,
				children: make(map[string]*memNode),
				isDir:    true,
			}
			return nil
		}
		if !child.isDir {
			return &os.PathError{
				Op:   "open",
				Path: name,
				Err:  syscall.ENOTDIR,
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return &subFS{dir: name, FS: y}, nil
}

// Exists implements FS.Exists.
func (y *MemFS) Exists(name string) (bool, error) {
	_, err := y.Stat(name)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

// Remove implements FS.Remove.
func (y *MemFS) Remove(fullName string) error {
	if lastDot(fullName) {
		return &os.PathError{Op: "remove", Path: fullName, Err: syscall.EINVAL}
	}
	if err := y.walk(fullName, func(dir *memNode, frag string, final bool) error {
		if !final {
			return nil
		}
		if frag == "" {
			return errors.New("memfs: empty filename")
		}
		if _, ok := dir.children[frag]; !ok {
			return nil
		}
		delete(dir.children, frag)
		return nil
	}); err != nil &&
		// Match os.RemoveAll which returns a nil error even if the parent directories
		// don't exist.
		!errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Rename implements FS.Rename.
func (y *MemFS) Rename(oldName, newName string) error {
	if lastDot(oldName) {
		return &os.LinkError{
			Op:  "rename",
			Old: oldName,
			New: newName,
			Err: syscall.EINVAL,
		}
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	var (
		target     *memNode
		targetFrag string
		ancestors  []*memNode
	)
	if err := y.walkLocked(newName, func(dir *memNode, frag string, final bool) error {
		ancestors = append(ancestors, dir)
		if !final {
			return nil
		}
		if frag == "" {
			return errors.New("memfs: empty filename")
		}
		target, targetFrag = dir, frag
		return nil
	}); err != nil {
		return err
	}
	return y.walkLocked(oldName, func(dir *memNode, frag string, final bool) error {
		if !final {
			return nil
		}
		if frag == "" {
			return errors.New("memfs: empty filename")
		}
		n := dir.children[frag]
		if n == nil {
			return &os.PathError{Op: "open", Path: oldName, Err: os.ErrNotExist}
		}
		if slices.Contains(ancestors, n) {
			return &os.LinkError{
				Op:  "rename",
				Old: oldName,
				New: newName,
				Err: errors.New("memfs: cannot move a directory into itself"),
			}
		}
		if err := renameOverError(n, target.children[targetFrag]); err != nil {
			return &os.LinkError{Op: "rename", Old: oldName, New: newName, Err: err}
		}
		delete(dir.children, frag)
		target.children[targetFrag] = n
		n.name = targetFrag
		return nil
	})
}

// renameOverError returns the error of a disk for a rename of n over old, or nil when
// the rename can replace old. As os.Rename, it refuses to replace a directory, and to
// put a directory in place of a file.
func renameOverError(n, old *memNode) error {
	switch {
	case old == nil || old == n:
		return nil
	case old.isDir:
		return syscall.EEXIST
	case n.isDir:
		return syscall.ENOTDIR
	}
	return nil
}

// SyncDir implements FS.SyncDir. A MemFS holds nothing durable, so SyncDir only checks
// name.
func (y *MemFS) SyncDir(name string) error {
	err := y.walk(name+sep, func(*memNode, string, bool) error { return nil })
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		pathErr.Op, pathErr.Path = "sync", name
	}
	return err
}

// List returns a list of files in the directory sorted by filename.
func (y *MemFS) List(dirname string) ([]os.FileInfo, error) {
	if !strings.HasSuffix(dirname, sep) {
		dirname += sep
	}
	var ret []os.FileInfo
	if err := y.walk(dirname, func(dir *memNode, frag string, final bool) error {
		if !final {
			return nil
		}
		if frag != "" {
			panic("unreachable")
		}
		ret = make([]os.FileInfo, 0, len(dir.children))
		for _, s := range dir.children {
			ret = append(ret, s.info())
		}
		return nil
	}); err != nil {
		return nil, err
	}
	sort.SliceStable(ret, func(i, j int) bool { return ret[i].Name() < ret[j].Name() })
	return ret, nil
}

// Stat implements FS.Stat.
func (y *MemFS) Stat(name string) (os.FileInfo, error) {
	var info os.FileInfo
	if err := y.walk(name, func(dir *memNode, frag string, final bool) error {
		if !final {
			return nil
		}
		if frag == "" {
			return errors.New("memfs: empty filename")
		}
		n := dir.children[frag]
		if n == nil {
			return &os.PathError{Op: "stat", Path: name, Err: os.ErrNotExist}
		}
		info = n.info()
		return nil
	}); err != nil {
		if pe, ok := errors.AsType[*os.PathError](err); ok {
			pe.Op = "stat"
		}
		return nil, err
	}
	return info, nil
}

const memChunkSize = 1 << 20

// memNode holds a file's data or a directory's children.
type memNode struct {
	children map[string]*memNode
	name     string
	// mu guards the data, size, and modTime of a file. MemFS.mu guards the children of
	// a directory.
	mu struct {
		modTime time.Time
		// chunks holds the file in parts of memChunkSize bytes, so that a file grows
		// with no copy of the bytes before its last part. The bytes of a part past the
		// end of its chunk are zeros that the node does not hold. Zeros written there
		// change only size, so a file that a disk preallocates costs no memory.
		chunks [][]byte
		// first is the storage of chunks for a file of one chunk, so that a write to a
		// small file allocates only its bytes.
		first [1][]byte
		size  int64
		sync.Mutex
	}
	refs  atomic.Int32
	isDir bool
}

func newRootMemNode() *memNode {
	return &memNode{name: sep, children: make(map[string]*memNode), isDir: true}
}

// info returns the state of f at the time of the call, as os.Stat does. The caller
// must hold MemFS.mu, which guards the name of f.
func (f *memNode) info() os.FileInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return memInfo{
		name:    f.name,
		size:    f.mu.size,
		modTime: f.mu.modTime,
		isDir:   f.isDir,
	}
}

// touch advances the modification time. The caller must hold f.mu. The new time is
// always strictly after the old one: the Windows wall clock is too coarse to separate
// writes landing in the same tick, and callers detect a change by comparing mod times.
func (f *memNode) touch() {
	now := time.Now()
	if !now.After(f.mu.modTime) {
		now = f.mu.modTime.Add(time.Nanosecond)
	}
	f.mu.modTime = now
}

// readAt copies the bytes of f from off into p, up to the size of f, and returns their
// number. The caller must hold f.mu.
func (f *memNode) readAt(p []byte, off int64) int {
	n := int(max(min(int64(len(p)), f.mu.size-off), 0))
	for rest := p[:n]; len(rest) > 0; {
		i, at := int(off/memChunkSize), int(off%memChunkSize)
		part := rest[:min(len(rest), memChunkSize-at)]
		held := 0
		if i < len(f.mu.chunks) && at < len(f.mu.chunks[i]) {
			held = copy(part, f.mu.chunks[i][at:])
		}
		clear(part[held:])
		rest, off = rest[len(part):], off+int64(len(part))
	}
	return n
}

// writeAt puts p in f at off. Zeros past the held bytes of a chunk change only the size
// of f. The caller must hold f.mu.
func (f *memNode) writeAt(p []byte, off int64) {
	f.mu.size = max(f.mu.size, off+int64(len(p)))
	for len(p) > 0 {
		i, at := int(off/memChunkSize), int(off%memChunkSize)
		part := p[:min(len(p), memChunkSize-at)]
		f.writeChunk(i, at, part)
		p, off = p[len(part):], off+int64(len(part))
	}
}

// writeChunk puts p in chunk i of f at the offset at. p must fit in the chunk, and the
// caller must hold f.mu.
func (f *memNode) writeChunk(i, at int, p []byte) {
	held := 0
	if i < len(f.mu.chunks) {
		held = len(f.mu.chunks[i])
	}
	if at >= held && allZero(p) {
		return
	}
	if f.mu.chunks == nil {
		f.mu.chunks = f.mu.first[:0]
	}
	if n := i + 1 - len(f.mu.chunks); n > 0 {
		f.mu.chunks = append(f.mu.chunks, make([][]byte, n)...)
		// A list that moved off first must not keep the old bytes of its chunk alive.
		f.mu.first[0] = nil
	}
	if end := at + len(p); end > held {
		f.mu.chunks[i] = append(f.mu.chunks[i], make([]byte, end-held)...)
	}
	copy(f.mu.chunks[i][at:], p)
}

// truncate sets the size of f and drops the held bytes past it. The caller must hold
// f.mu.
func (f *memNode) truncate(size int64) {
	f.mu.size = size
	i, at := int(size/memChunkSize), int(size%memChunkSize)
	if i >= len(f.mu.chunks) {
		return
	}
	f.mu.chunks[i] = f.mu.chunks[i][:min(at, len(f.mu.chunks[i]))]
	clear(f.mu.chunks[i+1:])
	f.mu.chunks = f.mu.chunks[:i+1]
}

// zeroBlock is the block of zeros that allZero compares against.
var zeroBlock [64 << 10]byte

func allZero(p []byte) bool {
	for len(p) > 0 {
		n := min(len(p), len(zeroBlock))
		if !bytes.Equal(p[:n], zeroBlock[:n]) {
			return false
		}
		p = p[n:]
	}
	return true
}

// memInfo implements os.FileInfo.
type memInfo struct {
	modTime time.Time
	name    string
	size    int64
	isDir   bool
}

const standardPerm = UserRWX | GroupRX | OtherRX

func (i memInfo) IsDir() bool { return i.isDir }

func (i memInfo) ModTime() time.Time { return i.modTime }

func (i memInfo) Mode() os.FileMode {
	if i.isDir {
		return os.ModeDir | standardPerm
	}
	return standardPerm
}

func (i memInfo) Name() string { return i.name }

func (i memInfo) Size() int64 { return i.size }

func (i memInfo) Sys() any { return nil }

// walk walks the directory tree for the fullname, calling f at each step. If f returns
// an error, the walk will be aborted and return that same error.
//
// Each walk is atomic: y's mutex is held for the entire operation, including all calls
// to f.
//
// dir is the directory at that step, frag is the name fragment, and final is whether it
// is the final step. For example, walking "/foo/bar/x" will result in 3 calls to f:
//   - "/", "foo", false
//   - "/foo/", "bar", false
//   - "/foo/bar/", "x", true
//
// Similarly, walking "/y/z/", with a trailing slash, will result in 3 calls to f:
//   - "/", "y", false
//   - "/y/", "z", false
//   - "/y/z/", "", true
func (y *MemFS) walk(fullname string, f func(*memNode, string, bool) error) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	return y.walkLocked(fullname, f)
}

// walkLocked is walk for a caller that holds y.mu.
func (y *MemFS) walkLocked(
	fullname string,
	f func(*memNode, string, bool) error,
) error {
	// For memfs, the current working directory is the same as the root directory, so we
	// strip off any leading "/"s to make fullname a relative path, and the walk starts
	// at y.root.
	for len(fullname) > 0 && fullname[0] == sep[0] {
		fullname = fullname[1:]
	}
	fullname = dropDots(fullname)
	dir := y.root

	for {
		frag, remaining := fullname, ""
		i := strings.IndexRune(fullname, rune(sep[0]))
		final := i < 0
		if !final {
			frag, remaining = fullname[:i], fullname[i+1:]
			for len(remaining) > 0 && remaining[0] == sep[0] {
				remaining = remaining[1:]
			}
		}
		if err := f(dir, frag, final); err != nil {
			return err
		}
		if final {
			break
		}
		child := dir.children[frag]
		if child == nil {
			return &os.PathError{Op: "open", Path: fullname, Err: os.ErrNotExist}
		}
		if !child.isDir {
			return &os.PathError{
				Op:   "open",
				Path: fullname,
				Err:  syscall.ENOTDIR,
			}
		}
		dir, fullname = child, remaining
	}
	return nil
}

// lastDot reports whether the last element of name is ".". A disk refuses to remove or
// rename such a name.
func lastDot(name string) bool {
	return name == "." || strings.HasSuffix(name, sep+".")
}

// dropDots removes each "." element from name. Such an element names the directory that
// holds it.
func dropDots(name string) string {
	if name != "." && !strings.HasPrefix(name, "./") &&
		!strings.HasSuffix(name, "/.") && !strings.Contains(name, "/./") {
		return name
	}
	elems := slices.DeleteFunc(
		strings.Split(name, sep),
		func(elem string) bool { return elem == "." },
	)
	return strings.Join(elems, sep)
}

// memFile is a reader or writer of a node's data, and implements File.
type memFile struct {
	fs          *MemFS
	n           *memNode
	rpos        int
	wpos        int
	read, write bool
	appending   bool
}

var _ File = (*memFile)(nil)

func (f *memFile) Close() error {
	if n := f.n.refs.Add(-1); n < 0 {
		panic(fmt.Sprintf("memfs: close of unopened file: %d", n))
	}
	f.n = nil
	return nil
}

func (f *memFile) Read(p []byte) (int, error) {
	if !f.read {
		return 0, errors.New("memfs: file was not opened for reading")
	}
	if f.n.isDir {
		return 0, errors.New("memfs: cannot read a directory")
	}
	f.n.mu.Lock()
	defer f.n.mu.Unlock()
	if int64(f.rpos) >= f.n.mu.size {
		return 0, io.EOF
	}
	n := f.n.readAt(p, int64(f.rpos))
	f.rpos += n
	return n, nil
}

func (f *memFile) ReadAt(p []byte, off int64) (int, error) {
	if !f.read {
		return 0, errors.New("memfs: file was not opened for reading")
	}
	if f.n.isDir {
		return 0, errors.New("memfs: cannot read a directory")
	}
	f.n.mu.Lock()
	defer f.n.mu.Unlock()
	if off >= f.n.mu.size {
		return 0, io.EOF
	}
	n := f.n.readAt(p, off)
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *memFile) Write(p []byte) (int, error) {
	if !f.write {
		return 0, invariants.ErrAccessDenied
	}
	if f.n.isDir {
		return 0, errors.New("memfs: cannot write a directory")
	}
	f.n.mu.Lock()
	defer f.n.mu.Unlock()
	f.n.touch()
	if f.appending {
		f.wpos = int(f.n.mu.size)
	}
	f.n.writeAt(p, int64(f.wpos))
	f.wpos += len(p)
	return len(p), nil
}

func (f *memFile) WriteAt(p []byte, ofs int64) (int, error) {
	if !f.write {
		return 0, invariants.ErrAccessDenied
	}
	if f.n.isDir {
		return 0, errors.New("memfs: cannot write a directory")
	}
	f.n.mu.Lock()
	defer f.n.mu.Unlock()
	f.n.touch()
	f.n.writeAt(p, ofs)
	return len(p), nil
}

// Truncate implements File. Its read offset is separate from its write offset, unlike
// os.File, which has one offset for both.
func (f *memFile) Truncate(size int64) error {
	if !f.write {
		return errors.New(
			"memfs: file was not created for writing (truncate requires write fd)",
		)
	}
	if f.n.isDir {
		return errors.New("memfs: cannot truncate a directory")
	}
	if size < 0 {
		return errors.New("memfs: truncate size must be non-negative")
	}

	f.n.mu.Lock()
	defer f.n.mu.Unlock()
	f.n.touch()
	f.n.truncate(size)
	return nil
}

func (f *memFile) Stat() (os.FileInfo, error) {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	return f.n.info(), nil
}

// Sync does nothing: a MemFS holds nothing durable.
func (f *memFile) Sync() error { return nil }
