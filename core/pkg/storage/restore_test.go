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
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

const (
	restoreMarkerFile = "RESTORING"
	// stagedDir is where a restore stages the store of a backup in the key-value store.
	stagedDir = "synnax-kv.restore"
	// staleFile has the name of a Pebble table, which a restore must not leave.
	staleFile = "999999.sst"
)

var (
	errRemove = errors.New("remove failed")
	errUnlock = errors.New("unlock failed")
)

// removeFailFS fails each Remove of name after the first. A restore removes the
// directory that it unpacks a backup into before and after it unpacks the backup.
type removeFailFS struct {
	xfs.FS
	name    string
	removes *int
}

func (f removeFailFS) Remove(name string) error {
	if name == f.name {
		*f.removes++
		if *f.removes > 1 {
			return errRemove
		}
	}
	return f.FS.Remove(name)
}

func (f removeFailFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return removeFailFS{FS: sub, name: f.name, removes: f.removes}, nil
}

// unlockFailFS releases each lock that it takes, and then returns errUnlock.
type unlockFailFS struct{ vfs.FS }

func (f unlockFailFS) Lock(name string) (io.Closer, error) {
	lock, err := f.FS.Lock(name)
	if err != nil {
		return nil, err
	}
	return xio.CloserFunc(func() error {
		return errors.Combine(errUnlock, lock.Close())
	}), nil
}

// storedKeys returns each key that the time-series engine of l holds files for.
func storedKeys(l *storage.Layer) []cesium.ChannelKey {
	GinkgoHelper()
	return lo.Map(
		MustSucceed(l.TS.Keys()),
		func(k cesium.StoredKey, _ int) cesium.ChannelKey { return k.Key },
	)
}

// writeRunning writes as write does, while Run of l runs.
func writeRunning(
	ctx context.Context,
	l *storage.Layer,
	start int,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	stop := StartRun(l.Run)
	write(ctx, l, start, keys...)
	stop()
}

