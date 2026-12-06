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
	"io"
	"maps"
	"os"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	invariants "github.com/synnaxlabs/x/io/fs/internal/invariants"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Default", func() {
	It("Should sync the working directory for an empty name", func() {
		Expect(xfs.Default.SyncDir("")).To(Succeed())
	})
})

var _ = Describe("CopyFile", func() {
	It("Should sync the copy, so its bytes stay after a power loss", func() {
		src, dst := xfs.NewMem(), MustSucceed(fault.New(fault.Config{}))
		Expect(xfs.WriteFile(src, "f.txt", []byte("tacocat"))).To(Succeed())
		Expect(xfs.CopyFile(src, dst, "f.txt")).To(Succeed())
		Expect(dst.SyncDir("")).To(Succeed())
		image := MustSucceed(dst.Crash(fault.CrashConfig{}))
		Expect(xfs.ReadFile(image, "f.txt")).To(Equal([]byte("tacocat")))
	})
})

var _ = Describe("CopyDir", func() {
	It("Should sync the copy, so the whole tree stays after a power loss", func() {
		src, dst := xfs.NewMem(), MustSucceed(fault.New(fault.Config{}))
		MustSucceed(src.Sub("dir/child/empty"))
		Expect(xfs.WriteFile(src, "dir/a.txt", []byte("a"))).To(Succeed())
		Expect(xfs.WriteFile(src, "dir/child/b.txt", []byte("b"))).To(Succeed())
		Expect(xfs.CopyDir(src, dst, "dir")).To(Succeed())
		Expect(dst.SyncDir("")).To(Succeed())
		image := MustSucceed(dst.Crash(fault.CrashConfig{}))
		Expect(xfs.ReadFile(image, "dir/a.txt")).To(Equal([]byte("a")))
		Expect(xfs.ReadFile(image, "dir/child/b.txt")).To(Equal([]byte("b")))
		Expect(image.Exists("dir/child/empty")).To(BeTrue())
	})
})

var _ = Describe("TempName", func() {
	It("Should name the file that WriteFile writes before it renames it", func() {
		disk := &openRecorder{FS: xfs.NewMem()}
		Expect(xfs.WriteFile(disk, "f.txt", []byte("tacocat"))).To(Succeed())
		Expect(disk.opened).To(ContainElement(xfs.TempName("f.txt")))
		Expect(disk.Exists(xfs.TempName("f.txt"))).To(BeFalse())
	})
})

// openRecorder records the name of each file that it opens.
type openRecorder struct {
	xfs.FS
	opened []string
}

func (r *openRecorder) Open(name string, flag int) (xfs.File, error) {
	r.opened = append(r.opened, name)
	return r.FS.Open(name, flag)
}

var _ = Describe("WriteFile", func() {
	DescribeTable(
		"Should keep the whole file after a power loss",
		func(crash fault.CrashConfig) {
			disk := MustSucceed(fault.New(fault.Config{}))
			MustSucceed(disk.Sub("dir"))
			Expect(disk.SyncDir("")).To(Succeed())
			Expect(xfs.WriteFile(disk, "dir/f.txt", []byte("tacocat"))).To(Succeed())
			image := MustSucceed(disk.Crash(crash))
			Expect(xfs.ReadFile(image, "dir/f.txt")).To(Equal([]byte("tacocat")))
		},
		Entry("that keeps no change that is not durable", fault.CrashConfig{}),
		Entry(
			"that keeps each directory entry but no data that is not durable",
			fault.CrashConfig{EntrySurvivalRate: 1},
		),
	)
	It(
		"Should keep the old file and leave no temporary file when the sync fails",
		func() {
			disk := MustSucceed(fault.New(fault.Config{}))
			Expect(xfs.WriteFile(disk, "f.txt", []byte("old"))).To(Succeed())
			Expect(disk.Arm(fault.Config{SyncErrorAt: 1})).To(Succeed())
			Expect(xfs.WriteFile(disk, "f.txt", []byte("new"))).
				To(MatchError(syscall.EIO))
			Expect(xfs.ReadFile(disk, "f.txt")).To(Equal([]byte("old")))
			Expect(disk.Exists("f.txt.tmp")).To(BeFalse())
		},
	)
})

