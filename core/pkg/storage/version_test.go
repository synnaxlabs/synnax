// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	pebblev1 "github.com/cockroachdb/pebble"
	"github.com/cockroachdb/pebble/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	. "github.com/synnaxlabs/x/kv/pebblekv/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// openAt opens a Layer on dir as a Core of the given version, then closes it.
func openAt(ctx context.Context, dir, version string) {
	GinkgoHelper()
	Expect(openLayer(ctx, dir, version).Close(ctx)).To(Succeed())
}

func recordedVersion(dir string) string {
	GinkgoHelper()
	return string(MustSucceed(fs.ReadFile(os.DirFS(dir), "VERSION")))
}

// entries returns the names in dir, or nothing when dir does not exist.
func entries(dir string) []string {
	GinkgoHelper()
	found, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	Expect(err).ToNot(HaveOccurred())
	names := make([]string, len(found))
	for i, e := range found {
		names[i] = e.Name()
	}
	return names
}

// writeNewerLayout writes an index channel with three samples to the time-series data
// of dir in the pointer log layout, and leaves the recorded version as it is.
func writeNewerLayout(ctx context.Context, dir string) {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
		Dirname:     dir,
		Version:     "0.0.0",
		LogFileSize: LogFileSize,
	}))
	stop := StartRun(l.Run)
	write(ctx, l, 10, indexCh.Key)
	stop()
	Expect(l.Close(ctx)).To(Succeed())
}

// files returns the contents of each file under dir by its path.
func files(dir string) map[string]string {
	GinkgoHelper()
	found := make(map[string]string)
	root := os.DirFS(dir)
	Expect(fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(root, p)
		found[p] = string(data)
		return err
	})).To(Succeed())
	return found
}

// linkToDisk moves each of the stores of dir to a directory that stands for another
// disk, and leaves a link in its place. It returns the directory.
func linkToDisk(dir string, stores ...string) string {
	GinkgoHelper()
	disk := filepath.Join(filepath.Dir(dir), "disk")
	Expect(os.Mkdir(disk, 0o700)).To(Succeed())
	for _, name := range stores {
		store, target := filepath.Join(dir, name), filepath.Join(disk, name)
		Expect(os.Rename(store, target)).To(Succeed())
		Expect(os.Symlink(target, store)).To(Succeed())
	}
	return disk
}

func newDataDir() string {
	GinkgoHelper()
	tempDir := MustSucceed(os.MkdirTemp("", "synnax-storage-version"))
	DeferCleanup(func() { Expect(os.RemoveAll(tempDir)).To(Succeed()) })
	return filepath.Join(tempDir, "data")
}

func isTable(name string) bool { return filepath.Ext(name) == ".sst" }

func isLock(name string) bool { return name == "LOCK" }

var _ = Describe("Dirs", func() {
	It("Should return each directory that a Core makes", func(ctx SpecContext) {
		dir := newDataDir()
		openAt(ctx, dir, "0.60.0")
		openAt(ctx, dir, "0.61.0")
		var made []string
		for _, entry := range MustSucceed(os.ReadDir(dir)) {
			if entry.IsDir() {
				made = append(made, filepath.Join(dir, entry.Name()))
			}
		}
		Expect(storage.Dirs(dir)).To(ConsistOf(made))
	})
})

