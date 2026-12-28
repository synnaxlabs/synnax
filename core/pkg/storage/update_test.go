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
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const (
	updateMarkerFile = "UPDATING"
	failedUpdateFile = "UPDATE_FAILED"
)

// startUpdate opens a Layer on dir as a Core of the given version without committing
// the update that the open starts.
func startUpdate(ctx context.Context, dir, version string) *storage.Layer {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{Dirname: dir, Version: version, LogFileSize: LogFileSize},
	))
	Expect(l.Update).ToNot(BeNil())
	return l
}

// oldIntents returns a file of the delete intents of the old Cesium layout that holds
// one batch, which deletes keys: the count of its records, then a CRC32C of its offset
// and its records, then each key with zero flags.
func oldIntents(keys ...cesium.ChannelKey) []byte {
	records := make([]byte, 0, 8*len(keys))
	for _, k := range keys {
		records = binary.LittleEndian.AppendUint32(records, k)
		records = binary.LittleEndian.AppendUint32(records, 0)
	}
	table := crc32.MakeTable(crc32.Castagnoli)
	sum := crc32.Update(0, table, binary.LittleEndian.AppendUint64(nil, 0))
	b := binary.LittleEndian.AppendUint32(nil, uint32(len(keys)))
	b = binary.LittleEndian.AppendUint32(b, crc32.Update(sum, table, records))
	return append(b, records...)
}

// live matches a stored key of the time-series engine that is key and has no delete in
// progress.
func live(key cesium.ChannelKey) types.GomegaMatcher {
	return And(HaveField("Key", key), HaveField("Deleted", false))
}

func readValue(l *storage.Layer) string {
	GinkgoHelper()
	value, closer := MustSucceed2(l.KV.Get([]byte("key")))
	defer func() { Expect(closer.Close()).To(Succeed()) }()
	return string(value)
}

func updateState(dir, version string) storage.UpdateState {
	GinkgoHelper()
	return MustSucceed(newBackups(dir).UpdateState(version))
}

