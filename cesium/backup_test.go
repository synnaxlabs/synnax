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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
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
	Expect(cesium.HoldsHead(fs)).To(BeFalse())
	for _, file := range MustSucceed(cesium.MetaFiles(fs)) {
		MustSucceed(backup.Sub(path.Dir(file)))
		Expect(xfs.CopyFile(fs, backup, file)).To(Succeed())
	}
}

var _ = Describe("Meta backup", func() {
	var fs, backup xfs.FS
	BeforeEach(func() {
		DeferCleanup(func() { fs, backup = nil, nil })
	})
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
				db := openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				writeSamples(ctx, db, 1, metaIndexCh.Key, metaDataCh.Key)
				Expect(db.Close(ctx)).To(Succeed())
				Expect(entryNames(fs, "2")).To(ContainElement(Not(Equal("meta.json"))))

				Expect(cesium.MetaFiles(fs)).To(ConsistOf("1/meta.json", "2/meta.json"))
			},
		)

		It(
			"Should skip deleted channels and entries that are not channels",
			func(ctx SpecContext) {
				db := openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaIndexCh)).To(Succeed())
				Expect(db.Close(ctx)).To(Succeed())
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
				db := openDBOnFS(ctx, fs, cesium.WithPointerLog())
				stop := StartRun(db.Run)
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				writeSamples(ctx, db, 1, metaIndexCh.Key, metaDataCh.Key)
				stop()
				Expect(db.Close(ctx)).To(Succeed())

				Expect(cesium.MetaFiles(fs)).To(BeEmpty())
			},
		)

		It(
			"Should return the metadata files that a conversion keeps",
			func(ctx SpecContext) {
				old := openDBOnFS(ctx, fs)
				Expect(old.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				writeSamples(ctx, old, 1, metaIndexCh.Key, metaDataCh.Key)
				Expect(old.Close(ctx)).To(Succeed())
				db := openDBOnFS(ctx, fs, cesium.WithPointerLog())
				Expect(db.Close(ctx)).To(Succeed())
				Expect(cesium.MetaFiles(fs)).To(ConsistOf("1/meta.json", "2/meta.json"))
			},
		)
	})

	Describe("HoldsHead", func() {
		It("Should report no head for an empty root", func() {
			Expect(cesium.HoldsHead(fs)).To(BeFalse())
		})

		It("Should report no head for the old layout", func(ctx SpecContext) {
			db := openDBOnFS(ctx, fs)
			Expect(db.CreateChannel(ctx, metaIndexCh)).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(cesium.HoldsHead(fs)).To(BeFalse())
		})

		It(
			"Should report the head of a conversion, and no head once an undo moves "+
				"the pointer log aside",
			func(ctx SpecContext) {
				old := openDBOnFS(ctx, fs)
				Expect(old.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				Expect(old.Close(ctx)).To(Succeed())
				db := openDBOnFS(ctx, fs, cesium.WithPointerLog())
				Expect(db.Close(ctx)).To(Succeed())
				Expect(cesium.HoldsHead(fs)).To(BeTrue())
				MustSucceed(cesium.UndoPointerLog(fs))
				Expect(cesium.HoldsHead(fs)).To(BeFalse())
			},
		)

		It("Should report an incomplete head", func() {
			Expect(
				MustSucceed(fs.Open("0000000000000001.head", os.O_CREATE)).Close(),
			).To(Succeed())
			Expect(cesium.HoldsHead(fs)).To(BeTrue())
		})
	})

	Describe("RestoreMeta", func() {
		It(
			"Should put back the metadata and move channels the backup does not know",
			func(ctx SpecContext) {
				db := openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				writeSamples(ctx, db, 1, metaIndexCh.Key, metaDataCh.Key)
				Expect(db.Close(ctx)).To(Succeed())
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
				Expect(db.Close(ctx)).To(Succeed())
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
				Expect(db.Close(ctx)).To(Succeed())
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
				Expect(db.Close(ctx)).To(Succeed())
				backUpMeta(fs, backup)

				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				db = openDBOnFS(ctx, fs)
				frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
				Expect(frame.Len()).To(BeEquivalentTo(3))
				Expect(db.Close(ctx)).To(Succeed())
			},
		)

		It(
			"Should give back a channel whose delete has not finished with no data and "+
				"no delete",
			func(ctx SpecContext) {
				db := openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaIndexCh)).To(Succeed())
				writeSamples(ctx, db, 1, metaIndexCh.Key)
				Expect(db.Close(ctx)).To(Succeed())
				backUpMeta(fs, backup)
				db = openDBOnFS(ctx, fs)
				i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: []cesium.ChannelKey{metaIndexCh.Key},
				}))
				Expect(db.Delete([]cesium.ChannelKey{metaIndexCh.Key})).To(Succeed())
				Expect(db.Close(ctx)).To(MatchError(cesium.ErrOpen))
				Expect(i.Close()).To(Succeed())
				Expect(db.Close(ctx)).To(Succeed())

				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				Expect(MustSucceed(fs.Stat("delete-intents")).Size()).To(BeZero())
				for range 2 {
					db = openDBOnFS(ctx, fs)
					MustSucceed(db.RetrieveChannel(ctx, metaIndexCh.Key))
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
				db := openDBOnFS(ctx, data)
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				Expect(db.Close(ctx)).To(Succeed())
				backUpMeta(data, backup)
				db = openDBOnFS(ctx, data)
				Expect(db.CreateChannel(ctx, metaAddedCh)).To(Succeed())
				Expect(db.Delete([]cesium.ChannelKey{metaDataCh.Key})).To(Succeed())
				Expect(db.Close(ctx)).To(Succeed())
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
			Expect(db.Close(ctx)).To(Succeed())
			backUpMeta(data, backup)
			db = openDBOnFS(ctx, data)
			Expect(db.CreateChannel(ctx, metaAddedCh)).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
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
		var (
			rootFile    = regexp.MustCompile(`^[0-9a-f]{16}\.[a-z]+$`)
			channelFile = regexp.MustCompile(`^(channel|[0-9a-f]{16}\.[a-z]+)$`)
			// id is the identity of the database that the last convert made.
			id uint64
		)
		BeforeEach(func() { id = 0 })
		// logFiles returns the paths of the files of the pointer log layout in fs.
		logFiles := func(fs xfs.FS) []string {
			GinkgoHelper()
			var files []string
			for _, info := range MustSucceed(fs.List("")) {
				name := info.Name()
				if !info.IsDir() {
					if rootFile.MatchString(name) {
						files = append(files, name)
					}
					continue
				}
				if _, err := strconv.Atoi(name); err != nil {
					continue
				}
				for _, file := range entryNames(fs, name) {
					if channelFile.MatchString(file) {
						files = append(files, path.Join(name, file))
					}
				}
			}
			return files
		}
		// convert takes the metadata of the old layout out of fs and writes three
		// samples at start seconds to metaIndexCh and metaDataCh on the pointer log,
		// with the identity that src draws, which it keeps in id. It returns the files
		// of the pointer log layout in fs.
		convert := func(
			ctx context.Context,
			fs xfs.FS,
			src rand.Source,
			start telem.TimeStamp,
		) []string {
			GinkgoHelper()
			putBack := takeOldMeta(fs)
			db := openDBOnFS(ctx, fs, cesium.WithPointerLog(), cesium.WithRandom(src))
			id = db.Identity().DB
			stop := StartRun(db.Run)
			Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
			writeSamples(ctx, db, start, metaIndexCh.Key, metaDataCh.Key)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			putBack()
			return logFiles(fs)
		}
		// undone returns the names that an undo gives files of the database whose
		// identity src draws.
		undone := func(files []string, src rand.Source) []string {
			suffix := fmt.Sprintf(".%016x.undone", src.Uint64())
			return lo.Map(
				files,
				func(file string, _ int) string { return file + suffix },
			)
		}
		// expectOld opens fs on the old layout and reads the three samples of
		// metaDataCh that it wrote before the conversion.
		expectOld := func(ctx context.Context, fs xfs.FS) {
			GinkgoHelper()
			db := openDBOnFS(ctx, fs)
			frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
			Expect(frame.Len()).To(BeEquivalentTo(3))
			Expect(db.Close(ctx)).To(Succeed())
		}
		// expectUndone expects no file of the pointer log layout in fs, and each file
		// of want.
		expectUndone := func(fs xfs.FS, want []string) {
			GinkgoHelper()
			Expect(logFiles(fs)).To(BeEmpty())
			for _, file := range want {
				Expect(fs.Exists(file)).To(BeTrue(), file)
			}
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
			root := MustSucceed(
				xfs.Default.Sub("testutil/oldlayout/testdata/v0.62.0/three-samples"),
			)
			Expect(oldlayout.Write(fs, MustSucceed(oldlayout.Read(root))...)).
				To(Succeed())
			backUpMeta(fs, backup)
		}

		It("Should rename each file of the pointer log layout with the identity of "+
			"its database, so the old layout opens the database again", func(
			ctx SpecContext,
		) {
			writeOld(fs)
			files := convert(ctx, fs, rand.NewPCG(1, 2), 10)
			Expect(files).To(ContainElements(
				"0000000000000001.head",
				"0000000000000001.log",
				"1/channel",
				"2/channel",
			))
			Expect(files).To(ContainElement(MatchRegexp(`^2/[0-9a-f]{16}\.seg$`)))

			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			expectUndone(fs, undone(files, rand.NewPCG(1, 2)))
			expectOld(ctx, fs)
		})

		It(
			"Should rename each kind of file that only a newer version writes, and keep "+
				"each file that is set aside already",
			func(ctx SpecContext) {
				writeOld(fs)
				convert(ctx, fs, rand.NewPCG(1, 2), 10)
				addNewerFiles(fs)
				files := logFiles(fs)
				Expect(files).To(ContainElements(
					"0000000000000001.part",
					"00000000000000ff.part",
					"0000000000000001.other",
					"2/0000000000000001.other",
				))
				aside := []string{
					"0000000000000007.log.damaged",
					"0000000000000007.log.unrecovered",
					"000000000000000g.part",
					"0000000000000007.part.0000000000000005.undone",
					"2/0000000000000007.seg.0000000000000005.undone",
				}
				for _, file := range aside {
					Expect(xfs.WriteFile(fs, file, []byte(file))).To(Succeed())
				}

				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				expectUndone(fs, undone(files, rand.NewPCG(1, 2)))
				for _, file := range aside {
					Expect(xfs.ReadFile(fs, file)).To(BeEquivalentTo(file))
				}
				expectOld(ctx, fs)
			},
		)

		It("Should take the identity from a log header when no head passes", func(
			ctx SpecContext,
		) {
			writeOld(fs)
			files := convert(ctx, fs, rand.NewPCG(1, 2), 10)
			head := MustSucceed(fs.Open("0000000000000001.head", os.O_RDWR))
			MustSucceed(head.WriteAt(make([]byte, 64), 0))
			Expect(head.Close()).To(Succeed())

			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			expectUndone(fs, undone(files, rand.NewPCG(1, 2)))
			expectOld(ctx, fs)
		})

		It("Should rename with identity 0 when no head or log header passes", func(
			ctx SpecContext,
		) {
			writeOld(fs)
			files := convert(ctx, fs, rand.NewPCG(1, 2), 10)
			tear(fs)

			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			expectUndone(fs, lo.Map(files, func(file string, _ int) string {
				return file + ".0000000000000000.undone"
			}))
			expectOld(ctx, fs)
		})

		It("Should keep the files of an earlier undo", func(ctx SpecContext) {
			writeOld(fs)
			first := undone(convert(ctx, fs, rand.NewPCG(1, 2), 10), rand.NewPCG(1, 2))
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			kept := lo.Map(first, func(file string, _ int) []byte {
				return MustSucceed(xfs.ReadFile(fs, file))
			})

			second := convert(ctx, fs, rand.NewPCG(3, 4), 20)
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			expectUndone(fs, undone(second, rand.NewPCG(3, 4)))
			for i, file := range first {
				Expect(xfs.ReadFile(fs, file)).To(Equal(kept[i]), file)
			}
			expectOld(ctx, fs)
		})

		It("Should list the suffix of each undo whose files the root holds, in rising "+
			"order", func(ctx SpecContext) {
			writeOld(fs)
			Expect(cesium.UndoneSuffixes(fs)).To(BeEmpty())
			convert(ctx, fs, rand.NewPCG(1, 2), 10)
			first := id
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			convert(ctx, fs, rand.NewPCG(3, 4), 20)
			second := id
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			suffixes := []string{
				fmt.Sprintf(".%016x.undone", min(first, second)),
				fmt.Sprintf(".%016x.undone", max(first, second)),
			}
			Expect(cesium.UndoneSuffixes(fs)).To(Equal(suffixes))
		})

		It(
			"Should keep the files of an undo at a channel delete on the old "+
				"layout, and create the channel again",
			func(ctx SpecContext) {
				writeOld(fs)
				files := undone(
					convert(ctx, fs, rand.NewPCG(1, 2), 10),
					rand.NewPCG(1, 2),
				)
				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				var (
					mu       sync.Mutex
					reported []error
				)
				// open opens fs on the old layout, and adds each error it reports to
				// reported.
				open := func() *cesium.DB {
					GinkgoHelper()
					return openDBOnFS(ctx, fs, cesium.WithErrorHandler(func(err error) {
						mu.Lock()
						defer mu.Unlock()
						reported = append(reported, err)
					}))
				}
				keys := []cesium.ChannelKey{metaIndexCh.Key, metaDataCh.Key}
				// drop deletes the two channels, waits until each directory holds only
				// its undone files, and closes db.
				drop := func(db *cesium.DB) {
					GinkgoHelper()
					Expect(db.Delete(keys)).To(Succeed())
					for _, key := range keys {
						dir := channelKeyToPath(key)
						var want []string
						for _, file := range files {
							if path.Dir(file) == dir {
								want = append(want, path.Base(file))
							}
						}
						Expect(want).ToNot(BeEmpty())
						Eventually(func() []string { return entryNames(fs, dir) }).
							Should(ConsistOf(want))
					}
					Expect(db.Close(ctx)).To(Succeed())
				}
				drop(open())
				db := open()
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				writeSamples(ctx, db, 1, keys...)
				frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
				Expect(frame.Len()).To(BeEquivalentTo(3))
				drop(db)
				mu.Lock()
				defer mu.Unlock()
				Expect(reported).To(BeEmpty())
			},
		)

		It("Should keep the files of an undo at a failed create of a channel with "+
			"the key", func(ctx SpecContext) {
			writeOld(fs)
			files := undone(convert(ctx, fs, rand.NewPCG(1, 2), 10), rand.NewPCG(1, 2))
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			db := openDBOnFS(ctx, fs)
			Expect(db.Delete([]cesium.ChannelKey{metaIndexCh.Key, metaDataCh.Key})).
				To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			// A file in place of the directory of key 5 fails its create.
			Expect(MustSucceed(fs.Open("5", os.O_CREATE)).Close()).To(Succeed())
			blocked := cesium.Channel{Key: 5, IsIndex: true, DataType: telem.TimestampT}
			db = openDBOnFS(ctx, fs)
			Expect(db.CreateChannel(ctx, blocked, metaIndexCh, metaDataCh)).
				To(MatchError(syscall.ENOTDIR))
			Expect(db.Close(ctx)).To(Succeed())
			expectUndone(fs, files)
		})

		It("Should keep the files of an undo of a channel whose delete RestoreMeta "+
			"finishes", func(ctx SpecContext) {
			writeOld(fs)
			files := undone(convert(ctx, fs, rand.NewPCG(1, 2), 10), rand.NewPCG(1, 2))
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			db := openDBOnFS(ctx, fs)
			i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{metaDataCh.Key},
			}))
			Expect(db.Delete([]cesium.ChannelKey{metaDataCh.Key})).To(Succeed())
			Expect(db.Close(ctx)).To(MatchError(cesium.ErrOpen))
			Expect(i.Close()).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			expectUndone(fs, files)
			db = openDBOnFS(ctx, fs)
			frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
			Expect(frame.Len()).To(BeZero())
			Expect(db.Close(ctx)).To(Succeed())
		})

		It("Should take the next identity up when the files of an earlier undo have "+
			"the names of its identity", func(ctx SpecContext) {
			writeOld(fs)
			first := convert(ctx, fs, rand.NewPCG(1, 2), 10)
			tear(fs)
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			first = lo.Map(first, func(file string, _ int) string {
				return file + ".0000000000000000.undone"
			})
			kept := lo.Map(first, func(file string, _ int) []byte {
				return MustSucceed(xfs.ReadFile(fs, file))
			})

			second := convert(ctx, fs, rand.NewPCG(3, 4), 20)
			tear(fs)
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			expectUndone(fs, lo.Map(second, func(file string, _ int) string {
				return file + ".0000000000000001.undone"
			}))
			for i, file := range first {
				Expect(xfs.ReadFile(fs, file)).To(Equal(kept[i]), file)
			}
			expectOld(ctx, fs)
		})

		It(
			"Should keep the files of an earlier undo at a channel delete on the pointer "+
				"log, and create the channel again",
			func(ctx SpecContext) {
				writeOld(fs)
				first := undone(
					convert(ctx, fs, rand.NewPCG(1, 2), 10),
					rand.NewPCG(1, 2),
				)
				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				kept := lo.Map(first, func(file string, _ int) []byte {
					return MustSucceed(xfs.ReadFile(fs, file))
				})
				// expectKept expects each file of the first undo to hold its bytes.
				expectKept := func() {
					GinkgoHelper()
					for i, file := range first {
						Expect(xfs.ReadFile(fs, file)).To(Equal(kept[i]), file)
					}
				}
				convert(ctx, fs, rand.NewPCG(3, 4), 20)
				var (
					mu       sync.Mutex
					reported []error
				)
				// open opens fs on the pointer log, and adds each error it reports to
				// reported.
				open := func() *cesium.DB {
					GinkgoHelper()
					return openDBOnFS(
						ctx,
						fs,
						cesium.WithPointerLog(),
						cesium.WithErrorHandler(func(err error) {
							mu.Lock()
							defer mu.Unlock()
							reported = append(reported, err)
						}),
					)
				}
				// channelFiles returns the files of the pointer log layout in the
				// channel directories of fs.
				channelFiles := func() []string {
					return lo.Filter(logFiles(fs), func(file string, _ int) bool {
						return !rootFile.MatchString(file)
					})
				}
				keys := []cesium.ChannelKey{metaIndexCh.Key, metaDataCh.Key}
				db := open()
				stop := StartRun(db.Run)
				Expect(db.Delete(keys)).To(Succeed())
				Eventually(channelFiles).Should(BeEmpty())
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				expectKept()

				db = open()
				Expect(db.Keys()).To(BeEmpty())
				stop = StartRun(db.Run)
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				writeSamples(ctx, db, 30, keys...)
				frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
				Expect(frame.Len()).To(BeEquivalentTo(3))
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				expectKept()
				mu.Lock()
				defer mu.Unlock()
				Expect(reported).To(BeEmpty())
			},
		)

		It(
			"Should leave the key out of torn and keep the files of an earlier undo when "+
				"the sync of their directory fails at a channel delete on the pointer log",
			func(ctx SpecContext) {
				writeOld(fs)
				first := undone(
					convert(ctx, fs, rand.NewPCG(1, 2), 10),
					rand.NewPCG(1, 2),
				)
				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				convert(ctx, fs, rand.NewPCG(3, 4), 20)
				dir := strconv.Itoa(int(metaDataCh.Key))
				inDir := func(file string) bool { return path.Dir(file) == dir }
				seg := MustBeOk(lo.Find(logFiles(fs), func(file string) bool {
					return inDir(file) && strings.HasSuffix(file, ".seg")
				}))
				kept := lo.Filter(first, func(file string, _ int) bool {
					return inDir(file)
				})
				Expect(kept).ToNot(BeEmpty())
				errs := make(chan error, 10)
				db := openDBOnFS(
					ctx,
					syncRefuseFS{
						FS:      fs,
						target:  seg,
						synced:  dir,
						removed: &atomic.Bool{},
					},
					cesium.WithPointerLog(),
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
				Expect(entryNames(fs, dir)).To(ConsistOf(lo.Map(
					kept,
					func(file string, _ int) string { return path.Base(file) },
				)))
				Expect(db.CreateChannel(ctx, metaDataCh)).To(Succeed())
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			},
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
			convert(ctx, data, rand.NewPCG(1, 2), 10)
			damage(ctx, data)
			want := lo.Map(logFiles(data), func(file string, _ int) string {
				return fmt.Sprintf("%s.%016x.undone", file, identity)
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
					expectOld(ctx, image)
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
					convert(ctx, fs, rand.NewPCG(3, 4), 20)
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
					convert(ctx, fs, rand.NewPCG(3, 4), 20)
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
					convert(ctx, fs, rand.NewPCG(3, 4), 20)
					tear(fs)
				},
				uint64(1),
			),
			Entry(
				"when an earlier undo of the same identity has every name but that of "+
					"the head",
				func(ctx SpecContext, fs xfs.FS) {
					Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
					head := undone([]string{"0000000000000001.head"}, rand.NewPCG(1, 2))
					Expect(fs.Remove(head[0])).To(Succeed())
					convert(ctx, fs, rand.NewPCG(1, 2), 20)
				},
				rand.NewPCG(1, 2).Uint64()+1,
			),
			Entry(
				"when an earlier undo with a higher identity has its names",
				func(ctx SpecContext, fs xfs.FS) {
					Expect(rand.NewPCG(5, 6).Uint64()).
						To(BeNumerically("<", rand.NewPCG(1, 2).Uint64()))
					Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
					convert(ctx, fs, rand.NewPCG(5, 6), 20)
				},
				rand.NewPCG(5, 6).Uint64(),
			),
			Entry(
				"when an earlier undo with a higher identity has its names, and no head "+
					"or log header passes",
				func(ctx SpecContext, fs xfs.FS) {
					Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
					convert(ctx, fs, rand.NewPCG(3, 4), 20)
					tear(fs)
				},
				uint64(0),
			),
		)
	})

	Describe("HoldsChannels", func() {
		DescribeTable("Should tell whether the database has a channel",
			func(ctx SpecContext, opts ...cesium.Option) {
				db := openDBOnFS(ctx, fs, opts...)
				Expect(db.Close(ctx)).To(Succeed())
				Expect(cesium.HoldsChannels(fs)).To(BeFalse())
				db = openDBOnFS(ctx, fs, opts...)
				Expect(db.CreateChannel(ctx, metaIndexCh)).To(Succeed())
				Expect(db.Close(ctx)).To(Succeed())
				Expect(cesium.HoldsChannels(fs)).To(BeTrue())
			},
			Entry("in the old layout"),
			Entry("in the pointer log layout", cesium.WithPointerLog()),
		)

		It("Should not take another directory for a channel", func() {
			MustSucceed(fs.Sub("lost+found"))
			MustSucceed(fs.Sub("4-DELETE-123"))
			Expect(cesium.HoldsChannels(fs)).To(BeFalse())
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
			Expect(db.Close(ctx)).To(MatchError(cesium.ErrOpen))
			Expect(i.Close()).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(cesium.ClearDeletes(fs)).To(Succeed())
			db = openDBOnFS(ctx, fs)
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
