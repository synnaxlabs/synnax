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
	"os"
	"path/filepath"

	pebblev1 "github.com/cockroachdb/pebble"
	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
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
			migrated := MustOpen(pebble.Open(tempDir, &pebble.Options{
				FormatMajorVersion: pebble.FormatNewest,
				Logger:             pebblekv.NewNoopLogger(),
			}))
			value, closer := MustSucceed2(migrated.Get([]byte("key")))
			Expect(string(value)).To(Equal("value"))
			Expect(closer.Close()).To(Succeed())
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
