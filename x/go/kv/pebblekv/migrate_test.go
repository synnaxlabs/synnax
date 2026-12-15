// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pebblekv_test

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"

	pebblev1 "github.com/cockroachdb/pebble"
	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/cockroachdb/pebble/v2/vfs/atomicfs"
	vfsv1 "github.com/cockroachdb/pebble/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/kv/pebblekv"
	. "github.com/synnaxlabs/x/testutil"
)

// removeFormatMarker returns the path of the marker, which is an empty file.
func removeFormatMarker(dir string) string {
	GinkgoHelper()
	markers := MustSucceed(filepath.Glob(filepath.Join(dir, "marker.format-version.*")))
	Expect(markers).To(HaveLen(1))
	Expect(os.Remove(markers[0])).To(Succeed())
	return markers[0]
}

// stopFS is a strict Pebble v1 file system in memory that keeps the first n syncs and
// ignores each later one. A reset of its MemFS then leaves what a kill after sync n
// leaves on a disk.
type stopFS struct {
	*vfsv1.MemFS
	n     int64
	syncs atomic.Int64
}

func (fs *stopFS) file(f vfsv1.File, err error) (vfsv1.File, error) {
	if err != nil {
		return nil, err
	}
	return stopFile{File: f, fs: fs}, nil
}

func (fs *stopFS) Create(name string) (vfsv1.File, error) {
	return fs.file(fs.MemFS.Create(name))
}

func (fs *stopFS) OpenReadWrite(
	name string,
	opts ...vfsv1.OpenOption,
) (vfsv1.File, error) {
	return fs.file(fs.MemFS.OpenReadWrite(name, opts...))
}

func (fs *stopFS) OpenDir(name string) (vfsv1.File, error) {
	return fs.file(fs.MemFS.OpenDir(name))
}

func (fs *stopFS) ReuseForWrite(oldName, newName string) (vfsv1.File, error) {
	return fs.file(fs.MemFS.ReuseForWrite(oldName, newName))
}

// sync counts a sync, and ignores it and each later one when it comes after sync n.
func (fs *stopFS) sync() {
	if fs.syncs.Add(1) == fs.n+1 {
		fs.SetIgnoreSyncs(true)
	}
}

type stopFile struct {
	vfsv1.File
	fs *stopFS
}

func (f stopFile) Sync() error {
	f.fs.sync()
	return f.File.Sync()
}

func (f stopFile) SyncData() error {
	f.fs.sync()
	return f.File.SyncData()
}

func (f stopFile) SyncTo(length int64) (bool, error) {
	f.fs.sync()
	return f.File.SyncTo(length)
}

