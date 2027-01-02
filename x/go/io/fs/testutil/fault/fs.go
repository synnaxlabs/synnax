// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package fault provides an FS in memory that models a disk, for crash and fault tests.
package fault

import (
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/validate"
)

// FS is a disk in memory. Only a Sync makes the bytes of a file durable, and only a
// SyncDir makes the entries of a directory durable. A rename between two directories is
// one change: a SyncDir of either makes it durable in both. A node in a directory that
// is not durable itself is lost. Crash returns what a power loss keeps. It is safe for
// concurrent use, and each call is atomic.
type FS struct {
	d *disk
	// root is the cleaned absolute path of the directory that names resolve against.
	root string
}

var _ xfs.FS = (*FS)(nil)

// Config sets the faults of an FS. The zero value is a disk with no faults.
type Config struct {
	// RunKey fixes every random choice of the FS.
	RunKey uint64
	// SyncErrorRate is the chance, from 0 to 1, that a Sync or a SyncDir with changes
	// to make durable fails with EIO. A failed Sync drops its changes as Linux does:
	// its blocks are clean again, so a later Sync writes one of them only after a new
	// write to that block. Each handle that is open on the file gets the error from its
	// next Sync, once. A failed SyncDir keeps its changes for the next SyncDir.
	SyncErrorRate float64
	// EvictionRate is the chance, from 0 to 1, that a block dropped by a failed Sync
	// reads its durable bytes from then on. Otherwise the block reads its new bytes
	// until a crash.
	EvictionRate float64
	// SyncErrorAt fails the Sync or SyncDir with changes of this number, from 1, as a
	// drawn sync error does. Zero fails none. Arm counts again from its call.
	SyncErrorAt uint64
	// ReadCorruptionRate is the chance, from 0 to 1, that a read gets one flipped bit
	// in a 4 KiB block of a file. The bytes on the disk do not change. Until the disk
	// gives its first read fault of either kind, each read of a block has the chance.
	// After it, only the first read of a block has it, so a second read of bytes that a
	// read got before is good.
	ReadCorruptionRate float64
	// MisdirectedReadRate is the chance, from 0 to 1, that a read gets a 4 KiB block of
	// a file from the wrong place: another block of the file, or a block of another
	// file. The bytes on the disk do not change, and the rule of ReadCorruptionRate
	// sets which reads have the chance. The wrong block is one that the disk holds at
	// the read, so a write to another file can change the bytes that come back, but not
	// the blocks that the fault hits.
	MisdirectedReadRate float64
	// ReadFaultsRepeated gives each read of a block the chance of a read fault, also
	// after the first fault. Then a second read of the same bytes can fault again.
	ReadFaultsRepeated bool
	// ReadFaultAt flips one bit of the block read of this number, from 1, among the
	// block reads of the disk, as a drawn read corruption does. Zero flips none.
	ReadFaultAt uint64
	// Capacity is the size of the disk in bytes, which the lengths of its files fill. A
	// removed file fills it until its last handle closes. Zero is no limit. A write
	// past it writes the bytes that fit and fails with ENOSPC.
	Capacity int64
}

func (c Config) validate() error {
	v := validate.New()
	validateRate(v, "sync_error_rate", c.SyncErrorRate)
	validateRate(v, "eviction_rate", c.EvictionRate)
	validateRate(v, "read_corruption_rate", c.ReadCorruptionRate)
	validateRate(v, "misdirected_read_rate", c.MisdirectedReadRate)
	v.GreaterThanEq("capacity", c.Capacity, 0)
	return v.Error()
}

// ReadFaults returns a fault for each block that a read fault hit on the disk of f, in
// the order of the faults. A block that two reads got with a fault is in it two times.
func (f *FS) ReadFaults() []Fault {
	f.d.mu.Lock()
	defer f.d.mu.Unlock()
	return slices.Clone(f.d.faults)
}

// New returns an empty FS with the faults of cfg. The error matches
// validate.ErrValidation when a rate of cfg is not from 0 to 1, or its capacity is
// under zero.
func New(cfg Config) (*FS, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &FS{d: newDisk(cfg, newDir(), 0, 0), root: "/"}, nil
}

func (f *FS) abs(name string) string { return path.Join(f.root, name) }

