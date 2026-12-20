// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"context"
	"os"
	"strconv"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	errSync = errors.New("sync failed")
	errRead = errors.New("read failed")
)

var _ = Describe("Files", func() {
	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var fs *opFS
			BeforeEach(func() { fs = newOpFS(makeFS()) })

			name := checkpoint.Name(generation)
			exists := func(name string) bool {
				GinkgoHelper()
				return MustSucceed(fs.Exists(name))
			}

			Describe("Write", func() {
				It(
					"Should write the body, sync, sync the root, then commit the "+
						"header sector",
					func() {
						Expect(
							checkpoint.Write(fs, db, generation, sample(2)),
						).To(Succeed())
						b := fileBytes(fs, name)
						Expect(fs.Ops()).To(Equal([]string{
							"truncate " + name + " " + itoa(len(b)),
							"write " + name + " 4096 " + itoa(len(b)-4096),
							"sync " + name,
							`syncdir ""`,
							"write " + name + " 0 512",
							"sync " + name,
						}))
						_, s := MustSucceed2(checkpoint.Read(fs, generation))
						Expect(s.Sequence).To(Equal(uint64(77)))
						Expect(s.Channels).To(HaveLen(3))
					},
				)

				DescribeTable(
					"Should remove the head of a failed attempt and sync the root",
					func(failSync int) {
						fs.failSync = failSync
						Expect(
							checkpoint.Write(fs, db, generation, sample(2)),
						).To(MatchError(errSync))
						Expect(exists(name)).To(BeFalse())
						ops := fs.Ops()
						Expect(ops[len(ops)-2:]).
							To(Equal([]string{"remove " + name, `syncdir ""`}))
						syncs := 0
						for _, op := range ops {
							if op == "sync "+name {
								syncs++
							}
						}
						Expect(
							syncs,
						).To(Equal(failSync-1), "no sync after the failed one")
					},
					Entry("at the body sync", 1),
					Entry("at the commit sync", 2),
				)

				It(
					"Should remove the head and sync the root when the root sync "+
						"before the commit fails",
					func() {
						fs.failDir = 1
						Expect(
							checkpoint.Write(fs, db, generation, sample(2)),
						).To(MatchError(errSync))
						Expect(exists(name)).To(BeFalse())
						ops := fs.Ops()
						Expect(ops).ToNot(ContainElement("write " + name + " 0 512"))
						Expect(ops[len(ops)-2:]).
							To(Equal([]string{"remove " + name, `syncdir ""`}))
					},
				)

				It("Should refuse a head that exists", func() {
					Expect(
						checkpoint.Write(fs, db, generation, sample(2)),
					).To(Succeed())
					Expect(checkpoint.Write(fs, db, generation, sample(2))).
						To(MatchError(ContainSubstring("exists")))
					_, s := MustSucceed2(checkpoint.Read(fs, generation))
					Expect(s.Channels).To(HaveLen(3))
				})
			})

			Describe("Sync", func() {
				It("Should sync the head and write nothing to it", func() {
					Expect(
						checkpoint.Write(fs, db, generation, sample(2)),
					).To(Succeed())
					b := fileBytes(fs, name)
					ops := len(fs.Ops())
					Expect(checkpoint.Sync(fs, generation)).To(Succeed())
					Expect(fs.Ops()[ops:]).To(HaveExactElements("sync " + name))
					Expect(fileBytes(fs, name)).To(Equal(b))
				})

				It("Should return the open error of a missing head", func() {
					Expect(checkpoint.Sync(fs, generation)).
						To(MatchError(os.ErrNotExist))
				})
			})

			Describe("Read", func() {
				var b []byte
				BeforeEach(func() {
					Expect(
						checkpoint.Write(fs, db, generation, sample(4000)),
					).To(Succeed())
					b = fileBytes(fs, name)
				})

				DescribeTable(
					"Should pass when each bad range reads well a second time",
					func(offs ...int64) {
						for i, off := range offs {
							if off < 0 {
								offs[i] = int64(len(b)) + off
							}
							fs.Flip(offs[i], 1)
						}
						_, s := MustSucceed2(checkpoint.Read(fs, generation))
						Expect(s.Channels).To(HaveLen(3))
						for _, off := range offs {
							Expect(fs.Reads(off)).To(Equal(2))
						}
					},
					Entry("header sector", int64(30)),
					Entry("second chunk", int64(4096+65_536+9)),
					Entry("chunk table, at its end", int64(-1)),
					Entry("header sector, then a chunk", int64(30), int64(4096+7)),
				)

				DescribeTable(
					"Should refuse a range that fails on both reads",
					func(off int64, msg string) {
						fs.Flip(off, -1)
						Expect(checkpoint.Read(fs, generation)).Error().To(And(
							MatchError(place.ErrCorrupt),
							MatchError(ContainSubstring(msg)),
						))
						Expect(fs.Reads(off)).To(Equal(2))
					},
					Entry("header sector", int64(30), "header sector fails"),
					Entry("first chunk", int64(4096), "chunk at 4096 fails"),
				)

				// failFirst fails the first n reads of the head with failure, and
				// returns the number of reads of the head.
				failFirst := func(n int, failure error) func() int {
					var (
						readsMu sync.Mutex
						reads   int
					)
					fs.mu.Lock()
					defer fs.mu.Unlock()
					fs.onRead = func(file string, _ int64, _ int, err error) error {
						if file != name {
							return err
						}
						readsMu.Lock()
						defer readsMu.Unlock()
						if reads++; reads <= n {
							return failure
						}
						return err
					}
					return func() int {
						readsMu.Lock()
						defer readsMu.Unlock()
						return reads
					}
				}

				It("Should pass when the first read of the head fails", func() {
					reads := failFirst(1, errRead)
					_, s := MustSucceed2(checkpoint.Read(fs, generation))
					Expect(s.Channels).To(HaveLen(3))
					Expect(reads()).To(Equal(2))
				})

				DescribeTable(
					"Should return the read error when both reads of the head fail",
					func(failure error) {
						reads := failFirst(2, failure)
						Expect(checkpoint.Read(fs, generation)).Error().To(SatisfyAll(
							MatchError(failure),
							Not(MatchError(place.ErrCorrupt)),
						))
						Expect(reads()).To(Equal(2))
					},
					Entry("a disk fault", errRead),
					Entry("a head gone after the open", os.ErrNotExist),
					Entry("a canceled read", context.Canceled),
				)

				It(
					"Should report a zero header sector as incomplete after two reads",
					func() {
						f := MustSucceed(fs.Open(name, os.O_RDWR))
						Expect(f.WriteAt(make([]byte, 512), 0)).To(Equal(512))
						Expect(f.Close()).To(Succeed())
						fs.Flip(3, 0)
						Expect(checkpoint.Read(fs, generation)).Error().
							To(MatchError(checkpoint.ErrIncomplete))
						Expect(fs.Reads(3)).To(Equal(2))
					},
				)

				It(
					"Should refuse a head under the filename of another generation",
					func() {
						other := checkpoint.Name(generation + 1)
						Expect(fs.Rename(name, other)).To(Succeed())
						Expect(checkpoint.Read(fs, generation+1)).Error().
							To(MatchError(place.ErrCorrupt))
					},
				)
			})

			Describe("Prepare", func() {
				// prepare makes the file of log 4 through an owner of logs of size
				// bytes, and returns the error that it reports to OnPrepared.
				prepare := func(size int64) error {
					GinkgoHelper()
					p := &calls{}
					c := MustSucceed(checkpoint.New(checkpoint.Config{
						FS:         fs,
						DB:         db,
						LogSize:    size,
						OnPrepared: p.on,
						OnFailed:   noFailure,
						Executor:   goExec,
					}))
					start(c)
					c.Prepare(4)
					Eventually(p.count).WithTimeout(fileTimeout).Should(Equal(1))
					return p.errs[0]
				}

				It(
					"Should make a missing log of its size and remove a leftover head",
					func() {
						f := MustSucceed(
							fs.Open(checkpoint.Name(4), os.O_CREATE|os.O_RDWR),
						)
						Expect(f.Close()).To(Succeed())
						Expect(prepare(3 * log.BlockSize)).To(Succeed())
						Expect(exists(checkpoint.Name(4))).To(BeFalse())
						info := MustSucceed(fs.Stat(log.Name(4)))
						Expect(info.Size()).To(Equal(int64(3 * log.BlockSize)))
					},
				)

				It("Should keep a log of its size and remake a short one", func() {
					Expect(prepare(3 * log.BlockSize)).To(Succeed())
					writes := len(fs.Ops())
					Expect(prepare(3 * log.BlockSize)).To(Succeed())
					Expect(fs.Ops()[writes:]).To(HaveExactElements(
						"remove "+checkpoint.Name(4),
						"sync "+log.Name(4),
						`syncdir ""`,
					), "no write")
					Expect(prepare(4 * log.BlockSize)).To(Succeed())
					info := MustSucceed(fs.Stat(log.Name(4)))
					Expect(info.Size()).To(Equal(int64(4 * log.BlockSize)))
				})
			})

			Describe("Clean", func() {
				create := func(names ...string) {
					GinkgoHelper()
					for _, n := range names {
						f := MustSucceed(fs.Open(n, os.O_CREATE|os.O_RDWR))
						Expect(f.Close()).To(Succeed())
					}
				}
				left := func() []string {
					GinkgoHelper()
					entries := MustSucceed(fs.List(""))
					names := make([]string, 0, len(entries))
					for _, e := range entries {
						names = append(names, e.Name())
					}
					return names
				}
				head, lg := checkpoint.Name, log.Name
				// clean runs the first step of an owner whose recovery opened the head
				// of live, which cleans the root against it, and returns the error that
				// the owner sent to OnFailed, or nil.
				clean := func(live uint64) error {
					GinkgoHelper()
					var failure error
					c := MustSucceed(checkpoint.New(checkpoint.Config{
						FS:         fs,
						DB:         db,
						LogSize:    log.BlockSize,
						OnPrepared: func(uint64, error) {},
						OnFailed:   func(_ uint64, err error) { failure = err },
						Executor:   goExec,
						Live:       live,
					}))
					ctx, cancel := context.WithCancel(context.Background())
					cancel()
					c.Run(ctx)
					return failure
				}
				// complete writes a head that Read takes for each generation of gs.
				complete := func(gs ...uint64) {
					GinkgoHelper()
					for _, g := range gs {
						Expect(
							checkpoint.Write(fs, db, g, &state.Snapshot{Sequence: 1}),
						).To(Succeed())
					}
				}

				It(
					"Should keep the newest older head and every log from it on",
					func() {
						complete(1, 2, 3)
						create(lg(1), lg(2), lg(3), lg(4))
						Expect(clean(3)).To(Succeed())
						Expect(
							left(),
						).To(ConsistOf(head(2), head(3), lg(2), lg(3), lg(4)))
						Expect(fs.Ops()[len(fs.Ops())-1]).To(Equal(`syncdir ""`))
					},
				)

				It(
					"Should keep an older head across a generation with no head",
					func() {
						complete(1, 3)
						create(lg(1), lg(2), lg(3))
						Expect(clean(3)).To(Succeed())
						Expect(
							left(),
						).To(ConsistOf(head(1), head(3), lg(1), lg(2), lg(3)))
					},
				)

				It("Should read only names of 16 hex digits as generations", func() {
					complete(1, 4)
					create("3.head", lg(1), lg(2), lg(3), lg(4))
					Expect(clean(4)).To(Succeed())
					Expect(
						left(),
					).To(ConsistOf(head(1), "3.head", head(4), lg(1), lg(2),
						lg(3), lg(4)))
				})

				It("Should keep the complete head before a head that Read refuses",
					func() {
						complete(1, 3)
						create(head(2), lg(1), lg(2), lg(3))
						Expect(clean(3)).To(Succeed())
						Expect(left()).To(ConsistOf(head(1), head(2), head(3), lg(1),
							lg(2), lg(3)))
					})

				It(
					"Should return a read error of an older head and remove nothing",
					func() {
						complete(1, 2, 3)
						create(lg(2), lg(3), lg(4))
						fs.failRead = head(2)
						Expect(clean(3)).To(SatisfyAll(
							MatchError(errRead),
							beMarked(checkpoint.ErrCleanFailed),
						))
						Expect(
							left(),
						).To(ConsistOf(head(1), head(2), head(3), lg(2), lg(3), lg(4)))
					},
				)

				It("Should keep no older head whose logs are not all there", func() {
					complete(1, 2, 4)
					create(lg(1), lg(3), lg(4), "meta.json", head(1)+".damaged")
					Expect(clean(4)).To(Succeed())
					Expect(left()).
						To(ConsistOf(head(4), lg(4), "meta.json", head(1)+".damaged"))
				})
			})
		})
	}
})

func readErr(fs xfs.FS, gen uint64) error {
	_, _, err := checkpoint.Read(fs, gen)
	return err
}

func itoa(n int) string { return strconv.Itoa(n) }

// fileBytes returns the bytes of the file name in fs.
func fileBytes(fs xfs.FS, name string) []byte {
	GinkgoHelper()
	f := MustSucceed(fs.Open(name, os.O_RDONLY))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	b := make([]byte, MustSucceed(f.Stat()).Size())
	MustSucceed(f.ReadAt(b, 0))
	return b
}