var _ = Describe("Restore", func() {
	var dir string
	BeforeEach(func() { dir = newDataDir() })

	It(
		"Should put the metadata back and move channels the backup does not know",
		func(ctx SpecContext) {
			l := openLayer(ctx, dir, "0.59.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			createOld(ctx, dir, "0.59.0")
			writeOld(dir, 1, indexCh.Key, dataCh.Key)

			l, closeLayer := MustSucceed2(openOnLog(ctx, storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.60.0",
				LogFileSize: LogFileSize,
			}))
			Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
			write(ctx, l, 10, indexCh.Key, dataCh.Key, addedCh.Key)
			Expect(closeLayer()).To(Succeed())

			name := onlyBackup(dir)
			res := MustSucceed(newBackups(dir).Restore(name))
			Expect(res.Backup.Name).To(Equal(name))
			Expect(res.Backup.Version).To(Equal("0.59.0"))
			Expect(res.OrphanedDir).
				To(HavePrefix(filepath.Join(dir, "cesium", "orphaned-")))
			Expect(entries(res.OrphanedDir)).To(HaveLen(1))
			Expect(recordedVersion(dir)).To(Equal("0.59.0"))
			// The samples written after the backup stay only in the files of the
			// pointer log, which the undo set aside.
			cesiumFS := os.DirFS(filepath.Join(dir, "cesium"))
			undone := MustSucceed(fs.Glob(cesiumFS, "*/*.seg.*.undone"))
			Expect(undone).ToNot(BeEmpty())
			Expect(lo.ContainsBy(undone, func(file string) bool {
				return bytes.Contains(
					MustSucceed(fs.ReadFile(cesiumFS, file)),
					samples(10, indexCh.Key).Data,
				)
			})).To(BeTrue())

			l, closeLayer = MustSucceed2(openOnLog(ctx, storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.59.0",
				LogFileSize: LogFileSize,
			}))
			value, closer := MustSucceed2(l.KV.Get([]byte("key")))
			Expect(string(value)).To(Equal("before"))
			Expect(closer.Close()).To(Succeed())
			Expect(storedKeys(l)).ToNot(ContainElement(addedCh.Key))
			frame := MustSucceed(l.TS.Read(ctx, telem.TimeRangeMax, dataCh.Key))
			Expect(frame.Len()).To(BeEquivalentTo(3))
			write(ctx, l, 20, indexCh.Key, addedCh.Key)
			Expect(closeLayer()).To(Succeed())
			Expect(MustSucceed(newBackups(dir).List())).To(HaveLen(1))
		},
	)

	DescribeTable(
		"Should keep each store on its disk",
		func(ctx SpecContext, linked ...string) {
			l := openLayer(ctx, dir, "0.59.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			createOld(ctx, dir, "0.59.0")
			writeOld(dir, 1, indexCh.Key, dataCh.Key)
			disk := linkToDisk(dir, linked...)
			l = openLayer(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
			writeRunning(ctx, l, 10, indexCh.Key, addedCh.Key)
			Expect(l.Close(ctx)).To(Succeed())

			res := MustSucceed(newBackups(dir).Restore(onlyBackup(dir)))
			Expect(entries(res.OrphanedDir)).To(HaveLen(1))
			for _, name := range linked {
				store := filepath.Join(dir, name)
				Expect(os.Readlink(store)).To(Equal(filepath.Join(disk, name)))
			}
			l = openLayer(ctx, dir, "0.59.0")
			Expect(readValue(l)).To(Equal("before"))
			Expect(storedKeys(l)).ToNot(ContainElement(addedCh.Key))
			Expect(l.Close(ctx)).To(Succeed())
		},
		Entry("the data disk"),
		Entry("the key-value store on another", "kv"),
		Entry("the time-series engine on another", "cesium"),
		Entry("both on another", "kv", "cesium"),
	)

	It("Should keep each other file of a disk that a store links to the top of", func(
		ctx SpecContext,
	) {
		l := openLayer(ctx, dir, "0.59.0")
		Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		createOld(ctx, dir, "0.59.0")
		writeOld(dir, 1, indexCh.Key, dataCh.Key)
		disk := linkToDisk(dir, "cesium")
		kv := filepath.Join(dir, "kv")
		Expect(os.CopyFS(disk, os.DirFS(kv))).To(Succeed())
		Expect(os.RemoveAll(kv)).To(Succeed())
		Expect(os.Symlink(disk, kv)).To(Succeed())
		for _, name := range []string{
			"notes.txt",
			"lost+found/#1234",
			"restore/notes.txt",
			"restore/000001.sst",
		} {
			file := filepath.Join(disk, filepath.FromSlash(name))
			Expect(os.MkdirAll(filepath.Dir(file), 0o700)).To(Succeed())
			writeFile(file, "the content of "+name)
		}
		ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
		l = MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Instrumentation: ins,
			Dirname:         dir,
			Version:         "0.60.0",
			LogFileSize:     LogFileSize,
		}))
		Expect(l.Update.Commit()).To(Succeed())
		Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		left := logs.FilterMessageSnippet("left out of the backup").All()
		Expect(left).To(HaveLen(1))
		Expect(left[0].ContextMap()).To(HaveKeyWithValue(
			"entries",
			ConsistOf("cesium", "lost+found", "notes.txt", "restore"),
		))
		name := onlyBackup(dir)
		Expect(archiveEntries(archiveFile(dir, name))).To(HaveEach(Or(
			Equal("cesium/"),
			MatchRegexp("^kv/[^/]*$"),
			HaveSuffix("/meta.json"),
		)))
		Expect(archiveEntries(archiveFile(dir, name))).
			ToNot(ContainElement("kv/notes.txt"))
		others := func() map[string]string {
			GinkgoHelper()
			return lo.PickBy(files(disk), func(name, _ string) bool {
				return name == "notes.txt" || strings.Contains(name, "/")
			})
		}
		before := others()
		Expect(len(before)).To(BeNumerically(">", 8))

		MustSucceed(newBackups(dir).Restore(name))
		// The undo renames each file of the pointer log, and clears the deletes of the
		// old layout.
		undone := regexp.MustCompile(`\.[0-9a-f]{16}\.undone$`)
		restored := make(map[string]string)
		for name, data := range others() {
			restored[undone.ReplaceAllString(name, "")] = data
		}
		Expect(restored).To(Equal(lo.Assign(
			before,
			map[string]string{"cesium/delete-intents": ""},
		)))
		Expect(entries(disk)).ToNot(ContainElement(stagedDir))
		l = openLayer(ctx, dir, "0.59.0")
		Expect(readValue(l)).To(Equal("before"))
		Expect(l.Close(ctx)).To(Succeed())
	})

	DescribeTable(
		"Should put back the link to the store that Core 0.62.0 moved aside",
		func(ctx SpecContext, mounted bool) {
			openAt(ctx, dir, "0.59.0")
			openAt(ctx, dir, "0.60.0")
			name := onlyBackup(dir)
			disk := linkToDisk(dir, "kv")
			writeFile(filepath.Join(dir, restoreMarkerFile), name)
			store := filepath.Join(dir, "kv")
			Expect(os.Rename(store, store+".old")).To(Succeed())
			Expect(os.Mkdir(store+".restore", 0o700)).To(Succeed())
			if !mounted {
				Expect(os.Rename(disk, disk+".unmounted")).To(Succeed())
				Expect(newBackups(dir).Restore(name)).Error().
					To(MatchError(ContainSubstring("no data at %s", store)))
				Expect(os.Rename(disk+".unmounted", disk)).To(Succeed())
			}
			MustSucceed(newBackups(dir).Restore(name))
			Expect(os.Readlink(store)).To(Equal(filepath.Join(disk, "kv")))
			Expect(entries(dir)).ToNot(ContainElement(HavePrefix("kv.")))
			openAt(ctx, dir, "0.59.0")
		},
		Entry("with its disk mounted", true),
		Entry("with its disk not mounted at first", false),
	)

	DescribeTable(
		"Should keep the store that a person moved aside, after a restore that stopped",
		func(ctx SpecContext, mounted bool) {
			openAt(ctx, dir, "0.59.0")
			openAt(ctx, dir, "0.60.0")
			name := onlyBackup(dir)
			store := filepath.Join(dir, "kv")
			// Core 0.62.0 stopped while it staged its copy.
			writeFile(filepath.Join(dir, restoreMarkerFile), name)
			Expect(os.Mkdir(store+".restore", 0o700)).To(Succeed())
			target := filepath.Join(linkToDisk(dir, "kv"), "kv")
			retired := GinkgoT().TempDir()
			writeFile(filepath.Join(retired, "CURRENT"), "retired")
			Expect(os.Symlink(retired, store+".old")).To(Succeed())
			if !mounted {
				Expect(os.Rename(target, target+".unmounted")).To(Succeed())
				Expect(newBackups(dir).Restore(name)).Error().
					To(MatchError(ContainSubstring("no data at %s", store)))
				Expect(os.Rename(target+".unmounted", target)).To(Succeed())
			}
			MustSucceed(newBackups(dir).Restore(name))
			Expect(os.Readlink(store)).To(Equal(target))
			Expect(os.Readlink(store + ".old")).To(Equal(retired))
			Expect(entries(retired)).To(ConsistOf("CURRENT"))
		},
		Entry("with the disk of the store mounted", true),
		Entry("with the disk of the store not mounted at first", false),
	)

	It("Should set the channels of each undo aside under a name of its own", func(
		ctx SpecContext,
	) {
		createOld(ctx, dir, "0.59.0")
		moved := make([]string, 0, 2)
		for range 2 {
			l, closeLayer := MustSucceed2(openOnLog(ctx, storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.60.0",
				LogFileSize: LogFileSize,
			}))
			write(ctx, l, 1, indexCh.Key, addedCh.Key)
			Expect(closeLayer()).To(Succeed())
			moved = append(
				moved,
				MustSucceed(newBackups(dir).Restore(onlyBackup(dir))).OrphanedDir,
			)
			Expect(os.RemoveAll(filepath.Join(dir, "backups"))).To(Succeed())
		}
		Expect(moved[0]).ToNot(Equal(moved[1]))
		for _, orphaned := range moved {
			Expect(entries(orphaned)).To(HaveLen(2))
			for _, key := range entries(orphaned) {
				Expect(filepath.Glob(filepath.Join(orphaned, key, "*.seg.*.undone"))).
					ToNot(BeEmpty())
			}
		}
	})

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
			l := openLayer(ctx, dir, "0.59.0")
			writeRunning(ctx, l, 1, indexCh.Key, dataCh.Key)
			Expect(l.Close(ctx)).To(Succeed())
			l = openLayer(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			name := onlyBackup(dir)
			writeFile(filepath.Join(dir, restoreMarkerFile), name)
			interrupt()
			before := entries(dir)
			Expect(storage.OpenLayer(
				ctx,
				storage.LayerConfig{
					Dirname:     dir,
					Version:     "0.60.0",
					LogFileSize: LogFileSize,
				},
			)).Error().To(MatchError(ContainSubstring(
				"Run `synnax update undo %s` again", name,
			)))
			Expect(entries(dir)).To(Equal(before))
			MustSucceed(newBackups(dir).Restore(name))
			Expect(entries(dir)).ToNot(ContainElement(
				BeElementOf("kv.restore", restoreMarkerFile),
			))
			Expect(entries(filepath.Join(dir, "kv"))).
				ToNot(ContainElement(BeElementOf(staleFile, stagedDir)))
			l = openLayer(ctx, dir, "0.59.0")
			Expect(l.KV.Get([]byte("key"))).Error().
				To(MatchError(query.ErrNotFound))
			Expect(l.Close(ctx)).To(Succeed())
		},
		Entry("before it changed the data", func() {}),
		Entry("in Core 0.62.0, after it moved the live store aside", func() {
			Expect(os.Rename(filepath.Join(dir, "kv"), filepath.Join(dir, "kv.old"))).
				To(Succeed())
			Expect(os.MkdirAll(filepath.Join(dir, "kv.restore", "stale"), 0o700)).
				To(Succeed())
		}),
		Entry("in Core 0.62.0, before it removed the old store", func() {
			Expect(os.MkdirAll(filepath.Join(dir, "kv.old", "stale"), 0o700)).
				To(Succeed())
		}),
		Entry("in Core 0.62.0, while it copied the store", func() {
			Expect(os.MkdirAll(filepath.Join(dir, "kv.restore", "stale"), 0o700)).
				To(Succeed())
		}),
		Entry("while it copied the store", func() {
			staged := filepath.Join(dir, "kv", stagedDir)
			Expect(os.Mkdir(staged, 0o700)).To(Succeed())
			writeFile(filepath.Join(staged, staleFile), "stale")
		}),
		Entry("after it removed the old store", func() {
			Expect(os.RemoveAll(filepath.Join(dir, "kv"))).To(Succeed())
			staged := filepath.Join(dir, "kv", stagedDir)
			Expect(os.MkdirAll(staged, 0o700)).To(Succeed())
			writeFile(filepath.Join(staged, staleFile), "stale")
		}),
		Entry("while it moved the store in", func() {
			Expect(os.RemoveAll(filepath.Join(dir, "kv"))).To(Succeed())
			Expect(os.MkdirAll(filepath.Join(dir, "kv", stagedDir), 0o700)).
				To(Succeed())
			writeFile(filepath.Join(dir, "kv", staleFile), "stale")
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
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.60.0",
				LogFileSize: LogFileSize,
			},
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

	It("Should finish when the update marker does not read", func(ctx SpecContext) {
		openAt(ctx, dir, "0.59.0")
		openAt(ctx, dir, "0.60.0")
		marker := filepath.Join(dir, updateMarkerFile)
		Expect(os.Mkdir(marker, 0o750)).To(Succeed())
		MustSucceed(newBackups(dir).Restore(onlyBackup(dir)))
		Expect(marker).ToNot(BeAnExistingFile())
		Expect(filepath.Join(dir, restoreMarkerFile)).ToNot(BeAnExistingFile())
		openAt(ctx, dir, "0.59.0")
	})

	DescribeTable(
		"Should change nothing while the disk of a store is missing, then restore",
		func(ctx SpecContext, store, other string, mountPoint bool) {
			openAt(ctx, dir, "0.59.0")
			l := openLayer(ctx, dir, "0.60.0")
			writeRunning(ctx, l, 1, indexCh.Key, dataCh.Key)
			Expect(l.Close(ctx)).To(Succeed())
			name := onlyBackup(dir)
			target := filepath.Join(linkToDisk(dir, store), store)
			Expect(os.Rename(target, target+".unmounted")).To(Succeed())
			if mountPoint {
				Expect(os.Mkdir(target, 0o700)).To(Succeed())
			}
			wayOn := ContainSubstring(
				"To make the store again from the backup, move %s away",
				filepath.Join(dir, "kv"),
			)
			if store != "kv" {
				wayOn = Not(wayOn)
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
		Entry("the key-value store, with no mount point", "kv", "cesium", false),
		Entry("the key-value store, with an empty mount point", "kv", "cesium", true),
		Entry("the time-series engine, with no mount point", "cesium", "kv", false),
	)

	It("Should restore over a store in a format that this Core cannot open", func(
		ctx SpecContext,
	) {
		openAt(ctx, dir, "0.59.0")
		openAt(ctx, dir, "0.60.0")
		writeFile(filepath.Join(dir, "kv", "marker.format-version.999999.999"), "")
		Expect(storage.OpenLayer(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.59.0",
				LogFileSize: LogFileSize,
			},
		)).Error().To(beRefused())
		MustSucceed(newBackups(dir).Restore(onlyBackup(dir)))
		openAt(ctx, dir, "0.59.0")
	})

	DescribeTable("Should make the key-value store again when a person took it away",
		func(ctx SpecContext, remove func(store string), left ...string) {
			l := openLayer(ctx, dir, "0.59.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
			writeRunning(ctx, l, 1, indexCh.Key, dataCh.Key)
			Expect(l.Close(ctx)).To(Succeed())
			openAt(ctx, dir, "0.60.0")
			remove(filepath.Join(dir, "kv"))
			MustSucceed(newBackups(dir).Restore(onlyBackup(dir)))
			for _, name := range left {
				Expect(filepath.Join(dir, name, "LOCK")).To(BeARegularFile())
			}
			l = openLayer(ctx, dir, "0.59.0")
			Expect(readValue(l)).To(Equal("before"))
			Expect(l.Close(ctx)).To(Succeed())
		},
		Entry("and removed it", func(store string) {
			Expect(os.RemoveAll(store)).To(Succeed())
		}),
		Entry("and removed it before an undo of Core 0.62.0 that stopped", func(
			store string,
		) {
			dir := filepath.Dir(store)
			writeFile(filepath.Join(dir, restoreMarkerFile), onlyBackup(dir))
			Expect(os.Rename(store, store+".restore")).To(Succeed())
		}),
		Entry("and kept it next to its place", func(store string) {
			Expect(os.Rename(store, store+".old")).To(Succeed())
		}, "kv.old"),
		Entry("and kept it there after an undo that stopped", func(store string) {
			dir := filepath.Dir(store)
			writeFile(filepath.Join(dir, restoreMarkerFile), onlyBackup(dir))
			Expect(os.Rename(store, store+".old")).To(Succeed())
		}, "kv.old"),
	)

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

	It(
		"Should not change the data when the backup lacks the key-value store",
		func(ctx SpecContext) {
			const missing = "kv"
			openAt(ctx, dir, "0.59.0")
			l := openLayer(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
			writeRunning(ctx, l, 1, indexCh.Key)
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
			Expect(MustSucceed(l.TS.Read(ctx, telem.TimeRangeMax, indexCh.Key)).Len()).
				To(BeEquivalentTo(3))
			Expect(l.Close(ctx)).To(Succeed())
		},
	)

	DescribeTable("Should not restore an archive with a bad entry",
		func(ctx SpecContext, entry tar.Header, problem string) {
			openAt(ctx, dir, "0.59.0")
			openAt(ctx, dir, "0.60.0")
			name := onlyBackup(dir)
			f := MustSucceed(os.Create(archiveFile(dir, name)))
			w := tar.NewWriter(f)
			entry.Mode = 0o600
			Expect(w.WriteHeader(&entry)).To(Succeed())
			Expect(w.Close()).To(Succeed())
			Expect(f.Close()).To(Succeed())
			Expect(newBackups(dir).Restore(name)).Error().To(MatchError(
				ContainSubstring("archive entry %q %s", entry.Name, problem),
			))
			Expect(filepath.Join(dir, "backups", "escape")).ToNot(BeAnExistingFile())
			Expect(entries(filepath.Join(dir, "backups"))).To(ConsistOf(name + ".tar"))
			Expect(recordedVersion(dir)).To(Equal("0.60.0"))
		},
		Entry(
			"outside the backup",
			tar.Header{Typeflag: tar.TypeReg, Name: "../escape"},
			"is not a local path",
		),
		Entry(
			"that leaves the directory of the key-value store",
			tar.Header{Typeflag: tar.TypeReg, Name: "kv/../escape"},
			"is not a local path",
		),
		Entry(
			"that is a link the restore would skip",
			tar.Header{Typeflag: tar.TypeSymlink, Name: "kv/escape", Linkname: "/"},
			"is not a directory or a file",
		),
	)

	It(
		"Should return no backup when it cannot remove the backup that it unpacked",
		func(ctx SpecContext) {
			openAt(ctx, dir, "0.59.0")
			openAt(ctx, dir, "0.60.0")
			name := onlyBackup(dir)
			b := MustSucceed(storage.NewBackups(storage.BackupsConfig{
				Dirname: dir,
				FS: removeFailFS{
					FS:      xfs.Default,
					name:    path.Join("backups", name+".restore"),
					removes: new(int),
				},
			}))
			Expect(b.Restore(name)).Error().To(MatchError(errRemove))
			Expect(recordedVersion(dir)).To(Equal("0.59.0"))
		},
	)

	It(
		"Should return no backup when it cannot release the lock",
		func(ctx SpecContext) {
			openAt(ctx, dir, "0.59.0")
			openAt(ctx, dir, "0.60.0")
			b := MustSucceed(storage.NewBackups(storage.BackupsConfig{
				Dirname: dir,
				KVFS:    unlockFailFS{FS: vfs.Default},
			}))
			Expect(b.Restore(onlyBackup(dir))).Error().To(MatchError(errUnlock))
			Expect(recordedVersion(dir)).To(Equal("0.59.0"))
		},
	)

	It("Should not restore while a Core runs on the data", func(ctx SpecContext) {
		openAt(ctx, dir, "0.59.0")
		openAt(ctx, dir, "0.60.0")
		name := onlyBackup(dir)
		MustOpenContext(storage.OpenLayer(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.60.0",
				LogFileSize: LogFileSize,
			},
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
		res, err := newBackups(dir).Undo()
		Expect(err).To(SatisfyAll(
			MatchError(
				func(err error) bool { return errors.Is(err, storage.ErrUndone) },
				"storage.ErrUndone",
			),
			MatchError(ContainSubstring(
				"The last update is already undone. To restore backup %s again", name,
			)),
		))
		Expect(res.Backup.Name).To(Equal(name))
		Expect(res.Backup.Version).To(Equal("0.59.0"))
		MustSucceed(newBackups(dir).Restore(name))
	})

	It(
		"Should report a lock release failure on a second undo",
		func(ctx SpecContext) {
			openAt(ctx, dir, "0.59.0")
			openAt(ctx, dir, "0.60.0")
			undone := MustSucceed(newBackups(dir).Undo())
			b := MustSucceed(storage.NewBackups(storage.BackupsConfig{
				Dirname: dir,
				KVFS:    unlockFailFS{FS: vfs.Default},
			}))
			Expect(b.Undo()).Error().To(SatisfyAll(
				MatchError(errUnlock),
				Not(MatchError(
					func(err error) bool { return errors.Is(err, storage.ErrUndone) },
					"storage.ErrUndone",
				)),
			))
			res, err := newBackups(dir).Undo()
			Expect(err).To(MatchError(
				func(err error) bool { return errors.Is(err, storage.ErrUndone) },
				"storage.ErrUndone",
			))
			Expect(res).To(Equal(storage.Restored{Backup: undone.Backup}))
		},
	)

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
		again, err := newBackups(dir).Undo()
		Expect(err).
			To(MatchError(ContainSubstring("The last update is already undone")))
		Expect(again).To(Equal(storage.Restored{Backup: res.Backup}))
	})

	It(
		"Should not check the undo while a Core runs on the data",
		func(ctx SpecContext) {
			openAt(ctx, dir, "0.59.0")
			openAt(ctx, dir, "0.60.0")
			MustSucceed(newBackups(dir).Undo())
			MustOpenContext(storage.OpenLayer(
				ctx,
				storage.LayerConfig{
					Dirname:     dir,
					Version:     "0.59.0",
					LogFileSize: LogFileSize,
				},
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

	Describe("NextUndo", func() {
		It("Should name the backup that the next Undo restores, and change no data",
			func(ctx SpecContext) {
				openAt(ctx, dir, "0.58.0")
				openAt(ctx, dir, "0.59.0")
				openAt(ctx, dir, "0.60.0")
				backups := MustSucceed(newBackups(dir).List())
				Expect(newBackups(dir).NextUndo()).To(Equal(backups[1].Name))
				Expect(recordedVersion(dir)).To(Equal("0.60.0"))
				MustSucceed(newBackups(dir).Undo())
				Expect(newBackups(dir).NextUndo()).Error().To(MatchError(
					ContainSubstring("The last update is already undone"),
				))
				writeFile(filepath.Join(dir, restoreMarkerFile), backups[0].Name)
				Expect(newBackups(dir).NextUndo()).To(Equal(backups[0].Name))
			})

		It("Should return an error when there is no backup", func(ctx SpecContext) {
			openAt(ctx, dir, "0.60.0")
			Expect(newBackups(dir).NextUndo()).Error().
				To(MatchError(ContainSubstring("there is no update to undo")))
		})
	})
})
