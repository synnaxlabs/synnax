// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs_test

import (
	"bytes"
	"io"
	"math/rand/v2"
	"os"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Mem", func() {
	Describe("SyncDir", func() {
		It("Should take a current directory element as the directory itself", func() {
			fs := fs.NewMem()
			MustSucceed(fs.Sub("a"))
			Expect(fs.SyncDir(".")).To(Succeed())
			Expect(fs.SyncDir("./a/.")).To(Succeed())
		})
		It("Should name the call and the path of the caller in its error", func() {
			fs := fs.NewMem()
			MustSucceed(fs.Sub("a/b"))
			Expect(fs.SyncDir("a/b/missing")).To(MatchError(
				&os.PathError{Op: "sync", Path: "a/b/missing", Err: os.ErrNotExist},
			))
		})
	})

	DescribeTable(
		"Should refuse an empty filename",
		func(op func(*fs.MemFS) error) {
			mem := fs.NewMem()
			MustSucceed(mem.Sub("a"))
			Expect(op(mem)).To(MatchError(ContainSubstring("empty filename")))
		},
		Entry("open", func(mem *fs.MemFS) error {
			_, err := mem.Open("a/", os.O_CREATE|os.O_RDWR)
			return err
		}),
		Entry("remove", func(mem *fs.MemFS) error { return mem.Remove("a/") }),
		Entry(
			"rename from",
			func(mem *fs.MemFS) error { return mem.Rename("a/", "b") },
		),
	)

	Describe("Current directory elements", func() {
		It("Should refuse a rename onto the root, named by a lone .", func() {
			mem := fs.NewMem()
			MustSucceed(mem.Sub("x"))
			Expect(mem.Rename("x", ".")).
				To(MatchError(ContainSubstring("empty filename")))
			Expect(mem.Exists("x")).To(BeTrue())
		})
		It("Should refuse to rename a name that ends in .", func() {
			mem := fs.NewMem()
			MustSucceed(mem.Sub("a"))
			Expect(mem.Rename("a/.", "b")).To(MatchError(syscall.EINVAL))
			Expect(mem.Exists("a")).To(BeTrue())
		})
		// Each backend is a root FS with no subFS, so no path.Join cleans a name. The
		// string is the prefix that puts a relative name under the root.
		for name, open := range map[string]func() (fs.FS, string){
			"memFS": func() (fs.FS, string) { return fs.NewMem(), "" },
			"faultFS": func() (fs.FS, string) {
				GinkgoHelper()
				return MustSucceed(fault.New(fault.Config{})), ""
			},
			"osFS": func() (fs.FS, string) {
				return fs.Default, GinkgoT().TempDir() + "/"
			},
		} {
			Context(name, func() {
				var (
					fsys fs.FS
					root string
				)
				BeforeEach(func() {
					fsys, root = open()
					MustSucceed(fsys.Sub(root + "a"))
				})
				It(
					"Should stat a directory named with a trailing . like SyncDir",
					func() {
						Expect(fsys.SyncDir(root + "a/.")).To(Succeed())
						info := MustSucceed(fsys.Stat(root + "a/."))
						Expect(info.IsDir()).To(BeTrue())
						Expect(fsys.Exists(root + "a/.")).To(BeTrue())
					},
				)
				DescribeTable("Should fail to open a directory for a write",
					func(flag int) {
						Expect(fsys.Open(root+"a", flag)).Error().
							To(MatchError(syscall.EISDIR))
					},
					Entry("write only", os.O_WRONLY),
					Entry("read and write", os.O_RDWR),
				)
				It(
					"Should refuse to remove a directory named with a trailing .",
					func() {
						Expect(fsys.Remove(root + "a/.")).To(MatchError(syscall.EINVAL))
						Expect(fsys.Exists(root + "a")).To(BeTrue())
					},
				)
				It("Should not create a file named . in a directory", func() {
					Expect(fsys.Open(root+"a/.", os.O_CREATE|os.O_WRONLY)).Error().
						To(MatchError(syscall.EISDIR))
					Expect(fsys.List(root + "a")).To(BeEmpty())
				})
				It(
					"Should keep a file reachable after a rename onto a trailing .",
					func() {
						sub := MustSucceed(fsys.Sub(root + "x"))
						f := MustSucceed(sub.Open("f.txt", os.O_CREATE|os.O_WRONLY))
						Expect(f.Close()).To(Succeed())
						renamed := fsys.Rename(root+"x", root+"a/.") == nil
						at := root + "x/f.txt"
						if renamed {
							at = root + "a/./f.txt"
						}
						Expect(fsys.Exists(at)).To(BeTrue(), "renamed: %v", renamed)
					},
				)
				It("Should return ENOTDIR from SyncDir for a file under a .", func() {
					f := MustSucceed(fsys.Open(root+"a/./f.txt", os.O_CREATE))
					Expect(f.Close()).To(Succeed())
					Expect(fsys.SyncDir(root + "a/./f.txt")).
						To(MatchError(syscall.ENOTDIR))
					Expect(fsys.Exists(root + "a/f.txt")).To(BeTrue())
				})
			})
		}
	})

	It("Should grow a file past its end in one step, with zeros in the gap", func() {
		fsys := fs.NewMem()
		f := MustOpen(fsys.Open("f.bin", os.O_CREATE|os.O_RDWR))
		MustSucceed(f.WriteAt(bytes.Repeat([]byte{0xff}, 8), 0))
		Expect(f.Truncate(2)).To(Succeed())
		MustSucceed(f.WriteAt([]byte{1, 2}, 6))
		Expect(MustSucceed(f.Stat()).Size()).To(BeEquivalentTo(8))
		read := make([]byte, 8)
		MustSucceed(f.ReadAt(read, 0))
		Expect(read).To(Equal([]byte{0xff, 0xff, 0, 0, 0, 0, 1, 2}))

		tail := []byte{1, 2}
		// growAllocs returns the allocations of a write at offset into an empty file.
		// AllocsPerRun counts the allocations of the whole process and returns the
		// integer part of their mean, so other goroutines must allocate runs times or
		// more to change it.
		growAllocs := func(offset int64) float64 {
			GinkgoHelper()
			const runs = 100
			// AllocsPerRun calls the function once more before it counts.
			files := make([]fs.File, runs+1)
			for i := range files {
				name := strconv.FormatInt(offset, 10) + "-" + strconv.Itoa(i) + ".bin"
				files[i] = MustOpen(fsys.Open(name, os.O_CREATE|os.O_RDWR))
			}
			next := 0
			return testing.AllocsPerRun(runs, func() {
				MustSucceed(files[next].WriteAt(tail, offset))
				next++
			})
		}
		Expect(growAllocs(1 << 16)).To(Equal(growAllocs(1 << 10)))
	})

	It("Should hold no memory for zeros written past the bytes of a file", func() {
		const size = 64 << 20
		f := MustOpen(fs.NewMem().Open("f.log", os.O_CREATE|os.O_RDWR))
		zeros := make([]byte, 1<<20)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for off := int64(0); off < size; off += int64(len(zeros)) {
			MustSucceed(f.WriteAt(zeros, off))
		}
		runtime.ReadMemStats(&after)
		Expect(after.TotalAlloc - before.TotalAlloc).To(BeNumerically("<", 1<<20))
		Expect(MustSucceed(f.Stat()).Size()).To(BeEquivalentTo(size))
	})

	It("Should grow a large file without a copy of what it holds", func() {
		const size = 64 << 20
		f := MustOpen(fs.NewMem().Open("f.bin", os.O_CREATE|os.O_RDWR))
		data := bytes.Repeat([]byte{0xff}, 160<<10)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for off := int64(0); off < size; off += int64(len(data)) {
			MustSucceed(f.WriteAt(data, off))
		}
		runtime.ReadMemStats(&after)
		Expect(after.TotalAlloc - before.TotalAlloc).
			To(BeNumerically("<", size+size/8))
	})

	It("Should hold the same bytes as a slice after writes and truncates", func() {
		const limit = 2 << 20
		var (
			rng  = rand.New(rand.NewPCG(uint64(GinkgoRandomSeed()), 0))
			f    = MustOpen(fs.NewMem().Open("f.bin", os.O_CREATE|os.O_RDWR))
			want []byte
		)
		// resize cuts want to size bytes, or grows it with zeros.
		resize := func(size int) {
			grown := make([]byte, size)
			copy(grown, want)
			want = grown
		}
		// offset returns a byte of the file, on a 64 KiB border half of the time.
		offset := func() int {
			off := rng.IntN(limit)
			if rng.IntN(2) == 0 {
				off &^= 64<<10 - 1
			}
			return off
		}
		for range 200 {
			off := offset()
			if rng.IntN(4) == 0 {
				Expect(f.Truncate(int64(off))).To(Succeed())
				resize(off)
			} else {
				p := bytes.Repeat([]byte{byte(rng.IntN(3))}, rng.IntN(600<<10))
				Expect(f.WriteAt(p, int64(off))).To(Equal(len(p)))
				resize(max(len(want), off+len(p)))
				copy(want[off:], p)
			}
			Expect(MustSucceed(f.Stat()).Size()).To(BeEquivalentTo(len(want)))
			got := make([]byte, len(want))
			if len(want) > 0 {
				Expect(f.ReadAt(got, 0)).To(Equal(len(want)))
			}
			// Equal prints both slices of a failure.
			Expect(bytes.Equal(got, want)).To(BeTrue())
		}
	})

	It("Should read zeros past the bytes of a file that zeros grew", func() {
		f := MustOpen(fs.NewMem().Open("f.bin", os.O_CREATE|os.O_RDWR))
		MustSucceed(f.WriteAt(bytes.Repeat([]byte{0xff}, 8), 0))
		Expect(f.Truncate(2)).To(Succeed())
		MustSucceed(f.WriteAt(make([]byte, 14), 2))
		Expect(MustSucceed(f.Stat()).Size()).To(BeEquivalentTo(16))
		read := make([]byte, 16)
		Expect(f.ReadAt(read, 0)).To(Equal(16))
		Expect(read).To(Equal(append([]byte{0xff, 0xff}, make([]byte, 14)...)))
		MustSucceed(f.WriteAt([]byte{1}, 7))
		Expect(f.ReadAt(read, 0)).To(Equal(16))
		Expect(
			read,
		).To(Equal([]byte{0xff, 0xff, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0}))
		Expect(f.ReadAt(read[:4], 12)).To(Equal(4))
		Expect(read[:4]).To(Equal(make([]byte, 4)))
		Expect(f.ReadAt(read, 16)).Error().To(MatchError(io.EOF))
	})

	It("Should advance the modification time on every write", func() {
		fs := fs.NewMem()
		var prev time.Time
		for range 100 {
			f := MustSucceed(fs.Open("f.txt", os.O_CREATE|os.O_WRONLY|os.O_TRUNC))
			MustSucceed(f.Write([]byte("tacocat")))
			Expect(f.Close()).To(Succeed())
			mod := MustSucceed(fs.Stat("f.txt")).ModTime()
			Expect(mod).To(BeTemporally(">", prev))
			prev = mod
		}
	})

	It("Should read a file info name while another goroutine renames it", func() {
		fs := fs.NewMem()
		f := MustSucceed(fs.Open("a", os.O_CREATE|os.O_WRONLY))
		Expect(f.Close()).To(Succeed())
		info := MustSucceed(fs.Stat("a"))
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			Expect(fs.Rename("a", "b")).To(Succeed())
		}()
		Expect(info.Name()).To(Equal("a"))
		Eventually(done).Should(BeClosed())
	})
})
