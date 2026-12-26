// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"os"
	"path"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/ginkgo/v2/types"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

const (
	// OpSub is a call of FS.Sub, which makes the directory when it does not exist.
	OpSub Op = "sub"
	// OpList is a call of FS.List.
	OpList Op = "list"
	// OpExists is a call of FS.Exists.
	OpExists Op = "exists"
	// OpStat is a call of FS.Stat or File.Stat.
	OpStat Op = "stat"
	// OpRemove is a call of FS.Remove.
	OpRemove Op = "remove"
	// OpRename is a call of FS.Rename.
	OpRename Op = "rename"
	// OpSyncDir is a call of FS.SyncDir.
	OpSyncDir Op = "sync_dir"
	// OpSync is a call of File.Sync.
	OpSync Op = "sync"
	// OpTruncate is a call of File.Truncate.
	OpTruncate Op = "truncate"
	// OpClose is a call of File.Close.
	OpClose Op = "close"
)

// Call is one call of an intercepted file system or of a file that it opened.
type Call struct {
	Op Op
	// Path is the path of the call from the root of the intercepted file system, through
	// each Sub. The root itself is ".".
	Path string
	// To is the new path of a rename, from the same root.
	To string
	// Flag holds the flags of an open.
	Flag int
	// Offset is the place of a ReadAt or a WriteAt, and the new size of a Truncate.
	Offset int64
	// Data holds the bytes of a write, or the buffer of a read, which next fills. A Do
	// can set a shorter slice for a write that stops partway, and then returns an
	// error.
	Data []byte
}

// Match reports whether a rule applies to c.
type Match func(c *Call) bool

// On returns a Match for each call of one of ops.
func On(ops ...Op) Match {
	return func(c *Call) bool { return slices.Contains(ops, c.Op) }
}

// Changes is a Match for each call that can change what the disk holds or what a crash
// keeps.
func Changes(c *Call) bool {
	switch c.Op {
	case OpSub, OpRemove, OpRename, OpSyncDir, OpSync, OpTruncate, OpWrite, OpWriteAt:
		return true
	case OpOpen:
		return c.Flag&(os.O_CREATE|os.O_TRUNC) != 0
	default:
		return false
	}
}

// Do decides what a call does. next does the call and returns its error. A Do that
// returns an error with no call of next fails the call before it reaches the disk, and
// one that waits before next holds it. It calls next at most once. Several goroutines
// can be in a Do at the same time.
type Do func(c *Call, next func() error) error

// Interceptor is a file system whose calls, and the calls of the files that it opens,
// pass through the rules that a spec adds and stops while its subject works. With no
// rule it does what the file system below it does. A Sub of it has the same rules and
// gives them paths from the root.
type Interceptor struct {
	interceptFS
	rules *rules
}

// Intercept returns an Interceptor over fs with no rule.
func Intercept(fs xfs.FS) *Interceptor {
	r := &rules{}
	return &Interceptor{interceptFS: interceptFS{fs: fs, do: r.do}, rules: r}
}

// Rule is one rule of an Interceptor. The end of the spec stops it.
type Rule struct {
	rules *rules
	match Match
	do    Do
	hits  atomic.Int64
}

// Add passes each call that match accepts to do. When several rules accept a call, the
// newest is the outermost. A call that already waits in a rule does not meet a new one.
// A rule that no call meets fails the spec, so a wrong path or operation in match does
// not pass in silence.
func (i *Interceptor) Add(match Match, do Do) *Rule {
	ginkgo.GinkgoHelper()
	r := i.Try(match, do)
	at := types.NewCodeLocation(0)
	ginkgo.DeferCleanup(func() {
		gomega.Expect(r.Hits()).To(
			gomega.BeNumerically(">", 0),
			"no call met the rule of %s",
			at,
		)
	})
	return r
}

// Try is Add for a rule that a spec may never meet, as in a spec with random steps.
func (i *Interceptor) Try(match Match, do Do) *Rule {
	r := &Rule{rules: i.rules, match: match, do: do}
	i.rules.change(func(all []*Rule) []*Rule { return append(all, r) })
	ginkgo.DeferCleanup(r.Stop)
	return r
}

// Fail makes each call that match accepts return err and not reach the disk.
func (i *Interceptor) Fail(match Match, err error) *Rule {
	ginkgo.GinkgoHelper()
	return i.Add(match, func(*Call, func() error) error { return err })
}

// After calls f after each call that match accepts, a failed one included.
func (i *Interceptor) After(match Match, f func()) *Rule {
	ginkgo.GinkgoHelper()
	return i.Add(match, func(_ *Call, next func() error) error {
		err := next()
		f()
		return err
	})
}

// Stop ends r. A call that r holds stays held.
func (r *Rule) Stop() {
	r.rules.change(func(all []*Rule) []*Rule {
		return slices.DeleteFunc(all, func(o *Rule) bool { return o == r })
	})
}

// Hits returns how many calls met r.
func (r *Rule) Hits() int { return int(r.hits.Load()) }

// Gate is a rule that holds calls.
type Gate struct {
	*Rule
	// Held closes when the first call waits.
	Held <-chan struct{}
	free func()
}

// Hold makes each call that match accepts wait before it reaches the disk, until
// Release or the end of the spec.
func (i *Interceptor) Hold(match Match) *Gate {
	ginkgo.GinkgoHelper()
	held, free := make(chan struct{}), make(chan struct{})
	enter := sync.OnceFunc(func() { close(held) })
	g := &Gate{Held: held, free: sync.OnceFunc(func() { close(free) })}
	g.Rule = i.Add(match, func(_ *Call, next func() error) error {
		enter()
		<-free
		return next()
	})
	ginkgo.DeferCleanup(g.Release)
	return g
}

