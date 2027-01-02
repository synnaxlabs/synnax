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
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/json"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	metaIndexCh = testutil.Channel{
		Key:      1,
		IsIndex:  true,
		DataType: telem.TimestampT,
	}
	metaDataCh = testutil.Channel{
		Key:      2,
		Index:    1,
		DataType: telem.Float64T,
	}
	metaAddedCh = testutil.Channel{
		Key:      3,
		Index:    1,
		DataType: telem.Float64T,
	}
)

// writeSamples writes three samples to each of the channels, starting at start seconds.
// The first key must be the index channel, and each other key a float64 channel on it.
func writeSamples(
	ctx context.Context,
	db *cesium.DB,
	start telem.TimeStamp,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	series := make([]telem.Series, len(keys))
	series[0] = telem.NewSeriesSecondsTSV(start, start+1, start+2)
	chs := []testutil.Channel{{Key: keys[0], IsIndex: true, DataType: telem.TimestampT}}
	for i := 1; i < len(keys); i++ {
		series[i] = telem.NewSeriesV(1.0, 2.0, 3.0)
		chs = append(
			chs,
			testutil.Channel{Key: keys[i], Index: keys[0], DataType: telem.Float64T},
		)
	}
	fr := telem.MultiFrame(keys, series)
	Expect(write(ctx, db, start*telem.SecondTS, fr, chs...)).To(Succeed())
}

func entryNames(fs xfs.FS, dir string) []string {
	GinkgoHelper()
	return lo.Map(
		MustSucceed(fs.List(dir)),
		func(info xfs.FileInfo, _ int) string { return info.Name() },
	)
}

// writeOldSamples writes to fs the root of the old layout that Cesium at core/v0.62.0
// wrote with three samples at 1 second to metaIndexCh and metaDataCh.
func writeOldSamples(fs xfs.FS) {
	GinkgoHelper()
	root := MustSucceed(
		xfs.Default.Sub("testutil/oldlayout/testdata/v0.62.0/three-samples"),
	)
	Expect(oldlayout.Write(fs, MustSucceed(oldlayout.Read(root))...)).To(Succeed())
}

// oldChannel returns the old layout of ch with no samples.
func oldChannel(ch testutil.Channel) oldlayout.Channel {
	return oldlayout.Channel{
		Key:      ch.Key,
		Index:    ch.Index,
		IsIndex:  ch.IsIndex,
		DataType: ch.DataType,
		Version:  3,
	}
}

// writeOldChannels writes to fs the old layout of each of chs, with no samples.
func writeOldChannels(fs xfs.FS, chs ...testutil.Channel) {
	GinkgoHelper()
	keys := lo.Map(chs, func(ch testutil.Channel, _ int) oldlayout.Key {
		return oldlayout.Key{Channel: oldChannel(ch)}
	})
	Expect(oldlayout.Write(fs, keys...)).To(Succeed())
}

// writePointerLog starts a pointer log beside the old layout of fs, with the identity
// that src draws, and writes three samples at start seconds to metaIndexCh and
// metaDataCh. It hides the old layout for that, and puts back its data files but not
// its metadata, which a restore brings back. It returns the identity.
func writePointerLog(
	ctx context.Context,
	fs xfs.FS,
	src rand.Source,
	start telem.TimeStamp,
) uint64 {
	GinkgoHelper()
	putBack := takeOldMeta(fs)
	db := openDBOnFS(ctx, fs, cesium.WithRandom(src))
	id := db.Identity().DB
	stop := StartRun(db.Run)
	writeSamples(ctx, db, start, metaIndexCh.Key, metaDataCh.Key)
	stop()
	Expect(db.Close(ctx)).To(Succeed())
	putBack()
	return id
}

// undoneIn returns the bytes of each file of fs that an undo set aside, by path, and
// expects at least one.
func undoneIn(fs xfs.FS) map[string][]byte {
	GinkgoHelper()
	files := lo.PickBy(filesOf(fs), func(file string, _ []byte) bool {
		return strings.HasSuffix(file, ".undone")
	})
	Expect(files).ToNot(BeEmpty())
	return files
}

// expectBytes expects fs to hold each of files with its bytes.
func expectBytes(fs xfs.FS, files map[string][]byte) {
	GinkgoHelper()
	for file, b := range files {
		Expect(xfs.ReadFile(fs, file)).To(Equal(b), file)
	}
}

