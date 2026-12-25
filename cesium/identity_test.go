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
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// layoutFile matches the path of each file of the pointer log layout.
var layoutFile = regexp.MustCompile(
	`^([0-9a-f]{16}\.(head|log|part)|\d+/(channel|[0-9a-f]{16}\.(seg|chk)))$`,
)

// layoutFiles returns the paths of the files of the pointer log layout in fs, sorted.
func layoutFiles(fs xfs.FS) []string {
	GinkgoHelper()
	var files []string
	for name := range filesOf(fs) {
		if layoutFile.MatchString(name) {
			files = append(files, name)
		}
	}
	slices.Sort(files)
	return files
}

// unsteadyFS gives a file whose reads at the path name never agree: each read of it
// flips its bytes by another mask.
type unsteadyFS struct {
	xfs.FS
	name string
}

func (f unsteadyFS) Sub(dir string) (xfs.FS, error) {
	sub, err := f.FS.Sub(dir)
	if err != nil {
		return nil, err
	}
	name, ok := strings.CutPrefix(f.name, path.Clean(dir)+"/")
	if path.Clean(dir) == "." {
		name, ok = f.name, true
	}
	if !ok {
		return sub, nil
	}
	return unsteadyFS{FS: sub, name: name}, nil
}

func (f unsteadyFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != f.name {
		return file, err
	}
	return &unsteadyFile{File: file}, nil
}

type unsteadyFile struct {
	xfs.File
	reads byte
}

func (f *unsteadyFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	f.reads++
	for i := range p[:n] {
		p[i] ^= f.reads
	}
	return n, err
}

// errOnce is the error of onceFS.
var errOnce = errors.New("stopped after one remove")

// onceFS removes one file, and fails each remove after it.
type onceFS struct {
	xfs.FS
	removed bool
}

func (f *onceFS) Remove(name string) error {
	if f.removed {
		return errOnce
	}
	f.removed = true
	return f.FS.Remove(name)
}

// errUnreadable is the error of unreadableFS.
var errUnreadable = errors.New("input/output error")

// unreadableFS fails each open of the file name.
type unreadableFS struct {
	xfs.FS
	name string
}

func (f unreadableFS) Open(name string, flag int) (xfs.File, error) {
	if name == f.name {
		return nil, errUnreadable
	}
	return f.FS.Open(name, flag)
}