var _ = Describe("Recorded version", func() {
	var dir string
	BeforeEach(func() { dir = newDataDir() })

	It("Should record the version in a new data directory", func(ctx SpecContext) {
		openAt(ctx, dir, "0.60.0")
		Expect(recordedVersion(dir)).To(Equal("0.60.0"))
		Expect(entries(filepath.Join(dir, "backups"))).To(BeEmpty())
	})

	It("Should back up data without a recorded version", func(ctx SpecContext) {
		openAt(ctx, dir, "0.0.0")
		Expect(filepath.Join(dir, "VERSION")).ToNot(BeAnExistingFile())
		openAt(ctx, dir, "0.60.0")
		Expect(recordedVersion(dir)).To(Equal("0.60.0"))
		Expect(entries(filepath.Join(dir, "backups"))).
			To(ConsistOf(HaveSuffix("-before-0.61.0.tar")))
	})

	DescribeTable(
		"Opening data that an older or equal version recorded",
		func(ctx SpecContext, recorded, current string, backedUp bool) {
			openAt(ctx, dir, recorded)
			openAt(ctx, dir, current)
			Expect(recordedVersion(dir)).To(Equal(current))
			backups := entries(filepath.Join(dir, "backups"))
			if backedUp {
				Expect(backups).To(ConsistOf(HaveSuffix("-" + recorded + ".tar")))
			} else {
				Expect(backups).To(BeEmpty())
			}
		},
		Entry("same version", "0.60.0", "0.60.0", false),
		Entry("older patch", "0.60.0", "0.60.1", true),
		Entry("older minor", "0.59.3", "0.60.0", true),
		Entry("candidate of the release", "0.60.0-rc.1", "0.60.0", true),
		Entry("earlier candidate", "0.60.0-rc.9", "0.60.0-rc.10", true),
		Entry("earlier numeric pre-release", "0.60.0-1", "0.60.0-2", true),
	)

	DescribeTable(
		"Opening data that a newer version recorded",
		func(ctx SpecContext, recorded, current string) {
			openAt(ctx, dir, recorded)
			Expect(storage.OpenLayer(
				ctx,
				storage.LayerConfig{
					Dirname:     dir,
					Version:     current,
					LogFileSize: LogFileSize,
				},
			)).Error().To(And(
				beRefused(),
				MatchError("Data was last opened by Core "+recorded+". Run Core "+
					recorded+" or newer, or undo the update with `synnax update undo`."),
			))
			Expect(recordedVersion(dir)).To(Equal(recorded))
			Expect(entries(filepath.Join(dir, "backups"))).To(BeEmpty())
		},
		Entry("newer patch", "0.60.1", "0.60.0"),
		Entry("newer minor", "0.61.0", "0.60.5"),
		Entry("release of the candidate", "0.60.0", "0.60.0-rc.3"),
		Entry("later candidate", "0.60.0-rc.10", "0.60.0-rc.9"),
	)

	It("Should name the newer version that recorded data in a newer layout", func(
		ctx SpecContext,
	) {
		openAt(ctx, dir, "0.64.0")
		writeNewerLayout(ctx, dir)
		Expect(storage.OpenLayer(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.63.0",
				LogFileSize: LogFileSize,
			},
		)).Error().To(And(
			beRefused(),
			MatchError(ContainSubstring("Data was last opened by Core 0.64.0.")),
		))
	})

	It("Should update data in the newer layout with the pointer log on", func(
		ctx SpecContext,
	) {
		openAt(ctx, dir, "0.62.0")
		writeNewerLayout(ctx, dir)
		l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.64.0",
			LogFileSize: LogFileSize,
		}))
		Expect(MustSucceed(l.TS.Read(ctx, telem.TimeRangeMax, indexCh.Key)).Len()).
			To(BeEquivalentTo(3))
		Expect(l.Update.Commit()).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		Expect(recordedVersion(dir)).To(Equal("0.64.0"))
	})

	DescribeTable(
		"Opening as a dev Core",
		func(ctx SpecContext, dev string) {
			openAt(ctx, dir, dev)
			Expect(filepath.Join(dir, "VERSION")).ToNot(BeAnExistingFile())
			openAt(ctx, dir, "0.60.1")
			openAt(ctx, dir, dev)
			Expect(recordedVersion(dir)).To(Equal("0.60.1"))
			Expect(entries(filepath.Join(dir, "backups"))).
				To(ConsistOf(HaveSuffix("-before-0.61.0.tar")))
		},
		Entry("unstamped", "0.0.0"),
		Entry("dev build", "0.0.0-dev.0.60.1.abc1234"),
		Entry("dev build with a numeric commit", "0.0.0-dev.0123456"),
	)

	It("Should keep the metadata of a store in the oldest format", func(
		ctx SpecContext,
	) {
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		old := MustSucceed(pebblev1.Open(filepath.Join(dir, "kv"), &pebblev1.Options{
			FormatMajorVersion: pebblev1.FormatMostCompatible,
			Logger:             NewNoopLogger(),
		}))
		Expect(old.Set([]byte("key"), []byte("before"), pebblev1.Sync)).To(Succeed())
		Expect(old.Close()).To(Succeed())
		l := openLayer(ctx, dir, "0.61.0")
		Expect(readValue(l)).To(Equal("before"))
		Expect(l.Close(ctx)).To(Succeed())
		Expect(entries(filepath.Join(dir, "backups"))).
			To(ConsistOf(HaveSuffix("-before-0.61.0.tar")))
	})

	DescribeTable(
		"Should back up data after a start at which the disk of a store was missing",
		func(ctx SpecContext, missing string, linked ...string) {
			openAt(ctx, dir, "0.60.0")
			disk := linkToDisk(dir, linked...)
			Expect(os.Rename(disk, disk+".unmounted")).To(Succeed())
			for _, version := range []string{"0.60.0", "0.61.0"} {
				Expect(storage.OpenLayer(
					ctx,
					storage.LayerConfig{
						Dirname:     dir,
						Version:     version,
						LogFileSize: LogFileSize,
					},
				)).Error().To(And(
					MatchError(ContainSubstring(
						"no data at %s: mount its disk, or put the directory back",
						filepath.Join(dir, missing),
					)),
					// A service does not start again after a refusal, and the disk can
					// mount late.
					Not(beRefused()),
				))
			}
			Expect(recordedVersion(dir)).To(Equal("0.60.0"))
			Expect(os.Rename(disk+".unmounted", disk)).To(Succeed())
			openAt(ctx, dir, "0.61.0")
			Expect(entries(filepath.Join(dir, "backups"))).
				To(ConsistOf(HaveSuffix("-0.60.0.tar")))
		},
		Entry("the key-value store", "kv", "kv"),
		Entry("the time-series engine", "cesium", "cesium"),
		Entry("both stores", "cesium", "kv", "cesium"),
	)

	DescribeTable(
		"Should not start while the key-value store is missing",
		func(ctx SpecContext, version string, linked, mountPoint bool) {
			l := openLayer(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
			writeRunning(ctx, l, 1, indexCh.Key, dataCh.Key)
			Expect(l.Close(ctx)).To(Succeed())
			store := filepath.Join(dir, "kv")
			if linked {
				store = filepath.Join(linkToDisk(dir, "kv"), "kv")
			}
			Expect(os.Rename(store, store+".unmounted")).To(Succeed())
			if mountPoint {
				Expect(os.Mkdir(store, 0o700)).To(Succeed())
			}
			names, channels := entries(dir), files(filepath.Join(dir, "cesium"))
			Expect(storage.OpenLayer(
				ctx,
				storage.LayerConfig{
					Dirname:     dir,
					Version:     version,
					LogFileSize: LogFileSize,
				},
			)).Error().To(And(
				MatchError(ContainSubstring(
					"no data at %s: mount its disk, or put the directory back. To "+
						"start with no data, move the data directory away",
					filepath.Join(dir, "kv"),
				)),
				Not(beRefused()),
			))
			Expect(entries(dir)).To(Equal(names))
			Expect(files(filepath.Join(dir, "cesium"))).To(Equal(channels))
			Expect(recordedVersion(dir)).To(Equal("0.60.0"))
			Expect(os.RemoveAll(store)).To(Succeed())
			Expect(os.Rename(store+".unmounted", store)).To(Succeed())
			l = openLayer(ctx, dir, version)
			Expect(readValue(l)).To(Equal("before"))
			Expect(l.Close(ctx)).To(Succeed())
		},
		Entry("behind a link, with no mount point", "0.61.0", true, false),
		Entry("behind a link, with an empty mount point", "0.61.0", true, true),
		Entry("with an empty mount point in its place", "0.61.0", false, true),
		Entry("with nothing in its place", "0.61.0", false, false),
		Entry("at the version of the data", "0.60.0", true, true),
		Entry("in a dev build", "0.0.0-dev.abc1234", true, true),
	)

	DescribeTable(
		"Should keep what is left of a key-value store that lost its database",
		func(ctx SpecContext, version string, left func(name string) bool) {
			l := openLayer(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
			writeRunning(ctx, l, 1, indexCh.Key, dataCh.Key)
			Expect(l.Close(ctx)).To(Succeed())
			// An open flushes the log of the last one to a table.
			openAt(ctx, dir, "0.60.0")
			store := filepath.Join(dir, "kv")
			for name := range files(store) {
				if !left(name) {
					Expect(os.Remove(filepath.Join(store, name))).To(Succeed())
				}
			}
			before := files(dir)
			Expect(before).To(HaveKey(HavePrefix("kv/")))
			for range 2 {
				Expect(storage.OpenLayer(
					ctx,
					storage.LayerConfig{
						Dirname:     dir,
						Version:     version,
						LogFileSize: LogFileSize,
					},
				)).Error().To(MatchError(ContainSubstring("no data at %s", store)))
				Expect(files(dir)).To(Equal(before))
			}
		},
		Entry("its tables, at a new version", "0.61.0", isTable),
		Entry("its tables, at the same version", "0.60.0", isTable),
		Entry("its lock file, at a new version", "0.61.0", isLock),
		Entry("its lock file, at the same version", "0.60.0", isLock),
	)

	It("Should keep a key-value store that lost its format marker", func(
		ctx SpecContext,
	) {
		l := openLayer(ctx, dir, "0.60.0")
		Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		// An open flushes the log of the last one to a table.
		openAt(ctx, dir, "0.60.0")
		store := filepath.Join(dir, "kv")
		markers := MustSucceed(
			filepath.Glob(filepath.Join(store, "marker.format-version.*")),
		)
		Expect(markers).To(HaveLen(1))
		root := MustOpen(os.OpenRoot(store))
		markerName := filepath.Base(markers[0])
		marker := MustSucceed(root.ReadFile(markerName))
		Expect(root.Remove(markerName)).To(Succeed())
		before := files(store)
		for range 2 {
			Expect(storage.OpenLayer(
				ctx,
				storage.LayerConfig{
					Dirname:     dir,
					Version:     "0.60.0",
					LogFileSize: LogFileSize,
				},
			)).Error().To(MatchError(pebble.ErrDBNotPristine))
			after := files(store)
			for name, data := range before {
				Expect(after).To(HaveKeyWithValue(name, data))
			}
		}
		Expect(root.WriteFile(markerName, marker, 0o600)).To(Succeed())
		l = openLayer(ctx, dir, "0.60.0")
		Expect(readValue(l)).To(Equal("before"))
		Expect(l.Close(ctx)).To(Succeed())
	})

	DescribeTable(
		"Should start on a store with no database while there is no channel",
		func(ctx SpecContext, before string, stores ...string) {
			Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
			// A first start records its version before it opens the stores.
			writeFile(filepath.Join(dir, "VERSION"), before)
			for _, store := range stores {
				Expect(os.Mkdir(filepath.Join(dir, store), 0o700)).To(Succeed())
			}
			openAt(ctx, dir, "0.60.0")
			Expect(recordedVersion(dir)).To(Equal("0.60.0"))
			Expect(entries(filepath.Join(dir, "backups"))).To(BeEmpty())
		},
		Entry("after a first start that stopped before the stores", "0.60.0"),
		Entry("after a first start that stopped in the store", "0.60.0", "kv"),
		Entry("at the first start of a new version", "0.59.0"),
		Entry("at the first start of a new version, with empty stores",
			"0.59.0", "kv", "cesium"),
	)

	It("Should not open data with an invalid recorded version", func(ctx SpecContext) {
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "VERSION"), []byte("garbage"), 0o600)).
			To(Succeed())
		Expect(storage.OpenLayer(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.60.0",
				LogFileSize: LogFileSize,
			},
		)).Error().To(MatchError(ContainSubstring(`invalid version "garbage"`)))
	})

	It("Should not open when the backup fails", func(ctx SpecContext) {
		openAt(ctx, dir, "0.59.0")
		// A file in place of the backups directory makes every copy fail.
		Expect(os.WriteFile(filepath.Join(dir, "backups"), nil, 0o600)).To(Succeed())
		Expect(storage.OpenLayer(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.60.0",
				LogFileSize: LogFileSize,
			},
		)).Error().To(MatchError(ContainSubstring("failed to back up metadata")))
		Expect(recordedVersion(dir)).To(Equal("0.59.0"))
		Expect(os.Remove(filepath.Join(dir, "backups"))).To(Succeed())
		openAt(ctx, dir, "0.60.0")
		Expect(entries(filepath.Join(dir, "backups"))).
			To(ConsistOf(HaveSuffix("-0.59.0.tar")))
	})
})
