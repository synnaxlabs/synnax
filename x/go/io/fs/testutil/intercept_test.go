// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"bytes"
	"io"
	"os"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// every matches each call.
func every(*Call) bool { return true }

// closeFS counts the files that it opened and the caller closed.
type closeFS struct {
	xfs.FS
	closed int
}

type closeFile struct {
	xfs.File
	fs *closeFS
}

func (f *closeFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return &closeFile{File: file, fs: f}, nil
}

func (f *closeFile) Close() error {
	f.fs.closed++
	return f.File.Close()
}

// callEverything makes each call of a file system and of a file.
func callEverything(fs xfs.FS) {
	GinkgoHelper()
	sub := MustSucceed(MustSucceed(fs.Sub("a")).Sub("b"))
	f := MustSucceed(sub.Open("f", os.O_CREATE|os.O_RDWR))
	Expect(f.Write([]byte("12345678"))).To(Equal(8))
	Expect(f.WriteAt([]byte("ab"), 2)).To(Equal(2))
	Expect(f.ReadAt(make([]byte, 3), 1)).To(Equal(3))
	Expect(f.Truncate(4)).To(Succeed())
	Expect(MustSucceed(f.Stat()).Size()).To(BeEquivalentTo(4))
	Expect(f.Sync()).To(Succeed())
	Expect(f.Close()).To(Succeed())
	f = MustSucceed(sub.Open("f", os.O_RDONLY))
	Expect(io.ReadAll(io.LimitReader(f, 2))).To(Equal([]byte("12")))
	Expect(f.Close()).To(Succeed())
	Expect(sub.Exists("f")).To(BeTrue())
	Expect(MustSucceed(sub.Stat("f")).Size()).To(BeEquivalentTo(4))
	Expect(sub.Rename("f", "g")).To(Succeed())
	Expect(sub.List("")).To(HaveLen(1))
	Expect(sub.SyncDir("")).To(Succeed())
	Expect(sub.Remove("g")).To(Succeed())
}