var _ = Describe("Database identity", func() {
	It("Should report the conversion of the old layout at the first open only, with "+
		"an identity that a reopen keeps", func(ctx SpecContext) {
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, oldRootOf("one-writer")...)).To(Succeed())
		db, closeDB := openConverted(ctx, disk)
		id := db.Identity()
		Expect(id.DB).ToNot(BeZero())
		Expect(id.Converted).To(BeTrue())
		Expect(id.Unread).To(BeEmpty())
		closeDB()

		db, closeDB = openConverted(ctx, disk, cesium.WithIdentity(id.DB))
		Expect(db.Identity()).To(Equal(cesium.Identity{DB: id.DB}))
		closeDB()
		Expect(slices.Collect(maps.Keys(filesOf(disk)))).
			ToNot(ContainElement(HaveSuffix(".undone")))
	})

	It("Should give a new database on the pointer log an identity and report no "+
		"conversion", func(ctx SpecContext) {
		disk := xfs.NewMem()
		db, closeDB := openConverted(ctx, disk)
		id := db.Identity()
		Expect(id.DB).ToNot(BeZero())
		Expect(id.Converted).To(BeFalse())
		closeDB()

		db, closeDB = openConverted(ctx, disk, cesium.WithIdentity(id.DB))
		Expect(db.Identity()).To(Equal(cesium.Identity{DB: id.DB}))
		closeDB()
	})

	DescribeTable("Should refuse with ErrIdentity a caller that holds another "+
		"identity, store nothing, and change no file", func(
		ctx SpecContext,
		heldFor func(id uint64) uint64,
	) {
		disk := xfs.NewMem()
		db, closeDB := openConverted(ctx, disk)
		id := db.Identity().DB
		closeDB()
		files := filesOf(disk)
		Expect(cesium.Open(
			ctx,
			"",
			cesium.WithFS(disk),
			cesium.WithIdentity(heldFor(id)),
			cesium.WithIdentityStore(func(uint64) error {
				Fail("a refused Open stored an identity")
				return nil
			}),
		)).Error().To(MatchError(cesium.ErrIdentity))
		Expect(filesOf(disk)).To(Equal(files))
	},
		Entry("no identity", func(uint64) uint64 { return 0 }),
		Entry("another identity", func(id uint64) uint64 { return id + 1 }),
	)

	Describe("WithIdentityStore", func() {
		const head = "0000000000000001.head"
		oldRoot := func() xfs.FS {
			GinkgoHelper()
			disk := xfs.NewMem()
			Expect(oldlayout.Write(disk, oldRootOf("one-writer")...)).To(Succeed())
			return disk
		}

		DescribeTable(
			"Should store the identity that Open draws, not the one that the "+
				"caller holds, before a head names it",
			func(
				ctx SpecContext,
				root func() xfs.FS,
			) {
				disk := root()
				var stored []uint64
				store := func(id uint64) error {
					GinkgoHelper()
					Expect(disk.Exists(head)).To(BeFalse())
					stored = append(stored, id)
					return nil
				}
				db, closeDB := openConverted(
					ctx,
					disk,
					cesium.WithIdentity(7),
					cesium.WithIdentityStore(store),
				)
				id := db.Identity().DB
				Expect(id).ToNot(Equal(uint64(7)))
				Expect(stored).To(Equal([]uint64{id}))
				closeDB()

				_, closeDB = openConverted(
					ctx,
					disk,
					cesium.WithIdentity(id),
					cesium.WithIdentityStore(store),
				)
				Expect(stored).To(HaveLen(1))
				closeDB()
			},
			Entry("a new database", func() xfs.FS { return xfs.NewMem() }),
			Entry("a conversion of the old layout", oldRoot),
		)

		It(
			"Should fail the Open with the error of the store, and leave the old layout "+
				"to a later conversion",
			func(ctx SpecContext) {
				disk := oldRoot()
				errStore := errors.New("the store failed")
				Expect(cesium.Open(
					ctx,
					"",
					cesium.WithFS(disk),
					cesium.WithIdentityStore(func(uint64) error { return errStore }),
				)).Error().To(MatchError(errStore))
				Expect(disk.Exists(head)).To(BeFalse())
				db, closeDB := openConverted(ctx, disk)
				Expect(db.Identity().Converted).To(BeTrue())
				closeDB()
			},
		)
	})

	Describe("WithConversionProgress", func() {
		var (
			disk  xfs.FS
			calls [][2]int
		)
		BeforeEach(func() {
			disk, calls = xfs.NewMem(), nil
		})
		record := cesium.WithConversionProgress(func(done, total int) error {
			calls = append(calls, [2]int{done, total})
			return nil
		})

		It("Should count the channels of a conversion, and call nothing at the next "+
			"open", func(ctx SpecContext) {
			root := oldRootOf("one-writer")
			Expect(oldlayout.Write(disk, root...)).To(Succeed())
			db, closeDB := openConverted(
				ctx,
				disk,
				record,
			)
			id := db.Identity().DB
			closeDB()
			want := make([][2]int, len(root)+1)
			for done := range want {
				want[done] = [2]int{done, len(root)}
			}
			Expect(calls).To(Equal(want))
			calls = nil
			_, closeDB = openConverted(
				ctx,
				disk,
				cesium.WithIdentity(id),
				record,
			)
			closeDB()
			Expect(calls).To(BeEmpty())
		})

		It("Should call nothing for a new database", func(ctx SpecContext) {
			_, closeDB := openConverted(
				ctx,
				disk,
				record,
			)
			closeDB()
			Expect(calls).To(BeEmpty())
		})

		It("Should fail the Open with the error of the function, and leave the old "+
			"layout to a later conversion", func(ctx SpecContext) {
			Expect(oldlayout.Write(disk, oldRootOf("one-writer")...)).To(Succeed())
			before := filesOf(disk)
			errStop := errors.New("stop")
			Expect(cesium.Open(
				ctx,
				"",
				cesium.WithFS(disk),
				cesium.WithConversionProgress(func(done, _ int) error {
					if done == 1 {
						return errStop
					}
					return nil
				}),
			)).Error().To(MatchError(errStop))
			for name, b := range before {
				Expect(filesOf(disk)).To(HaveKeyWithValue(name, b))
			}
			db, closeDB := openConverted(ctx, disk)
			Expect(db.Identity().Converted).To(BeTrue())
			closeDB()
		})
	})

	It("Should report each old file that the conversion left unread, with the time "+
		"range of its samples", func(ctx SpecContext) {
		root := oldRootOf("three-samples")
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		// The conversion reads the stamps of an index, and the data that its one file
		// timed goes with it.
		db, closeDB := openConverted(ctx, unsteadyFS{FS: disk, name: "1/1.domain"})
		id := db.Identity()
		Expect(id.Converted).To(BeTrue())
		Expect(id.Unread).To(Equal([]cesium.UnreadFile{{
			Channel:   1,
			Name:      "1/1.domain",
			TimeRange: root[0].Pointers[0].TimeRange,
		}}))
		Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(map[cesium.ChannelKey][]byte{
			1: {},
			2: {},
		}))
		closeDB()
	})

	It("Should report each channel directory that the conversion skipped, with the "+
		"reason, and convert the other channels", func(ctx SpecContext) {
		root := oldRootOf("three-samples")
		held := heldBy(ctx, root)
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		Expect(oldlayout.Write(
			disk,
			oldlayout.Key{Channel: oldlayout.Channel{
				Key: 10, DataType: telem.Int64T, Index: 7, Version: 3,
			}},
			oldlayout.Key{Channel: oldlayout.Channel{
				Key: 8, DataType: telem.Int64T, Virtual: true, Version: 3,
			}},
		)).To(Succeed())
		for name, b := range map[string]string{
			"7/meta.json": "{",
			"7/1.domain":  "12345678",
			// An undo of an earlier conversion leaves a directory with only such files.
			"9/channel.00000000000000ab.undone": "undone",
			"11/1.domain":                       "12345678",
			// 013 is not the name of the directory of key 13, so no channel owns it.
			"013/1.domain": "12345678",
		} {
			MustSucceed(disk.Sub(path.Dir(name)))
			Expect(xfs.WriteFile(disk, name, []byte(b))).To(Succeed())
		}
		// A stop in a create of the old layout can leave an empty directory.
		MustSucceed(disk.Sub("12"))
		db, closeDB := openConverted(ctx, disk)
		id := db.Identity()
		Expect(id.Unread).To(HaveExactElements(
			SatisfyAll(
				HaveField("Channel", cesium.ChannelKey(7)),
				HaveField("Name", "7"),
				HaveField(
					"Cause",
					MatchError(ContainSubstring("decode of 7/meta.json")),
				),
				HaveField("TimeRange", telem.TimeRange{}),
			),
			SatisfyAll(
				HaveField("Channel", cesium.ChannelKey(10)),
				HaveField("Name", "10"),
				HaveField(
					"Cause",
					MatchError("its index, channel 7, does not convert"),
				),
			),
			SatisfyAll(
				HaveField("Channel", cesium.ChannelKey(11)),
				HaveField("Name", "11"),
				HaveField("Cause", MatchError("no meta.json")),
			),
		))
		Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
		closeDB()
		db, closeDB = openConverted(ctx, disk, cesium.WithIdentity(id.DB))
		Expect(db.Identity().Unread).To(BeEmpty())
		closeDB()
		for _, name := range []string{"7/1.domain", "10/meta.json", "11/1.domain"} {
			Expect(disk.Exists(name)).To(BeTrue(), name)
		}
	})

	It("Should convert the old layout again after an undo, with the samples that the "+
		"old layout wrote since and none that the pointer log wrote", func(
		ctx SpecContext,
	) {
		root := oldRootOf("three-samples")
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		db, closeDB := openConverted(ctx, disk)
		first := db.Identity().DB
		writeSamples(ctx, db, 10, 1, 2)
		closeDB()
		files := layoutFiles(disk)
		Expect(files).To(ContainElements("0000000000000001.head", "1/channel"))

		Expect(cesium.UndoPointerLog(disk)).
			To(Equal(fmt.Sprintf(".%016x.undone", first)))
		Expect(layoutFiles(disk)).To(BeEmpty())
		for _, file := range files {
			Expect(disk.Exists(fmt.Sprintf("%s.%016x.undone", file, first))).
				To(BeTrue(), file)
		}

		// v0.62 appends a commit of the stamps 20, 21, and 22 seconds and the values 1,
		// 2, and 3 to the data file of each key.
		appended := map[cesium.ChannelKey]telem.Series{
			1: telem.NewSeriesSecondsTSV(20, 21, 22),
			2: telem.NewSeriesV(1.0, 2.0, 3.0),
		}
		undone := MustSucceed(oldlayout.Read(disk))
		for _, k := range undone {
			data := appended[k.Channel.Key].Data
			n := k.Pointers[0].File
			k.Pointers = append(k.Pointers, oldlayout.Pointer{
				TimeRange: (20 * telem.SecondTS).Range(22*telem.SecondTS + 1),
				File:      n,
				Offset:    uint32(len(k.Files[n])),
				Size:      uint32(len(data)),
			})
			k.Files[n] = append(k.Files[n], data...)
			Expect(oldlayout.Write(disk, k)).To(Succeed())
		}
		held := map[cesium.ChannelKey][]byte{
			1: telem.NewSeriesSecondsTSV(1, 2, 3, 20, 21, 22).Data,
			2: telem.NewSeriesV(1.0, 2.0, 3.0, 1.0, 2.0, 3.0).Data,
		}

		db, closeDB = openConverted(ctx, disk)
		id := db.Identity()
		Expect(id.Converted).To(BeTrue())
		Expect(id.DB).ToNot(Equal(first))
		Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
		closeDB()
	})

	It(
		"Should refuse with ErrIdentity, and change no file, when an undo stopped "+
			"after it renamed the parts and before the heads, and finish with the "+
			"same identity",
		func(ctx SpecContext) {
			disk := xfs.NewMem()
			// The files of 48 bytes give each key several old files, and so a
			// converted head whose sealed segment records the first switch moves to a
			// part.
			Expect(oldlayout.Write(disk, oldRootOf("one-writer")...)).To(Succeed())
			db := openDBOnFS(ctx, disk, cesium.WithPartSize(1))
			stop := StartRun(db.Run)
			Eventually(func() []string { return layoutFiles(disk) }).
				Should(ContainElement(MatchRegexp(`^[0-9a-f]{16}\.part$`)))
			id := db.Identity().DB
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			// The undo renames the files of the channel directories, the logs, and the
			// parts before the heads.
			var heads []string
			for _, file := range layoutFiles(disk) {
				if strings.HasSuffix(file, ".head") {
					heads = append(heads, file)
					continue
				}
				Expect(disk.Rename(file, fmt.Sprintf("%s.%016x.undone", file, id))).
					To(Succeed())
			}
			Expect(heads).ToNot(BeEmpty())
			files := entryNames(disk, "")

			open := func(held uint64) error {
				db, err := cesium.Open(
					ctx,
					"",
					cesium.WithFS(disk),
					cesium.WithIdentity(held),
				)
				if err == nil {
					err = db.Close(ctx)
				}
				return err
			}
			Expect(open(0)).To(MatchError(cesium.ErrIdentity))
			Expect(open(id + 1)).To(MatchError(cesium.ErrIdentity))
			root, cut := MustSucceed2(cesium.RootIdentity(disk))
			Expect(root).To(Equal(id))
			Expect(cut).To(BeTrue())
			Expect(entryNames(disk, "")).To(Equal(files))
			// The logs that the heads name are gone, so the open of the database that
			// they belong to fails past the identity check.
			Expect(open(id)).To(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("is missing or holds no header")),
			))

			Expect(cesium.UndoPointerLog(disk)).
				To(Equal(fmt.Sprintf(".%016x.undone", id)))
			Expect(layoutFiles(disk)).To(BeEmpty())
			for _, head := range heads {
				Expect(disk.Exists(fmt.Sprintf("%s.%016x.undone", head, id))).
					To(BeTrue(), head)
			}
			Expect(open(0)).To(Succeed())
		},
	)

	Describe("RemoveConversion", func() {
		var (
			disk xfs.FS
			kept map[string][]byte
			id   uint64
		)
		head := "0000000000000001.head"
		// The root holds the old files, those of an earlier undo, and those of a
		// conversion that stored id.
		BeforeEach(func(ctx SpecContext) {
			disk = xfs.NewMem()
			Expect(oldlayout.Write(disk, oldRootOf("three-samples")...)).To(Succeed())
			_, closeDB := openConverted(ctx, disk)
			closeDB()
			MustSucceed(cesium.UndoPointerLog(disk))
			kept = filesOf(disk)
			db, closeDB := openConverted(ctx, disk)
			id = db.Identity().DB
			closeDB()
			Expect(layoutFiles(disk)).To(ContainElements(head, "1/channel"))
		})
		// zero fills the file at name with zeros, as Cesium leaves it before its write.
		zero := func(name string) {
			GinkgoHelper()
			size := MustSucceed(disk.Stat(name)).Size()
			Expect(xfs.WriteFile(disk, name, make([]byte, size))).To(Succeed())
		}
		// stopBeforeIdentity leaves the files of a conversion that stopped before the
		// caller stored its identity. The check pass writes its check files only after
		// the Open, so such a conversion holds none.
		stopBeforeIdentity := func() {
			GinkgoHelper()
			Expect(disk.Remove(head)).To(Succeed())
			Expect(disk.Remove("0000000000000002.log")).To(Succeed())
			for _, name := range layoutFiles(disk) {
				if strings.HasSuffix(name, ".chk") {
					Expect(disk.Remove(name)).To(Succeed())
				}
			}
			zero("0000000000000001.log")
		}
		expectRemoved := func(id uint64) {
			GinkgoHelper()
			Expect(cesium.RemoveConversion(disk, id)).To(BeTrue())
			Expect(filesOf(disk)).To(Equal(kept))
			Expect(cesium.RemoveConversion(disk, id)).To(BeFalse())
			Expect(filesOf(disk)).To(Equal(kept))
		}
		expectKept := func(id uint64) {
			GinkgoHelper()
			files := filesOf(disk)
			Expect(cesium.RemoveConversion(disk, id)).To(BeFalse())
			Expect(filesOf(disk)).To(Equal(files))
		}

		It("Should remove the files of the database that the caller stored, and keep "+
			"the old files and those of an earlier undo", func() { expectRemoved(id) })

		It("Should count the channel directories", func() {
			var calls [][2]int
			Expect(cesium.RemoveConversion(disk, id, cesium.WithUndoProgress(
				func(done, total int) { calls = append(calls, [2]int{done, total}) },
			))).To(BeTrue())
			total := len(oldRootOf("three-samples"))
			Expect(calls).To(HaveLen(total))
			Expect(calls[0]).To(Equal([2]int{1, total}))
			Expect(calls[total-1]).To(Equal([2]int{total, total}))
		})

		It("Should remove the files when the caller stored an identity and no head "+
			"passes its checks", func() {
			zero(head)
			expectRemoved(id)
		})

		It("Should remove the files of a conversion that stopped before the caller "+
			"stored its identity", func() {
			stopBeforeIdentity()
			expectRemoved(0)
		})

		It("Should remove the file that names the database last, so a stop before its "+
			"end can run again", func() {
			count := len(layoutFiles(disk))
			Expect(count).To(BeNumerically(">", 2))
			for left := count; left > 1; left-- {
				Expect(cesium.RemoveConversion(&onceFS{FS: disk}, id)).
					Error().To(MatchError(errOnce))
				Expect(layoutFiles(disk)).To(HaveLen(left - 1))
				root, _ := MustSucceed2(cesium.RootIdentity(disk))
				Expect(root).To(Equal(id), "files left: %d", left-1)
			}
			expectRemoved(id)
		})

		It("Should keep the files of another database", func() {
			expectKept(id + 1)
			expectKept(0)
		})

		It("Should keep a head that fails its checks when the caller stored no "+
			"identity", func() {
			zero(head)
			zero("0000000000000001.log")
			expectKept(0)
		})

		DescribeTable("Should keep the files when the caller stored no identity and "+
			"the root holds more than a conversion writes before that", func(name string) {
			stopBeforeIdentity()
			size := MustSucceed(disk.Stat("0000000000000001.log")).Size()
			Expect(xfs.WriteFile(disk, name, make([]byte, size))).To(Succeed())
			expectKept(0)
		},
			Entry("a segment", "1/0000000000000001.seg"),
			Entry("a checksum file", "1/0000000000000001.chk"),
			Entry("a part", "0000000000000001.part"),
			Entry("a second log", "0000000000000002.log"),
		)

		It("Should keep a log with a frame when the caller stored no identity", func(
			ctx SpecContext,
		) {
			db, closeDB := openConverted(ctx, disk, cesium.WithIdentity(id))
			writeSamples(ctx, db, 10, 1, 2)
			closeDB()
			for _, name := range layoutFiles(disk) {
				if !strings.HasSuffix(name, ".log") && path.Base(name) != "channel" {
					Expect(disk.Remove(name)).To(Succeed())
				}
			}
			expectKept(0)
		})

		It("Should keep the rest of the files that an undo stopped before its end "+
			"moved aside", func() {
			Expect(disk.Rename("1/channel", fmt.Sprintf("1/channel.%016x.undone", id))).
				To(Succeed())
			expectKept(id)
		})

		It("Should return the error of a head that does not read, and remove nothing",
			func() {
				files := filesOf(disk)
				Expect(cesium.RemoveConversion(unreadableFS{FS: disk, name: head}, id)).
					Error().To(MatchError(errUnreadable))
				Expect(filesOf(disk)).To(Equal(files))
			})
	})

	Describe("RootIdentity", func() {
		var disk xfs.FS
		BeforeEach(func() { disk = xfs.NewMem() })

		It("Should return the identity that an open reports, and change no file", func(
			ctx SpecContext,
		) {
			db, closeDB := openConverted(ctx, disk)
			id := db.Identity().DB
			closeDB()
			files := filesOf(disk)
			root, cut := MustSucceed2(cesium.RootIdentity(disk))
			Expect(root).To(Equal(id))
			Expect(cut).To(BeFalse())
			Expect(filesOf(disk)).To(Equal(files))
		})

		It("Should skip a newer head that fails its checks", func(ctx SpecContext) {
			db, closeDB := openConverted(ctx, disk)
			id := db.Identity().DB
			closeDB()
			Expect(xfs.WriteFile(disk, "00000000000000ff.head", []byte("torn"))).
				To(Succeed())
			root, cut := MustSucceed2(cesium.RootIdentity(disk))
			Expect(root).To(Equal(id))
			Expect(cut).To(BeFalse())
		})

		It("Should return 0 when no head passes, though a log names a database", func(
			ctx SpecContext,
		) {
			_, closeDB := openConverted(ctx, disk)
			closeDB()
			for _, file := range layoutFiles(disk) {
				if strings.HasSuffix(file, ".head") {
					Expect(xfs.WriteFile(disk, file, []byte("torn"))).To(Succeed())
				}
			}
			root, cut := MustSucceed2(cesium.RootIdentity(disk))
			Expect(root).To(BeZero())
			Expect(cut).To(BeFalse())
		})

		It("Should return 0 for an empty root and for the old layout", func() {
			root, cut := MustSucceed2(cesium.RootIdentity(disk))
			Expect(root).To(BeZero())
			Expect(cut).To(BeFalse())
			Expect(oldlayout.Write(disk, oldRootOf("one-writer")...)).To(Succeed())
			root, cut = MustSucceed2(cesium.RootIdentity(disk))
			Expect(root).To(BeZero())
			Expect(cut).To(BeFalse())
		})

		It("Should report no undo that was cut short beside the files of one that "+
			"finished", func(ctx SpecContext) {
			Expect(oldlayout.Write(disk, oldRootOf("one-writer")...)).To(Succeed())
			_, closeDB := openConverted(ctx, disk)
			closeDB()
			MustSucceed(cesium.UndoPointerLog(disk))
			root, cut := MustSucceed2(cesium.RootIdentity(disk))
			Expect(root).To(BeZero())
			Expect(cut).To(BeFalse())
			db, closeDB := openConverted(ctx, disk)
			id := db.Identity().DB
			closeDB()
			root, cut = MustSucceed2(cesium.RootIdentity(disk))
			Expect(root).To(Equal(id))
			Expect(cut).To(BeFalse())
		})
	})
})
