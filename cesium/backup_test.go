// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"os"
	"path"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/json"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	metaIndexCh = cesium.Channel{
		Key:      1,
		IsIndex:  true,
		DataType: telem.TimestampT,
	}
	metaDataCh = cesium.Channel{
		Key:      2,
		Index:    1,
		DataType: telem.Float64T,
	}
	metaAddedCh = cesium.Channel{
		Key:      3,
		Index:    1,
		DataType: telem.Float64T,
	}
)

// writeSamples writes three samples to each of the channels, starting at start seconds.
// The first key must be the index channel.
func writeSamples(
	ctx context.Context,
	db *cesium.DB,
	start telem.TimeStamp,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	series := make([]telem.Series, len(keys))
	series[0] = telem.NewSeriesSecondsTSV(start, start+1, start+2)
	for i := 1; i < len(keys); i++ {
		series[i] = telem.NewSeriesV(1.0, 2.0, 3.0)
	}
	Expect(write(ctx, db, start*telem.SecondTS, telem.MultiFrame(keys, series))).
		To(Succeed())
}

func entryNames(fs xfs.FS, dir string) []string {
	GinkgoHelper()
	return lo.Map(
		MustSucceed(fs.List(dir)),
		func(info xfs.FileInfo, _ int) string { return info.Name() },
	)
}

// backUpMeta copies the metadata files of the database in fs to backup.
func backUpMeta(fs, backup xfs.FS) {
	GinkgoHelper()
	for _, file := range MustSucceed(cesium.MetaFiles(fs)) {
		MustSucceed(backup.Sub(path.Dir(file)))
		Expect(xfs.CopyFile(fs, backup, file)).To(Succeed())
	}
}