var _ = Describe("FS", func() {
	for fsName, openFS := range fileSystemsWithFault() {
		var fs xfs.FS
		Context("FS: "+fsName, Ordered, func() {
			BeforeEach(func() { fs = openFS() })
			Describe("Sub", func() {
				It("Should fail with ENOTDIR on a file", func() {
					file := MustSucceed(fs.Open("sub_file.txt", os.O_CREATE))
					Expect(file.Close()).To(Succeed())
					Expect(fs.Sub("sub_file.txt")).Error().
						To(MatchError(syscall.ENOTDIR))
					Expect(fs.Remove("sub_file.txt")).To(Succeed())
				})
			})
			Describe("Stat", func() {
				It("Should return the correct file info", func() {
					file := MustSucceed(fs.Open("test_file.txt", os.O_CREATE|os.O_RDWR))
					Expect(file.Write([]byte("tacocat"))).To(Equal(7))
					stats := MustSucceed(file.Stat())
					Expect(stats.Size()).To(Equal(int64(7)))
					Expect(file.Close()).To(Succeed())
					Expect(fs.Remove("test_file.txt")).To(Succeed())
				})
			})
			Describe("Open", func() {
				Describe("Create test CREATE flag", func() {
					It("Should create a file", func() {
						file := MustSucceed(fs.Open("test_file.txt", os.O_CREATE))
						fileStats := MustSucceed(file.Stat())
						Expect(fileStats.Name()).To(Equal("test_file.txt"))
						Expect(file.Close()).To(Succeed())
					})
				})
				Describe("Create test without create flag", func() {
					It("Should not create a file", func() {
						Expect(fs.Open("test_file.txt", os.O_RDONLY)).Error().
							To(MatchError(os.ErrNotExist))
					})
					It("Should not create a file under write mode", func() {
						Expect(fs.Open("test_file.txt", os.O_WRONLY)).Error().
							To(MatchError(os.ErrNotExist))
						Expect(MustSucceed(fs.Exists("test_file.txt"))).To(BeFalse())
					})
					It("Should not create a file under read write mode", func() {
						Expect(fs.Open("test_file.txt", os.O_RDWR)).Error().
							To(MatchError(os.ErrNotExist))
						Expect(MustSucceed(fs.Exists("test_file.txt"))).To(BeFalse())
					})
				})
				Describe("Create test with exclusive", func() {
					It("Should create a file in MemFS", func() {
						f := MustSucceed(
							fs.Open("test_file.txt", os.O_CREATE|os.O_EXCL),
						)
						Expect(f.Close()).To(Succeed())
					})
					It("Should fail with ErrExist when the file exists", func() {
						f := MustSucceed(fs.Open("test_file.txt", os.O_CREATE))
						Expect(f.Close()).To(Succeed())
						Expect(fs.Open("test_file.txt", os.O_CREATE|os.O_EXCL)).Error().
							To(MatchError(os.ErrExist))
					})
				})
				Describe("Read file test", func() {
					It("Should read a file in MemFS", func() {
						f := MustSucceed(fs.Open("test_file.txt", os.O_CREATE))
						Expect(f.Close()).To(Succeed())

						file := MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						info := MustSucceed(file.Stat())
						Expect(info.Name()).To(Equal("test_file.txt"))
						Expect(file.Close()).To(Succeed())
					})
					It("Should read a file even when passed in with create", func() {
						f := MustSucceed(
							fs.Open("test_file.txt", os.O_CREATE|os.O_RDWR),
						)
						Expect(f.Write([]byte{1, 2, 3, 4})).To(Equal(4))
						Expect(f.Close()).To(Succeed())

						f = MustSucceed(fs.Open("test_file.txt", os.O_CREATE|os.O_RDWR))
						stats := MustSucceed(f.Stat())
						Expect(stats.Size()).To(BeEquivalentTo(4))
						buf := make([]byte, 4)
						Expect(f.Read(buf)).To(Equal(4))
						Expect(buf).To(Equal([]byte{1, 2, 3, 4}))
						Expect(f.Close()).To(Succeed())
					})
				})
				Describe("Read nonexistent file test", func() {
					It("Should break when no such file exists", func() {
						Expect(fs.Open("test_file.txt", os.O_RDONLY)).Error().
							To(MatchError(os.ErrNotExist))
					})
				})
				Describe("Reader/Writer test", func() {
					It("Should write & read the contents of file in MemFS", func() {
						f := MustSucceed(fs.Open("test_file.txt", os.O_CREATE))
						Expect(f.Close()).To(Succeed())

						file := MustSucceed(fs.Open("test_file.txt", os.O_RDWR))
						Expect(file.Write([]byte("tacocat"))).To(Equal(7))
						Expect(file.Close()).To(Succeed())

						file = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						r := make([]byte, 7)
						Expect(file.Read(r)).To(Equal(7))
						Expect(r).To(Equal([]byte("tacocat")))
						Expect(file.Close()).To(Succeed())
					})
				})
				Describe("Reader/Writer without permission", func() {
					It("Should read but not write to file", func() {
						f := MustSucceed(fs.Open("test_file.txt", os.O_CREATE))
						Expect(f.Close()).To(Succeed())

						file := MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						Expect(file.Write([]byte("tacocat"))).Error().
							To(MatchError(invariants.ErrAccessDenied))
						Expect(file.Close()).To(Succeed())

						file = MustSucceed(fs.Open("test_file.txt", os.O_WRONLY))
						Expect(file.Write([]byte("tacocat"))).To(Equal(7))
						Expect(file.Close()).To(Succeed())

						file = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						r := make([]byte, 7)
						Expect(file.Read(r)).To(Equal(7))
						Expect(r).To(Equal([]byte("tacocat")))
						Expect(file.Close()).To(Succeed())
					})
				})
				Describe("ReaderAt/WriterAt test", func() {
					It("Should write & read the contents of file in MemFS", func() {
						f := MustSucceed(fs.Open("test_file.txt", os.O_CREATE))
						Expect(f.Close()).To(Succeed())

						file := MustSucceed(fs.Open("test_file.txt", os.O_RDWR))
						Expect(file.WriteAt([]byte("tacocat"), 3)).To(Equal(7))
						Expect(file.Close()).To(Succeed())

						file = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						r := make([]byte, 10)
						Expect(file.Read(r)).To(Equal(10))
						Expect(r).To(Equal([]byte("\x00\x00\x00tacocat")))
						Expect(file.Close()).To(Succeed())

						file = MustSucceed(fs.Open("test_file.txt", os.O_RDWR))
						Expect(file.WriteAt([]byte("ocataco"), 1)).To(Equal(7))
						Expect(file.Close()).To(Succeed())

						file = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						r = make([]byte, 10)
						Expect(file.Read(r)).To(Equal(10))
						Expect(r).To(Equal([]byte("\x00ocatacoat")))
						Expect(file.Close()).To(Succeed())
					})
				})

				// Added test to assert a fix to the behavior that memFS's open does not
				// open with the os.O_APPEND flag.
				Describe("Append mode", func() {
					It("Should append to the end of a file", func() {
						f := MustSucceed(
							fs.Open("test_file.txt", os.O_CREATE|os.O_WRONLY),
						)
						Expect(f.Write([]byte("oldoldold"))).To(Equal(9))
						Expect(f.Close()).To(Succeed())

						f = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						stats := MustSucceed(fs.Stat("test_file.txt"))
						Expect(stats.Size()).To(BeEquivalentTo(9))
						buf := make([]byte, 9)
						Expect(f.Read(buf)).To(Equal(9))
						Expect(buf).To(Equal([]byte("oldoldold")))
						Expect(f.Close()).To(Succeed())

						f = MustSucceed(fs.Open("test_file.txt", os.O_RDWR|os.O_APPEND))
						Expect(f.Write([]byte("newnew"))).To(Equal(6))
						Expect(f.Close()).To(Succeed())

						f = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						stats = MustSucceed(fs.Stat("test_file.txt"))
						Expect(stats.Size()).To(BeEquivalentTo(15))
						buf = make([]byte, 15)
						Expect(f.Read(buf)).To(Equal(15))
						Expect(buf).To(Equal([]byte("oldoldoldnewnew")))
						Expect(f.Close()).To(Succeed())
					})
					It("Should append at the end after another handle writes", func() {
						flag := os.O_CREATE | os.O_WRONLY | os.O_APPEND
						a := MustSucceed(fs.Open("test_file.txt", flag))
						b := MustSucceed(fs.Open("test_file.txt", flag))
						Expect(a.Write([]byte("aa"))).To(Equal(2))
						Expect(b.Write([]byte("bb"))).To(Equal(2))
						Expect(a.Write([]byte("cc"))).To(Equal(2))
						Expect(a.Close()).To(Succeed())
						Expect(b.Close()).To(Succeed())
						f := MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						buf := make([]byte, 6)
						Expect(f.Read(buf)).To(Equal(6))
						Expect(buf).To(Equal([]byte("aabbcc")))
						Expect(f.Close()).To(Succeed())
					})
					It("Should overwrite when there is no Append flag", func() {
						f := MustSucceed(
							fs.Open("test_file.txt", os.O_CREATE|os.O_WRONLY),
						)
						Expect(f.Write([]byte("oldoldold"))).To(Equal(9))
						Expect(f.Close()).To(Succeed())

						f = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						stats := MustSucceed(fs.Stat("test_file.txt"))
						Expect(stats.Size()).To(BeEquivalentTo(9))
						buf := make([]byte, 9)
						Expect(f.Read(buf)).To(Equal(9))
						Expect(buf).To(Equal([]byte("oldoldold")))
						Expect(f.Close()).To(Succeed())

						f = MustSucceed(fs.Open("test_file.txt", os.O_RDWR))
						Expect(f.Write([]byte("newnew"))).To(Equal(6))
						Expect(f.Close()).To(Succeed())

						f = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						stats = MustSucceed(fs.Stat("test_file.txt"))
						Expect(stats.Size()).To(BeEquivalentTo(9))
						buf = make([]byte, 9)
						Expect(f.Read(buf)).To(Equal(9))
						Expect(buf).To(Equal([]byte("newnewold")))
						Expect(f.Close()).To(Succeed())
					})
					It(
						"Should work for a combination of APPEND and not APPEND",
						func() {
							f := MustSucceed(
								fs.Open("test_file.txt", os.O_CREATE|os.O_WRONLY),
							)
							Expect(f.Write([]byte("oldoldold"))).To(Equal(9))
							Expect(f.Close()).To(Succeed())

							f = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
							stats := MustSucceed(fs.Stat("test_file.txt"))
							Expect(stats.Size()).To(BeEquivalentTo(9))
							buf := make([]byte, 9)
							Expect(f.Read(buf)).To(Equal(9))
							Expect(buf).To(Equal([]byte("oldoldold")))
							Expect(f.Close()).To(Succeed())

							f = MustSucceed(fs.Open("test_file.txt", os.O_WRONLY))
							Expect(f.Write([]byte("newnew"))).To(Equal(6))
							Expect(f.Close()).To(Succeed())

							f = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
							stats = MustSucceed(fs.Stat("test_file.txt"))
							Expect(stats.Size()).To(BeEquivalentTo(9))
							Expect(f.Read(buf)).To(Equal(9))
							Expect(buf).To(Equal([]byte("newnewold")))
							Expect(f.Close()).To(Succeed())

							f = MustSucceed(
								fs.Open("test_file.txt", os.O_WRONLY|os.O_APPEND),
							)
							Expect(f.Write([]byte("brandnew"))).To(Equal(8))
							Expect(f.Write([]byte("haha"))).To(Equal(4))
							Expect(f.Close()).To(Succeed())

							f = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
							stats = MustSucceed(fs.Stat("test_file.txt"))
							Expect(stats.Size()).To(BeEquivalentTo(21))
							buf = make([]byte, 21)
							Expect(f.Read(buf)).To(Equal(21))
							Expect(buf).To(Equal([]byte("newnewoldbrandnewhaha")))
							Expect(f.Close()).To(Succeed())

							f = MustSucceed(fs.Open("test_file.txt", os.O_WRONLY))
							Expect(f.Write([]byte("ipromise"))).To(Equal(8))
							Expect(f.Write([]byte("n"))).To(Equal(1))
							Expect(f.Write([]byte("e"))).To(Equal(1))
							Expect(f.Write([]byte("w"))).To(Equal(1))
							Expect(f.Close()).To(Succeed())

							f = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
							stats = MustSucceed(fs.Stat("test_file.txt"))
							Expect(stats.Size()).To(BeEquivalentTo(21))
							buf = make([]byte, 21)
							Expect(f.Read(buf)).To(Equal(21))
							Expect(buf).To(Equal([]byte("ipromisenewandnewhaha")))
							Expect(f.Close()).To(Succeed())

							f = MustSucceed(
								fs.Open("test_file.txt", os.O_WRONLY|os.O_APPEND),
							)
							Expect(f.Write([]byte("t"))).To(Equal(1))
							Expect(f.Write([]byte("e"))).To(Equal(1))
							Expect(f.Write([]byte("a"))).To(Equal(1))
							Expect(f.Close()).To(Succeed())

							f = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
							stats = MustSucceed(fs.Stat("test_file.txt"))
							Expect(stats.Size()).To(BeEquivalentTo(24))
							buf = make([]byte, 24)
							Expect(f.Read(buf)).To(Equal(24))
							Expect(buf).To(Equal([]byte("ipromisenewandnewhahatea")))
							Expect(f.Close()).To(Succeed())
						},
					)
				})
				Describe("Truncate mode", func() {
					It(
						"Should truncate an existing file to zero length with O_TRUNC",
						func() {
							f := MustSucceed(
								fs.Open("test_file.txt", os.O_CREATE|os.O_WRONLY),
							)
							Expect(f.Write([]byte("original content"))).To(Equal(16))
							Expect(f.Close()).To(Succeed())

							stats := MustSucceed(fs.Stat("test_file.txt"))
							Expect(stats.Size()).To(BeEquivalentTo(16))

							f = MustSucceed(
								fs.Open("test_file.txt", os.O_WRONLY|os.O_TRUNC),
							)
							Expect(f.Close()).To(Succeed())

							stats = MustSucceed(fs.Stat("test_file.txt"))
							Expect(stats.Size()).To(BeZero())

							f = MustSucceed(fs.Open("test_file.txt", os.O_WRONLY))
							Expect(f.Write([]byte("new content"))).To(Equal(11))
							Expect(f.Close()).To(Succeed())

							f = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
							buf := make([]byte, 11)
							Expect(f.Read(buf)).To(Equal(11))
							Expect(buf).To(Equal([]byte("new content")))
							Expect(f.Close()).To(Succeed())
						},
					)

					It("Should truncate and write in a single operation", func() {
						f := MustSucceed(
							fs.Open("test_file.txt", os.O_CREATE|os.O_WRONLY),
						)
						Expect(f.Write([]byte("old data that should be gone"))).
							To(Equal(28))
						Expect(f.Close()).To(Succeed())

						f = MustSucceed(
							fs.Open("test_file.txt", os.O_WRONLY|os.O_TRUNC),
						)
						Expect(f.Write([]byte("new data"))).To(Equal(8))
						Expect(f.Close()).To(Succeed())

						stats := MustSucceed(fs.Stat("test_file.txt"))
						Expect(stats.Size()).To(BeEquivalentTo(8))
						f = MustSucceed(fs.Open("test_file.txt", os.O_RDONLY))
						buf := make([]byte, 8)
						Expect(f.Read(buf)).To(Equal(8))
						Expect(buf).To(Equal([]byte("new data")))
						Expect(f.Close()).To(Succeed())
					})
				})
			})
			Describe("Sub", func() {
				It("Should make subdirectories", func() {
					Expect(fs.Sub("sub1")).ToNot(BeNil())
					Expect(fs.Exists("sub1")).To(BeTrue())
					Expect(fs.Exists("sub2")).To(BeFalse())

					Expect(fs.Sub("sub2")).ToNot(BeNil())
					Expect(fs.Exists("sub1")).To(BeTrue())
					Expect(fs.Exists("sub2")).To(BeTrue())
				})
				It("Should make missing parent directories", func() {
					Expect(fs.Sub("parent/child")).ToNot(BeNil())
					Expect(fs.Exists("parent/child")).To(BeTrue())
				})
				It("Should give FS of subdirectories", func() {
					Expect(fs.Sub("sub1")).ToNot(BeNil())
					Expect(fs.Exists("sub1")).To(BeTrue())
					Expect(fs.Exists("sub2")).To(BeFalse())

					subFS := MustSucceed(fs.Sub("sub2"))
					Expect(fs.Exists("sub1")).To(BeTrue())
					Expect(fs.Exists("sub2")).To(BeTrue())

					f := MustSucceed(subFS.Open("yum.txt", os.O_CREATE))
					Expect(f.Close()).To(Succeed())
					Expect(subFS.Exists("yum.txt")).To(BeTrue())
				})
				It("Should correctly interpret relative paths", func() {
					Expect(fs.Sub("./sub1")).ToNot(BeNil())
					l := MustSucceed(fs.List(""))
					Expect(l).To(HaveLen(1))
					Expect(l[0].Name()).To(Equal("sub1"))
				})
			})
			Describe("SyncDir", func() {
				It("Should sync a directory", func() {
					MustSucceed(fs.Sub("dir"))
					Expect(fs.SyncDir("dir")).To(Succeed())
				})
				It("Should sync the root of the FS for an empty name", func() {
					sub := MustSucceed(fs.Sub("dir"))
					Expect(sub.SyncDir("")).To(Succeed())
					Expect(fs.Remove("dir")).To(Succeed())
					Expect(sub.SyncDir("")).To(MatchError(os.ErrNotExist))
				})
				It("Should return os.ErrNotExist for a missing directory", func() {
					Expect(fs.SyncDir("missing")).To(MatchError(os.ErrNotExist))
				})
				It("Should return ENOTDIR for a file", func() {
					f := MustSucceed(fs.Open("f.txt", os.O_CREATE))
					Expect(f.Close()).To(Succeed())
					Expect(fs.SyncDir("f.txt")).To(MatchError(syscall.ENOTDIR))
				})
			})
			Describe("CopyFile", func() {
				write := func(fs xfs.FS, name, data string) {
					GinkgoHelper()
					f := MustSucceed(fs.Open(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC))
					MustSucceed(f.Write([]byte(data)))
					Expect(f.Close()).To(Succeed())
				}
				It(
					"Should copy a file and replace the file in the destination",
					func() {
						src, dst := MustSucceed(
							fs.Sub("src"),
						), MustSucceed(
							fs.Sub("dst"),
						)
						write(src, "data.txt", "new")
						write(dst, "data.txt", "older data")
						Expect(xfs.CopyFile(src, dst, "data.txt")).To(Succeed())
						f := MustSucceed(dst.Open("data.txt", os.O_RDONLY))
						Expect(io.ReadAll(f)).To(Equal([]byte("new")))
						Expect(f.Close()).To(Succeed())
					},
				)
				It("Should return an error for a missing file", func() {
					src, dst := MustSucceed(fs.Sub("src")), MustSucceed(fs.Sub("dst"))
					Expect(xfs.CopyFile(src, dst, "data.txt")).
						To(MatchError(os.ErrNotExist))
				})
			})
			Describe("CopyDir", func() {
				It("Should copy a directory with everything in it", func() {
					src, dst := MustSucceed(fs.Sub("src")), MustSucceed(fs.Sub("dst"))
					MustSucceed(src.Sub("dir/empty"))
					Expect(xfs.WriteFile(src, "dir/a.txt", []byte("a"))).To(Succeed())
					MustSucceed(src.Sub("dir/child"))
					Expect(xfs.WriteFile(src, "dir/child/b.txt", []byte("b"))).
						To(Succeed())
					Expect(xfs.CopyDir(src, dst, "dir")).To(Succeed())
					Expect(xfs.ReadFile(dst, "dir/a.txt")).To(Equal([]byte("a")))
					Expect(xfs.ReadFile(dst, "dir/child/b.txt")).To(Equal([]byte("b")))
					Expect(dst.Exists("dir/empty")).To(BeTrue())
				})
				It("Should copy all of the source for an empty name", func() {
					src, dst := MustSucceed(fs.Sub("src")), MustSucceed(fs.Sub("dst"))
					Expect(xfs.WriteFile(src, "a.txt", []byte("a"))).To(Succeed())
					Expect(xfs.CopyDir(src, dst, "")).To(Succeed())
					Expect(xfs.ReadFile(dst, "a.txt")).To(Equal([]byte("a")))
				})
			})
			Describe("ReadFile", func() {
				It("Should return an error for a missing file", func() {
					Expect(xfs.ReadFile(fs, "missing.txt")).Error().
						To(MatchError(os.ErrNotExist))
				})
			})
			Describe("WriteFile", func() {
				It("Should replace the file and leave no temporary file", func() {
					Expect(xfs.WriteFile(fs, "data.txt", []byte("older data"))).
						To(Succeed())
					Expect(xfs.WriteFile(fs, "data.txt", []byte("new"))).To(Succeed())
					Expect(xfs.ReadFile(fs, "data.txt")).To(Equal([]byte("new")))
					Expect(fs.Exists("data.txt.tmp")).To(BeFalse())
				})
				It("Should keep the old file when the write fails", func() {
					Expect(xfs.WriteFile(fs, "data.txt", []byte("old"))).To(Succeed())
					faulty := WrapFaultyFS(fs, WithFailWrite())
					Expect(xfs.WriteFile(faulty, "data.txt", []byte("new"))).
						To(MatchError(ErrFault))
					Expect(xfs.ReadFile(fs, "data.txt")).To(Equal([]byte("old")))
					Expect(fs.Exists("data.txt.tmp")).To(BeFalse())
				})
			})
			_ = Describe("Exists", func() {
				It(
					"Should return false if a file does not exist and true if it does",
					func() {
						Expect(fs.Exists("yum.txt")).To(BeFalse())
						f := MustSucceed(fs.Open("yum.txt", os.O_CREATE))
						Expect(f.Close()).To(Succeed())
						Expect(fs.Exists("yum.txt")).To(BeTrue())
					},
				)
				It(
					"Should return false if a directory does not exist and true if it does",
					func() {
						Expect(fs.Exists("yum")).To(BeFalse())
						Expect(fs.Sub("yum")).ToNot(BeNil())
						Expect(fs.Exists("yum")).To(BeTrue())
					},
				)
			})
			Describe("List", func() {
				It("Should provide a list of all the files and directories", func() {
					Expect(fs.Sub("sub1")).ToNot(BeNil())
					Expect(fs.Sub("sub2")).ToNot(BeNil())
					f := MustSucceed(fs.Open("file1.json", os.O_CREATE))
					Expect(f.Close()).To(Succeed())

					f = MustSucceed(fs.Open("file2.json", os.O_CREATE))
					Expect(f.Close()).To(Succeed())

					l := MustSucceed(fs.List(""))

					Expect(l[0].Name()).To(Equal("file1.json"))
					Expect(l[0].IsDir()).To(BeFalse())

					Expect(l[1].Name()).To(Equal("file2.json"))
					Expect(l[1].IsDir()).To(BeFalse())

					Expect(l[2].Name()).To(Equal("sub1"))
					Expect(l[2].IsDir()).To(BeTrue())

					Expect(l[3].Name()).To(Equal("sub2"))
					Expect(l[3].IsDir()).To(BeTrue())
				})

				It("Should correctly list files in sub-filesystems", func() {
					subFS := MustSucceed(fs.Sub("sub1"))
					subFS2 := MustSucceed(subFS.Sub("sub2"))
					f := MustSucceed(subFS2.Open("file1.json", os.O_CREATE))
					l := MustSucceed(subFS2.List(""))
					Expect(l).To(HaveLen(1))
					Expect(l[0].Name()).To(Equal("file1.json"))
					Expect(f.Close()).To(Succeed())
				})
				Context("Windows Regression", func() {
					It("Should list file sizes in the directory correctly", func() {
						// Windows has a different implementation of DirEntry.Info()
						// than other OS's - one of its problems is that it has trouble
						// returning the size of a file that still has handles open to
						// it. We avoided it by calling os.Stat() instead in our
						// implementation of List().
						subFS := MustSucceed(fs.Sub("sub1"))
						f := MustSucceed(subFS.Open("file1.txt", os.O_CREATE|os.O_RDWR))
						Expect(f.Write([]byte("tacocat"))).To(Equal(7))
						l := MustSucceed(subFS.List(""))
						s := MustSucceed(f.Stat())
						Expect(s.Size()).To(BeEquivalentTo(7))
						Expect(l[0].Size()).To(BeEquivalentTo(7))
						Expect(f.Close()).To(Succeed())
					})
				})
			})
			Describe("Rename", func() {
				It("Should rename a file for Mem FS", func() {
					f := MustSucceed(fs.Open("a.json", os.O_CREATE))
					Expect(f.Close()).To(Succeed())
					Expect(fs.Rename("a.json", "b.json")).To(Succeed())
					Expect(fs.Exists("a.json")).To(BeFalse())
					Expect(fs.Exists("b.json")).To(BeTrue())
				})
				It("Should rename a directory for Mem FS", func() {
					Expect(fs.Sub("a")).ToNot(BeNil())
					Expect(fs.Rename("a", "b")).To(Succeed())
					Expect(fs.Exists("a")).To(BeFalse())
					Expect(fs.Exists("b")).To(BeTrue())
				})
				DescribeTable("Should return a not-exist error for a missing source",
					func(oldName string) {
						Expect(
							fs.Rename(oldName, "b.json"),
						).To(MatchError(os.ErrNotExist))
					},
					Entry("missing file", "missing.json"),
					Entry("missing parent directory", "missing/a.json"),
				)
				It("Should keep the source when the target is missing", func() {
					f := MustSucceed(fs.Open("a.txt", os.O_CREATE))
					Expect(f.Close()).To(Succeed())
					Expect(fs.Rename("a.txt", "missing/b.txt")).
						To(MatchError(os.ErrNotExist))
					Expect(fs.Exists("a.txt")).To(BeTrue())
				})
				It("Should keep a directory moved into its own subtree", func() {
					Expect(fs.Sub("a")).ToNot(BeNil())
					Expect(fs.Rename("a", "a/b")).To(MatchError(
						func(err error) bool {
							_, ok := errors.AsType[*os.LinkError](err)
							return ok
						},
						"be an *os.LinkError",
					))
					Expect(fs.Exists("a")).To(BeTrue())
					Expect(fs.Exists("a/b")).To(BeFalse())
				})
			})
			Describe("Truncate", func() {
				It(
					"Should truncate a file when the size is smaller than original",
					func() {
						f := MustSucceed(fs.Open("b.txt", os.O_CREATE|os.O_RDWR))
						Expect(f.Write([]byte("hello world"))).To(Equal(11))
						Expect(f.Truncate(5)).To(Succeed())
						stats := MustSucceed(f.Stat())
						Expect(stats.Size()).To(BeEquivalentTo(5))
						Expect(f.Close()).To(Succeed())

						f = MustSucceed(fs.Open("b.txt", os.O_RDONLY))
						buf := make([]byte, 5)
						Expect(f.Read(buf)).To(Equal(5))
						Expect(f.Close()).To(Succeed())
						Expect(buf).To(Equal([]byte("hello")))
					},
				)
				It("Should not reset the file handle after down-truncate", func() {
					f := MustSucceed(fs.Open("b.txt", os.O_CREATE|os.O_RDWR))
					Expect(f.Write([]byte("helloworld"))).To(Equal(10))
					Expect(f.Truncate(5)).To(Succeed())
					buf := []byte("hihihi")
					Expect(f.Write(buf)).To(Equal(6))
					Expect(f.Close()).To(Succeed())

					f = MustSucceed(fs.Open("b.txt", os.O_RDONLY))
					buf = make([]byte, 16)
					Expect(f.Read(buf)).To(Equal(16))
					Expect(f.Close()).To(Succeed())
					Expect(buf).To(Equal([]byte("hello\x00\x00\x00\x00\x00hihihi")))
				})
				It("Should not reset the file handle after up-truncate", func() {
					f := MustSucceed(fs.Open("c.txt", os.O_CREATE|os.O_WRONLY))
					buf := []byte("hehehe")
					Expect(f.Write(buf)).To(Equal(6))
					Expect(f.Truncate(15)).To(Succeed())
					buf = []byte("haha")
					Expect(f.Write(buf)).To(Equal(4))
					Expect(f.Close()).To(Succeed())

					buf = make([]byte, 15)
					f = MustSucceed(fs.Open("c.txt", os.O_RDONLY))
					Expect(f.Read(buf)).To(Equal(15))
					Expect(f.Close()).To(Succeed())
					Expect(buf).To(Equal([]byte("hehehehaha\x00\x00\x00\x00\x00")))
				})
				It(
					"Should extend a file when the size is bigger than original",
					func() {
						f := MustSucceed(fs.Open("d.txt", os.O_CREATE|os.O_RDWR))
						Expect(f.Write([]byte("hello"))).To(Equal(5))
						Expect(f.Truncate(10)).To(Succeed())
						stats := MustSucceed(f.Stat())
						Expect(stats.Size()).To(BeEquivalentTo(10))
						Expect(f.Close()).To(Succeed())
						f = MustSucceed(fs.Open("d.txt", os.O_RDONLY))
						buf := make([]byte, 10)
						Expect(f.Read(buf)).To(Equal(10))
						Expect(f.Close()).To(Succeed())
						Expect(buf).To(Equal([]byte("hello\x00\x00\x00\x00\x00")))
					},
				)
			})
		})
	}
})

func fileSystemsWithFault() map[string]Factory {
	fileSystems := maps.Clone(FileSystems)
	fileSystems["faultFS"] = func() xfs.FS {
		GinkgoHelper()
		return MustSucceed(MustSucceed(fault.New(fault.Config{})).Sub("testdata"))
	}
	return fileSystems
}