var _ = Describe("Intercept", func() {
	for name, open := range FileSystems {
		Context("FS: "+name, func() {
			It("Should do what the file system below does with no rule", func() {
				callEverything(Intercept(open()))
			})

			It(
				"Should give a rule each open, change, and read with its path from the root",
				func() {
					fs := Intercept(open())
					var calls []Call
					fs.Add(every, func(c *Call, next func() error) error {
						err := next()
						calls = append(calls, *c)
						return err
					})
					callEverything(fs)
					at := func(op Op) Call { return Call{Op: op, Path: "a/b/f"} }
					open := at(OpOpen)
					open.Flag = os.O_CREATE | os.O_RDWR
					write := at(OpWrite)
					write.Data = []byte("12345678")
					writeAt := at(OpWriteAt)
					writeAt.Offset, writeAt.Data = 2, []byte("ab")
					readAt := at(OpReadAt)
					readAt.Offset, readAt.Data = 1, []byte("2ab")
					read := at(OpRead)
					read.Data = []byte("12")
					Expect(calls).To(HaveExactElements(
						Call{Op: OpSub, Path: "a"},
						Call{Op: OpSub, Path: "a/b"},
						open,
						write,
						writeAt,
						readAt,
						at(OpTruncate),
						at(OpSync),
						at(OpOpen),
						read,
						at(OpRename),
						Call{Op: OpSyncDir, Path: "a/b"},
						Call{Op: OpRemove, Path: "a/b/g"},
					))
				},
			)
		})
	}

	Describe("rules", func() {
		var fs *Interceptor
		BeforeEach(func() { fs = Intercept(xfs.NewMem()) })
		errFault := errors.New("fault of the spec")
		create := func(name string) xfs.File {
			GinkgoHelper()
			return DeferClose(MustSucceed(fs.Open(name, os.O_CREATE|os.O_RDWR)))
		}

		// fail makes each call that match accepts return err and not reach the disk.
		fail := func(match Match, err error) *Rule {
			GinkgoHelper()
			return fs.Add(match, func(*Call, func() error) error { return err })
		}

		It("Should name the root with a dot", func() {
			var path string
			fs.Add(On(OpSyncDir), func(c *Call, next func() error) error {
				path = c.Path
				return next()
			})
			Expect(fs.SyncDir("")).To(Succeed())
			Expect(path).To(Equal("."))
		})

		It("Should fail a call before it reaches the disk until Stop", func() {
			rule := fail(On(OpOpen), errFault)
			Expect(fs.Open("f", os.O_CREATE)).Error().To(MatchError(errFault))
			Expect(fs.Exists("f")).To(BeFalse())
			rule.Stop()
			create("f")
		})

		It("Should close the file of an open that a rule fails after it", func() {
			below := &closeFS{FS: xfs.NewMem()}
			fs = Intercept(below)
			fs.Add(On(OpOpen), func(_ *Call, next func() error) error {
				return errors.Join(next(), errFault)
			})
			Expect(fs.Open("f", os.O_CREATE)).Error().To(MatchError(errFault))
			Expect(below.closed).To(Equal(1))
		})

		It("Should fail a ReadAt before it reads", func() {
			f := create("f")
			Expect(f.Write([]byte("ab"))).To(Equal(2))
			fail(On(OpReadAt), errFault)
			b := make([]byte, 2)
			Expect(f.ReadAt(b, 0)).Error().To(MatchError(errFault))
			Expect(b).To(Equal([]byte{0, 0}))
		})

		It(
			"Should give a rule only the bytes that a short ReadAt read, and the caller "+
				"the bytes that the rule leaves",
			func() {
				f := create("f")
				Expect(f.Write([]byte("abc"))).To(Equal(3))
				var before, after []byte
				fs.Add(On(OpReadAt), func(c *Call, next func() error) error {
					before = c.Data
					err := next()
					after = bytes.Clone(c.Data)
					c.Data[0] = 'x'
					return err
				})
				b := make([]byte, 4)
				n, err := f.ReadAt(b, 1)
				Expect(err).To(MatchError(io.EOF))
				Expect(before).To(BeNil())
				Expect(after).To(Equal([]byte("bc")))
				Expect(b[:n]).To(Equal([]byte("xc")))
			},
		)

		It("Should pass a call to the newest rule first", func() {
			var order []string
			for _, name := range []string{"old", "new"} {
				fs.Add(On(OpSyncDir), func(_ *Call, next func() error) error {
					order = append(order, name+" before")
					defer func() { order = append(order, name+" after") }()
					return next()
				})
			}
			Expect(fs.SyncDir("")).To(Succeed())
			Expect(order).To(Equal([]string{
				"new before", "old before", "old after", "new after",
			}))
		})

		It("Should call the function of After once the call is done", func() {
			f := create("f")
			var sizes []int64
			fs.After(On(OpWrite), func() {
				sizes = append(sizes, MustSucceed(fs.Stat("f")).Size())
			})
			MustSucceed(f.Write([]byte("12")))
			MustSucceed(f.Write([]byte("3")))
			Expect(sizes).To(Equal([]int64{2, 3}))
		})

		It("Should hold each call that matches, and only those, until Release", func() {
			held, free := create("held"), create("free")
			hold := fs.Hold(func(c *Call) bool {
				return c.Op == OpSync && c.Path == "held"
			})
			Expect(free.Sync()).To(Succeed())
			Expect(hold.Held).ToNot(BeClosed())
			var wg sync.WaitGroup
			done := make(chan error, 2)
			for range 2 {
				wg.Go(func() { done <- held.Sync() })
			}
			Eventually(hold.Held).Should(BeClosed())
			Consistently(done).WithTimeout(20 * time.Millisecond).ShouldNot(Receive())
			hold.Release()
			wg.Wait()
			Eventually(done).Should(Receive(BeNil()))
			Eventually(done).Should(Receive(BeNil()))
			Expect(held.Sync()).To(Succeed())
		})

		It("Should fail a spec whose rule no call reaches, and name the rule", func() {
			// The check of a rule comes at the end of the spec, before this cleanup.
			var failures []string
			DeferCleanup(func() {
				RegisterFailHandler(Fail)
				Expect(failures).To(ConsistOf(SatisfyAll(
					ContainSubstring("no call met the rule of"),
					ContainSubstring("intercept_test.go"),
				)))
			})
			reached := errors.New("reached")
			// A newer rule that fails a call keeps it from the older one.
			hidden := fail(On(OpRemove), reached)
			fail(On(OpRemove), errFault)
			Expect(fs.Remove("f")).To(MatchError(errFault))
			hidden.Stop()
			RegisterFailHandler(func(message string, _ ...int) {
				failures = append(failures, message)
			})
		})

		It("Should stop each rule and release each held call at the end of the spec",
			func() {
				held := make(chan error, 1)
				DeferCleanup(func() {
					Eventually(held).Should(Receive(BeNil()))
					f := MustSucceed(fs.Open("f", os.O_CREATE))
					Expect(f.Close()).To(Succeed())
				})
				fail(On(OpOpen), errFault)
				Expect(fs.Open("f", os.O_CREATE)).Error().To(MatchError(errFault))
				hold := fs.Hold(On(OpSyncDir))
				go func() { held <- fs.SyncDir(".") }()
				Eventually(hold.Held).Should(BeClosed())
			},
		)
	})

	DescribeTable("Changes",
		func(c Call, changes bool) { Expect(Changes(&c)).To(Equal(changes)) },
		Entry("an open that creates", Call{Op: OpOpen, Flag: os.O_CREATE}, true),
		Entry("an open that empties", Call{Op: OpOpen, Flag: os.O_TRUNC}, true),
		Entry("an open to read", Call{Op: OpOpen}, false),
		Entry("a read", Call{Op: OpRead}, false),
		Entry("a read at a place", Call{Op: OpReadAt}, false),
		Entry("a sub", Call{Op: OpSub}, true),
		Entry("a write", Call{Op: OpWrite}, true),
		Entry("a write at a place", Call{Op: OpWriteAt}, true),
		Entry("a truncate", Call{Op: OpTruncate}, true),
		Entry("a sync", Call{Op: OpSync}, true),
		Entry("a directory sync", Call{Op: OpSyncDir}, true),
		Entry("a rename", Call{Op: OpRename}, true),
		Entry("a removal", Call{Op: OpRemove}, true),
	)
})
