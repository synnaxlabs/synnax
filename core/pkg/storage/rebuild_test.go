// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"bytes"
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/io/fs/testutil/pebblefs"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// fullFS is a vfs.FS on a disk with free bytes of space.
type fullFS struct {
	vfs.FS
	free uint64
}

func (f fullFS) GetDiskUsage(string) (vfs.DiskUsage, error) {
	return vfs.DiskUsage{AvailBytes: f.free}, nil
}

var _ = Describe("Rebuild", func() {
	const (
		version = "0.63.0"
		keyFile = "secrets.key"
	)
	var dir string
	BeforeEach(func() { dir = newDataDir() })

	// backUpOf returns a backup that a Core of the given version made, with the value
	// before under the key.
	backUpOf := func(ctx context.Context, version string) []byte {
		GinkgoHelper()
		l := openLayer(ctx, newDataDir(), version)
		Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
		var b bytes.Buffer
		Expect(l.WriteBackup(ctx, &b)).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		return b.Bytes()
	}

	// changes returns the value under the key "changed" of store, or "" with none.
	changes := func(store kv.DB) (string, error) {
		v, closer, err := store.Get([]byte("changed"))
		if errors.Is(err, query.ErrNotFound) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		return string(v), closer.Close()
	}

	// configOn returns the config of a Rebuild of backup on the data directory dir of
	// fs, which goes on, takes each store, and adds a mark to the value under the key
	// "changed" of the store.
	configOn := func(fs xfs.FS, dir string, backup []byte) storage.RebuildConfig {
		return storage.RebuildConfig{
			Backup:     bytes.NewReader(backup),
			Confirm:    func() bool { return true },
			CheckStore: func(context.Context, kv.DB) error { return nil },
			ChangeStore: func(ctx context.Context, store kv.DB) error {
				old, err := changes(store)
				if err != nil {
					return err
				}
				return store.Set(ctx, []byte("changed"), []byte(old+"x"))
			},
			WriteKeyFile: func() error {
				return xfs.WriteFile(fs, path.Join(dir, keyFile), []byte("secret"))
			},
			KeyFilename: keyFile,
		}
	}

	rebuild := func(
		ctx context.Context,
		backup []byte,
		cfgs ...storage.RebuildConfig,
	) (bool, error) {
		cfg := configOn(xfs.Default, dir, backup)
		for _, c := range cfgs {
			cfg = cfg.Override(c)
		}
		return storage.Rebuild(
			ctx,
			cfg,
			storage.LayerConfig{Dirname: dir, Version: version},
		)
	}

	take := func(ctx context.Context, l *storage.Layer, commit bool) bool {
		GinkgoHelper()
		tx := l.KV.OpenTx()
		rebuilt := MustSucceed(storage.TakeRebuilt(ctx, tx))
		if commit {
			Expect(tx.Commit(ctx)).To(Succeed())
		}
		Expect(tx.Close()).To(Succeed())
		return rebuilt
	}

	// entries returns the names in the data directory, apart from the lock.
	entries := func() []string {
		GinkgoHelper()
		var found []string
		for _, e := range MustSucceed(os.ReadDir(dir)) {
			if e.Name() != "LOCK" {
				found = append(found, e.Name())
			}
		}
		return found
	}

	It(
		"Should put the backup into a folder that does not exist",
		func(ctx SpecContext) {
			Expect(rebuild(ctx, backUpOf(ctx, version))).To(BeTrue())
			Expect(entries()).To(ConsistOf("VERSION", "kv", keyFile))
			l := openLayer(ctx, dir, version)
			Expect(readValue(l)).To(Equal("before"))
			stop := GoRun(ctx, l.Run)
			write(ctx, l, 10, indexCh.Key, dataCh.Key)
			Expect(stop()).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
		},
	)

	It(
		"Should update the data of an older backup at the next open",
		func(ctx SpecContext) {
			backup := backUpOf(ctx, "0.62.0")
			Expect(rebuild(ctx, backup)).To(BeTrue())
			l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname:     dir,
				Version:     version,
				LogFileSize: LogFileSize,
			}))
			Expect(l.Update).ToNot(BeNil())
			Expect(l.Update.Commit()).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
		},
	)

	DescribeTable("a folder that counts as empty",
		func(ctx SpecContext, prepare func()) {
			Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
			prepare()
			Expect(rebuild(ctx, backUpOf(ctx, version))).To(BeTrue())
			l := DeferCloseContext(openLayer(ctx, dir, version))
			Expect(readValue(l)).To(Equal("before"))
		},
		Entry("with nothing", func() {}),
		Entry("with what a refused start leaves", func() {
			writeFile(filepath.Join(dir, "LOCK"), "")
			writeFile(filepath.Join(dir, keyFile), "other")
		}),
		Entry("with empty folders", func() {
			for _, name := range []string{"kv", "cesium", "backups", "lost+found"} {
				Expect(os.Mkdir(filepath.Join(dir, name), 0o700)).To(Succeed())
			}
		}),
		Entry("with folders at the top of a disk", func() {
			for _, name := range []string{"kv", "cesium"} {
				Expect(os.MkdirAll(filepath.Join(dir, name, "lost+found"), 0o700)).
					To(Succeed())
			}
		}),
		Entry("with a marker that is half written", func() {
			writeFile(filepath.Join(dir, "RESTORING.tmp"), "")
		}),
	)

	It("Should refuse a folder with an empty restore marker", func(
		ctx SpecContext,
	) {
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		writeFile(filepath.Join(dir, "RESTORING"), "")
		Expect(rebuild(ctx, backUpOf(ctx, version))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("it holds RESTORING")),
		))
	})

	DescribeTable("a folder that holds something else",
		func(ctx SpecContext, name string) {
			file := filepath.Join(dir, filepath.FromSlash(name))
			Expect(os.MkdirAll(filepath.Dir(file), 0o700)).To(Succeed())
			writeFile(file, "data")
			Expect(rebuild(ctx, backUpOf(ctx, version))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("%s is not empty: it holds %s.", dir, name),
				),
			))
			Expect(os.ReadFile(filepath.Clean(file))).To(BeEquivalentTo("data"))
			Expect(filepath.Join(dir, keyFile)).ToNot(BeAnExistingFile())
		},
		Entry("a metadata store", "kv/000001.sst"),
		Entry("telemetry", "cesium/segment"),
		Entry("a backup of an update", "backups/update.tar"),
		Entry("a version", "VERSION"),
		Entry("another file", "notes.txt"),
	)

	It("Should refuse the folder of a running Core", func(ctx SpecContext) {
		backup := backUpOf(ctx, version)
		DeferCloseContext(openLayer(ctx, dir, version))
		Expect(rebuild(ctx, backup)).Error().
			To(MatchError(ContainSubstring("Failed to acquire lock")))
	})

	It("Should change nothing when nobody confirms", func(ctx SpecContext) {
		Expect(rebuild(ctx, backUpOf(ctx, version), storage.RebuildConfig{
			Confirm: func() bool {
				Expect(entries()).To(BeEmpty())
				return false
			},
		})).To(BeFalse())
		Expect(entries()).To(BeEmpty())
	})

	DescribeTable("a refusal before the question",
		func(
			ctx SpecContext,
			made, current string,
			keep func([]byte) []byte,
			expected OmegaMatcher,
		) {
			backup := keep(backUpOf(ctx, made))
			cfg := configOn(xfs.Default, dir, backup)
			cfg.Confirm = func() bool {
				defer GinkgoRecover()
				Fail("asked")
				return true
			}
			Expect(storage.Rebuild(
				ctx,
				cfg,
				storage.LayerConfig{Dirname: dir, Version: current},
			)).Error().To(expected)
			Expect(entries()).To(BeEmpty())
		},
		Entry(
			"of a backup that is cut off",
			version,
			version,
			func(b []byte) []byte { return b[:len(b)/2] },
			markedBy(storage.ErrInvalidBackup),
		),
		Entry(
			"of a backup of a newer Core",
			"0.64.0",
			version,
			bytes.Clone,
			SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"the backup is from Core 0.64.0, and this is Core 0.63.0",
				)),
			),
		),
		Entry(
			"of a backup of a dev build",
			"0.0.0",
			version,
			bytes.Clone,
			SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the backup names no version")),
			),
		),
	)

	DescribeTable("a dev build takes each backup",
		func(ctx SpecContext, made string) {
			Expect(storage.Rebuild(
				ctx,
				configOn(xfs.Default, dir, backUpOf(ctx, made)),
				storage.LayerConfig{Dirname: dir, Version: "0.0.0"},
			)).To(BeTrue())
			l := DeferCloseContext(openLayer(ctx, dir, "0.0.0"))
			Expect(readValue(l)).To(Equal("before"))
		},
		Entry("of a release", "0.64.0"),
		Entry("of a dev build", "0.0.0"),
	)

	It("Should refuse a disk with no room for the backup", func(ctx SpecContext) {
		backup := backUpOf(ctx, version)
		rebuildIn := func(free uint64) (bool, error) {
			return storage.Rebuild(
				ctx,
				configOn(xfs.Default, dir, backup),
				storage.LayerConfig{
					Dirname: dir,
					Version: version,
					KVFS:    fullFS{FS: vfs.Default, free: free},
				},
			)
		}
		needed := uint64(len(backup))
		Expect(rebuildIn(needed - 1)).Error().To(SatisfyAll(
			markedBy(storage.ErrDiskFull),
			MatchError(
				ContainSubstring("MB of free space, and the disk of the Core has"),
			),
		))
		Expect(entries()).To(BeEmpty())
		Expect(rebuildIn(needed)).To(BeTrue())
	})

	It(
		"Should change nothing when the store is refused, and start over",
		func(ctx SpecContext) {
			backup := backUpOf(ctx, version)
			refused := errors.New("refused")
			Expect(rebuild(ctx, backup, storage.RebuildConfig{
				CheckStore: func(_ context.Context, store kv.DB) error {
					v, closer := MustSucceed2(store.Get([]byte("key")))
					Expect(string(v)).To(Equal("before"))
					Expect(closer.Close()).To(Succeed())
					Expect(store.Set(ctx, []byte("key"), []byte("after"))).
						To(MatchError(pebble.ErrReadOnly))
					return refused
				},
			})).Error().To(MatchError(refused))
			Expect(entries()).To(BeEmpty())
			Expect(rebuild(ctx, backup)).To(BeTrue())
		},
	)

	It("Should check the store before the question, and change it after", func(
		ctx SpecContext,
	) {
		var calls []string
		Expect(rebuild(ctx, backUpOf(ctx, version), storage.RebuildConfig{
			CheckStore: func(context.Context, kv.DB) error {
				calls = append(calls, "check")
				return nil
			},
			Confirm: func() bool {
				calls = append(calls, "confirm")
				return true
			},
			ChangeStore: func(context.Context, kv.DB) error {
				calls = append(calls, "change")
				return nil
			},
		})).To(BeTrue())
		Expect(calls).To(Equal([]string{"check", "confirm", "change"}))
	})

	It(
		"Should change nothing when a change of the store fails, and start over",
		func(ctx SpecContext) {
			backup := backUpOf(ctx, version)
			failed := errors.New("failed")
			Expect(rebuild(ctx, backup, storage.RebuildConfig{
				ChangeStore: func(_ context.Context, store kv.DB) error {
					Expect(store.Set(ctx, []byte("changed"), []byte("y"))).
						To(Succeed())
					return failed
				},
			})).Error().To(MatchError(failed))
			Expect(entries()).To(BeEmpty())
			Expect(rebuild(ctx, backup)).To(BeTrue())
			l := openLayer(ctx, dir, version)
			Expect(changes(l.KV)).To(Equal("x"))
			Expect(l.Close(ctx)).To(Succeed())
		},
	)

	It("Should change nothing when the context ends", func(ctx SpecContext) {
		backup := backUpOf(ctx, version)
		ended, cancel := context.WithCancel(ctx)
		cancel()
		Expect(rebuild(ended, backup)).Error().To(MatchError(context.Canceled))
		Expect(entries()).To(BeEmpty())
	})

	It(
		"Should make the Core and an undo refuse data that is not finished",
		func(ctx SpecContext) {
			backup := backUpOf(ctx, version)
			failed := errors.New("failed")
			Expect(rebuild(ctx, backup, storage.RebuildConfig{
				WriteKeyFile: func() error { return failed },
			})).Error().To(MatchError(failed))
			unfinished := SatisfyAll(
				beRefused(),
				MatchError(
					ContainSubstring("`synnax restore` did not finish on this data"),
				),
			)
			Expect(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname: dir,
				Version: version,
			})).Error().To(unfinished)
			Expect(newBackups(dir).NextUndo()).Error().To(unfinished)
			Expect(newBackups(dir).Undo()).Error().To(unfinished)
			Expect(rebuild(ctx, backup)).To(BeTrue())
			l := DeferCloseContext(openLayer(ctx, dir, version))
			Expect(readValue(l)).To(Equal("before"))
		},
	)

	DescribeTable(
		"a config with a missing field",
		func(ctx SpecContext, field string, drop func(*storage.RebuildConfig)) {
			cfg := configOn(xfs.Default, dir, nil)
			drop(&cfg)
			Expect(storage.Rebuild(ctx, cfg, storage.LayerConfig{Dirname: dir})).
				Error().To(MatchError(ContainSubstring(field)))
		},
		Entry(
			"the backup",
			"backup",
			func(c *storage.RebuildConfig) { c.Backup = nil },
		),
		Entry("the question", "confirm", func(c *storage.RebuildConfig) {
			c.Confirm = nil
		}),
		Entry("the check", "check_store", func(c *storage.RebuildConfig) {
			c.CheckStore = nil
		}),
		Entry("the change", "change_store", func(c *storage.RebuildConfig) {
			c.ChangeStore = nil
		}),
		Entry(
			"the writer of the key",
			"write_key_file",
			func(c *storage.RebuildConfig) {
				c.WriteKeyFile = nil
			},
		),
		Entry("the name of the key", "key_filename", func(c *storage.RebuildConfig) {
			c.KeyFilename = ""
		}),
	)

	It("Should refuse a Core that keeps its data in memory", func(ctx SpecContext) {
		Expect(storage.Rebuild(
			ctx,
			configOn(xfs.Default, dir, nil),
			storage.LayerConfig{InMemory: new(true)},
		)).Error().To(MatchError(validate.ErrValidation))
	})

	Describe("Power loss", func() {
		// faultTimeout ends a spec whose disk never lets a call return.
		const faultTimeout = time.Minute
		// expectWhole checks that a Core opens the data on disk with the records of the
		// backup, the secrets key, and the mark of the Rebuild.
		expectWhole := func(ctx context.Context, disk xfs.FS) {
			GinkgoHelper()
			Expect(diskExists(disk, keyFile)).To(BeTrue())
			l := MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, version)))
			Expect(l.Update).To(BeNil())
			Expect(readValue(l)).To(Equal("before"))
			Expect(changes(l.KV)).To(Equal("x"))
			Expect(take(ctx, l, false)).To(BeTrue())
			Expect(l.Close(ctx)).To(Succeed())
		}
		// expectWholeOrAgain checks that disk holds the whole data, or data that no
		// Core opens and that a Rebuild finishes. It reports whether it did a Rebuild.
		expectWholeOrAgain := func(
			ctx context.Context,
			disk xfs.FS,
			backup []byte,
		) bool {
			GinkgoHelper()
			unfinished := diskExists(disk, restoreMarkerFile)
			again := unfinished || !diskExists(disk, "VERSION")
			if again {
				if unfinished {
					Expect(storage.OpenLayer(ctx, diskConfig(disk, version))).
						Error().To(beRefused())
				}
				Expect(storage.Rebuild(
					ctx,
					configOn(disk, diskDir, backup),
					diskConfig(disk, version),
				)).To(BeTrue())
			}
			expectWhole(ctx, disk)
			return again
		}

		It(
			"Should keep the whole data, or start over, after a failed sync",
			SpecTimeout(faultTimeout),
			func(ctx SpecContext) {
				backup := backUpOf(ctx, version)
				// As at each start, a failed sync of the parent of the directory is
				// only logged, so the directory is durable before.
				base := MustSucceed(fault.New(fault.Config{}))
				MustSucceed(base.Sub(diskDir))
				base.Writeback()
				finished := false
				failEachSync(
					base,
					func(disk *fault.FS) error {
						_, err := storage.Rebuild(
							ctx,
							configOn(disk, diskDir, backup),
							diskConfig(disk, version),
						)
						finished = err == nil
						return err
					},
					func(disk *fault.FS) {
						again := expectWholeOrAgain(ctx, disk, backup)
						if finished {
							Expect(again).To(BeFalse())
						}
					},
				)
			},
		)

		It(
			"Should start over after a stop at each of its changes",
			SpecTimeout(faultTimeout),
			func(ctx SpecContext) {
				backup := backUpOf(ctx, version)
				stopped := 0
				for ; ; stopped++ {
					disk := MustSucceed(fault.New(fault.Config{}))
					limited := stopFS{FS: disk, left: new(stopped)}
					cfg := diskConfig(disk, version)
					cfg.KVFS, cfg.TSFS = pebblefs.New(limited), limited
					_, err := storage.Rebuild(
						ctx,
						configOn(limited, diskDir, backup),
						cfg,
					)
					if err == nil {
						expectWhole(ctx, disk)
						break
					}
					Expect(err).To(MatchError(ContainSubstring(errStopped.Error())))
					expectWholeOrAgain(ctx, disk, backup)
				}
				Expect(stopped).To(BeNumerically(">", 10))
			},
		)

		It(
			"Should start over after a full disk",
			SpecTimeout(faultTimeout),
			func(ctx SpecContext) {
				backup := backUpOf(ctx, version)
				// The smallest file of a store is about 1 KiB, so a step falls inside
				// each one.
				for room := int64(0); ; room += 1 << 10 {
					disk := MustSucceed(fault.New(fault.Config{}))
					disk.Fill(room)
					_, err := storage.Rebuild(
						ctx,
						configOn(disk, diskDir, backup),
						diskConfig(disk, version),
					)
					disk.Free()
					if err == nil {
						expectWhole(ctx, disk)
						break
					}
					Expect(err).To(MatchError(syscall.ENOSPC))
					expectWholeOrAgain(ctx, disk, backup)
				}
			},
		)

		It("Should mark the data after a stop at each change of the first start",
			SpecTimeout(faultTimeout),
			func(ctx SpecContext) {
				base := MustSucceed(fault.New(fault.Config{}))
				Expect(storage.Rebuild(
					ctx,
					configOn(base, diskDir, backUpOf(ctx, version)),
					diskConfig(base, version),
				)).To(BeTrue())
				base.Writeback()
				stopped := 0
				for ; ; stopped++ {
					disk := MustSucceed(base.Crash(fault.CrashConfig{}))
					cfg := diskConfig(disk, version)
					cfg.TSFS = stopFS{FS: disk, left: new(stopped)}
					l, err := storage.OpenLayer(ctx, cfg)
					if err == nil {
						Expect(l.Close(ctx)).To(Succeed())
					} else {
						Expect(err).To(MatchError(errStopped))
					}
					l = MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, version)))
					Expect(take(ctx, l, true)).To(BeTrue())
					Expect(l.Close(ctx)).To(Succeed())
					image := MustSucceed(disk.Crash(fault.CrashConfig{}))
					l = MustSucceed(storage.OpenLayer(ctx, diskConfig(image, version)))
					Expect(take(ctx, l, true)).To(BeFalse())
					Expect(l.Close(ctx)).To(Succeed())
					if err == nil {
						break
					}
				}
				Expect(stopped).To(BeNumerically(">", 1))
			},
		)
	})

	Describe("TakeRebuilt", func() {
		It("Should return false for data that no Rebuild made", func(ctx SpecContext) {
			l := DeferCloseContext(openLayer(ctx, dir, version))
			Expect(take(ctx, l, true)).To(BeFalse())
		})

		It("Should return true until its transaction commits", func(ctx SpecContext) {
			Expect(rebuild(ctx, backUpOf(ctx, version))).To(BeTrue())
			for range 2 {
				l := openLayer(ctx, dir, version)
				Expect(take(ctx, l, false)).To(BeTrue())
				Expect(l.Close(ctx)).To(Succeed())
			}
			l := openLayer(ctx, dir, version)
			Expect(take(ctx, l, true)).To(BeTrue())
			Expect(l.Close(ctx)).To(Succeed())
			l = DeferCloseContext(openLayer(ctx, dir, version))
			Expect(take(ctx, l, true)).To(BeFalse())
		})

		It(
			"Should return true again after the undo of a failed first start",
			func(ctx SpecContext) {
				Expect(rebuild(ctx, backUpOf(ctx, "0.62.0"))).To(BeTrue())
				l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
					Dirname:     dir,
					Version:     version,
					LogFileSize: LogFileSize,
				}))
				Expect(l.Update).ToNot(BeNil())
				Expect(take(ctx, l, true)).To(BeTrue())
				Expect(l.Close(ctx)).To(Succeed())
				MustSucceed(newBackups(dir).Undo())
				l = DeferCloseContext(openLayer(ctx, dir, "0.62.0"))
				Expect(take(ctx, l, true)).To(BeTrue())
			},
		)

		It(
			"Should return true again after the undo of a first start that committed",
			func(ctx SpecContext) {
				Expect(rebuild(ctx, backUpOf(ctx, "0.62.0"))).To(BeTrue())
				l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
					Dirname:     dir,
					Version:     version,
					LogFileSize: LogFileSize,
				}))
				Expect(take(ctx, l, true)).To(BeTrue())
				Expect(l.Update.Commit()).To(Succeed())
				Expect(l.Close(ctx)).To(Succeed())
				l = openLayer(ctx, dir, version)
				Expect(take(ctx, l, true)).To(BeFalse())
				Expect(l.Close(ctx)).To(Succeed())
				MustSucceed(newBackups(dir).Undo())
				l = DeferCloseContext(openLayer(ctx, dir, "0.62.0"))
				Expect(take(ctx, l, true)).To(BeTrue())
			},
		)

		It(
			"Should leave the mark to the first start when a command opens the data",
			func(ctx SpecContext) {
				Expect(rebuild(ctx, backUpOf(ctx, version))).To(BeTrue())
				l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
					Dirname:        dir,
					Version:        version,
					LogFileSize:    LogFileSize,
					UpdateDisabled: new(true),
				}))
				Expect(l.Close(ctx)).To(Succeed())
				l = DeferCloseContext(openLayer(ctx, dir, version))
				Expect(take(ctx, l, true)).To(BeTrue())
			},
		)

		It(
			"Should return false for a backup made after the first start",
			func(ctx SpecContext) {
				Expect(rebuild(ctx, backUpOf(ctx, version))).To(BeTrue())
				l := openLayer(ctx, dir, version)
				Expect(take(ctx, l, true)).To(BeTrue())
				var b bytes.Buffer
				Expect(l.WriteBackup(ctx, &b)).To(Succeed())
				Expect(l.Close(ctx)).To(Succeed())

				// A person unpacks the backup by hand, so no Rebuild sets the key
				// again.
				archive := filepath.Join(GinkgoT().TempDir(), "backup.tar")
				writeFile(archive, b.String())
				to := newDataDir()
				for _, e := range readArchive(archive) {
					name := filepath.Join(to, filepath.FromSlash(e.header.Name))
					if strings.HasSuffix(e.header.Name, "/") {
						Expect(os.MkdirAll(name, 0o700)).To(Succeed())
					} else {
						writeFile(name, string(e.data))
					}
				}
				l = DeferCloseContext(openLayer(ctx, to, version))
				Expect(readValue(l)).To(Equal("before"))
				Expect(take(ctx, l, true)).To(BeFalse())
			},
		)
	})
})
