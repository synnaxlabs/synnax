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

// Call is one call that can change an intercepted file system, an open, or a read.
type Call struct {
	// Op is the kind of the call.
	Op Op
	// Path is the path from the root of the Interceptor, through each Sub. The root
	// itself is ".". It is the former path of a rename, and a file that is open then
	// keeps it.
	Path string
	// Flag holds the flags of an open.
	Flag int
	// Offset is the place of a WriteAt or a ReadAt.
	Offset int64
	// Data holds the bytes of a Write or a WriteAt, and, once next returned, the bytes
	// that a Read or a ReadAt read. It is the buffer of the caller, so a rule that
	// keeps it past the call copies it. A rule can change the bytes of a read, and then
	// the caller
	// gets the changed ones. It must not change the bytes of a write.
	Data []byte
}

// Match reports whether a rule applies to c.
type Match func(c *Call) bool

// On returns a Match for each call of one of ops.
func On(ops ...Op) Match {
	return func(c *Call) bool { return slices.Contains(ops, c.Op) }
}

// Changes is a Match for each call that can change what the disk holds or what a crash
// keeps: each one but a read and an open that neither creates nor truncates.
func Changes(c *Call) bool {
	if c.Op == OpOpen {
		return c.Flag&(os.O_CREATE|os.O_TRUNC) != 0
	}
	return c.Op != OpRead && c.Op != OpReadAt
}

// Do decides what a call does. next does the call and returns its error. A Do that
// returns an error with no call of next fails the call before it reaches the disk, and
// one that waits before next holds it. It calls next at most once. Several goroutines
// can be in a Do at the same time.
type Do func(c *Call, next func() error) error

// Interceptor is a file system whose opens and changes, and the changes and reads of
// the files that it opens, pass through the rules that a spec adds and stops while its
// subject works. Other calls, such as List and Stat, meet no rule. A Sub of it
// has the same rules and gives them paths from the root.
//
// Use it to fail, hold, or follow chosen calls. Use fault.FS for what a disk keeps at a
// crash, and crash.Run to check an engine at each crash point.
type Interceptor struct {
	interceptFS
	rules *rules
}

// Intercept returns an Interceptor over fs with no rule.
func Intercept(fs xfs.FS) *Interceptor {
	r := &rules{}
	return &Interceptor{FS: fs, do: r.do, rules: r}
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
// not pass in silence. A call from a cleanup that the spec adds after the rule counts.
func (i *Interceptor) Add(match Match, do Do) *Rule {
	ginkgo.GinkgoHelper()
	r := &Rule{rules: i.rules, match: match, do: do}
	i.rules.change(func(all []*Rule) []*Rule { return append(all, r) })
	ginkgo.DeferCleanup(r.Stop)
	at := types.NewCodeLocation(0)
	ginkgo.DeferCleanup(func() {
		gomega.Expect(r.hits.Load()).To(
			gomega.BeNumerically(">", 0),
			"no call met the rule of %s",
			at,
		)
	})
	return r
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

// Stop ends r. It does not wait for a call that already met r, which goes on.
func (r *Rule) Stop() {
	r.rules.change(func(all []*Rule) []*Rule {
		return slices.DeleteFunc(all, func(o *Rule) bool { return o == r })
	})
}

// Gate is a rule that holds calls.
type Gate struct {
	*Rule
	// Held closes when the first call waits.
	Held <-chan struct{}
	free func()
}

// Hold makes each call that match accepts wait before it reaches the disk, until
// Release or the end of the spec. Add it after the subject opens: cleanups go last in
// first out, so one from before the open still holds the close of a failed spec.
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
		inner := next
		next = func() error {
			rule.hits.Add(1)
			return rule.do(c, inner)
		}
	}
	return next()
}

type interceptFS struct {
	xfs.FS
	do  Do
	dir string
}

func (f *interceptFS) path(name string) string { return path.Join(".", f.dir, name) }

func (f *interceptFS) Open(name string, flag int) (file xfs.File, err error) {
	c := &Call{Op: OpOpen, Path: f.path(name), Flag: flag}
	if err = f.do(c, func() (err error) {
		file, err = f.FS.Open(name, flag)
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
		sub, err = f.FS.Sub(name)
		return err
	}); err != nil {
		return nil, err
	}
	return &interceptFS{FS: sub, do: f.do, dir: p}, nil
}

func (f *interceptFS) Remove(name string) error {
	return f.do(&Call{Op: OpRemove, Path: f.path(name)}, func() error {
		return f.FS.Remove(name)
	})
}

func (f *interceptFS) Rename(from, to string) error {
	return f.do(&Call{Op: OpRename, Path: f.path(from)}, func() error {
		return f.FS.Rename(from, to)
	})
}

func (f *interceptFS) SyncDir(name string) error {
	return f.do(&Call{Op: OpSyncDir, Path: f.path(name)}, func() error {
		return f.FS.SyncDir(name)
	})
}

type interceptFile struct {
	xfs.File
	do   Do
	path string
}

func (f *interceptFile) Write(p []byte) (n int, err error) {
	err = f.do(&Call{Op: OpWrite, Path: f.path, Data: p}, func() (err error) {
		n, err = f.File.Write(p)
		return err
	})
	return n, err
}

func (f *interceptFile) WriteAt(p []byte, off int64) (n int, err error) {
	c := &Call{Op: OpWriteAt, Path: f.path, Offset: off, Data: p}
	err = f.do(c, func() (err error) {
		n, err = f.File.WriteAt(p, off)
		return err
	})
	return n, err
}

func (f *interceptFile) Read(p []byte) (n int, err error) {
	c := &Call{Op: OpRead, Path: f.path}
	err = f.do(c, func() (err error) {
		n, err = f.File.Read(p)
		c.Data = p[:n]
		return err
	})
	return n, err
}

func (f *interceptFile) ReadAt(p []byte, off int64) (n int, err error) {
	c := &Call{Op: OpReadAt, Path: f.path, Offset: off}
	err = f.do(c, func() (err error) {
		n, err = f.File.ReadAt(p, off)
		c.Data = p[:n]
		return err
	})
	return n, err
}

func (f *interceptFile) Truncate(size int64) error {
	return f.do(&Call{Op: OpTruncate, Path: f.path}, func() error {
		return f.File.Truncate(size)
	})
}

func (f *interceptFile) Sync() error {
	return f.do(&Call{Op: OpSync, Path: f.path}, f.File.Sync)
}
