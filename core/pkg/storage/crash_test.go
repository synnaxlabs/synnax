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
	"os"
	"path"
	"strings"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/io/fs/testutil/pebblefs"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
)

// diskDir is the data directory on each fault disk.
const diskDir = "data"

func diskConfig(disk xfs.FS, version string) storage.LayerConfig {
	GinkgoHelper()
	logger := MustSucceed(
		alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.NewNop()}),
	)
	return storage.LayerConfig{
		// Pebble logs a failed sync of a flush, and a nil logger panics.
		Instrumentation: alamos.New("storage", alamos.WithLogger(logger)),
		Dirname:         diskDir,
		Version:         version,
		KVFS:            pebblefs.New(disk),
		TSFS:            disk,
		LogFileSize:     LogFileSize,
	}
}

func diskBackups(disk xfs.FS) *storage.Backups {
	GinkgoHelper()
	return MustSucceed(storage.NewBackups(storage.BackupsConfig{
		Dirname: diskDir,
		FS:      disk,
		KVFS:    pebblefs.New(disk),
	}))
}

func diskExists(disk xfs.FS, name string) bool {
	GinkgoHelper()
	return MustSucceed(disk.Exists(path.Join(diskDir, name)))
}

func names(fs xfs.FS, dir string) []string {
	GinkgoHelper()
	return lo.Map(
		MustSucceed(fs.List(dir)),
		func(info xfs.FileInfo, _ int) string { return info.Name() },
	)
}

// updateOnDisk puts data of the old layout at Core 0.59.0 on disk, then starts an
// update to Core 0.60.0
// that changes the value of the key, adds a channel, and deletes one. It commits the
// update when commit is true. Each change on disk is durable when it returns.
func updateOnDisk(ctx context.Context, disk *fault.FS, commit bool) {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.59.0")))
	Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
	Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
	Expect(l.Close(ctx)).To(Succeed())
	writeOldOnDisk(disk)
	l = MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.60.0")))
	if commit {
		Expect(l.Update.Commit()).To(Succeed())
	}
	stop := GoRun(ctx, l.Run)
	Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
	write(ctx, l, 10, indexCh.Key, addedCh.Key)
	Expect(l.TS.Delete([]cesium.ChannelKey{dataCh.Key})).To(Succeed())
	// A stop between the Drop of the channel and the removal of its directory leaves
	// old files, which the next open lists as a channel that is not deleted.
	Expect(l.TS.WaitRemoved(ctx, []cesium.ChannelKey{dataCh.Key})).To(Succeed())
	Expect(stop()).To(Succeed())
	Expect(l.Close(ctx)).To(Succeed())
	disk.Writeback()
}

// expectData checks that a Core of version opens the data on disk with no update, and
// finds value under the key, the channel kept, and not the channel gone.
func expectData(
	ctx context.Context,
	disk xfs.FS,
	version, value string,
	kept, gone cesium.ChannelKey,
) {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, version)))
	Expect(l.Update).To(BeNil())
	Expect(readValue(l)).To(Equal(value))
	Expect(l.TS.Keys()).To(ContainElement(live(kept)))
	Expect(l.TS.Keys()).ToNot(ContainElement(live(gone)))
	Expect(l.Close(ctx)).To(Succeed())
}

// writeOldOnDisk replaces the time-series data on disk with three samples of indexCh
// and dataCh on the old layout, as a Core before 0.63 wrote them.
func writeOldOnDisk(disk xfs.FS) {
	GinkgoHelper()
	ts := MustSucceed(disk.Sub(path.Join(diskDir, "cesium")))
	for _, info := range MustSucceed(ts.List("")) {
		Expect(ts.Remove(info.Name())).To(Succeed())
	}
	writeOldOn(ts, 1, indexCh.Key, dataCh.Key)
}

// expectUndone checks that disk holds the data from before the update of updateOnDisk,
// with the channel that the update added set aside in the time-series engine.
func expectUndone(ctx context.Context, disk xfs.FS) {
	GinkgoHelper()
	ts := path.Join(diskDir, "cesium")
	orphaned := lo.Filter(names(disk, ts), func(name string, _ int) bool {
		return strings.HasPrefix(name, "orphaned-")
	})
	Expect(orphaned).To(HaveLen(1))
	Expect(names(disk, path.Join(ts, orphaned[0]))).To(ConsistOf("3"))
	expectData(ctx, disk, "0.59.0", "before", dataCh.Key, addedCh.Key)
}

