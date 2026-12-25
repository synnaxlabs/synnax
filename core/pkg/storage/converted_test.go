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
	"encoding/binary"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// logFile matches the path, from the Cesium directory, of a file of the pointer log.
var logFile = regexp.MustCompile(
	`^([0-9a-f]{16}\.(head|log|part)|\d+/(channel|[0-9a-f]{16}\.(seg|chk)))$`,
)

// undoneSuffix matches the suffix that a move aside gives a file.
var undoneSuffix = regexp.MustCompile(`\.[0-9a-f]{16}\.undone$`)

// treeOf returns the bytes of each file under dir by its path from dir, with "/" as the
// separator on every OS, as Cesium names its files.
func treeOf(dir string) map[string]string {
	GinkgoHelper()
	files := make(map[string]string)
	root := os.DirFS(dir)
	Expect(fs.WalkDir(root, ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := fs.ReadFile(root, p)
		files[p] = string(b)
		return err
	})).To(Succeed())
	return files
}

// openHookFS calls hook before each open of the file name with all the bits of flag.
// name is a path from the Cesium directory of the data, not of a backup.
type openHookFS struct {
	xfs.FS
	dir, name string
	flag      int
	hook      func()
}

func (f openHookFS) Sub(dir string) (xfs.FS, error) {
	sub, err := f.FS.Sub(dir)
	if err != nil {
		return nil, err
	}
	f.FS, f.dir = sub, path.Join(f.dir, filepath.ToSlash(dir))
	return f, nil
}

func (f openHookFS) Open(name string, flag int) (xfs.File, error) {
	file := path.Join(f.dir, name)
	live := !strings.Contains(file, "/backups/")
	if live && strings.HasSuffix(file, "/cesium/"+f.name) && flag&f.flag == f.flag {
		f.hook()
	}
	return f.FS.Open(name, flag)
}

// newestBackup returns the name of the newest backup of the data directory dir.
func newestBackup(dir string) string {
	GinkgoHelper()
	backups := MustSucceed(newBackups(dir).List())
	Expect(backups).ToNot(BeEmpty())
	return backups[len(backups)-1].Name
}

// closedFS fails each open of a file in the extracted store of a backup.
type closedFS struct{ vfs.FS }

func (f closedFS) Open(name string, opts ...vfs.OpenOption) (vfs.File, error) {
	if strings.Contains(filepath.ToSlash(name), ".restore/kv/") {
		return nil, errors.New("the store of the backup does not open")
	}
	return f.FS.Open(name, opts...)
}