// expectOldSamples opens fs, which converts the old layout, and expects the samples of
// writeOldSamples.
func expectOldSamples(ctx context.Context, fs xfs.FS) {
	GinkgoHelper()
	db := openDBOnFS(ctx, fs)
	Expect(dataOf(ctx, db, []cesium.ChannelKey{metaIndexCh.Key, metaDataCh.Key})).
		To(Equal(map[cesium.ChannelKey][]byte{
			metaIndexCh.Key: telem.NewSeriesSecondsTSV(1, 2, 3).Data,
			metaDataCh.Key:  telem.NewSeriesV(1.0, 2.0, 3.0).Data,
		}))
	Expect(db.Close(ctx)).To(Succeed())
}

// backUpMeta copies the metadata files of the database in fs to backup.
func backUpMeta(fs, backup xfs.FS) {
	GinkgoHelper()
	Expect(cesium.HoldsPointerLog(fs)).To(BeFalse())
	for _, file := range MustSucceed(cesium.MetaFiles(fs)) {
		MustSucceed(backup.Sub(path.Dir(file)))
		Expect(xfs.CopyFile(fs, backup, file)).To(Succeed())
	}
}

var _ = Describe("Meta backup", func() {
	var fs, backup xfs.FS
	BeforeEach(func() { DeferCleanup(func() { fs, backup = nil, nil }) })
	BeforeEach(func() {
		root := xfs.NewMem()
		fs = MustSucceed(root.Sub("db"))
		backup = MustSucceed(root.Sub("backup"))
	})

	Describe("MetaFiles", func() {
		It(
			"Should return the metadata file of every channel and no telemetry",
			func(ctx SpecContext) {
				writeOldSamples(fs)
				Expect(entryNames(fs, "2")).To(ContainElement(Not(Equal("meta.json"))))

				Expect(cesium.MetaFiles(fs)).To(ConsistOf("1/meta.json", "2/meta.json"))
			},
		)

		It(
			"Should skip deleted channels and entries that are not channels",
			func(ctx SpecContext) {
				writeOldChannels(fs, metaIndexCh)
				deleted := MustSucceed(fs.Sub("4-DELETE-123"))
				Expect(MustSucceed(deleted.Open("meta.json", os.O_CREATE)).Close()).
					To(Succeed())
				MustSucceed(fs.Sub("notes"))
				Expect(MustSucceed(fs.Open("5", os.O_CREATE)).Close()).To(Succeed())

				Expect(cesium.MetaFiles(fs)).To(ConsistOf("1/meta.json"))
			},
		)

		It(
			"Should return no files for a database on the pointer log, whose undo "+
				"keeps its files",
			func(ctx SpecContext) {
				db := openDBOnFS(ctx, fs)
				stop := StartRun(db.Run)
				writeSamples(ctx, db, 1, metaIndexCh.Key, metaDataCh.Key)
				stop()
				Expect(db.Close(ctx)).To(Succeed())

				Expect(cesium.MetaFiles(fs)).To(BeEmpty())
			},
		)

		It(
			"Should return the metadata files that a conversion keeps",
			func(ctx SpecContext) {
				writeOldSamples(fs)
				db := openDBOnFS(ctx, fs)
				Expect(db.Close(ctx)).To(Succeed())
				Expect(cesium.MetaFiles(fs)).To(ConsistOf("1/meta.json", "2/meta.json"))
			},
		)
	})

	Describe("HoldsPointerLog", func() {
		It("Should report false for an empty root", func() {
			Expect(cesium.HoldsPointerLog(fs)).To(BeFalse())
		})

		It("Should report false for the old layout", func() {
			writeOldChannels(fs, metaIndexCh)
			Expect(cesium.HoldsPointerLog(fs)).To(BeFalse())
		})

		It(
			"Should report the head of a conversion, and no head once an undo moves "+
				"the pointer log aside",
			func(ctx SpecContext) {
				writeOldChannels(fs, metaIndexCh, metaDataCh)
				db := openDBOnFS(ctx, fs)
				Expect(db.Close(ctx)).To(Succeed())
				Expect(cesium.HoldsPointerLog(fs)).To(BeTrue())
				MustSucceed(cesium.UndoPointerLog(fs))
				Expect(cesium.HoldsPointerLog(fs)).To(BeFalse())
			},
		)

		It("Should report an incomplete head", func() {
			Expect(
				MustSucceed(fs.Open("0000000000000001.head", os.O_CREATE)).Close(),
			).To(Succeed())
			Expect(cesium.HoldsPointerLog(fs)).To(BeTrue())
		})

		It("Should report the segment files of a root whose heads and logs are lost, "+
			"so a restore leaves them in place", func(ctx SpecContext) {
			db := openDBOnFS(ctx, fs)
			stop := StartRun(db.Run)
			Expect(writeSeries(
				ctx,
				db,
				metaIndexCh.Key,
				1*telem.SecondTS,
				telem.NewSeriesSecondsTSV(1, 2, 3),
				metaIndexCh,
			)).To(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			for _, info := range MustSucceed(fs.List("")) {
				if ext := path.Ext(info.Name()); ext == ".head" || ext == ".log" {
					Expect(fs.Remove(info.Name())).To(Succeed())
				}
			}
			Expect(cesium.HoldsPointerLog(fs)).To(BeTrue())
		})
	})

	Describe("RestoreMeta", func() {
		It("Should count the channel directories in each pass", func() {
			writeOldSamples(fs)
			backUpMeta(fs, backup)
			var calls [][2]int
			Expect(cesium.RestoreMeta(fs, backup, "orphans", cesium.WithUndoProgress(
				func(done, total int) { calls = append(calls, [2]int{done, total}) },
			))).To(Succeed())
			pass := [][2]int{{1, 2}, {2, 2}}
			Expect(calls).To(Equal(slices.Concat(pass, pass)))
		})

		It(
			"Should put back the metadata and move channels the backup does not know",
			func(ctx SpecContext) {
				writeOldSamples(fs)
				backUpMeta(fs, backup)
				// The old layout after three more samples at 10 seconds to each channel
				// and a new channel.
				all := telem.SecondTS.Range(12*telem.SecondTS + 1)
				later := (10 * telem.SecondTS).Range(12*telem.SecondTS + 1)
				Expect(oldlayout.Write(
					fs,
					oldKey(
						oldChannel(metaIndexCh),
						all,
						telem.NewSeriesSecondsTSV(1, 2, 3, 10, 11, 12),
					),
					oldKey(
						oldChannel(metaDataCh),
						all,
						telem.NewSeriesV(1.0, 2.0, 3.0, 1.0, 2.0, 3.0),
					),
					oldKey(
						oldChannel(metaAddedCh),
						later,
						telem.NewSeriesV(1.0, 2.0, 3.0),
					),
				)).To(Succeed())
				changed := metaDataCh
				changed.Concurrency = testutil.Concurrency(control.ConcurrencyShared)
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
				var restored testutil.Channel
				Expect(json.Codec.Decode(MustSucceed(xfs.ReadFile(
					MustSucceed(fs.Sub(channelKeyToPath(metaDataCh.Key))),
					meta.File,
				)), &restored)).To(Succeed())
				Expect(restored.Concurrency).
					To(Equal(testutil.Concurrency(control.ConcurrencyExclusive)))

				db := mustOpenDBOnFS(ctx, fs)
				frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
				Expect(frame.Len()).To(BeEquivalentTo(6))
				added := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaAddedCh.Key))
				Expect(added.Len()).To(BeZero())
			},
		)

		It(
			"Should move nothing when the backup has every channel",
			func(ctx SpecContext) {
				writeOldChannels(fs, metaIndexCh)
				backUpMeta(fs, backup)

				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				Expect(fs.Exists("orphans")).To(BeFalse())
			},
		)

		It("Should move no channel when a file has the name of the orphans", func() {
			writeOldChannels(fs, metaIndexCh)
			backUpMeta(fs, backup)
			writeOldChannels(fs, metaAddedCh)
			Expect(xfs.WriteFile(fs, "orphans", nil)).To(Succeed())

			Expect(cesium.RestoreMeta(fs, backup, "orphans")).
				To(MatchError(syscall.ENOTDIR))
			Expect(fs.Exists(channelKeyToPath(metaAddedCh.Key))).To(BeTrue())
		})

		It(
			"Should keep the data of a deleted index that a kept data channel names",
			func(ctx SpecContext) {
				writeOldSamples(fs)
				writeOldDeletes(fs, metaIndexCh.Key)
				backUpMeta(fs, backup)

				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				db := openDBOnFS(ctx, fs)
				frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
				Expect(frame.Len()).To(BeEquivalentTo(3))
				Expect(db.Close(ctx)).To(Succeed())
			},
		)

		It(
			"Should give back a channel whose delete has not finished with no data and "+
				"no delete",
			func(ctx SpecContext) {
				Expect(oldlayout.Write(fs, oldKey(
					oldChannel(metaIndexCh),
					telem.SecondTS.Range(3*telem.SecondTS+1),
					telem.NewSeriesSecondsTSV(1, 2, 3),
				))).To(Succeed())
				backUpMeta(fs, backup)
				writeOldDeletes(fs, metaIndexCh.Key)

				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				Expect(MustSucceed(fs.Stat("delete-intents")).Size()).To(BeZero())
				for range 2 {
					db := openDBOnFS(ctx, fs)
					frame := MustSucceed(
						db.Read(ctx, telem.TimeRangeMax, metaIndexCh.Key),
					)
					Expect(frame.Len()).To(BeZero())
					Expect(db.Close(ctx)).To(Succeed())
				}
			},
		)

		It(
			"Should keep the restored metadata and the moved channels after a power "+
				"loss",
			func(ctx SpecContext) {
				disk := MustSucceed(fault.New(fault.Config{}))
				data := MustSucceed(disk.Sub("db"))
				writeOldChannels(data, metaIndexCh, metaDataCh)
				backUpMeta(data, backup)
				// The old layout after a new channel and a delete of metaDataCh.
				writeOldChannels(data, metaAddedCh)
				Expect(data.Remove(channelKeyToPath(metaDataCh.Key))).To(Succeed())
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
			writeOldChannels(data, metaIndexCh)
			backUpMeta(data, backup)
			writeOldChannels(data, metaAddedCh)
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

	Describe("RestoreMeta on a database converted to the pointer log", func() {
		// layout matches the path of each file of the pointer log layout, of any kind.
		layout := regexp.MustCompile(`^((\d+/)?[0-9a-f]{16}\.[a-z]+|\d+/channel)$`)
		// logFiles returns the paths of the files of the pointer log layout in fs.
		logFiles := func(fs xfs.FS) []string {
			GinkgoHelper()
			return lo.Filter(lo.Keys(filesOf(fs)), func(file string, _ int) bool {
				return layout.MatchString(file)
			})
		}
		// expectUndone expects no file of the pointer log layout in fs, and each of
		// files with its bytes.
		expectUndone := func(fs xfs.FS, files map[string][]byte) {
			GinkgoHelper()
			Expect(logFiles(fs)).To(BeEmpty())
			expectBytes(fs, files)
		}
		// tear zeroes the first head and log of the pointer log in fs, so no head or
		// log header passes.
		tear := func(fs xfs.FS) {
			GinkgoHelper()
			for _, file := range []string{"0000000000000001.head", "0000000000000001.log"} {
				f := MustSucceed(fs.Open(file, os.O_RDWR))
				MustSucceed(f.WriteAt(make([]byte, 8192), 0))
				Expect(f.Close()).To(Succeed())
			}
		}
		// addNewerFiles adds to fs files of kinds that only a newer version writes.
		addNewerFiles := func(fs xfs.FS) {
			GinkgoHelper()
			for _, file := range []string{
				"0000000000000001.part",
				"00000000000000ff.part",
				"0000000000000001.other",
				"2/0000000000000001.other",
			} {
				Expect(xfs.WriteFile(fs, file, []byte(file))).To(Succeed())
			}
		}
		// newerHeader gives the header of size bytes at off of file, of generation 1 in
		// fs, the next format version and the check of its place.
		newerHeader := func(
			fs xfs.FS,
			file string,
			off uint64,
			size int,
			at func(db, generation, offset uint64, version uint16) place.Place,
		) {
			GinkgoHelper()
			f := MustSucceed(fs.Open(file, os.O_RDWR))
			b := make([]byte, size)
			MustSucceed(f.ReadAt(b, int64(off)))
			version := binary.LittleEndian.Uint16(b[8:]) + 1
			binary.LittleEndian.PutUint16(b[8:], version)
			db := binary.LittleEndian.Uint64(b[16:])
			sum := at(db, 1, off, version).Sum(b[:size-4])
			binary.LittleEndian.PutUint32(b[size-4:], sum)
			MustSucceed(f.WriteAt(b, int64(off)))
			Expect(f.Close()).To(Succeed())
		}
		// newerHead gives the first head in fs the next format version.
		newerHead := func(fs xfs.FS) {
			GinkgoHelper()
			newerHeader(fs, checkpoint.Name(1), 0, 512, place.Head)
			Expect(checkpoint.Read(fs, 1)).Error().To(MatchError(checkpoint.ErrUnknown))
		}
		// newerLog gives both headers of the first log in fs the next format version.
		newerLog := func(fs xfs.FS) {
			GinkgoHelper()
			for _, off := range []uint64{0, log.HeaderCopy} {
				newerHeader(fs, log.Name(1), off, log.HeaderSize, place.Log)
			}
			b := MustSucceed(xfs.ReadFile(fs, log.Name(1)))
			db, _ := log.HeaderDB(b)
			Expect(log.DecodeHeader(b, db, 1, 0)).Error().
				To(MatchError(log.ErrUnknown))
		}
		// writeOld writes to fs the root of the old layout that Cesium at core/v0.62.0
		// wrote with three samples at 1 second to metaIndexCh and metaDataCh, and backs
		// up their metadata.
		writeOld := func(fs xfs.FS) {
			GinkgoHelper()
			writeOldSamples(fs)
			backUpMeta(fs, backup)
		}

		It("Should list the suffix of each undo whose files the root holds, in rising "+
			"order", func(ctx SpecContext) {
			writeOld(fs)
			Expect(cesium.UndoneSuffixes(fs)).To(BeEmpty())
			first := writePointerLog(ctx, fs, rand.NewPCG(1, 2), 10)
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			second := writePointerLog(ctx, fs, rand.NewPCG(3, 4), 20)
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			suffixes := []string{
				fmt.Sprintf(".%016x.undone", min(first, second)),
				fmt.Sprintf(".%016x.undone", max(first, second)),
			}
			Expect(cesium.UndoneSuffixes(fs)).To(Equal(suffixes))
		})

		It("Should list the suffix of an undo whose files sit only in channel "+
			"directories", func(ctx SpecContext) {
			writeOld(fs)
			id := writePointerLog(ctx, fs, rand.NewPCG(1, 2), 10)
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			for _, info := range MustSucceed(fs.List("")) {
				if !info.IsDir() && strings.HasSuffix(info.Name(), ".undone") {
					Expect(fs.Remove(info.Name())).To(Succeed())
				}
			}
			Expect(cesium.UndoneSuffixes(fs)).To(Equal([]string{
				fmt.Sprintf(".%016x.undone", id),
			}))
		})

		It("Should keep the files of an undo at a failed write of a channel with "+
			"the key", func(ctx SpecContext) {
			writeOld(fs)
			writePointerLog(ctx, fs, rand.NewPCG(1, 2), 10)
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			files := undoneIn(fs)
			db := openDBOnFS(ctx, fs)
			stop := StartRun(db.Run)
			Expect(db.Delete([]cesium.ChannelKey{metaIndexCh.Key, metaDataCh.Key})).
				To(Succeed())
			Eventually(db.Keys).Should(BeEmpty())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			// A file in place of the directory of key 5 fails its write.
			Expect(MustSucceed(fs.Open("5", os.O_CREATE)).Close()).To(Succeed())
			blocked := testutil.Channel{
				Key:      5,
				IsIndex:  true,
				DataType: telem.TimestampT,
			}
			db = openDBOnFS(ctx, fs)
			stop = StartRun(db.Run)
			Expect(writeSeries(
				ctx,
				db,
				blocked.Key,
				telem.SecondTS,
				telem.NewSeriesSecondsTSV(1),
				blocked,
			)).To(MatchError(syscall.ENOTDIR))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			expectBytes(fs, files)
		})

		It("Should keep the files of an undo of a channel whose delete RestoreMeta "+
			"finishes", func(ctx SpecContext) {
			writeOld(fs)
			writePointerLog(ctx, fs, rand.NewPCG(1, 2), 10)
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			files := undoneIn(fs)
			// A delete of the old layout that has not finished.
			writeOldDeletes(fs, metaDataCh.Key)
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			expectUndone(fs, files)
			db := openDBOnFS(ctx, fs)
			frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
			Expect(frame.Len()).To(BeZero())
			Expect(db.Close(ctx)).To(Succeed())
		})

		It(
			"Should leave the key out of torn and keep the files of an earlier undo when "+
				"the sync of their directory fails at a channel delete on the pointer log",
			func(ctx SpecContext) {
				writeOld(fs)
				writePointerLog(ctx, fs, rand.NewPCG(1, 2), 10)
				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				first := undoneIn(fs)
				writePointerLog(ctx, fs, rand.NewPCG(3, 4), 20)
				dir := strconv.Itoa(int(metaDataCh.Key))
				inDir := func(file string) bool { return path.Dir(file) == dir }
				seg := MustBeOK(lo.Find(logFiles(fs), func(file string) bool {
					return inDir(file) && strings.HasSuffix(file, ".seg")
				}))
				kept := lo.Filter(lo.Keys(first), func(file string, _ int) bool {
					return inDir(file)
				})
				Expect(kept).ToNot(BeEmpty())
				errs := make(chan error, 10)
				disk := fstestutil.Intercept(fs)
				refuseSync(disk, dir, seg)
				db := openDBOnFS(
					ctx,
					disk,
					cesium.WithErrorHandler(func(err error) { errs <- err }),
				)
				stop := StartRun(db.Run)
				Expect(db.Delete([]cesium.ChannelKey{metaDataCh.Key})).To(Succeed())
				Eventually(errs).Should(Receive(SatisfyAll(
					MatchError(errSyncRefused),
					beMarked(cesium.ErrRemoveFailed),
				)))
				// Run marks a key torn on its next pass after a failed removal.
				left := ConsistOf(HaveField("Key", metaIndexCh.Key))
				Eventually(db.Keys).Should(left)
				Consistently(db.Keys).Should(left)
				// The mark of the delete stays, so the next open finishes the removal.
				Expect(entryNames(fs, dir)).To(ConsistOf(append(
					lo.Map(kept, func(file string, _ int) string {
						return path.Base(file)
					}),
					"0000000000000000.dropped",
				)))
				writeSamples(ctx, db, 30, metaIndexCh.Key, metaDataCh.Key)
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				db = openDBOnFS(ctx, fs)
				frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
				Expect(frame.Len()).To(BeEquivalentTo(3))
				Expect(db.Close(ctx)).To(Succeed())
				expectBytes(fs, first)
			},
		)

		DescribeTable(
			"Should finish at the next restore after a rename or a removal fails",
			func(ctx SpecContext, prepare func(ctx SpecContext, fs xfs.FS)) {
				writeOld(fs)
				prepare(ctx, fs)
				// The backup does not know this channel, so a restore moves it.
				writeOldChannels(fs, metaAddedCh)
				// The delete of this one has not finished, so a restore removes it.
				deleted := testutil.Channel{
					Key:      4,
					IsIndex:  true,
					DataType: telem.TimestampT,
				}
				writeOldChannels(fs, deleted)
				writeOldDeletes(fs, deleted.Key)
				// restore copies fs and fails the call at of a restore there, or none
				// when at is 0. It returns the copy.
				restore := func(at int) (xfs.FS, error) {
					GinkgoHelper()
					image := xfs.NewMem()
					Expect(xfs.CopyDir(fs, image, "")).To(Succeed())
					disk := fstestutil.Intercept(image)
					var calls int
					disk.Add(
						fstestutil.On(fstestutil.OpRename, fstestutil.OpRemove),
						func(_ *fstestutil.Call, next func() error) error {
							if calls++; calls == at {
								return syscall.EACCES
							}
							return next()
						},
					)
					return image, cesium.RestoreMeta(disk, backup, "orphans")
				}
				want := filesOf(MustSucceed(restore(0)))
				Expect(want).To(HaveKey(HavePrefix("orphans/3/")))
				for at := 1; ; at++ {
					image, err := restore(at)
					if err == nil {
						Expect(at).To(BeNumerically(">", 3))
						return
					}
					Expect(err).To(MatchError(syscall.EACCES))
					Expect(cesium.RestoreMeta(image, backup, "orphans")).To(Succeed())
					Expect(filesOf(image)).To(Equal(want), "call %d", at)
				}
			},
			Entry("of a database converted to the pointer log", func(
				ctx SpecContext,
				fs xfs.FS,
			) {
				writePointerLog(ctx, fs, rand.NewPCG(1, 2), 10)
			}),
			Entry("of the old layout", func(SpecContext, xfs.FS) {}),
		)

		DescribeTable("Should rename again with the same identity at the next restore "+
			"after a crash in the middle of the renames", func(
			ctx SpecContext,
			damage func(ctx SpecContext, fs xfs.FS),
			identity uint64,
		) {
			base := MustSucceed(fault.New(fault.Config{}))
			data := MustSucceed(base.Sub("db"))
			writeOld(data)
			writePointerLog(ctx, data, rand.NewPCG(1, 2), 10)
			damage(ctx, data)
			files := logFiles(data)
			Expect(files).To(ContainElements(
				Equal("0000000000000001.head"),
				Equal("0000000000000001.log"),
				MatchRegexp(`^2/[0-9a-f]{16}\.seg$`),
			))
			// Each file keeps its bytes, and only those of the pointer log layout take
			// the suffix.
			want := lo.MapKeys(filesOf(data), func(_ []byte, file string) string {
				if slices.Contains(files, file) {
					return fmt.Sprintf("%s.%016x.undone", file, identity)
				}
				return file
			})
			base.Writeback()
			// Fail the first sync, then the second, and so on, until RestoreMeta
			// succeeds. A crash at each failure keeps each rename since the last
			// sync or not, and the next restore renames what is left.
			for at := uint64(1); ; at++ {
				disk := MustSucceed(base.Crash(fault.CrashConfig{}))
				Expect(disk.Arm(fault.Config{SyncErrorAt: at})).To(Succeed())
				err := cesium.RestoreMeta(
					MustSucceed(disk.Sub("db")),
					backup,
					"orphans",
				)
				for key := range uint64(4) {
					image := MustSucceed(MustSucceed(disk.Crash(fault.CrashConfig{
						RunKey:            key + 1,
						EntrySurvivalRate: 0.5,
					})).Sub("db"))
					Expect(cesium.RestoreMeta(image, backup, "orphans")).To(Succeed())
					expectUndone(image, want)
					expectOldSamples(ctx, image)
				}
				if err == nil {
					return
				}
				Expect(err).To(MatchError(syscall.EIO))
			}
		},
			Entry(
				"when every head passes",
				func(SpecContext, xfs.FS) {},
				rand.NewPCG(1, 2).Uint64(),
			),
			Entry("when only an older head passes", func(_ SpecContext, fs xfs.FS) {
				Expect(xfs.WriteFile(fs, "0000000000000002.head", make([]byte, 4096))).
					To(Succeed())
			}, rand.NewPCG(1, 2).Uint64()),
			Entry("when no head passes", func(_ SpecContext, fs xfs.FS) {
				head := MustSucceed(fs.Open("0000000000000001.head", os.O_RDWR))
				MustSucceed(head.WriteAt(make([]byte, 64), 0))
				Expect(head.Close()).To(Succeed())
			}, rand.NewPCG(1, 2).Uint64()),
			Entry(
				"when a newer version added other kinds of files",
				func(_ SpecContext, fs xfs.FS) { addNewerFiles(fs) },
				rand.NewPCG(1, 2).Uint64(),
			),
			Entry("when other files are set aside already", func(
				_ SpecContext,
				fs xfs.FS,
			) {
				for _, file := range []string{
					"0000000000000007.log.damaged",
					"0000000000000007.log.unrecovered",
					"000000000000000g.part",
					"0000000000000007.part.0000000000000005.undone",
					"2/0000000000000007.seg.0000000000000005.undone",
				} {
					Expect(xfs.WriteFile(fs, file, []byte(file))).To(Succeed())
				}
			}, rand.NewPCG(1, 2).Uint64()),
			Entry(
				"when no head or log header passes",
				func(_ SpecContext, fs xfs.FS) { tear(fs) },
				uint64(0),
			),
			Entry(
				"when the head has a format that only a newer version reads",
				func(_ SpecContext, fs xfs.FS) { newerHead(fs) },
				rand.NewPCG(1, 2).Uint64(),
			),
			Entry(
				"when the head and the log have formats that only a newer version reads",
				func(_ SpecContext, fs xfs.FS) {
					addNewerFiles(fs)
					newerHead(fs)
					newerLog(fs)
				},
				uint64(0),
			),
			Entry(
				"when an earlier undo of formats that only a newer version reads has the "+
					"names of identity 0",
				func(ctx SpecContext, fs xfs.FS) {
					newerHead(fs)
					newerLog(fs)
					Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
					writePointerLog(ctx, fs, rand.NewPCG(3, 4), 20)
					newerHead(fs)
					newerLog(fs)
				},
				uint64(1),
			),
			Entry(
				"when an earlier undo has the names of identity 0",
				func(ctx SpecContext, fs xfs.FS) {
					tear(fs)
					Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
					writePointerLog(ctx, fs, rand.NewPCG(3, 4), 20)
					tear(fs)
				},
				uint64(1),
			),
			Entry(
				"when an earlier undo has the names of identity 0 for the channel files "+
					"only",
				func(ctx SpecContext, fs xfs.FS) {
					tear(fs)
					Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
					for _, info := range MustSucceed(fs.List("")) {
						if strings.HasSuffix(info.Name(), ".undone") {
							Expect(fs.Remove(info.Name())).To(Succeed())
						}
					}
					writePointerLog(ctx, fs, rand.NewPCG(3, 4), 20)
					tear(fs)
				},
				uint64(1),
			),
			Entry(
				"when an earlier undo of the same identity holds files of the root only",
				func(ctx SpecContext, fs xfs.FS) {
					Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
					for file := range undoneIn(fs) {
						if path.Dir(file) != "." {
							Expect(fs.Remove(file)).To(Succeed())
						}
					}
					writePointerLog(ctx, fs, rand.NewPCG(1, 2), 20)
				},
				rand.NewPCG(1, 2).Uint64()+1,
			),
			Entry(
				"when an earlier undo of the same identity has every name but that of "+
					"the head",
				func(ctx SpecContext, fs xfs.FS) {
					Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
					Expect(fs.Remove(fmt.Sprintf(
						"0000000000000001.head.%016x.undone",
						rand.NewPCG(1, 2).Uint64(),
					))).To(Succeed())
					writePointerLog(ctx, fs, rand.NewPCG(1, 2), 20)
				},
				rand.NewPCG(1, 2).Uint64()+1,
			),
			Entry(
				"when an earlier undo with a higher identity has its names",
				func(ctx SpecContext, fs xfs.FS) {
					Expect(rand.NewPCG(5, 6).Uint64()).
						To(BeNumerically("<", rand.NewPCG(1, 2).Uint64()))
					Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
					writePointerLog(ctx, fs, rand.NewPCG(5, 6), 20)
				},
				rand.NewPCG(5, 6).Uint64(),
			),
			Entry(
				"when an earlier undo with a higher identity has its names, and no head "+
					"or log header passes",
				func(ctx SpecContext, fs xfs.FS) {
					Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
					writePointerLog(ctx, fs, rand.NewPCG(3, 4), 20)
					tear(fs)
				},
				uint64(0),
			),
		)
	})

	Describe("HoldsChannels", func() {
		It("Should tell whether the old layout has a channel", func() {
			Expect(cesium.HoldsChannels(fs)).To(BeFalse())
			writeOldChannels(fs, metaIndexCh)
			Expect(cesium.HoldsChannels(fs)).To(BeTrue())
		})

		It("Should tell whether the pointer log layout has a channel", func(
			ctx SpecContext,
		) {
			db := openDBOnFS(ctx, fs)
			Expect(db.Close(ctx)).To(Succeed())
			Expect(cesium.HoldsChannels(fs)).To(BeFalse())
			db = openDBOnFS(ctx, fs)
			stop := StartRun(db.Run)
			writeSamples(ctx, db, 1, metaIndexCh.Key)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			Expect(cesium.HoldsChannels(fs)).To(BeTrue())
		})

		It("Should not take another directory for a channel", func() {
			MustSucceed(fs.Sub("lost+found"))
			MustSucceed(fs.Sub("4-DELETE-123"))
			Expect(cesium.HoldsChannels(fs)).To(BeFalse())
		})
	})

	Describe("ClearDeletes", func() {
		It("Should clear each delete that has not finished, so the next open keeps "+
			"its channel", func(ctx SpecContext) {
			writeOldSamples(fs)
			writeOldDeletes(fs, metaIndexCh.Key, metaDataCh.Key)
			Expect(cesium.ClearDeletes(fs)).To(Succeed())
			db := openDBOnFS(ctx, fs)
			frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaIndexCh.Key))
			Expect(frame.Len()).To(BeEquivalentTo(3))
			Expect(db.Close(ctx)).To(Succeed())
		})

		It("Should write no file in a database with no deletes", func() {
			Expect(cesium.ClearDeletes(fs)).To(Succeed())
			Expect(fs.Exists("delete-intents")).To(BeFalse())
		})
	})
})

// takeOldMeta removes each meta.json of the old layout from fs and sets the old data
// files of its directory aside, since Open skips a directory with old data files and no
// meta.json. It returns a function that puts the old data files back.
func takeOldMeta(fs xfs.FS) func() {
	GinkgoHelper()
	aside := map[string][]byte{}
	for _, file := range MustSucceed(cesium.MetaFiles(fs)) {
		Expect(fs.Remove(file)).To(Succeed())
		dir := path.Dir(file)
		for _, name := range entryNames(fs, dir) {
			if !strings.HasSuffix(name, ".domain") {
				continue
			}
			old := path.Join(dir, name)
			aside[old] = MustSucceed(xfs.ReadFile(fs, old))
			Expect(fs.Remove(old)).To(Succeed())
		}
	}
	return func() {
		GinkgoHelper()
		for old, b := range aside {
			Expect(xfs.WriteFile(fs, old, b)).To(Succeed())
		}
	}
}