// crashes are the power losses that each disk takes: one keeps no change that is not
// durable, and the others keep half of them.
var crashes = append(
	[]fault.CrashConfig{{}},
	lo.Times(8, func(i int) fault.CrashConfig {
		return fault.CrashConfig{
			RunKey:            uint64(i + 1),
			DataSurvivalRate:  0.5,
			EntrySurvivalRate: 0.5,
		}
	})...,
)

// failEachSync runs op on a copy of base with its first sync failing, then on a copy
// with its second sync failing, and so on until op succeeds. It gives check each crash
// image of each copy, and each copy after a failed op. No image of an op that succeeded
// may hold the restore marker.
func failEachSync(base *fault.FS, op func(*fault.FS) error, check func(*fault.FS)) {
	GinkgoHelper()
	for at := uint64(1); ; at++ {
		disk := MustSucceed(base.Crash(fault.CrashConfig{}))
		Expect(disk.Arm(fault.Config{SyncErrorAt: at})).To(Succeed())
		err := op(disk)
		for _, crash := range crashes {
			image := MustSucceed(disk.Crash(crash))
			if err == nil {
				Expect(diskExists(image, restoreMarkerFile)).To(BeFalse())
			}
			check(image)
		}
		if err == nil {
			return
		}
		Expect(err).To(MatchError(ContainSubstring(syscall.EIO.Error())))
		check(disk)
	}
}

var errStopped = errors.New("stopped")

// stopFS makes left more changes, then fails every change, as a process that was killed
// makes no more of them. It counts no writes, so a stop never falls between two writes.
type stopFS struct {
	xfs.FS
	left *int
}

func (f stopFS) change() error {
	if *f.left == 0 {
		return errStopped
	}
	*f.left--
	return nil
}

func (f stopFS) Open(name string, flag int) (xfs.File, error) {
	if flag&os.O_CREATE != 0 {
		if err := f.change(); err != nil {
			return nil, err
		}
	}
	return f.FS.Open(name, flag)
}

func (f stopFS) Sub(name string) (xfs.FS, error) {
	if exists, err := f.Exists(name); err != nil {
		return nil, err
	} else if !exists {
		if err = f.change(); err != nil {
			return nil, err
		}
	}
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return stopFS{FS: sub, left: f.left}, nil
}

func (f stopFS) Remove(name string) error {
	if err := f.change(); err != nil {
		return err
	}
	return f.FS.Remove(name)
}

func (f stopFS) Rename(oldPath, newPath string) error {
	if err := f.change(); err != nil {
		return err
	}
	return f.FS.Rename(oldPath, newPath)
}

