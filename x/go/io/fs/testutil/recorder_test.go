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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// matchName matches the events of the file called name.
func matchName(name string) EventFilter {
	return func(e Event) bool { return e.Name == name }
}

var _ = Describe("Recorder", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var rec *Recorder
			BeforeEach(func() { rec = NewRecorder(openFS()) })

			Describe("Open", func() {
				It("Should record a successful open", func() {
					f := MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(f)
					Expect(rec.Filter(matchName("a.bin"))).To(ConsistOf(
						Event{Op: OpOpen, Name: "a.bin"},
					))
				})

				It("Should not record a failed open", func() {
					Expect(
						rec.Open("missing.bin", os.O_RDONLY),
					).Error().
						To(MatchError(os.ErrNotExist))
					Expect(rec.Events()).To(BeEmpty())
				})
			})

			Describe("File operations", func() {
				var f xfs.File
				BeforeEach(func() {
					f = MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(f)
					rec.Reset()
				})

				It("Should record Write with the requested length", func() {
					MustSucceed(f.Write([]byte("hello")))
					Expect(rec.Filter(matchName("a.bin"))).To(ConsistOf(
						Event{Op: OpWrite, Name: "a.bin", Length: 5},
					))
				})

				It("Should record WriteAt with offset and length", func() {
					MustSucceed(f.WriteAt([]byte("hi"), 7))
					Expect(rec.Filter(matchName("a.bin"))).To(ConsistOf(
						Event{
							Op:     OpWriteAt,
							Name:   "a.bin",
							Offset: 7,
							Length: 2,
						},
					))
				})

				It("Should record ReadAt with offset and length", func() {
					MustSucceed(f.WriteAt([]byte("hello"), 0))
					rec.Reset()
					buf := make([]byte, 4)
					MustSucceed(f.ReadAt(buf, 1))
					Expect(rec.Filter(matchName("a.bin"))).To(ConsistOf(
						Event{
							Op:     OpReadAt,
							Name:   "a.bin",
							Offset: 1,
							Length: 4,
						},
					))
				})

				It("Should record events in the order they occurred", func() {
					MustSucceed(f.Write([]byte("ab")))
					MustSucceed(f.WriteAt([]byte("cd"), 4))
					MustSucceed(f.ReadAt(make([]byte, 1), 0))
					Expect(rec.Filter(matchName("a.bin"))).To(Equal([]Event{
						{Op: OpWrite, Name: "a.bin", Length: 2},
						{Op: OpWriteAt, Name: "a.bin", Offset: 4, Length: 2},
						{Op: OpReadAt, Name: "a.bin", Offset: 0, Length: 1},
					}))
				})
			})

			Describe("Read", func() {
				It("Should record Read with the requested length", func() {
					// A separate write handle is used so the read handle starts at
					// offset 0; on osFS the read and write offsets are shared, so a
					// Write followed by Read on the same handle hits EOF.
					g := MustSucceed(rec.Open("read.bin", os.O_CREATE|os.O_RDWR))
					MustSucceed(g.Write([]byte("hello")))
					Expect(g.Close()).To(Succeed())
					h := MustSucceed(rec.Open("read.bin", os.O_RDONLY))
					DeferClose(h)
					rec.Reset()
					buf := make([]byte, 5)
					MustSucceed(h.Read(buf))
					Expect(rec.Filter(matchName("read.bin"))).To(ConsistOf(
						Event{Op: OpRead, Name: "read.bin", Length: 5},
					))
				})
			})

			Describe("Sub", func() {
				It(
					"Should record events from sub-derived FS instances into the parent log",
					func() {
						sub := MustSucceed(rec.Sub("nested"))
						f := MustSucceed(sub.Open("a.bin", os.O_CREATE|os.O_RDWR))
						DeferClose(f)
						MustSucceed(f.Write([]byte("xyz")))
						Expect(rec.Events()).To(Equal([]Event{
							{Op: OpOpen, Name: "a.bin"},
							{Op: OpWrite, Name: "a.bin", Length: 3},
						}))
					},
				)

				It("Should share the event log across nested Subs", func() {
					subA := MustSucceed(rec.Sub("a"))
					subB := MustSucceed(subA.Sub("b"))
					f := MustSucceed(subB.Open("file.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(f)
					Expect(rec.Filter(matchName("file.bin"))).To(HaveLen(1))
				})

				It("Should reflect Reset across the parent and every sub", func() {
					sub := MustSucceed(rec.Sub("nested"))
					f := MustSucceed(sub.Open("a.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(f)
					rec.Reset()
					subRec, ok := sub.(*Recorder)
					Expect(ok).To(BeTrue())
					Expect(subRec.Events()).To(BeEmpty())
				})
			})

			Describe("Filter", func() {
				It("Should return only events satisfying every filter", func() {
					a := MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(a)
					b := MustSucceed(rec.Open("b.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(b)
					MustSucceed(a.Write([]byte("a")))
					MustSucceed(b.Write([]byte("bb")))
					Expect(rec.Filter(matchName("a.bin"))).To(Equal([]Event{
						{Op: OpOpen, Name: "a.bin"},
						{Op: OpWrite, Name: "a.bin", Length: 1},
					}))
					Expect(
						rec.Filter(matchName("b.bin"), MatchOp(OpWrite)),
					).
						To(Equal([]Event{
							{Op: OpWrite, Name: "b.bin", Length: 2},
						}))
				})

				It("Should return an empty slice for an unknown file", func() {
					Expect(rec.Filter(matchName("missing.bin"))).To(BeEmpty())
				})

				It("Should return all events with no filters", func() {
					a := MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(a)
					MustSucceed(a.Write([]byte("hi")))
					Expect(rec.Filter()).To(Equal(rec.Events()))
				})
			})

			Describe("Count", func() {
				It("Should count events satisfying every filter", func() {
					a := MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(a)
					MustSucceed(a.WriteAt([]byte("xy"), 0))
					MustSucceed(a.WriteAt([]byte("zw"), 4))
					MustSucceed(a.ReadAt(make([]byte, 1), 0))
					Expect(rec.Count(MatchOp(OpWriteAt))).To(Equal(2))
					Expect(
						rec.Count(MatchOp(OpWriteAt), MatchLength(2)),
					).To(Equal(2))
					Expect(rec.Count(MatchOp(OpReadAt))).To(Equal(1))
				})

				It("Should return the total count with no filters", func() {
					a := MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(a)
					MustSucceed(a.Write([]byte("hi")))
					Expect(rec.Count()).To(Equal(2))
				})
			})

			Describe("Reset", func() {
				It("Should clear every recorded event", func() {
					f := MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(f)
					MustSucceed(f.Write([]byte("hello")))
					Expect(rec.Events()).ToNot(BeEmpty())
					rec.Reset()
					Expect(rec.Events()).To(BeEmpty())
				})
			})

			Describe("Pass-through", func() {
				It(
					"Should pass non-recorded FS methods through to the inner FS without recording",
					func() {
						f := MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
						DeferClose(f)
						MustSucceed(f.Write([]byte("hello")))
						rec.Reset()

						Expect(rec.Exists("a.bin")).To(BeTrue())
						Expect(rec.Exists("missing.bin")).To(BeFalse())
						Expect(rec.Events()).To(BeEmpty())
					},
				)

				It(
					"Should pass non-recorded File methods through to the inner File without recording",
					func() {
						f := MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
						DeferClose(f)
						MustSucceed(f.Write([]byte("hello")))
						rec.Reset()

						Expect(f.Truncate(2)).To(Succeed())
						Expect(f.Sync()).To(Succeed())
						Expect(rec.Events()).To(BeEmpty())
					},
				)
			})

			Describe("Intent-based recording", func() {
				It("Should record the requested length on a short read", func() {
					f := MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(f)
					MustSucceed(f.Write([]byte("hi")))
					rec.Reset()

					// Asking for more bytes than the file contains is a short read; the
					// recorder should still record the requested length, not the
					// returned length.
					buf := make([]byte, 16)
					n, err := f.ReadAt(buf, 0)
					Expect(n).To(Equal(2))
					Expect(err).To(MatchError(io.EOF))
					Expect(rec.Filter(matchName("a.bin"))).To(ConsistOf(
						Event{
							Op:     OpReadAt,
							Name:   "a.bin",
							Offset: 0,
							Length: 16,
						},
					))
				})

				It(
					"Should record the requested length when ReadAt fails past EOF",
					func() {
						f := MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
						DeferClose(f)
						MustSucceed(f.Write([]byte("hi")))
						rec.Reset()

						// Reading past the end of the file fails, but the recorder
						// should still capture the attempt with the caller-requested
						// length.
						buf := make([]byte, 4)
						Expect(f.ReadAt(buf, 100)).Error().To(MatchError(io.EOF))
						Expect(rec.Filter(matchName("a.bin"))).To(ConsistOf(
							Event{
								Op:     OpReadAt,
								Name:   "a.bin",
								Offset: 100,
								Length: 4,
							},
						))
					},
				)
			})

			Describe("Concurrency", func() {
				It("Should record every event safely under concurrent writers", func() {
					const writers = 16
					const writesPerWriter = 64
					f := MustSucceed(rec.Open("a.bin", os.O_CREATE|os.O_RDWR))
					DeferClose(f)
					rec.Reset()

					var wg sync.WaitGroup
					wg.Add(writers)
					for range writers {
						go func() {
							defer GinkgoRecover()
							defer wg.Done()
							payload := []byte("x")
							for range writesPerWriter {
								MustSucceed(f.WriteAt(payload, 0))
							}
						}()
					}
					wg.Wait()

					Expect(
						rec.Filter(matchName("a.bin")),
					).To(HaveLen(writers * writesPerWriter))
				})
			})
		})
	}
})
