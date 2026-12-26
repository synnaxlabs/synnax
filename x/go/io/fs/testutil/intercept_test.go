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

// callEverything makes each call of a file system and of a file once.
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

			It("Should give a rule each call with its path from the root", func() {
				fs := Intercept(open())
				var calls []Call
				fs.Add(every, func(c *Call, next func() error) error {
					err := next()
					seen := *c
					seen.Data = nil
					calls = append(calls, seen)
					return err
				})
				callEverything(fs)
				at := func(op Op) Call { return Call{Op: op, Path: "a/b/f"} }
				open := at(OpOpen)
				open.Flag = os.O_CREATE | os.O_RDWR
				writeAt, readAt, truncate := at(OpWriteAt), at(OpReadAt), at(OpTruncate)
				writeAt.Offset, readAt.Offset, truncate.Offset = 2, 1, 4
				rename := at(OpRename)
				rename.To = "a/b/g"
				Expect(calls).To(HaveExactElements(
					Call{Op: OpSub, Path: "a"},
					Call{Op: OpSub, Path: "a/b"},
					open,
					at(OpWrite),
					writeAt,
					readAt,
					truncate,
					at(OpStat),
					at(OpSync),
					at(OpClose),
					at(OpOpen),
					at(OpRead),
					at(OpClose),
					at(OpExists),
					at(OpStat),
					rename,
					Call{Op: OpList, Path: "a/b"},
					Call{Op: OpSyncDir, Path: "a/b"},
					Call{Op: OpRemove, Path: "a/b/g"},
				))
			})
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
			rule := fs.Fail(On(OpOpen), errFault)
			Expect(fs.Open("f", os.O_CREATE)).Error().To(MatchError(errFault))
			Expect(fs.Exists("f")).To(BeFalse())
			rule.Stop()
			create("f")
			Expect(rule.Hits()).To(Equal(1))
		})

		It("Should let a rule stop a write partway", func() {
			f := create("f")
			fs.Add(On(OpWriteAt), func(c *Call, next func() error) error {
				c.Data = c.Data[:2]
				return errors.Join(next(), errFault)
			})
			n, err := f.WriteAt([]byte("1234"), 0)
			Expect(err).To(MatchError(errFault))
			Expect(n).To(Equal(2))
			Expect(MustSucceed(fs.Stat("f")).Size()).To(BeEquivalentTo(2))
		})

		It("Should close the file of an open that a rule fails after it", func() {
			var ops []Op
			below := Intercept(xfs.NewMem())
			below.Add(every, func(c *Call, next func() error) error {
				ops = append(ops, c.Op)
				return next()
			})
			fs = Intercept(below)
			fs.Add(On(OpOpen), func(_ *Call, next func() error) error {
				return errors.Join(next(), errFault)
			})
			Expect(fs.Open("f", os.O_CREATE)).Error().To(MatchError(errFault))
			Expect(ops).To(Equal([]Op{OpOpen, OpClose}))
		})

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
			Eventually(hold.Hits).Should(Equal(2))
			Consistently(done).WithTimeout(20 * time.Millisecond).ShouldNot(Receive())
			hold.Release()
			wg.Wait()
			Eventually(done).Should(Receive(BeNil()))
			Eventually(done).Should(Receive(BeNil()))
			Expect(held.Sync()).To(Succeed())
			Expect(hold.Hits()).To(Equal(2))
		})

		It("Should fail a spec whose rule no call meets, and name the rule", func() {
			// The check of a rule comes at the end of the spec, before this cleanup.
			var failures []string
			DeferCleanup(func() {
				RegisterFailHandler(Fail)
				Expect(failures).To(ConsistOf(SatisfyAll(
					ContainSubstring("no call met the rule of"),
					ContainSubstring("intercept_test.go"),
				)))
			})
			fs.Fail(On(OpRename), errFault)
			met := fs.Fail(On(OpRemove), errFault)
			Expect(fs.Remove("f")).To(MatchError(errFault))
			Expect(met.Hits()).To(Equal(1))
			RegisterFailHandler(func(message string, _ ...int) {
				failures = append(failures, message)
			})
		})

		It("Should stop each rule and release each held call at the end of the spec",
			func() {
				held := make(chan error, 1)
				DeferCleanup(func() {
					Eventually(held).Should(Receive(BeNil()))
					Expect(fs.Exists("f")).To(BeFalse())
				})
				fs.Fail(On(OpExists), errFault)
				Expect(fs.Exists("f")).Error().To(MatchError(errFault))
				hold := fs.Hold(On(OpSyncDir))
				go func() { held <- fs.SyncDir(".") }()
				Eventually(hold.Held).Should(BeClosed())
			},
		)

		It("Should count only the calls that reach the rule", func() {
			reached := errors.New("reached")
			older := fs.Fail(On(OpList), reached)
			newer := fs.Fail(On(OpList), errFault)
			Expect(fs.List(".")).Error().To(MatchError(errFault))
			Expect(older.Hits()).To(BeZero())
			newer.Stop()
			Expect(fs.List(".")).Error().To(MatchError(reached))
			Expect(older.Hits()).To(Equal(1))
		})
	})

	DescribeTable("Changes",
		func(c Call, changes bool) { Expect(Changes(&c)).To(Equal(changes)) },
		Entry("an open that creates", Call{Op: OpOpen, Flag: os.O_CREATE}, true),
		Entry("an open that empties", Call{Op: OpOpen, Flag: os.O_TRUNC}, true),
		Entry("an open to read", Call{Op: OpOpen}, false),
		Entry("a sub", Call{Op: OpSub}, true),
		Entry("a write", Call{Op: OpWrite}, true),
		Entry("a write at a place", Call{Op: OpWriteAt}, true),
		Entry("a truncate", Call{Op: OpTruncate}, true),
		Entry("a sync", Call{Op: OpSync}, true),
		Entry("a directory sync", Call{Op: OpSyncDir}, true),
		Entry("a rename", Call{Op: OpRename}, true),
		Entry("a removal", Call{Op: OpRemove}, true),
		Entry("a read", Call{Op: OpReadAt}, false),
		Entry("a list", Call{Op: OpList}, false),
		Entry("a close", Call{Op: OpClose}, false),
	)
})