var _ = Describe("Power loss", func() {
	DescribeTable("Should leave the data from before an undo or the whole undo", func(
		ctx SpecContext,
		committed bool,
	) {
		base := MustSucceed(fault.New(fault.Config{}))
		updateOnDisk(ctx, base, committed)
		failEachSync(
			base,
			func(disk *fault.FS) error {
				GinkgoHelper()
				res, err := diskBackups(disk).Undo()
				if err != nil {
					Expect(res).To(BeZero())
				}
				return err
			},
			func(disk *fault.FS) {
				GinkgoHelper()
				restoring := diskExists(disk, restoreMarkerFile)
				if restoring && committed {
					Expect(storage.OpenLayer(ctx, diskConfig(disk, "0.60.0"))).
						Error().To(beRefused())
				}
				version := MustSucceed(
					xfs.ReadFile(disk, path.Join(diskDir, "VERSION")),
				)
				if restoring || (string(version) == "0.59.0" &&
					diskExists(disk, updateMarkerFile)) {
					MustSucceed(diskBackups(disk).Undo())
					version = []byte("0.59.0")
				}
				Expect(diskExists(disk, failedUpdateFile)).To(BeFalse())
				if string(version) == "0.60.0" {
					Expect(diskExists(disk, updateMarkerFile)).To(Equal(!committed))
					if committed {
						expectData(
							ctx,
							disk,
							"0.60.0",
							"after",
							addedCh.Key,
							dataCh.Key,
						)
					}
					return
				}
				Expect(diskExists(disk, updateMarkerFile)).To(BeFalse())
				expectUndone(ctx, disk)
			},
		)
	},
		Entry("of a committed update", true),
		Entry("of an update that did not commit", false),
	)

	It("Should finish an undo that a full disk stopped", func(ctx SpecContext) {
		base := MustSucceed(fault.New(fault.Config{}))
		updateOnDisk(ctx, base, true)
		stopped := 0
		for room := int64(0); ; room += 4 << 10 {
			disk := MustSucceed(base.Crash(fault.CrashConfig{}))
			disk.Fill(room)
			_, err := diskBackups(disk).Undo()
			disk.Free()
			if err == nil {
				expectUndone(ctx, disk)
				break
			}
			Expect(err).To(MatchError(syscall.ENOSPC))
			if diskExists(disk, restoreMarkerFile) {
				stopped++
				Expect(storage.OpenLayer(ctx, diskConfig(disk, "0.60.0"))).
					Error().To(beRefused())
			}
			MustSucceed(diskBackups(disk).Undo())
			expectUndone(ctx, disk)
		}
		Expect(stopped).To(BeNumerically(">", 0))
	})

	It("Should finish an undo that stopped a second time, at each of its changes", func(
		ctx SpecContext,
	) {
		base := MustSucceed(fault.New(fault.Config{}))
		updateOnDisk(ctx, base, true)
		// The first undo stopped after it removed the old store.
		backup, ok := strings.CutSuffix(
			names(base, path.Join(diskDir, "backups"))[0],
			".tar",
		)
		Expect(ok).To(BeTrue())
		Expect(xfs.WriteFile(
			base,
			path.Join(diskDir, restoreMarkerFile),
			[]byte(backup),
		)).To(Succeed())
		Expect(base.Remove(path.Join(diskDir, "kv"))).To(Succeed())
		MustSucceed(base.Sub(path.Join(diskDir, "kv", stagedDir)))
		base.Writeback()
		stopped := 0
		for ; ; stopped++ {
			disk := MustSucceed(base.Crash(fault.CrashConfig{}))
			_, err := diskBackups(stopFS{FS: disk, left: new(stopped)}).Undo()
			if err == nil {
				break
			}
			Expect(err).To(MatchError(errStopped))
			if diskExists(disk, restoreMarkerFile) {
				MustSucceed(diskBackups(disk).Undo())
			}
			expectUndone(ctx, disk)
		}
		Expect(stopped).To(BeNumerically(">", 20))
	})

	It("Should leave no file of an uncommitted conversion once the undo that a power "+
		"loss cut short runs again", func(ctx SpecContext) {
		base := MustSucceed(fault.New(fault.Config{}))
		l := MustSucceed(storage.OpenLayer(ctx, diskConfig(base, "0.62.0")))
		Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		writeOldOnDisk(base)
		before := oldSamples(1)
		cfg := diskConfig(base, "0.63.0")
		l = MustSucceed(storage.OpenLayer(ctx, cfg))
		Expect(l.TS.Identity().Converted).To(BeTrue())
		Expect(l.Close(ctx)).To(Succeed())
		base.Writeback()
		failEachSync(
			base,
			func(disk *fault.FS) error {
				_, err := diskBackups(disk).Undo()
				return err
			},
			func(disk *fault.FS) {
				GinkgoHelper()
				if diskExists(disk, updateMarkerFile) ||
					diskExists(disk, restoreMarkerFile) {
					MustSucceed(diskBackups(disk).Undo())
				}
				for _, dir := range []string{"", "1", "2"} {
					Expect(names(disk, path.Join(diskDir, "cesium", dir))).ToNot(
						ContainElement(MatchRegexp(
							`\.(head|log|part|seg|chk|undone)$|^channel$`,
						)),
					)
				}
				l := MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.62.0")))
				Expect(samplesOf(ctx, l)).To(Equal(before))
				Expect(l.Close(ctx)).To(Succeed())
			},
		)
	})

	It("Should leave a failed update that the next start undoes, or the whole "+
		"undo with the failed version", func(ctx SpecContext) {
		base := MustSucceed(fault.New(fault.Config{}))
		updateOnDisk(ctx, base, false)
		failEachSync(
			base,
			func(disk *fault.FS) error {
				GinkgoHelper()
				l, err := storage.OpenLayer(ctx, diskConfig(disk, "0.60.0"))
				Expect(l).To(BeNil())
				if errors.Is(err, syscall.EIO) {
					return err
				}
				Expect(err).To(beRefused())
				return nil
			},
			func(disk *fault.FS) {
				GinkgoHelper()
				Expect(storage.OpenLayer(ctx, diskConfig(disk, "0.60.0"))).
					Error().To(And(
					beRefused(),
					MatchError(ContainSubstring("Update to Core 0.60.0 failed")),
				))
				Expect(xfs.ReadFile(disk, path.Join(diskDir, failedUpdateFile))).
					To(Equal([]byte("0.60.0")))
				expectUndone(ctx, disk)
			},
		)
	})

	It("Should update again after a kill that follows a stop", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		l := MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.59.0")))
		Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		disk.Writeback()
		startCtx, stop := context.WithCancel(ctx)
		defer stop()
		l = MustSucceed(storage.OpenLayer(startCtx, diskConfig(disk, "0.60.0")))
		Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
		stop()
		Eventually(func() ([]byte, error) {
			return xfs.ReadFile(disk, path.Join(diskDir, updateMarkerFile))
		}).Should(HaveSuffix("\nstopped"))
		// WriteFile syncs the directory after the rename that Eventually sees.
		var image *fault.FS
		Eventually(func() ([]byte, error) {
			image = MustSucceed(disk.Crash(fault.CrashConfig{}))
			return xfs.ReadFile(image, path.Join(diskDir, updateMarkerFile))
		}).Should(HaveSuffix("\nstopped"))
		Expect(l.Close(ctx)).To(Succeed())
		l = MustSucceed(storage.OpenLayer(ctx, diskConfig(image, "0.60.0")))
		Expect(l.Update).ToNot(BeNil())
		Expect(readValue(l)).To(Equal("before"))
		Expect(l.Close(ctx)).To(Succeed())
		Expect(diskExists(image, failedUpdateFile)).To(BeFalse())
	})

	It("Should finish the undo of a stopped update that a kill cut short, at each of "+
		"its changes", func(ctx SpecContext) {
		base := MustSucceed(fault.New(fault.Config{}))
		updateOnDisk(ctx, base, false)
		marker := path.Join(diskDir, updateMarkerFile)
		Expect(xfs.WriteFile(base, marker, append(
			MustSucceed(xfs.ReadFile(base, marker)),
			"\nstopped"...,
		))).To(Succeed())
		base.Writeback()
		finished := 0
		for left := 0; ; left++ {
			disk := MustSucceed(base.Crash(fault.CrashConfig{}))
			cfg := diskConfig(disk, "0.60.0")
			cfg.TSFS = stopFS{FS: disk, left: new(left)}
			Expect(storage.OpenLayer(ctx, cfg)).Error().To(MatchError(errStopped))
			if !diskExists(disk, updateMarkerFile) {
				break
			}
			if diskExists(disk, restoreMarkerFile) {
				finished++
			}
			l := MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.60.0")))
			Expect(l.Update).ToNot(BeNil())
			Expect(readValue(l)).To(Equal("before"))
			Expect(l.Close(ctx)).To(Succeed())
			Expect(diskExists(disk, failedUpdateFile)).To(BeFalse())
		}
		Expect(finished).To(BeNumerically(">", 10))
	})

	It("Should keep the backup and the mark of an update that started", func(
		ctx SpecContext,
	) {
		base := MustSucceed(fault.New(fault.Config{}))
		l := MustSucceed(storage.OpenLayer(ctx, diskConfig(base, "0.59.0")))
		Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		base.Writeback()
		failEachSync(
			base,
			func(disk *fault.FS) error {
				GinkgoHelper()
				l, err := storage.OpenLayer(ctx, diskConfig(disk, "0.60.0"))
				if err != nil {
					Expect(l).To(BeNil())
					return err
				}
				Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
				return l.Close(ctx)
			},
			func(disk *fault.FS) {
				GinkgoHelper()
				l := MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.59.0")))
				Expect(readValue(l)).To(Equal("before"))
				Expect(l.Close(ctx)).To(Succeed())
			},
		)
	})

	It("Should keep a committed update", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		Expect(MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.59.0"))).
			Close(ctx)).To(Succeed())
		disk.Writeback()
		l := MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.60.0")))
		Expect(l.Update.Commit()).To(Succeed())
		Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		Expect(l.Close(ctx)).To(Succeed())
		l = MustSucceed(storage.OpenLayer(ctx, diskConfig(image, "0.60.0")))
		Expect(l.Update).To(BeNil())
		Expect(readValue(l)).To(Equal("after"))
		Expect(l.Close(ctx)).To(Succeed())
	})

	It("Should keep a retry of a failed update", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		Expect(MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.59.0"))).
			Close(ctx)).To(Succeed())
		l := MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.60.0")))
		Expect(l.Close(ctx)).To(Succeed())
		Expect(l.Update.Undo(ctx, errors.New("no space left on device"))).
			To(beRefused())
		disk.Writeback()
		Expect(diskBackups(disk).Retry()).To(Equal("0.60.0"))
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		l = MustSucceed(storage.OpenLayer(ctx, diskConfig(image, "0.60.0")))
		Expect(l.Update).ToNot(BeNil())
		Expect(l.Close(ctx)).To(Succeed())
	})
})