var _ = Describe("Meta backup", func() {
	var fs, backup xfs.FS
	BeforeEach(func() {
		root := xfs.NewMem()
		fs = MustSucceed(root.Sub("db"))
		backup = MustSucceed(root.Sub("backup"))
	})

	Describe("MetaFiles", func() {
		It(
			"Should return the metadata file of every channel and no telemetry",
			func(ctx SpecContext) {
				db := openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				writeSamples(ctx, db, 1, metaIndexCh.Key, metaDataCh.Key)
				Expect(db.Close()).To(Succeed())
				Expect(entryNames(fs, "2")).To(ContainElement(Not(Equal("meta.json"))))

				Expect(cesium.MetaFiles(fs)).To(ConsistOf("1/meta.json", "2/meta.json"))
			},
		)

		It(
			"Should skip deleted channels and entries that are not channels",
			func(ctx SpecContext) {
				db := openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaIndexCh)).To(Succeed())
				Expect(db.Close()).To(Succeed())
				deleted := MustSucceed(fs.Sub("4-DELETE-123"))
				Expect(MustSucceed(deleted.Open("meta.json", os.O_CREATE)).Close()).
					To(Succeed())
				MustSucceed(fs.Sub("notes"))
				Expect(MustSucceed(fs.Open("5", os.O_CREATE)).Close()).To(Succeed())

				Expect(cesium.MetaFiles(fs)).To(ConsistOf("1/meta.json"))
			},
		)
	})

	Describe("RestoreMeta", func() {
		It(
			"Should put back the metadata and move channels the backup does not know",
			func(ctx SpecContext) {
				db := openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				writeSamples(ctx, db, 1, metaIndexCh.Key, metaDataCh.Key)
				Expect(db.Close()).To(Succeed())
				backUpMeta(fs, backup)

				db = openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaAddedCh)).To(Succeed())
				writeSamples(
					ctx,
					db,
					10,
					metaIndexCh.Key,
					metaDataCh.Key,
					metaAddedCh.Key,
				)
				Expect(db.Close()).To(Succeed())
				changed := metaDataCh
				changed.Concurrency = cesium.Concurrency(control.ConcurrencyShared)
				Expect(xfs.WriteFile(
					MustSucceed(fs.Sub(channelKeyToPath(metaDataCh.Key))),
					meta.File,
					MustSucceed(json.Codec.Encode(changed)),
				)).To(Succeed())

				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				Expect(entryNames(fs, "")).
					To(ConsistOf("1", "2", "orphans", "delete-intents"))
				Expect(entryNames(fs, "orphans")).To(ConsistOf("3"))
				Expect(entryNames(fs, "orphans/3")).To(ContainElement("meta.json"))
				Expect(fs.Remove("orphans")).To(Succeed())

				db = mustOpenDBOnFS(ctx, fs)
				restored := MustSucceed(db.RetrieveChannel(ctx, metaDataCh.Key))
				Expect(restored.Concurrency).
					To(Equal(cesium.Concurrency(control.ConcurrencyExclusive)))
				Expect(db.RetrieveChannel(ctx, metaAddedCh.Key)).Error().
					To(MatchError(cesium.ErrChannelNotFound))
				frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
				Expect(frame.Len()).To(BeEquivalentTo(6))
				Expect(db.CreateChannel(ctx, metaAddedCh)).To(Succeed())
			},
		)

		It(
			"Should move nothing when the backup has every channel",
			func(ctx SpecContext) {
				db := openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaIndexCh)).To(Succeed())
				Expect(db.Close()).To(Succeed())
				backUpMeta(fs, backup)

				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				Expect(fs.Exists("orphans")).To(BeFalse())
			},
		)

		It(
			"Should keep the data of a deleted index that a kept data channel names",
			func(ctx SpecContext) {
				db := openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				writeSamples(ctx, db, 1, metaIndexCh.Key, metaDataCh.Key)
				Expect(db.Delete([]cesium.ChannelKey{metaIndexCh.Key})).To(Succeed())
				Expect(db.Close()).To(Succeed())
				backUpMeta(fs, backup)

				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				db = openDBOnFS(ctx, fs)
				frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
				Expect(frame.Len()).To(BeEquivalentTo(3))
				Expect(db.Close()).To(Succeed())
			},
		)

		It(
			"Should give back a channel whose delete has not finished with no data and "+
				"no delete",
			func(ctx SpecContext) {
				db := openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaIndexCh)).To(Succeed())
				writeSamples(ctx, db, 1, metaIndexCh.Key)
				Expect(db.Close()).To(Succeed())
				backUpMeta(fs, backup)
				db = openDBOnFS(ctx, fs)
				i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: []cesium.ChannelKey{metaIndexCh.Key},
				}))
				Expect(db.Delete([]cesium.ChannelKey{metaIndexCh.Key})).To(Succeed())
				Expect(db.Close()).To(MatchError(cesium.ErrOpen))
				Expect(i.Close()).To(Succeed())
				Expect(db.Close()).To(Succeed())

				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				Expect(MustSucceed(fs.Stat("delete-intents")).Size()).To(BeZero())
				for range 2 {
					db = openDBOnFS(ctx, fs)
					MustSucceed(db.RetrieveChannel(ctx, metaIndexCh.Key))
					frame := MustSucceed(
						db.Read(ctx, telem.TimeRangeMax, metaIndexCh.Key),
					)
					Expect(frame.Len()).To(BeZero())
					Expect(db.Close()).To(Succeed())
				}
			},
		)

		It(
			"Should keep the restored metadata and the moved channels after a power "+
				"loss",
			func(ctx SpecContext) {
				disk := MustSucceed(fault.New(fault.Config{}))
				data := MustSucceed(disk.Sub("db"))
				db := openDBOnFS(ctx, data)
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				Expect(db.Close()).To(Succeed())
				backUpMeta(data, backup)
				db = openDBOnFS(ctx, data)
				Expect(db.CreateChannel(ctx, metaAddedCh)).To(Succeed())
				Expect(db.Delete([]cesium.ChannelKey{metaDataCh.Key})).To(Succeed())
				Expect(db.Close()).To(Succeed())
				Expect(data.Exists(channelKeyToPath(metaDataCh.Key))).To(BeFalse())
				disk.Writeback()

				Expect(cesium.RestoreMeta(data, backup, "orphans")).To(Succeed())
				image := MustSucceed(
					MustSucceed(disk.Crash(fault.CrashConfig{})).Sub("db"),
				)
				Expect(entryNames(image, "")).
					To(ConsistOf("1", "2", "orphans", "delete-intents"))
				Expect(entryNames(image, "orphans")).To(ConsistOf("3"))
				Expect(entryNames(image, "2")).To(ConsistOf(meta.File))
			},
		)

		It("Should lose no channel to a power loss before it returns", func(
			ctx SpecContext,
		) {
			base := MustSucceed(fault.New(fault.Config{}))
			data := MustSucceed(base.Sub("db"))
			db := openDBOnFS(ctx, data)
			Expect(db.CreateChannel(ctx, metaIndexCh)).To(Succeed())
			Expect(db.Close()).To(Succeed())
			backUpMeta(data, backup)
			db = openDBOnFS(ctx, data)
			Expect(db.CreateChannel(ctx, metaAddedCh)).To(Succeed())
			Expect(db.Close()).To(Succeed())
			base.Writeback()
			dir := channelKeyToPath(metaAddedCh.Key)
			// Fail the first sync, then the second, and so on, until RestoreMeta
			// succeeds.
			for at := uint64(1); ; at++ {
				disk := MustSucceed(base.Crash(fault.CrashConfig{}))
				Expect(disk.Arm(fault.Config{SyncErrorAt: at})).To(Succeed())
				data = MustSucceed(disk.Sub("db"))
				err := cesium.RestoreMeta(data, backup, "orphans")
				for key := range uint64(8) {
					image := MustSucceed(MustSucceed(disk.Crash(fault.CrashConfig{
						RunKey:            key + 1,
						EntrySurvivalRate: 0.5,
					})).Sub("db"))
					moved := MustSucceed(image.Exists(path.Join("orphans", dir)))
					Expect(image.Exists(dir)).To(Equal(!moved))
					if err == nil {
						Expect(moved).To(BeTrue())
					}
				}
				if err == nil {
					return
				}
				Expect(err).To(MatchError(syscall.EIO))
			}
		})
	})

	Describe("ClearDeletes", func() {
		It("Should clear each delete that has not finished, so the next open keeps "+
			"its channel", func(ctx SpecContext) {
			db := openDBOnFS(ctx, fs)
			Expect(db.CreateChannel(ctx, metaIndexCh)).To(Succeed())
			writeSamples(ctx, db, 1, metaIndexCh.Key)
			i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{metaIndexCh.Key},
			}))
			Expect(db.Delete([]cesium.ChannelKey{metaIndexCh.Key})).To(Succeed())
			Expect(db.Close()).To(MatchError(cesium.ErrOpen))
			Expect(i.Close()).To(Succeed())
			Expect(db.Close()).To(Succeed())
			Expect(cesium.ClearDeletes(fs)).To(Succeed())
			db = openDBOnFS(ctx, fs)
			frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaIndexCh.Key))
			Expect(frame.Len()).To(BeEquivalentTo(3))
			Expect(db.Close()).To(Succeed())
		})

		It("Should write no file in a database with no deletes", func() {
			Expect(cesium.ClearDeletes(fs)).To(Succeed())
			Expect(fs.Exists("delete-intents")).To(BeFalse())
		})
	})
})
