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
	"path"
	"strings"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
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
	}
}

func diskBackups(disk xfs.FS) *storage.Backups {
	GinkgoHelper()
	return MustSucceed(storage.NewBackups(storage.BackupsConfig{
		Dirname: diskDir,
		FS:      disk,
		LockFS:  pebblefs.New(disk),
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

// updateOnDisk puts data at Core 0.59.0 on disk, then starts an update to Core 0.60.0
// that changes the value of the key, adds a channel, and deletes one. It commits the
// update when commit is true. Each change on disk is durable when it returns.
func updateOnDisk(ctx context.Context, disk *fault.FS, commit bool) {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.59.0")))
	Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
	Expect(l.TS.CreateChannel(ctx, indexCh, dataCh)).To(Succeed())
	Expect(l.Close(ctx)).To(Succeed())
	l = MustSucceed(storage.OpenLayer(ctx, diskConfig(disk, "0.60.0")))
	if commit {
		Expect(l.Update.Commit()).To(Succeed())
	}
	Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
	Expect(l.TS.CreateChannel(ctx, addedCh)).To(Succeed())
	Expect(l.TS.Delete([]cesium.ChannelKey{dataCh.Key})).To(Succeed())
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
	MustSucceed(l.TS.RetrieveChannel(ctx, kept))
	Expect(l.TS.RetrieveChannel(ctx, gone)).Error().
		To(MatchError(cesium.ErrChannelNotFound))
	Expect(l.Close(ctx)).To(Succeed())
}

// expectUndone checks that disk holds the data from before the update of updateOnDisk,
// with the channel that the update added moved to the backups.
func expectUndone(ctx context.Context, disk xfs.FS) {
	GinkgoHelper()
	backups := path.Join(diskDir, "backups")
	orphaned := lo.Filter(names(disk, backups), func(name string, _ int) bool {
		return strings.HasPrefix(name, "orphaned-")
	})
	Expect(orphaned).To(HaveLen(1))
	Expect(names(disk, path.Join(backups, orphaned[0]))).To(ConsistOf("3"))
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

var _ = Describe("Power loss", func() {
	DescribeTable("Should leave the data from before an undo or the whole undo", func(
		ctx SpecContext,
		committed bool,
	) {
		base := MustSucceed(fault.New(fault.Config{}))
		updateOnDisk(ctx, base, committed)
		name := MustSucceed(diskBackups(base).List())[0].Name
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
				if diskExists(disk, restoreMarkerFile) {
					Expect(storage.OpenLayer(ctx, diskConfig(disk, "0.60.0"))).
						Error().To(beRefused())
					MustSucceed(diskBackups(disk).Restore(name))
				}
				Expect(diskExists(disk, failedUpdateFile)).To(BeFalse())
				version := MustSucceed(
					xfs.ReadFile(disk, path.Join(diskDir, "VERSION")),
				)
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

	It("Should leave a failed update that the next start undoes, or the whole "+
		"undo with the failed version", func(ctx SpecContext) {
		base := MustSucceed(fault.New(fault.Config{}))
		updateOnDisk(ctx, base, false)
		name := MustSucceed(diskBackups(base).List())[0].Name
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
				if diskExists(disk, restoreMarkerFile) {
					MustSucceed(diskBackups(disk).Restore(name))
				}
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
