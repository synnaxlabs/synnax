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
	"archive/tar"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const restoreMarkerFile = "RESTORING"

var _ = Describe("Restore", func() {
	var dir string
	BeforeEach(func() { dir = newDataDir() })

	It(
		"Should put the metadata back and move channels the backup does not know",
		func(ctx SpecContext) {
			l := openLayer(ctx, dir, "0.59.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
			Expect(l.TS.CreateChannel(ctx, indexCh, dataCh)).To(Succeed())
			write(ctx, l, 1, indexCh.Key, dataCh.Key)
			Expect(l.Close(ctx)).To(Succeed())

			l = openLayer(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
			Expect(l.TS.CreateChannel(ctx, addedCh)).To(Succeed())
			write(ctx, l, 10, indexCh.Key, dataCh.Key, addedCh.Key)
			Expect(l.Close(ctx)).To(Succeed())

			name := onlyBackup(dir)
			res := MustSucceed(newBackups(dir).Restore(name))
			Expect(res.Backup.Name).To(Equal(name))
			Expect(res.Backup.Version).To(Equal("0.59.0"))
			Expect(res.OrphanedDir).
				To(HavePrefix(filepath.Join(dir, "backups", "orphaned-")))
			Expect(entries(res.OrphanedDir)).To(HaveLen(1))
			Expect(recordedVersion(dir)).To(Equal("0.59.0"))

			l = openLayer(ctx, dir, "0.59.0")
			value, closer := MustSucceed2(l.KV.Get([]byte("key")))
			Expect(string(value)).To(Equal("before"))
			Expect(closer.Close()).To(Succeed())
			Expect(l.TS.RetrieveChannel(ctx, addedCh.Key)).Error().
				To(MatchError(cesium.ErrChannelNotFound))
			frame := MustSucceed(l.TS.Read(ctx, telem.TimeRangeMax, dataCh.Key))
			Expect(frame.Len()).To(BeEquivalentTo(6))
			Expect(l.TS.CreateChannel(ctx, addedCh)).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			Expect(MustSucceed(newBackups(dir).List())).To(HaveLen(1))
		},
	)

	It("Should remove the version of a backup without one", func(ctx SpecContext) {
		openAt(ctx, dir, "0.0.0")
		openAt(ctx, dir, "0.60.0")
		res := MustSucceed(newBackups(dir).Restore(onlyBackup(dir)))
		Expect(res.Backup.Version).To(Equal(storage.UnknownVersion))
		Expect(res.OrphanedDir).To(BeEmpty())
		Expect(entries(filepath.Join(dir, "backups"))).
			To(ConsistOf(res.Backup.Name + ".tar"))
		Expect(filepath.Join(dir, "VERSION")).ToNot(BeAnExistingFile())
	})

	DescribeTable(
		"Should not open the data until an interrupted restore runs again",
		func(ctx SpecContext, interrupt func()) {
			openAt(ctx, dir, "0.59.0")
			l := openLayer(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			name := onlyBackup(dir)
			writeFile(filepath.Join(dir, restoreMarkerFile), name)
			interrupt()
			before := entries(dir)
			Expect(storage.Layout()).To(ContainElements(before))
			Expect(storage.OpenLayer(
				ctx,
				storage.LayerConfig{Dirname: dir, Version: "0.60.0"},
			)).Error().To(MatchError(ContainSubstring(
				"Run `synnax update undo %s` again", name,
			)))
			Expect(entries(dir)).To(Equal(before))
			MustSucceed(newBackups(dir).Restore(name))
			Expect(entries(dir)).ToNot(ContainElement(
				Or(HavePrefix("kv."), Equal(restoreMarkerFile)),
			))
			Expect(entries(filepath.Join(dir, "kv"))).ToNot(ContainElement("stale"))
			l = openLayer(ctx, dir, "0.59.0")
			Expect(l.KV.Get([]byte("key"))).Error().
				To(MatchError(query.ErrNotFound))
			Expect(l.Close(ctx)).To(Succeed())
		},
		Entry("before it changed the data", func() {}),
		Entry("after it moved the live store aside", func() {
			Expect(os.Rename(filepath.Join(dir, "kv"), filepath.Join(dir, "kv.old"))).
				To(Succeed())
			Expect(os.MkdirAll(filepath.Join(dir, "kv.restore", "stale"), 0o700)).
				To(Succeed())
		}),
		Entry("before it removed the old store", func() {
			Expect(os.MkdirAll(filepath.Join(dir, "kv.old", "stale"), 0o700)).
				To(Succeed())
		}),
		Entry("while it copied the store", func() {
			Expect(os.MkdirAll(filepath.Join(dir, "kv.restore", "stale"), 0o700)).
				To(Succeed())
		}),
	)

	It(
		"Should move channels that an interrupted restore set aside",
		func(ctx SpecContext) {
			openAt(ctx, dir, "0.59.0")
			openAt(ctx, dir, "0.60.0")
			name := onlyBackup(dir)
			writeFile(filepath.Join(dir, restoreMarkerFile), name)
			Expect(os.MkdirAll(filepath.Join(dir, "cesium", "orphaned", "9"), 0o700)).
				To(Succeed())
			res := MustSucceed(newBackups(dir).Restore(name))
			Expect(
				entries(filepath.Join(dir, "cesium")),
			).ToNot(ContainElement("orphaned"))
			Expect(entries(res.OrphanedDir)).To(ConsistOf("9"))
		},
	)

	It("Should not open the data after a restore that failed", func(ctx SpecContext) {
		openAt(ctx, dir, "0.59.0")
		openAt(ctx, dir, "0.60.0")
		name := onlyBackup(dir)
		blocked := filepath.Join(dir, "VERSION.tmp", "blocked")
		Expect(os.MkdirAll(blocked, 0o700)).To(Succeed())
		Expect(newBackups(dir).Restore(name)).Error().
			To(MatchError(ContainSubstring("VERSION.tmp")))
		Expect(storage.OpenLayer(
			ctx,
			storage.LayerConfig{Dirname: dir, Version: "0.60.0"},
		)).Error().To(And(
			beRefused(),
			MatchError(
				ContainSubstring("The restore of backup %s did not finish", name),
			),
		))
		Expect(os.RemoveAll(filepath.Dir(blocked))).To(Succeed())
		MustSucceed(newBackups(dir).Restore(name))
		openAt(ctx, dir, "0.59.0")
	})

	DescribeTable(
		"Should change nothing while the disk of a store is missing, then restore",
		func(
			ctx SpecContext,
			store, other string,
			mountPoint bool,
			wayOn types.GomegaMatcher,
		) {
			openAt(ctx, dir, "0.59.0")
			l := openLayer(ctx, dir, "0.60.0")
			Expect(l.TS.CreateChannel(ctx, indexCh, dataCh)).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			name := onlyBackup(dir)
			target := filepath.Join(linkToDisk(dir, store), store)
			Expect(os.Rename(target, target+".unmounted")).To(Succeed())
			if mountPoint {
				Expect(os.Mkdir(target, 0o700)).To(Succeed())
			}
			names, data := entries(dir), files(filepath.Join(dir, other))
			Expect(newBackups(dir).Restore(name)).Error().To(MatchError(SatisfyAll(
				ContainSubstring("no data at %s: mount", filepath.Join(dir, store)),
				wayOn,
			)))
			Expect(entries(dir)).To(Equal(names))
			Expect(files(filepath.Join(dir, other))).To(Equal(data))
			Expect(recordedVersion(dir)).To(Equal("0.60.0"))
			Expect(os.RemoveAll(target)).To(Succeed())
			Expect(os.Rename(target+".unmounted", target)).To(Succeed())
			MustSucceed(newBackups(dir).Restore(name))
			openAt(ctx, dir, "0.59.0")
		},
		Entry(
			"the key-value store, with no mount point",
			"kv", "cesium", false, ContainSubstring("from the backup, move"),
		),
		Entry(
			"the key-value store, with an empty mount point",
			"kv", "cesium", true, ContainSubstring("from the backup, move"),
		),
		Entry(
			"the time-series engine, with no mount point",
			"cesium", "kv", false, Not(ContainSubstring("from the backup, move")),
		),
	)

	It("Should restore over a store in a format that this Core cannot open", func(
		ctx SpecContext,
	) {
		openAt(ctx, dir, "0.59.0")
		openAt(ctx, dir, "0.60.0")
		writeFile(filepath.Join(dir, "kv", "marker.format-version.999999.999"), "")
		Expect(storage.OpenLayer(
			ctx,
			storage.LayerConfig{Dirname: dir, Version: "0.59.0"},
		)).Error().To(beRefused())
		MustSucceed(newBackups(dir).Restore(onlyBackup(dir)))
		openAt(ctx, dir, "0.59.0")
	})

	It("Should make the key-value store again when a person removed it", func(
		ctx SpecContext,
	) {
		l := openLayer(ctx, dir, "0.59.0")
		Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
		Expect(l.TS.CreateChannel(ctx, indexCh, dataCh)).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		openAt(ctx, dir, "0.60.0")
		Expect(os.RemoveAll(filepath.Join(dir, "kv"))).To(Succeed())
		MustSucceed(newBackups(dir).Restore(onlyBackup(dir)))
		l = openLayer(ctx, dir, "0.59.0")
		Expect(readValue(l)).To(Equal("before"))
		Expect(l.Close(ctx)).To(Succeed())
	})

	DescribeTable(
		"Should not restore a backup that is not complete",
		func(ctx SpecContext, name string) {
			openAt(ctx, dir, "0.60.0")
			Expect(os.MkdirAll(filepath.Join(dir, "backups"), 0o700)).To(Succeed())
			writeFile(
				filepath.Join(dir, "backups", "0000000001-0.59.0.tar.partial"),
				"",
			)
			Expect(newBackups(dir).Restore(name)).Error().
				To(MatchError(query.ErrNotFound))
			Expect(recordedVersion(dir)).To(Equal("0.60.0"))
			Expect(filepath.Join(dir, restoreMarkerFile)).
				ToNot(BeAnExistingFile())
		},
		Entry("missing", "0000000001-0.59.0"),
		Entry("unfinished", "0000000001-0.59.0.partial"),
	)

	DescribeTable(
		"Should not change the data when the backup lacks a directory",
		func(ctx SpecContext, missing string) {
			openAt(ctx, dir, "0.59.0")
			l := openLayer(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
			Expect(l.TS.CreateChannel(ctx, indexCh)).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			name := onlyBackup(dir)
			dropFromArchive(archiveFile(dir, name), missing)
			Expect(newBackups(dir).Restore(name)).Error().
				To(MatchError(ContainSubstring("has no %s directory", missing)))
			Expect(entries(filepath.Join(dir, "backups"))).To(ConsistOf(name + ".tar"))
			Expect(filepath.Join(dir, restoreMarkerFile)).
				ToNot(BeAnExistingFile())
			l = openLayer(ctx, dir, "0.60.0")
			value, closer := MustSucceed2(l.KV.Get([]byte("key")))
			Expect(string(value)).To(Equal("after"))
			Expect(closer.Close()).To(Succeed())
			Expect(MustSucceed(l.TS.RetrieveChannel(ctx, indexCh.Key)).IsIndex).
				To(BeTrue())
			Expect(l.Close(ctx)).To(Succeed())
		},
		Entry("key-value store", "kv"),
		Entry("channel metadata", "cesium"),
	)

	It("Should not restore an archive entry outside the backup", func(ctx SpecContext) {
		openAt(ctx, dir, "0.59.0")
		openAt(ctx, dir, "0.60.0")
		name := onlyBackup(dir)
		f := MustSucceed(os.Create(archiveFile(dir, name)))
		w := tar.NewWriter(f)
		Expect(w.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg,
			Name:     "../escape",
			Mode:     0o600,
		})).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(f.Close()).To(Succeed())
		Expect(newBackups(dir).Restore(name)).Error().
			To(MatchError(ContainSubstring(`archive entry "../escape" is not a local path`)))
		Expect(filepath.Join(dir, "backups", "escape")).ToNot(BeAnExistingFile())
		Expect(entries(filepath.Join(dir, "backups"))).To(ConsistOf(name + ".tar"))
		Expect(recordedVersion(dir)).To(Equal("0.60.0"))
	})

	It("Should not restore while a Core runs on the data", func(ctx SpecContext) {
		openAt(ctx, dir, "0.59.0")
		openAt(ctx, dir, "0.60.0")
		name := onlyBackup(dir)
		MustOpenContext(storage.OpenLayer(
			ctx,
			storage.LayerConfig{Dirname: dir, Version: "0.60.0"},
		))
		Expect(newBackups(dir).Restore(name)).Error().
			To(MatchError(ContainSubstring("Failed to acquire lock")))
	})
})

var _ = Describe("Undo", func() {
	var dir string
	BeforeEach(func() { dir = newDataDir() })

	It("Should restore the newest backup", func(ctx SpecContext) {
		openAt(ctx, dir, "0.58.0")
		openAt(ctx, dir, "0.59.0")
		openAt(ctx, dir, "0.60.0")
		res := MustSucceed(newBackups(dir).Undo())
		Expect(res.Backup.Version).To(Equal("0.59.0"))
		Expect(recordedVersion(dir)).To(Equal("0.59.0"))
	})

	It("Should not undo the same update twice", func(ctx SpecContext) {
		openAt(ctx, dir, "0.59.0")
		openAt(ctx, dir, "0.60.0")
		name := MustSucceed(newBackups(dir).Undo()).Backup.Name
		Expect(newBackups(dir).Undo()).Error().To(SatisfyAll(
			MatchError(
				func(err error) bool { return errors.Is(err, storage.ErrUndone) },
				"storage.ErrUndone",
			),
			MatchError(ContainSubstring(
				"The last update is already undone. To restore backup %s again", name,
			)),
		))
		MustSucceed(newBackups(dir).Restore(name))
	})

	DescribeTable(
		"Should finish a restore that did not finish",
		func(ctx SpecContext, backup int, version string) {
			openAt(ctx, dir, "0.58.0")
			openAt(ctx, dir, "0.59.0")
			openAt(ctx, dir, "0.60.0")
			MustSucceed(newBackups(dir).Undo())
			name := MustSucceed(newBackups(dir).List())[backup].Name
			writeFile(filepath.Join(dir, restoreMarkerFile), name)
			res := MustSucceed(newBackups(dir).Undo())
			Expect(res.Backup.Name).To(Equal(name))
			Expect(recordedVersion(dir)).To(Equal(version))
			Expect(filepath.Join(dir, restoreMarkerFile)).ToNot(BeAnExistingFile())
		},
		Entry("of the newest backup after it wrote the version", 1, "0.59.0"),
		Entry("of an older backup", 0, "0.58.0"),
	)

	It("Should not undo twice when the backup has no version", func(ctx SpecContext) {
		openAt(ctx, dir, "0.59.0")
		Expect(os.Remove(filepath.Join(dir, "VERSION"))).To(Succeed())
		openAt(ctx, dir, "0.60.0")
		res := MustSucceed(newBackups(dir).Undo())
		Expect(res.Backup.Version).To(Equal(storage.UnknownVersion))
		Expect(filepath.Join(dir, "VERSION")).ToNot(BeAnExistingFile())
		Expect(newBackups(dir).Undo()).Error().
			To(MatchError(ContainSubstring("The last update is already undone")))
	})

	It(
		"Should not check the undo while a Core runs on the data",
		func(ctx SpecContext) {
			openAt(ctx, dir, "0.59.0")
			openAt(ctx, dir, "0.60.0")
			MustSucceed(newBackups(dir).Undo())
			MustOpenContext(storage.OpenLayer(
				ctx,
				storage.LayerConfig{Dirname: dir, Version: "0.59.0"},
			))
			Expect(newBackups(dir).Undo()).Error().
				To(MatchError(ContainSubstring("Failed to acquire lock")))
		},
	)

	It("Should return an error when there is no backup", func(ctx SpecContext) {
		openAt(ctx, dir, "0.60.0")
		Expect(newBackups(dir).Undo()).Error().
			To(MatchError(ContainSubstring("there is no update to undo")))
	})
})