var _ = Describe("Undo of an update that converted", func() {
	var (
		dir    string
		cfg    storage.LayerConfig
		before map[cesium.ChannelKey][]byte
	)
	key := []byte("cesium.identity")
	// files returns the paths of the files in the Cesium directory, sorted: those of
	// the pointer log, and those that an undo moved aside.
	files := func() (live, undone []string) {
		GinkgoHelper()
		paths := slices.Sorted(maps.Keys(treeOf(filepath.Join(dir, "cesium"))))
		for _, name := range paths {
			if logFile.MatchString(name) {
				live = append(live, name)
			} else if strings.HasSuffix(name, ".undone") {
				undone = append(undone, name)
			}
		}
		return live, undone
	}
	// start opens the data for the update and closes it before the commit.
	start := func(ctx context.Context) *storage.Update {
		GinkgoHelper()
		l := MustSucceed(storage.OpenLayer(ctx, cfg))
		Expect(l.Update).ToNot(BeNil())
		Expect(l.TS.Identity().Converted).To(BeTrue())
		Expect(l.Close(ctx)).To(Succeed())
		live, _ := files()
		Expect(live).To(ContainElements("0000000000000001.head", "1/channel"))
		return l.Update
	}
	// undo undoes u as a start that fails does, and lets the next start update again.
	undo := func(ctx context.Context, u *storage.Update) {
		GinkgoHelper()
		Expect(u.Undo(ctx, errors.New("crashed"))).
			To(MatchError(HavePrefix("Update to Core " + u.To + " failed: crashed.")))
		Expect(newBackups(dir).Retry()).To(Equal(u.To))
	}
	// expectConverts checks that an update converts the samples of the old layout.
	expectConverts := func(ctx context.Context) {
		GinkgoHelper()
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		Expect(l.TS.Identity().Converted).To(BeTrue())
		Expect(samplesOf(ctx, l)).To(Equal(before))
		Expect(closeLayer()).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		dir = newDataDir()
		cfg = storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.63.0",
			LogFileSize: LogFileSize,
		}
		createOld(ctx, dir, "0.62.0")
		writeOld(dir, 1, indexCh.Key, dataCh.Key)
		before = oldSamples(1)
	})

	DescribeTable(
		"Should leave no file of the conversion, so the next update converts "+
			"the old files again",
		func(
			ctx SpecContext,
			fail func(ctx context.Context),
		) {
			tree := treeOf(filepath.Join(dir, "cesium"))
			for range 3 {
				fail(ctx)
				live, undone := files()
				Expect(live).To(BeEmpty())
				Expect(undone).To(BeEmpty())
				after := treeOf(filepath.Join(dir, "cesium"))
				for name, b := range tree {
					Expect(after).To(HaveKeyWithValue(name, b))
				}
				Expect(newBackups(dir).Retry()).To(Equal("0.63.0"))
			}
			expectConverts(ctx)
		},
		Entry(
			"after a start that fails once Cesium is open",
			func(ctx context.Context) {
				GinkgoHelper()
				Expect(start(ctx).Undo(ctx, errors.New("no space left on device"))).
					To(MatchError(ContainSubstring("no space left on device")))
			},
		),
		Entry("after an open that fails before Cesium stores the identity",
			func(ctx context.Context) {
				GinkgoHelper()
				stopped := cfg
				stopped.TSFS = headStopFS{FS: xfs.Default, early: true}
				Expect(storage.OpenLayer(ctx, stopped)).Error().
					To(MatchError(ContainSubstring(errHeadStopped.Error())))
			}),
		Entry("after a crash inside the write of head 1, whose update the next start "+
			"undoes", func(ctx context.Context) {
			GinkgoHelper()
			start(ctx)
			// The commit of a head writes its first sector last, and the log writes no
			// frame before it.
			head := filepath.Join(dir, "cesium", "0000000000000001.head")
			b := MustSucceed(xfs.ReadFile(xfs.Default, head))
			clear(b[:4096])
			writeFile(head, string(b))
			log := filepath.Join(dir, "cesium", "0000000000000001.log")
			writeFile(log, string(make([]byte, MustSucceed(os.Stat(log)).Size())))
			Expect(storage.OpenLayer(ctx, cfg)).Error().
				To(MatchError(ContainSubstring("Update to Core 0.63.0 failed")))
		}),
		Entry("after an open that fails once head 1 exists", func(ctx context.Context) {
			GinkgoHelper()
			stopped := cfg
			stopped.TSFS = headStopFS{FS: xfs.Default}
			Expect(storage.OpenLayer(ctx, stopped)).Error().
				To(MatchError(ContainSubstring(errHeadStopped.Error())))
		}),
		Entry("after a start that a crash ends, whose update the next start undoes",
			func(ctx context.Context) {
				GinkgoHelper()
				start(ctx)
				Expect(storage.OpenLayer(ctx, cfg)).Error().
					To(MatchError(ContainSubstring("Update to Core 0.63.0 failed")))
			}),
	)

	It("Should end a conversion at a stop, and convert again at each next start", func(
		ctx SpecContext,
	) {
		for range 3 {
			startCtx, stop := context.WithCancel(ctx)
			stopped := cfg
			stopped.TSFS = openHookFS{FS: xfs.Default, name: "1/1.domain", hook: stop}
			Expect(storage.OpenLayer(startCtx, stopped)).Error().
				To(MatchError(context.Canceled))
			Expect(fs.ReadFile(os.DirFS(dir), updateMarkerFile)).
				To(BeEquivalentTo(newestBackup(dir) + "\n0.63.0\nstopped"))
			live, _ := files()
			Expect(live).ToNot(ContainElement(HaveSuffix(".head")))
		}
		expectConverts(ctx)
		_, undone := files()
		Expect(undone).To(BeEmpty())
		Expect(filepath.Join(dir, failedUpdateFile)).ToNot(BeAnExistingFile())
	})

	Describe("Messages", func() {
		// watched returns cfg with its log, and a file system that lets 25 seconds pass
		// at the first open of the file name with flag.
		watched := func(name string, flag int) (
			storage.LayerConfig,
			*observer.ObservedLogs,
			string,
		) {
			GinkgoHelper()
			ins, logs := ObservedInstrumentation(zapcore.InfoLevel)
			clock := timetestutil.NewClock(time.Unix(1_800_000_000, 0))
			watched, continues := cfg, "still converting the time-series data"
			if flag != 0 {
				continues = "still putting back the data of a backup"
			}
			watched.Instrumentation, watched.Clock = ins, clock
			watched.TSFS = openHookFS{
				FS:   xfs.Default,
				name: name,
				flag: flag,
				hook: sync.OnceFunc(func() {
					for i := range 2 {
						clock.Advance(10 * time.Second)
						Eventually(func() int {
							return logs.FilterMessage(continues).Len()
						}).
							Should(Equal(i + 1))
					}
					clock.Advance(5 * time.Second)
				}),
			}
			return watched, logs, continues
		}
		fieldsOf := func(logs *observer.ObservedLogs, msg string) []map[string]any {
			return lo.Map(
				logs.FilterMessage(msg).All(),
				func(e observer.LoggedEntry, _ int) map[string]any {
					return e.ContextMap()
				},
			)
		}

		It("Should log the start, the count of channels, and the end of a conversion",
			func(ctx SpecContext) {
				cfg, logs, continues := watched("1/1.domain", 0)
				l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
				Expect(l.TS.Identity().Converted).To(BeTrue())
				Expect(closeLayer()).To(Succeed())
				count := map[string]any{
					"channels_done": int64(0),
					"channels":      int64(2),
				}
				Expect(fieldsOf(
					logs,
					"converting the time-series data to the layout of this version",
				)).To(ConsistOf(count))
				Expect(fieldsOf(logs, continues)).To(ConsistOf(count, count))
				Expect(fieldsOf(logs, "converted the time-series data")).To(ConsistOf(
					HaveKeyWithValue("duration", 25*time.Second),
				))
			})

		It("Should log the start, the count of channels, and the end of an undo", func(
			ctx SpecContext,
		) {
			start(ctx)
			backup := onlyBackup(dir)
			cfg, logs, continues := watched("2/meta.json", os.O_CREATE)
			Expect(storage.OpenLayer(ctx, cfg)).Error().
				To(MatchError(ContainSubstring("Update to Core 0.63.0 failed")))
			Expect(fieldsOf(logs, "putting back the data of a backup")).
				To(ConsistOf(HaveKeyWithValue("backup", backup)))
			count := map[string]any{"channels_done": int64(1), "channels": int64(2)}
			Expect(fieldsOf(logs, continues)).To(ConsistOf(count, count))
			Expect(fieldsOf(logs, "put back the data of a backup")).To(ConsistOf(
				SatisfyAll(
					HaveKeyWithValue("backup", backup),
					HaveKeyWithValue("duration", 25*time.Second),
				),
			))
		})

		It("Should log nothing of a conversion for data that needs none", func(
			ctx SpecContext,
		) {
			expectConverts(ctx)
			cfg, logs, _ := watched("1/1.domain", 0)
			Expect(MustSucceed(storage.OpenLayer(ctx, cfg)).Close(ctx)).To(Succeed())
			Expect(logs.FilterMessageSnippet("converti").Len()).To(BeZero())
		})
	})

	// expectMovedAside checks that an undo of u keeps each file of the pointer log.
	expectMovedAside := func(ctx context.Context, u *storage.Update) {
		GinkgoHelper()
		made, earlier := files()
		undo(ctx, u)
		live, undone := files()
		Expect(live).To(BeEmpty())
		Expect(undone).To(HaveLen(len(made) + len(earlier)))
		expectConverts(ctx)
	}
	// store changes the metadata store of a start of cfg before its update commits.
	store := func(
		ctx context.Context,
		change func(l *storage.Layer) error,
	) *storage.Update {
		GinkgoHelper()
		l := MustSucceed(storage.OpenLayer(ctx, cfg))
		Expect(change(l)).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		return l.Update
	}

	It("Should move the files aside when the metadata store does not record their "+
		"database", func(ctx SpecContext) {
		expectMovedAside(ctx, store(ctx, func(l *storage.Layer) error {
			return l.KV.Delete(ctx, key)
		}))
	})

	It("Should move the files aside when the metadata store records another database",
		func(ctx SpecContext) {
			expectMovedAside(ctx, store(ctx, func(l *storage.Layer) error {
				id := l.TS.Identity().DB + 1
				return l.KV.Set(ctx, key, binary.LittleEndian.AppendUint64(nil, id))
			}))
		})

	It("Should move the files aside when the metadata store does not open", func(
		ctx SpecContext,
	) {
		u := start(ctx)
		manifests := MustSucceed(filepath.Glob(filepath.Join(dir, "kv", "MANIFEST-*")))
		Expect(manifests).ToNot(BeEmpty())
		for _, name := range manifests {
			writeFile(name, "torn")
		}
		expectMovedAside(ctx, u)
	})

	It("Should move the files aside when the update marker does not read", func(
		ctx SpecContext,
	) {
		u := start(ctx)
		marker := filepath.Join(dir, updateMarkerFile)
		Expect(os.Remove(marker)).To(Succeed())
		Expect(os.Mkdir(marker, 0o750)).To(Succeed())
		expectMovedAside(ctx, u)
	})

	It("Should move the files aside when the metadata store of the backup does not "+
		"open", func(ctx SpecContext) {
		cfg.KVFS = closedFS{FS: vfs.Default}
		u := start(ctx)
		cfg.KVFS = nil
		expectMovedAside(ctx, u)
	})

	It("Should move the files aside when the user restores the backup of an earlier "+
		"update", func(ctx SpecContext) {
		// The update to 0.62.1 converts, so its backup holds the old layout, as the
		// backup of a 0.62.1 Core does. The restore, the rewrite, and the version then
		// leave the old layout of a 0.62.1 Core for the next update to convert.
		Expect(openLayer(ctx, dir, "0.62.1").Close(ctx)).To(Succeed())
		earlier := onlyBackup(dir)
		MustSucceed(newBackups(dir).Restore(earlier))
		root := filepath.Join(dir, "cesium")
		Expect(os.RemoveAll(root)).To(Succeed())
		Expect(os.Mkdir(root, 0o700)).To(Succeed())
		writeOld(dir, 1, indexCh.Key, dataCh.Key)
		writeFile(filepath.Join(dir, "VERSION"), "0.62.1")
		start(ctx)
		made, _ := files()
		MustSucceed(newBackups(dir).Restore(earlier))
		live, undone := files()
		Expect(live).To(BeEmpty())
		Expect(undone).To(HaveLen(len(made)))
	})

	It("Should move the files aside when the backup records a database, as after a "+
		"convert that the user asked for", func(ctx SpecContext) {
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		Expect(l.KV.Set(ctx, key, binary.LittleEndian.AppendUint64(nil, 7))).
			To(Succeed())
		Expect(closeLayer()).To(Succeed())
		MustSucceed(cesium.UndoPointerLog(
			MustSucceed(xfs.Default.Sub(filepath.Join(dir, "cesium"))),
		))
		cfg.Version = "0.64.0"
		u := start(ctx)
		expectMovedAside(ctx, u)
	})

	It("Should keep the files that an undo by an older Core left, and remove only "+
		"those of its own conversion", func(ctx SpecContext) {
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		write(ctx, l, 100, indexCh.Key, dataCh.Key)
		// The undo of an older Core restores a metadata store with no identity and
		// leaves the files of the pointer log.
		Expect(l.KV.Delete(ctx, key)).To(Succeed())
		Expect(closeLayer()).To(Succeed())
		writeFile(filepath.Join(dir, "VERSION"), "0.62.1")
		earlier := make(map[string]string)
		for name, b := range treeOf(filepath.Join(dir, "cesium")) {
			if logFile.MatchString(name) {
				earlier[name] = b
			}
		}
		Expect(earlier).ToNot(BeEmpty())

		undo(ctx, start(ctx))
		live, undone := files()
		Expect(live).To(BeEmpty())
		kept := make(map[string]string)
		tree := treeOf(filepath.Join(dir, "cesium"))
		for _, name := range undone {
			kept[undoneSuffix.ReplaceAllString(name, "")] = tree[name]
		}
		Expect(kept).To(Equal(earlier))
		expectConverts(ctx)
	})

	It("Should change no Cesium file when the update is between two versions on the "+
		"pointer log", func(ctx SpecContext) {
		_, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		Expect(closeLayer()).To(Succeed())
		cfg.Version = "0.64.0"
		l := MustSucceed(storage.OpenLayer(ctx, cfg))
		Expect(l.Update).ToNot(BeNil())
		id := l.TS.Identity()
		Expect(id.Converted).To(BeFalse())
		Expect(l.Close(ctx)).To(Succeed())
		tree := treeOf(filepath.Join(dir, "cesium"))
		MustSucceed(newBackups(dir).Undo())
		Expect(treeOf(filepath.Join(dir, "cesium"))).To(Equal(tree))
		l, closeLayer = MustSucceed2(openOnLog(ctx, cfg))
		Expect(l.TS.Identity()).To(Equal(id))
		Expect(closeLayer()).To(Succeed())
	})
})