var _ = Describe("Update", func() {
	var dir string
	BeforeEach(func(ctx SpecContext) {
		dir = newDataDir()
		l := openLayer(ctx, dir, "0.59.0")
		Expect(l.KV.Set(ctx, []byte("key"), []byte("before"))).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
	})

	failedAt := func(version string) string {
		return "Update to Core " + version + " failed. The data is back at Core " +
			"0.59.0. Run Core 0.59.0, or fix the cause and run `synnax update retry`."
	}

	// deleteHeld writes a channel in the time-series engine of dir with no Core open,
	// and deletes it while an iterator holds it, so its removal is still open when Run
	// ends.
	deleteHeld := func(ctx SpecContext, id uint64) {
		GinkgoHelper()
		ts := MustSucceed(cesium.Open(
			ctx,
			filepath.Join(dir, "cesium"),
			cesium.WithIdentity(id),
		))
		stop := GoRun(ctx, ts.Run)
		w := MustSucceed(ts.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{indexCh.Key},
			Types:    testutil.Types(indexCh),
			Clock:    indexCh.Key,
			Start:    telem.SecondTS,
		}))
		MustSucceed2(w.Write(
			ctx,
			telem.UnaryFrame(indexCh.Key, samples(1, indexCh.Key)),
			nil,
		))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		i := MustSucceed(ts.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{indexCh.Key},
		}))
		Expect(ts.Delete([]cesium.ChannelKey{indexCh.Key})).To(Succeed())
		Expect(stop()).To(Succeed())
		Expect(i.Close()).To(Succeed())
		Expect(ts.Close(ctx)).To(Succeed())
	}

	It("Should clear the deletes of the time-series engine on an update from a Core "+
		"that cannot read them", func(ctx SpecContext) {
		createOld(ctx, dir, "0.59.0")
		writeOld(dir, 1, indexCh.Key)
		// A candidate of 0.63 on the old layout wrote the delete, and an undo of its
		// update kept the file.
		Expect(os.WriteFile(
			filepath.Join(dir, "cesium", "delete-intents"),
			oldIntents(indexCh.Key),
			0o644,
		)).To(Succeed())
		l := startUpdate(ctx, dir, "0.63.0")
		Expect(l.TS.Keys()).To(ContainElement(live(indexCh.Key)))
		Expect(l.Update.Commit()).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
	})

	DescribeTable(
		"Should keep the deletes of the time-series engine on an update from "+
			"a Core that reads them",
		func(ctx SpecContext, from, to string) {
			l := startUpdate(ctx, dir, from)
			Expect(l.Update.Commit()).To(Succeed())
			id := MustSucceed(storedIdentity(l))
			Expect(l.Close(ctx)).To(Succeed())
			deleteHeld(ctx, id)
			l = startUpdate(ctx, dir, to)
			Expect(l.TS.Keys()).ToNot(ContainElement(live(indexCh.Key)))
			Expect(l.Close(ctx)).To(Succeed())
		},
		Entry("a release", "0.63.0", "0.64.0"),
		Entry("a candidate", "0.63.0-rc.1", "0.63.0"),
	)

	It("Should start an update that a commit keeps", func(ctx SpecContext) {
		l := startUpdate(ctx, dir, "0.60.0")
		Expect(l.Update.From).To(Equal("0.59.0"))
		Expect(l.Update.To).To(Equal("0.60.0"))
		Expect(updateState(dir, "0.60.0")).To(Equal(storage.UpdatePending))
		Expect(l.Update.Commit()).To(Succeed())
		Expect(updateState(dir, "0.60.0")).To(Equal(storage.UpdateCommitted))
		Expect(l.Close(ctx)).To(Succeed())
		l = MustSucceed(storage.OpenLayer(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.60.0",
				LogFileSize: LogFileSize,
			},
		))
		Expect(l.Update).To(BeNil())
		Expect(l.Close(ctx)).To(Succeed())
	})

	It("Should put the data back when the Core fails", func(ctx SpecContext) {
		l := startUpdate(ctx, dir, "0.60.0")
		Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		Expect(l.Update.Undo(ctx, errors.New("no space left on device"))).To(And(
			beRefused(),
			MatchError("Update to Core 0.60.0 failed: no space left on device. The "+
				"data is back at Core 0.59.0. Run Core 0.59.0, or fix the cause and "+
				"run `synnax update retry`."),
		))
		Expect(recordedVersion(dir)).To(Equal("0.59.0"))
		Expect(updateState(dir, "0.60.0")).To(Equal(storage.UpdateUndone))
		l = openLayer(ctx, dir, "0.59.0")
		Expect(readValue(l)).To(Equal("before"))
		Expect(l.Close(ctx)).To(Succeed())
	})

	Describe("Stop on request", func() {
		marker := func() string {
			GinkgoHelper()
			return string(MustSucceed(fs.ReadFile(os.DirFS(dir), updateMarkerFile)))
		}
		// stopUpdate starts an update to 0.60.0 that a stop ends before the commit.
		stopUpdate := func(ctx context.Context) {
			GinkgoHelper()
			l := startUpdate(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			stopped, cancel := context.WithCancel(ctx)
			cancel()
			Expect(l.Update.Undo(stopped, context.Canceled)).
				To(MatchError(context.Canceled))
		}

		It("Should leave the undo to the next start, which updates again", func(
			ctx SpecContext,
		) {
			stopUpdate(ctx)
			Expect(marker()).To(Equal(onlyBackup(dir) + "\n0.60.0\nstopped"))
			Expect(recordedVersion(dir)).To(Equal("0.60.0"))
			Expect(updateState(dir, "0.60.0")).To(Equal(storage.UpdatePending))
			l := startUpdate(ctx, dir, "0.60.0")
			Expect(readValue(l)).To(Equal("before"))
			Expect(l.Update.From).To(Equal("0.59.0"))
			Expect(l.Update.Commit()).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			Expect(filepath.Join(dir, failedUpdateFile)).ToNot(BeAnExistingFile())
			Expect(updateState(dir, "0.60.0")).To(Equal(storage.UpdateCommitted))
		})

		It("Should put the data back at a start of the old version", func(
			ctx SpecContext,
		) {
			stopUpdate(ctx)
			l := openLayer(ctx, dir, "0.59.0")
			Expect(readValue(l)).To(Equal("before"))
			Expect(l.Close(ctx)).To(Succeed())
			Expect(filepath.Join(dir, updateMarkerFile)).ToNot(BeAnExistingFile())
			Expect(filepath.Join(dir, failedUpdateFile)).ToNot(BeAnExistingFile())
		})

		It("Should update again after a Core before 0.63.0 undid the update", func(
			ctx SpecContext,
		) {
			stopUpdate(ctx)
			MustSucceed(newBackups(dir).Undo())
			// Such a Core takes all that follows the first line as the version.
			writeFile(filepath.Join(dir, failedUpdateFile), "0.60.0\nstopped")
			l := startUpdate(ctx, dir, "0.60.0")
			Expect(readValue(l)).To(Equal("before"))
			Expect(l.Close(ctx)).To(Succeed())
		})

		It("Should keep a commit that follows the stop", func(ctx SpecContext) {
			startCtx, stop := context.WithCancel(ctx)
			defer stop()
			l := startUpdate(startCtx, dir, "0.60.0")
			stop()
			// On Windows, a read can fail while the update replaces the file.
			Eventually(fs.ReadFile).WithContext(ctx).
				WithArguments(os.DirFS(dir), updateMarkerFile).
				Should(HaveSuffix("\nstopped"))
			Expect(l.Update.Commit()).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			Expect(filepath.Join(dir, updateMarkerFile)).ToNot(BeAnExistingFile())
			Expect(updateState(dir, "0.60.0")).To(Equal(storage.UpdateCommitted))
		}, SpecTimeout(time.Minute))

		It("Should record no stop once the Layer closed", func(ctx SpecContext) {
			startCtx, stop := context.WithCancel(ctx)
			defer stop()
			l := startUpdate(startCtx, dir, "0.60.0")
			Expect(l.Close(ctx)).To(Succeed())
			stop()
			Consistently(marker, 50*time.Millisecond).
				Should(Equal(onlyBackup(dir) + "\n0.60.0"))
		})
	})

	It("Should refuse the failed version without a backup", func(ctx SpecContext) {
		l := startUpdate(ctx, dir, "0.60.0")
		Expect(l.Close(ctx)).To(Succeed())
		Expect(l.Update.Undo(ctx, errors.New("crashed"))).
			To(MatchError(HavePrefix("Update to Core 0.60.0 failed: crashed.")))
		Expect(storage.OpenLayer(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.60.0",
				LogFileSize: LogFileSize,
			},
		)).Error().
			To(And(beRefused(), MatchError(failedAt("0.60.0"))))
		Expect(recordedVersion(dir)).To(Equal("0.59.0"))
		Expect(entries(filepath.Join(dir, "backups"))).To(HaveLen(1))
	})

	It("Should update to another version after a failed one", func(ctx SpecContext) {
		l := startUpdate(ctx, dir, "0.60.0")
		Expect(l.Close(ctx)).To(Succeed())
		Expect(l.Update.Undo(ctx, errors.New("crashed"))).
			To(MatchError(HavePrefix("Update to Core 0.60.0 failed: crashed.")))
		l = startUpdate(ctx, dir, "0.60.1")
		Expect(l.Update.From).To(Equal("0.59.0"))
		Expect(l.Close(ctx)).To(Succeed())
	})

	It("Should update again after a retry", func(ctx SpecContext) {
		l := startUpdate(ctx, dir, "0.60.0")
		Expect(l.Close(ctx)).To(Succeed())
		Expect(l.Update.Undo(ctx, errors.New("crashed"))).
			To(MatchError(HavePrefix("Update to Core 0.60.0 failed: crashed.")))
		Expect(newBackups(dir).FailedVersion()).To(Equal("0.60.0"))
		Expect(newBackups(dir).Retry()).To(Equal("0.60.0"))
		Expect(filepath.Join(dir, failedUpdateFile)).ToNot(BeAnExistingFile())
		Expect(newBackups(dir).FailedVersion()).To(BeEmpty())
		l = startUpdate(ctx, dir, "0.60.0")
		Expect(l.Close(ctx)).To(Succeed())
	})

	It("Should not retry when no update failed", func() {
		Expect(newBackups(dir).Retry()).Error().
			To(MatchError("there is no failed update to retry"))
	})

	It(
		"Should undo an update that an earlier start did not commit",
		func(ctx SpecContext) {
			l := startUpdate(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			Expect(storage.OpenLayer(
				ctx,
				storage.LayerConfig{
					Dirname:     dir,
					Version:     "0.60.0",
					LogFileSize: LogFileSize,
				},
			)).Error().To(MatchError(failedAt("0.60.0")))
			Expect(filepath.Join(dir, updateMarkerFile)).ToNot(BeAnExistingFile())
			Expect(updateState(dir, "0.60.0")).To(Equal(storage.UpdateUndone))
			Expect(entries(dir)).To(ContainElement(failedUpdateFile))
			l = openLayer(ctx, dir, "0.59.0")
			Expect(readValue(l)).To(Equal("before"))
			Expect(l.Close(ctx)).To(Succeed())
		},
	)

	It(
		"Should open the old version on data that an update did not commit",
		func(ctx SpecContext) {
			l := startUpdate(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			l = openLayer(ctx, dir, "0.59.0")
			Expect(readValue(l)).To(Equal("before"))
			Expect(l.Close(ctx)).To(Succeed())
			Expect(MustSucceed(fs.ReadFile(os.DirFS(dir), failedUpdateFile))).
				To(BeEquivalentTo("0.60.0"))
		},
	)

	It("Should undo the update when the open fails after it", func(ctx SpecContext) {
		// A directory in place of the Pebble lock file fails the open of the store,
		// after the backup and the mark.
		lock := filepath.Join(dir, "kv", "LOCK")
		Expect(os.Remove(lock)).To(Succeed())
		Expect(os.MkdirAll(filepath.Join(lock, "blocked"), 0o700)).To(Succeed())
		Expect(storage.OpenLayer(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.60.0",
				LogFileSize: LogFileSize,
			},
		)).Error().To(MatchError(SatisfyAll(
			HavePrefix("Update to Core 0.60.0 failed: "),
			HaveSuffix(" The data is back at Core 0.59.0. Run Core 0.59.0, or "+
				"fix the cause and run `synnax update retry`."),
		)))
		Expect(recordedVersion(dir)).To(Equal("0.59.0"))
		Expect(updateState(dir, "0.60.0")).To(Equal(storage.UpdateUndone))
	})

	It(
		"Should undo an update after a start at which the metadata disk was missing",
		func(
			ctx SpecContext,
		) {
			disk := linkToDisk(dir, "kv")
			Expect(os.Rename(disk, disk+".unmounted")).To(Succeed())
			Expect(storage.OpenLayer(
				ctx,
				storage.LayerConfig{
					Dirname:     dir,
					Version:     "0.60.0",
					LogFileSize: LogFileSize,
				},
			)).Error().To(MatchError(ContainSubstring("no data at ")))
			Expect(os.Rename(disk+".unmounted", disk)).To(Succeed())
			l := startUpdate(ctx, dir, "0.60.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("after"))).To(Succeed())
			Expect(l.Update.Commit()).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			MustSucceed(newBackups(dir).Restore(onlyBackup(dir)))
			Expect(recordedVersion(dir)).To(Equal("0.59.0"))
			l = openLayer(ctx, dir, "0.59.0")
			Expect(readValue(l)).To(Equal("before"))
			Expect(l.Close(ctx)).To(Succeed())
		},
	)

	It("Should end an update that a restore undoes", func(ctx SpecContext) {
		l := startUpdate(ctx, dir, "0.60.0")
		Expect(l.Close(ctx)).To(Succeed())
		MustSucceed(newBackups(dir).Restore(onlyBackup(dir)))
		Expect(filepath.Join(dir, updateMarkerFile)).ToNot(BeAnExistingFile())
		Expect(filepath.Join(dir, failedUpdateFile)).ToNot(BeAnExistingFile())
		openAt(ctx, dir, "0.59.0")
	})

	It("Should skip the backup and the undo when disabled", func(ctx SpecContext) {
		l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:              dir,
			Version:              "0.60.0",
			UpdateBackupDisabled: new(true),
			LogFileSize:          LogFileSize,
		}))
		Expect(l.Update).To(BeNil())
		Expect(l.Close(ctx)).To(Succeed())
		Expect(recordedVersion(dir)).To(Equal("0.60.0"))
		Expect(entries(filepath.Join(dir, "backups"))).To(BeEmpty())
		Expect(updateState(dir, "0.60.0")).To(Equal(storage.UpdateCommitted))
	})

	Describe("With updates disabled", func() {
		openDisabled := func(ctx SpecContext, version string) (*storage.Layer, error) {
			return storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname:        dir,
				Version:        version,
				UpdateDisabled: new(true),
				LogFileSize:    LogFileSize,
			})
		}

		It("Should open data that the version committed", func(ctx SpecContext) {
			openAt(ctx, dir, "0.60.0")
			l := MustSucceed(openDisabled(ctx, "0.60.0"))
			Expect(l.Update).To(BeNil())
			Expect(l.Close(ctx)).To(Succeed())
		})

		refuseEmpty := func(ctx SpecContext, target string) {
			GinkgoHelper()
			Expect(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname:        target,
				Version:        "0.60.0",
				UpdateDisabled: new(true),
				LogFileSize:    LogFileSize,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("found no data of a Core in "+target)),
			))
		}

		It("Should refuse a directory that does not exist, and create nothing", func(
			ctx SpecContext,
		) {
			target := filepath.Join(GinkgoT().TempDir(), "missing")
			refuseEmpty(ctx, target)
			Expect(target).ToNot(BeAnExistingFile())
		})

		It("Should refuse a directory that holds no data, and write nothing in it",
			func(ctx SpecContext) {
				target := GinkgoT().TempDir()
				refuseEmpty(ctx, target)
				Expect(os.ReadDir(target)).To(BeEmpty())
			})

		It("Should refuse data that an older Core opened, and change nothing", func(
			ctx SpecContext,
		) {
			Expect(openDisabled(ctx, "0.60.0")).Error().To(And(
				beRefused(),
				MatchError("Core 0.60.0 has not updated the data from Core 0.59.0. "+
					"Start Core 0.60.0 on the data, stop it, and try again."),
			))
			Expect(recordedVersion(dir)).To(Equal("0.59.0"))
			Expect(entries(filepath.Join(dir, "backups"))).To(BeEmpty())
		})

		It("Should refuse data that a newer Core opened", func(ctx SpecContext) {
			Expect(openDisabled(ctx, "0.58.0")).Error().To(And(
				beRefused(),
				MatchError("Data was last opened by Core 0.59.0. Run Core 0.59.0 or "+
					"newer, or undo the update with `synnax update undo`."),
			))
		})

		It("Should refuse the version of a failed update", func(ctx SpecContext) {
			l := startUpdate(ctx, dir, "0.60.0")
			Expect(l.Close(ctx)).To(Succeed())
			Expect(l.Update.Undo(ctx, errors.New("crashed"))).To(beRefused())
			Expect(openDisabled(ctx, "0.60.0")).Error().
				To(And(beRefused(), MatchError(failedAt("0.60.0"))))
		})

		It("Should refuse an update that did not finish, and leave it to undo", func(
			ctx SpecContext,
		) {
			Expect(startUpdate(ctx, dir, "0.60.0").Close(ctx)).To(Succeed())
			Expect(openDisabled(ctx, "0.60.0")).Error().To(And(
				beRefused(),
				MatchError(HavePrefix("An update of the data did not finish.")),
			))
			Expect(filepath.Join(dir, updateMarkerFile)).To(BeAnExistingFile())
			Expect(updateState(dir, "0.60.0")).To(Equal(storage.UpdatePending))
		})

		It("Should refuse data that no Core recorded a version for", func(
			ctx SpecContext,
		) {
			Expect(os.Remove(filepath.Join(dir, "VERSION"))).To(Succeed())
			Expect(openDisabled(ctx, "0.60.0")).Error().To(And(
				beRefused(),
				MatchError("Core 0.60.0 has not opened the data. Start Core 0.60.0 on "+
					"the data, stop it, and try again."),
			))
			Expect(filepath.Join(dir, "VERSION")).ToNot(BeAnExistingFile())
		})

		It("Should open any data as a dev version", func(ctx SpecContext) {
			Expect(MustSucceed(openDisabled(ctx, "0.0.0")).Close(ctx)).To(Succeed())
			Expect(recordedVersion(dir)).To(Equal("0.59.0"))
		})
	})

	It("Should not count a version that the data is not at", func() {
		Expect(updateState(dir, "0.60.0")).To(Equal(storage.UpdateNotStarted))
		Expect(updateState(dir, "0.59.0")).To(Equal(storage.UpdateCommitted))
	})
})