// Release stops g and lets each call that it holds go on.
func (g *Gate) Release() {
	g.Stop()
	g.free()
}

// rules is the list of an Interceptor. A call reads the list with no lock, since a rule
// can hold the call.
type rules struct {
	mu  sync.Mutex
	all atomic.Pointer[[]*Rule]
}

func (r *rules) change(f func([]*Rule) []*Rule) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var all []*Rule
	if old := r.all.Load(); old != nil {
		all = slices.Clone(*old)
	}
	all = f(all)
	r.all.Store(&all)
}

func (r *rules) do(c *Call, next func() error) error {
	all := r.all.Load()
	if all == nil {
		return next()
	}
	for _, rule := range *all {
		if !rule.match(c) {
			continue
		}
		rule.hits.Add(1)
		inner := next
		next = func() error { return rule.do(c, inner) }
	}
	return next()
}

type interceptFS struct {
	fs  xfs.FS
	do  Do
	dir string
}

func (f *interceptFS) path(name string) string { return path.Join(".", f.dir, name) }

func (f *interceptFS) Open(name string, flag int) (file xfs.File, err error) {
	c := &Call{Op: OpOpen, Path: f.path(name), Flag: flag}
	if err = f.do(c, func() (err error) {
		file, err = f.fs.Open(name, flag)
		return err
	}); err != nil {
		if file != nil {
			err = errors.Join(err, file.Close())
		}
		return nil, err
	}
	return &interceptFile{File: file, do: f.do, path: c.Path}, nil
}

func (f *interceptFS) Sub(name string) (sub xfs.FS, err error) {
	p := f.path(name)
	if err = f.do(&Call{Op: OpSub, Path: p}, func() (err error) {
		sub, err = f.fs.Sub(name)
		return err
	}); err != nil {
		return nil, err
	}
	return &interceptFS{fs: sub, do: f.do, dir: p}, nil
}

func (f *interceptFS) List(name string) (infos []xfs.FileInfo, err error) {
	err = f.do(&Call{Op: OpList, Path: f.path(name)}, func() (err error) {
		infos, err = f.fs.List(name)
		return err
	})
	return infos, err
}

func (f *interceptFS) Exists(name string) (exists bool, err error) {
	err = f.do(&Call{Op: OpExists, Path: f.path(name)}, func() (err error) {
		exists, err = f.fs.Exists(name)
		return err
	})
	return exists, err
}

func (f *interceptFS) Stat(name string) (info xfs.FileInfo, err error) {
	err = f.do(&Call{Op: OpStat, Path: f.path(name)}, func() (err error) {
		info, err = f.fs.Stat(name)
		return err
	})
	return info, err
}

func (f *interceptFS) Remove(name string) error {
	return f.do(&Call{Op: OpRemove, Path: f.path(name)}, func() error {
		return f.fs.Remove(name)
	})
}

func (f *interceptFS) Rename(from, to string) error {
	return f.do(
		&Call{Op: OpRename, Path: f.path(from), To: f.path(to)},
		func() error { return f.fs.Rename(from, to) },
	)
}

func (f *interceptFS) SyncDir(name string) error {
	return f.do(&Call{Op: OpSyncDir, Path: f.path(name)}, func() error {
		return f.fs.SyncDir(name)
	})
}

type interceptFile struct {
	xfs.File
	do   Do
	path string
}

// bytes passes a read or a write of c to the rules and returns the count of call.
func (f *interceptFile) bytes(c *Call, call func() (int, error)) (n int, err error) {
	c.Path = f.path
	err = f.do(c, func() (err error) {
		n, err = call()
		return err
	})
	return n, err
}

func (f *interceptFile) Read(p []byte) (int, error) {
	c := &Call{Op: OpRead, Data: p}
	return f.bytes(c, func() (int, error) { return f.File.Read(c.Data) })
}

func (f *interceptFile) ReadAt(p []byte, off int64) (int, error) {
	c := &Call{Op: OpReadAt, Data: p, Offset: off}
	return f.bytes(c, func() (int, error) { return f.File.ReadAt(c.Data, off) })
}

func (f *interceptFile) Write(p []byte) (int, error) {
	c := &Call{Op: OpWrite, Data: p}
	return f.bytes(c, func() (int, error) { return f.File.Write(c.Data) })
}

func (f *interceptFile) WriteAt(p []byte, off int64) (int, error) {
	c := &Call{Op: OpWriteAt, Data: p, Offset: off}
	return f.bytes(c, func() (int, error) { return f.File.WriteAt(c.Data, off) })
}

func (f *interceptFile) Truncate(size int64) error {
	return f.do(&Call{Op: OpTruncate, Path: f.path, Offset: size}, func() error {
		return f.File.Truncate(size)
	})
}

func (f *interceptFile) Stat() (info xfs.FileInfo, err error) {
	err = f.do(&Call{Op: OpStat, Path: f.path}, func() (err error) {
		info, err = f.File.Stat()
		return err
	})
	return info, err
}

func (f *interceptFile) Sync() error {
	return f.do(&Call{Op: OpSync, Path: f.path}, f.File.Sync)
}

func (f *interceptFile) Close() error {
	return f.do(&Call{Op: OpClose, Path: f.path}, f.File.Close)
}