// Open implements fs.FS.
func (f *FS) Open(name string, flag int) (xfs.File, error) {
	p, d := f.abs(name), f.d
	d.mu.Lock()
	defer d.mu.Unlock()
	n, err := d.lookup("open", p)
	switch {
	case err == nil:
		if flag&os.O_CREATE != 0 && flag&os.O_EXCL != 0 {
			return nil, pathError("open", p, os.ErrExist)
		}
		if n.dir && flag&(os.O_WRONLY|os.O_RDWR) != 0 {
			return nil, pathError("open", p, syscall.EISDIR)
		}
		if flag&os.O_TRUNC != 0 && !n.dir {
			d.resize(n, 0)
		}
	case errors.Is(err, os.ErrNotExist) && flag&os.O_CREATE != 0:
		dir, base, err := d.parent("open", p)
		if err != nil {
			return nil, err
		}
		d.ids++
		n = &node{id: d.ids}
		d.record(p, d.set(dir, base, n))
		d.touch(n)
	default:
		return nil, err
	}
	d.open[n]++
	return &file{
		d:          d,
		n:          n,
		path:       p,
		readable:   flag&os.O_WRONLY == 0,
		writable:   flag&(os.O_WRONLY|os.O_RDWR) != 0,
		appending:  flag&os.O_APPEND != 0,
		syncErrors: n.syncErrors,
	}, nil
}

// Sub implements fs.FS.
func (f *FS) Sub(name string) (xfs.FS, error) {
	p, d := f.abs(name), f.d
	d.mu.Lock()
	defer d.mu.Unlock()
	n, at := d.root, ""
	for frag := range strings.SplitSeq(strings.TrimPrefix(p, "/"), "/") {
		if frag == "" {
			break
		}
		at += "/" + frag
		child, ok := n.entries[frag]
		if !ok {
			child = newDir()
			d.record(at, d.set(n, frag, child))
			d.touch(child)
		} else if !child.dir {
			return nil, pathError("mkdir", p, syscall.ENOTDIR)
		}
		n = child
	}
	return &FS{d: d, root: p}, nil
}

// List implements fs.FS.
func (f *FS) List(name string) ([]xfs.FileInfo, error) {
	p, d := f.abs(name), f.d
	d.mu.Lock()
	defer d.mu.Unlock()
	n, err := d.lookupDir("open", p)
	if err != nil {
		return nil, err
	}
	infos := make([]xfs.FileInfo, 0, len(n.entries))
	for _, name := range slices.Sorted(maps.Keys(n.entries)) {
		infos = append(infos, n.entries[name].info(name))
	}
	return infos, nil
}

// Exists implements fs.FS.
func (f *FS) Exists(name string) (bool, error) {
	_, err := f.Stat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Remove implements fs.FS.
func (f *FS) Remove(name string) error {
	if lastDot(name) {
		return pathError("remove", name, syscall.EINVAL)
	}
	p, d := f.abs(name), f.d
	d.mu.Lock()
	defer d.mu.Unlock()
	dir, base, err := d.parent("remove", p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, ok := dir.entries[base]; ok {
		d.record(p, d.set(dir, base, nil))
	}
	return nil
}

// Rename implements fs.FS.
func (f *FS) Rename(oldPath, newPath string) error {
	if lastDot(oldPath) {
		return &os.LinkError{
			Op:  "rename",
			Old: oldPath,
			New: newPath,
			Err: syscall.EINVAL,
		}
	}
	from, to, d := f.abs(oldPath), f.abs(newPath), f.d
	d.mu.Lock()
	defer d.mu.Unlock()
	toDir, toBase, err := d.parent("rename", to)
	if err != nil {
		return err
	}
	fromDir, fromBase, err := d.parent("rename", from)
	if err != nil {
		return err
	}
	n, ok := fromDir.entries[fromBase]
	if !ok {
		return pathError("rename", from, os.ErrNotExist)
	}
	if from == to {
		return nil
	}
	if strings.HasPrefix(to, from+"/") {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EINVAL}
	}
	// As os.Rename, refuse to replace a directory, or a file with a directory.
	if old := toDir.entries[toBase]; old != nil && old != n {
		if old.dir {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EEXIST}
		}
		if n.dir {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.ENOTDIR}
		}
	}
	d.record(from, d.set(fromDir, fromBase, nil), d.set(toDir, toBase, n))
	return nil
}

// lastDot reports whether the last element of name is ".", which path.Join cleans to
// the directory itself. A disk refuses to remove or rename such a name.
func lastDot(name string) bool {
	return name == "." || strings.HasSuffix(name, "/.")
}

// Stat implements fs.FS.
func (f *FS) Stat(name string) (xfs.FileInfo, error) {
	p, d := f.abs(name), f.d
	d.mu.Lock()
	defer d.mu.Unlock()
	n, err := d.lookup("stat", p)
	if err != nil {
		return nil, err
	}
	return n.info(path.Base(p)), nil
}

// Writeback makes each write and each directory change on the disk durable, as kernel
// writeback does for data written long ago. It fails no call, and it is no Sync: Stat
// reports the Syncs from before it.
func (f *FS) Writeback() {
	d := f.d
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.pending {
		c.makeDurable()
	}
	d.pending = nil
	d.writeback(d.root)
}

// SyncDir implements fs.FS.
func (f *FS) SyncDir(name string) error {
	p, d := f.abs(name), f.d
	d.mu.Lock()
	defer d.mu.Unlock()
	n, err := d.lookupDir("sync", p)
	if err != nil {
		return err
	}
	return d.syncDir(n, p)
}