var _ = Describe("Migrate", func() {
	var tempDir string

	BeforeEach(func() {
		tempDir = MustSucceed(os.MkdirTemp("", "pebblekv-migrate-test-*"))
	})

	AfterEach(func() {
		Expect(os.RemoveAll(tempDir)).To(Succeed())
	})

	Context("RequiresMigration", func() {
		It("should return false for a new database", func() {
			dbPath := filepath.Join(tempDir, "new-db")
			db := MustSucceed(pebble.Open(dbPath, &pebble.Options{
				FS:                 vfs.Default,
				FormatMajorVersion: pebble.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			Expect(db.Close()).To(Succeed())

			requiresMigration := MustSucceed(
				pebblekv.RequiresMigration(dbPath, vfs.Default),
			)
			Expect(requiresMigration).To(BeFalse())
		})

		It("should return true for an old database", func() {
			dbPath := filepath.Join(tempDir, "old-db")

			oldDB := MustSucceed(pebblev1.Open(dbPath, &pebblev1.Options{
				FormatMajorVersion: pebblev1.FormatDefault, // Use oldest supported format
				Logger:             pebblekv.NewNoopLogger(),
			}))
			Expect(oldDB.Close()).To(Succeed())

			requiresMigration := MustSucceed(
				pebblekv.RequiresMigration(dbPath, vfs.Default),
			)
			Expect(requiresMigration).To(BeTrue())
		})

		It("Should return false for a database that lost its format marker", func() {
			db := MustSucceed(pebble.Open(tempDir, &pebble.Options{
				FormatMajorVersion: pebble.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			Expect(db.Close()).To(Succeed())
			removeFormatMarker(tempDir)
			Expect(pebblekv.RequiresMigration(tempDir, vfs.Default)).To(BeFalse())
			Expect(pebblekv.Exists(tempDir, vfs.Default)).To(BeTrue())
		})

		It("Should fail on a format marker that names no number", func() {
			marker := filepath.Join(tempDir, "marker.format-version.000001.taco")
			Expect(os.WriteFile(marker, nil, 0o600)).To(Succeed())
			Expect(pebblekv.RequiresMigration(tempDir, vfs.Default)).Error().To(
				MatchError(ContainSubstring("pebble: the format marker of " + tempDir)),
			)
		})

		It("should return false for an empty directory", func() {
			Expect(pebblekv.RequiresMigration(tempDir, vfs.Default)).To(BeFalse())
		})

		It("should return false for non-existent database", func() {
			nonExistentPath := filepath.Join(tempDir, "non-existent")

			required := MustSucceed(
				pebblekv.RequiresMigration(nonExistentPath, vfs.Default),
			)
			Expect(required).To(BeFalse())
		})
	})

	Describe("Exists", func() {
		It("Should find a database in the newest format", func() {
			db := MustSucceed(pebble.Open(tempDir, &pebble.Options{
				FormatMajorVersion: pebble.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			Expect(db.Close()).To(Succeed())
			Expect(pebblekv.Exists(tempDir, vfs.Default)).To(BeTrue())
		})

		DescribeTable("Should find a database of Pebble v1",
			func(format pebblev1.FormatMajorVersion) {
				db := MustSucceed(pebblev1.Open(tempDir, &pebblev1.Options{
					FormatMajorVersion: format,
					Logger:             pebblekv.NewNoopLogger(),
				}))
				Expect(db.Close()).To(Succeed())
				Expect(pebblekv.Exists(tempDir, vfs.Default)).To(BeTrue())
			},
			Entry("in the oldest format", pebblev1.FormatMostCompatible),
			Entry("in the newest format", pebblev1.FormatNewest),
		)

		It("Should find a database in a format that this Pebble cannot open", func() {
			writeFile := func(name string) {
				GinkgoHelper()
				Expect(os.WriteFile(filepath.Join(tempDir, name), nil, 0o600)).
					To(Succeed())
			}
			writeFile("marker.format-version.000001.999")
			writeFile("marker.manifest.000001.MANIFEST-000001")
			Expect(pebblekv.Exists(tempDir, vfs.Default)).To(BeTrue())
		})

		It("Should find none in an empty directory", func() {
			Expect(pebblekv.Exists(tempDir, vfs.Default)).To(BeFalse())
		})

		It("Should find none where there is no directory", func() {
			Expect(pebblekv.Exists(filepath.Join(tempDir, "missing"), vfs.Default)).
				To(BeFalse())
		})
	})

	Context("Migrate", func() {
		It("should successfully migrate an old database", func() {
			dbPath := filepath.Join(tempDir, "migrate-db")

			oldDB := MustSucceed(pebblev1.Open(dbPath, &pebblev1.Options{
				FormatMajorVersion: pebblev1.FormatDefault, // Use oldest supported format
				Logger:             pebblekv.NewNoopLogger(),
			}))

			Expect(oldDB.Set([]byte("key"), []byte("value"), nil)).To(Succeed())

			Expect(oldDB.Close()).To(Succeed())

			requiresMigration := MustSucceed(
				pebblekv.RequiresMigration(dbPath, vfs.Default),
			)
			Expect(requiresMigration).To(BeTrue())

			Expect(pebblekv.Migrate(dbPath, alamos.Instrumentation{})).To(Succeed())

			newDB := MustSucceed(pebble.Open(dbPath, &pebble.Options{
				FS:                 vfs.Default,
				FormatMajorVersion: pebble.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))

			val, closer := MustSucceed2(newDB.Get([]byte("key")))
			Expect(string(val)).To(Equal("value"))
			Expect(closer.Close()).To(Succeed())
			Expect(newDB.Close()).To(Succeed())

			requiresMigration = MustSucceed(
				pebblekv.RequiresMigration(dbPath, vfs.Default),
			)
			Expect(requiresMigration).To(BeFalse())
		})

		It("Should keep a migrated database that lost its format marker", func() {
			db := MustSucceed(pebblev1.Open(tempDir, &pebblev1.Options{
				FormatMajorVersion: pebblev1.FormatDefault,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			Expect(db.Set([]byte("key"), []byte("value"), pebblev1.Sync)).To(Succeed())
			Expect(db.Close()).To(Succeed())
			Expect(pebblekv.Migrate(tempDir, alamos.Instrumentation{})).To(Succeed())
			marker := removeFormatMarker(tempDir)
			Expect(pebblekv.RequiresMigration(tempDir, vfs.Default)).To(BeTrue())
			Expect(pebblekv.Migrate(tempDir, alamos.Instrumentation{})).
				To(MatchError(ContainSubstring("could not open manifest file")))
			Expect(os.WriteFile(marker, nil, 0o600)).To(Succeed())
			migrated := MustSucceed(pebble.Open(tempDir, &pebble.Options{
				FormatMajorVersion: pebble.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			value, closer := MustSucceed2(migrated.Get([]byte("key")))
			Expect(string(value)).To(Equal("value"))
			Expect(closer.Close()).To(Succeed())
			Expect(migrated.Close()).To(Succeed())
		})

		It("Should refuse a database in a format newer than this Pebble, and keep its "+
			"files", func() {
			db := MustSucceed(pebble.Open(tempDir, &pebble.Options{
				FormatMajorVersion: pebble.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			Expect(db.Set([]byte("key"), []byte("value"), pebble.Sync)).To(Succeed())
			Expect(db.Close()).To(Succeed())
			removeFormatMarker(tempDir)
			newer := filepath.Join(tempDir, "marker.format-version.000009.999")
			Expect(os.WriteFile(newer, nil, 0o600)).To(Succeed())
			names := func() []string {
				GinkgoHelper()
				entries := MustSucceed(os.ReadDir(tempDir))
				names := make([]string, 0, len(entries))
				for _, entry := range entries {
					names = append(names, entry.Name())
				}
				return names
			}
			before := names()
			Expect(pebblekv.RequiresMigration(tempDir, vfs.Default)).To(BeFalse())
			Expect(pebblekv.Migrate(tempDir, alamos.Instrumentation{})).To(MatchError(
				ContainSubstring("written in unknown format major version 999"),
			))
			Expect(names()).To(Equal(before))
		})

		It("should handle migration of empty database", func() {
			dbPath := filepath.Join(tempDir, "empty-migrate-db")

			oldDB := MustSucceed(pebblev1.Open(dbPath, &pebblev1.Options{
				FormatMajorVersion: pebblev1.FormatDefault,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			Expect(oldDB.Close()).To(Succeed())

			Expect(pebblekv.Migrate(dbPath, alamos.Instrumentation{})).To(Succeed())
		})

		It("should handle database already at v2 newest format", func() {
			dbPath := filepath.Join(tempDir, "v2-newest-db")

			db := MustSucceed(pebble.Open(dbPath, &pebble.Options{
				FS:                 vfs.Default,
				FormatMajorVersion: pebble.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			Expect(db.Set([]byte("test-key"), []byte("test-value"), nil)).To(Succeed())
			Expect(db.Close()).To(Succeed())

			requiresMigration := MustSucceed(
				pebblekv.RequiresMigration(dbPath, vfs.Default),
			)
			Expect(requiresMigration).To(BeFalse())

			Expect(pebblekv.Migrate(dbPath, alamos.Instrumentation{})).To(Succeed())

			verifyDB := MustSucceed(pebble.Open(dbPath, &pebble.Options{
				FS:                 vfs.Default,
				FormatMajorVersion: pebble.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			val, closer := MustSucceed2(verifyDB.Get([]byte("test-key")))
			Expect(string(val)).To(Equal("test-value"))
			Expect(closer.Close()).To(Succeed())
			Expect(verifyDB.Close()).To(Succeed())
		})

		It("should handle database with v2 supported format but not newest", func() {
			dbPath := filepath.Join(tempDir, "v2-supported-db")

			db := MustSucceed(pebble.Open(dbPath, &pebble.Options{
				FS:                 vfs.Default,
				FormatMajorVersion: pebble.FormatMinSupported,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			Expect(db.Set([]byte("data-key"), []byte("data-value"), nil)).To(Succeed())
			Expect(db.Close()).To(Succeed())

			Expect(pebblekv.Migrate(dbPath, alamos.Instrumentation{})).To(Succeed())

			verifyDB := MustSucceed(pebble.Open(dbPath, &pebble.Options{
				FS:                 vfs.Default,
				FormatMajorVersion: pebble.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			val, closer := MustSucceed2(verifyDB.Get([]byte("data-key")))
			Expect(string(val)).To(Equal("data-value"))
			Expect(closer.Close()).To(Succeed())
			Expect(verifyDB.Close()).To(Succeed())
		})

		It("should handle database with v1 newest format", func() {
			dbPath := filepath.Join(tempDir, "v1-newest-db")

			oldDB := MustSucceed(pebblev1.Open(dbPath, &pebblev1.Options{
				FormatMajorVersion: pebblev1.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			Expect(oldDB.Set([]byte("v1-key"), []byte("v1-value"), nil)).To(Succeed())
			Expect(oldDB.Close()).To(Succeed())

			requiresMigration := MustSucceed(
				pebblekv.RequiresMigration(dbPath, vfs.Default),
			)
			Expect(requiresMigration).To(BeTrue())

			Expect(pebblekv.Migrate(dbPath, alamos.Instrumentation{})).To(Succeed())

			verifyDB := MustSucceed(pebble.Open(dbPath, &pebble.Options{
				FS:                 vfs.Default,
				FormatMajorVersion: pebble.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			val, closer := MustSucceed2(verifyDB.Get([]byte("v1-key")))
			Expect(string(val)).To(Equal("v1-value"))
			Expect(closer.Close()).To(Succeed())
			Expect(verifyDB.Close()).To(Succeed())

			requiresMigration = MustSucceed(
				pebblekv.RequiresMigration(dbPath, vfs.Default),
			)
			Expect(requiresMigration).To(BeFalse())
		})

		Context("After a kill in the upgrade through Pebble v1", func() {
			key := func(i int) []byte { return fmt.Appendf(nil, "key-%03d", i) }
			const keys = 100
			// old returns a strict file system that holds a database of the first
			// format of Pebble v1 in db, and the value of each key, with no entry for a
			// deleted key. The database has a table in the bottom level, which the
			// upgrade marks and compacts, tables in L0 that write over keys and delete
			// a range of them, and a write and a delete in the WAL.
			old := func() (*vfsv1.MemFS, map[string][]byte) {
				GinkgoHelper()
				mem := vfsv1.NewStrictMem()
				Expect(mem.MkdirAll("db", 0o700)).To(Succeed())
				root := MustSucceed(mem.OpenDir(""))
				Expect(root.Sync()).To(Succeed())
				Expect(root.Close()).To(Succeed())
				db := MustSucceed(pebblev1.Open("db", &pebblev1.Options{
					FS:                          mem,
					FormatMajorVersion:          pebblev1.FormatMostCompatible,
					DisableAutomaticCompactions: true,
					Logger:                      pebblekv.NewNoopLogger(),
				}))
				want := make(map[string][]byte, keys)
				set := func(i int, name string) {
					GinkgoHelper()
					value := fmt.Appendf(nil, "%s-%03d", name, i)
					Expect(db.Set(key(i), value, pebblev1.Sync)).To(Succeed())
					want[string(key(i))] = value
				}
				for i := range keys {
					set(i, "first")
				}
				Expect(db.Flush()).To(Succeed())
				Expect(db.Compact(key(0), key(keys), false)).To(Succeed())
				for i := 0; i < keys; i += 2 {
					set(i, "second")
				}
				Expect(db.Flush()).To(Succeed())
				Expect(db.DeleteRange(key(10), key(20), pebblev1.Sync)).To(Succeed())
				for i := 10; i < 20; i++ {
					delete(want, string(key(i)))
				}
				Expect(db.Flush()).To(Succeed())
				set(15, "third")
				Expect(db.Delete(key(30), pebblev1.Sync)).To(Succeed())
				delete(want, string(key(30)))
				levels := db.Metrics().Levels
				Expect(levels[0].NumFiles).To(BeEquivalentTo(2))
				Expect(levels[6].NumFiles).To(BeEquivalentTo(1))
				Expect(db.Close()).To(Succeed())
				return mem, want
			}
			// copyOut writes each file of the directory from in mem to the directory
			// to.
			copyOut := func(mem *vfsv1.MemFS, from, to string) {
				GinkgoHelper()
				Expect(os.MkdirAll(to, 0o700)).To(Succeed())
				for _, name := range MustSucceed(mem.List(from)) {
					f := MustSucceed(mem.Open(mem.PathJoin(from, name)))
					data := MustSucceed(io.ReadAll(f))
					Expect(f.Close()).To(Succeed())
					Expect(os.WriteFile(filepath.Join(to, name), data, 0o600)).
						To(Succeed())
				}
			}

			It("Should finish the upgrade and keep each key, wherever the kill falls",
				func() {
					for n := int64(0); ; n++ {
						mem, want := old()
						fs := &stopFS{MemFS: mem, n: n}
						db := MustSucceed(pebblev1.Open("db", &pebblev1.Options{
							FS:     fs,
							Logger: pebblekv.NewNoopLogger(),
						}))
						Expect(db.RatchetFormatMajorVersion(pebblev1.FormatNewest)).
							To(Succeed())
						Expect(db.Close()).To(Succeed())
						mem.ResetToSyncedState()
						mem.SetIgnoreSyncs(false)
						dir := filepath.Join(tempDir, strconv.FormatInt(n, 10))
						copyOut(mem, "db", dir)
						format := MustSucceed(
							atomicfs.ReadMarker(vfs.Default, dir, "format-version"),
						)
						kill := fmt.Sprintf(
							"a kill after sync %d, in format %q",
							n,
							format,
						)
						Expect(pebblekv.RequiresMigration(dir, vfs.Default)).
							To(BeTrue(), kill)
						Expect(pebblekv.Migrate(dir, alamos.Instrumentation{})).
							To(Succeed(), kill)
						Expect(pebblekv.RequiresMigration(dir, vfs.Default)).
							To(BeFalse(), kill)
						migrated := MustSucceed(pebble.Open(dir, &pebble.Options{
							FormatMajorVersion: pebble.FormatNewest,
							Logger:             pebblekv.NewNoopLogger(),
						}))
						for i := range keys {
							value, ok := want[string(key(i))]
							if !ok {
								Expect(migrated.Get(key(i))).Error().
									To(MatchError(pebble.ErrNotFound), kill)
								continue
							}
							got, closer := MustSucceed2(migrated.Get(key(i)))
							Expect(got).To(Equal(value), kill)
							Expect(closer.Close()).To(Succeed())
						}
						Expect(migrated.Close()).To(Succeed())
						if fs.syncs.Load() <= n {
							return
						}
					}
				},
			)
		})

		It("should verify format versions during migration", func() {
			dbPath := filepath.Join(tempDir, "format-verification-db")

			oldDB := MustSucceed(pebblev1.Open(dbPath, &pebblev1.Options{
				FormatMajorVersion: pebblev1.FormatMostCompatible,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			Expect(oldDB.Close()).To(Succeed())

			dbDesc := MustSucceed(pebble.Peek(dbPath, vfs.Default))
			initialFormat := dbDesc.FormatMajorVersion
			Expect(
				uint64(initialFormat),
			).To(BeNumerically("<", uint64(pebble.FormatMinSupported)))

			Expect(pebblekv.Migrate(dbPath, alamos.Instrumentation{})).To(Succeed())

			dbDesc = MustSucceed(pebble.Peek(dbPath, vfs.Default))
			Expect(dbDesc.FormatMajorVersion).To(Equal(pebble.FormatNewest))
		})
	})
})
