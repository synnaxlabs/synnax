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
	"cmp"
	"context"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// oldRootOf returns the keys of a root that Cesium at core/v0.62.0 wrote, from
// testutil/oldlayout/testdata/v0.62.0.
func oldRootOf(name string) []oldlayout.Key {
	GinkgoHelper()
	return MustSucceed(oldlayout.Read(MustSucceed(
		xfs.Default.Sub(path.Join("testutil/oldlayout/testdata/v0.62.0", name)),
	)))
}

// keysOf returns the key of each channel of root that stores samples.
func keysOf(root []oldlayout.Key) []cesium.ChannelKey {
	var keys []cesium.ChannelKey
	for _, k := range root {
		if !k.Channel.Virtual {
			keys = append(keys, k.Channel.Key)
		}
	}
	return keys
}

// typesOf returns the data type of each channel of root that stores samples.
func typesOf(root []oldlayout.Key) map[cesium.ChannelKey]telem.DataType {
	types := make(map[cesium.ChannelKey]telem.DataType, len(root))
	for _, k := range root {
		if !k.Channel.Virtual {
			types[k.Channel.Key] = k.Channel.DataType
		}
	}
	return types
}

// bytesOf returns the bytes of each of keys that a read of db returns.
func bytesOf(
	ctx context.Context,
	db *cesium.DB,
	keys []cesium.ChannelKey,
) map[cesium.ChannelKey][]byte {
	GinkgoHelper()
	fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
	data := make(map[cesium.ChannelKey][]byte, len(keys))
	for _, key := range keys {
		data[key] = []byte{}
		for _, s := range fr.Get(key).Series {
			data[key] = append(data[key], s.Data...)
		}
	}
	return data
}

// bytesOutside returns the bytes of each of keys that reads of db before tr and from
// its end on return.
func bytesOutside(
	ctx context.Context,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	tr telem.TimeRange,
) map[cesium.ChannelKey][]byte {
	GinkgoHelper()
	data := make(map[cesium.ChannelKey][]byte, len(keys))
	for _, key := range keys {
		data[key] = []byte{}
	}
	for _, r := range []telem.TimeRange{
		{Start: telem.TimeStampMin, End: tr.Start},
		{Start: tr.End, End: telem.TimeStampMax},
	} {
		fr := MustSucceed(db.Read(ctx, r, keys...))
		for _, key := range keys {
			for _, s := range fr.Get(key).Series {
				data[key] = append(data[key], s.Data...)
			}
		}
	}
	return data
}

// heldBy returns the bytes of each stored key of root that v0.62 reads: the bytes that
// each pointer of the key names, in time order. It reads no DB, so a spec that compares
// a converted read with it checks the conversion against the root as v0.62 wrote it.
func heldBy(_ context.Context, root []oldlayout.Key) map[cesium.ChannelKey][]byte {
	GinkgoHelper()
	data := make(map[cesium.ChannelKey][]byte, len(root))
	for _, k := range root {
		if k.Channel.Virtual {
			continue
		}
		key := k.Channel.Key
		data[key] = []byte{}
		ptrs := slices.SortedFunc(
			slices.Values(k.Pointers),
			func(a, b oldlayout.Pointer) int {
				return cmp.Compare(a.Start, b.Start)
			},
		)
		for _, p := range ptrs {
			file := k.Files[p.File]
			Expect(int(p.Offset + p.Size)).To(BeNumerically("<=", len(file)))
			data[key] = append(data[key], file[p.Offset:p.Offset+p.Size]...)
		}
	}
	return data
}

// openConverted opens fs on the pointer log, which converts a root of the old layout at
// its first open, and runs the DB until closeDB or the end of the spec.
func openConverted(
	ctx context.Context,
	fs xfs.FS,
	opts ...cesium.Option,
) (db *cesium.DB, closeDB func()) {
	GinkgoHelper()
	db = openDBOnFS(ctx, fs, opts...)
	stop := StartRun(db.Run)
	closeOnce := sync.OnceValue(func() error {
		stop()
		return db.Close(ctx)
	})
	DeferCleanup(func() { Expect(closeOnce()).To(Succeed()) })
	return db, func() {
		GinkgoHelper()
		Expect(closeOnce()).To(Succeed())
	}
}

// filesOf returns the bytes of each file under fs by its path.
func filesOf(fs xfs.FS) map[string][]byte {
	GinkgoHelper()
	return MustSucceed(treeOf(fs))
}

// sameOldFiles reports whether a and b hold the same old files of one key: meta.json,
// the counter, the pointers, and the bytes of each data file. A converted root adds
// new files to a channel directory, which Read gives as leftovers, so they do not
// count.
func sameOldFiles(a, b oldlayout.Key) bool {
	return a.Channel == b.Channel &&
		a.Counter == b.Counter &&
		slices.Equal(a.Pointers, b.Pointers) &&
		maps.EqualFunc(a.Files, b.Files, slices.Equal)
}

var _ = Describe("Conversion on the pointer log", func() {
	DescribeTable("Should read every sample that the old layout held, at the first "+
		"open and after a reopen", func(ctx SpecContext, name string) {
		root := oldRootOf(name)
		held := heldBy(ctx, root)
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		db, closeDB := openConverted(ctx, disk)
		Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
		stored := MustSucceed(db.Keys())
		for _, k := range root {
			if k.Channel.Virtual {
				continue
			}
			key := k.Channel.Key
			series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series
			for _, s := range series {
				Expect(s.DataType).To(Equal(k.Channel.DataType))
			}
			if !k.Channel.IsIndex && len(series) > 0 {
				Expect(stored).To(ContainElement(SatisfyAll(
					HaveField("Key", k.Channel.Index),
					HaveField("Users", ContainElement(key)),
				)))
			}
		}
		closeDB()
		db, closeDB = openConverted(ctx, disk)
		Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
		closeDB()
	},
		Entry("one writer", "one-writer"),
		Entry("two writers", "two-writers"),
		Entry("three samples", "three-samples"),
	)

	It("Should give each converted data series the alignment of a stretch of its "+
		"index", func(ctx SpecContext) {
		root := oldRootOf("two-writers")
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		db, closeDB := openConverted(ctx, disk)
		keys := keysOf(root)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
		stretches := make(map[uint32]telem.Series)
		for _, s := range fr.Get(keys[0]).Series {
			Expect(s.Alignment.SampleIndex()).To(BeZero())
			stretches[s.Alignment.DomainIndex()] = s
		}
		// Two writers in files of 48 bytes give the index many pointers, and each
		// holds data of each key, which no series crosses.
		Expect(len(stretches)).To(BeNumerically(">", 2))
		Expect(len(fr.Get(keys[1]).Series)).To(BeNumerically(">=", len(stretches)))
		for _, key := range keys[1:] {
			for _, s := range fr.Get(key).Series {
				clock, ok := stretches[s.Alignment.DomainIndex()]
				Expect(ok).To(BeTrue(), "series at %s has no stretch", s.Alignment)
				Expect(uint64(s.Alignment.SampleIndex()) + uint64(s.Len())).
					To(BeNumerically("<=", clock.Len()))
			}
		}
		closeDB()
	})

	It("Should convert a root whose meta.json files hold names as the same root "+
		"without them", func(ctx SpecContext) {
		named := oldRootOf("two-writers")
		bare := slices.Clone(named)
		for i := range bare {
			bare[i].Channel.Name = ""
		}
		// convert converts root on a new file system with one identity and one clock,
		// and returns its files.
		convert := func(root []oldlayout.Key) map[string][]byte {
			GinkgoHelper()
			disk := xfs.NewMem()
			Expect(oldlayout.Write(disk, root...)).To(Succeed())
			_, closeDB := openConverted(
				ctx,
				disk,
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithClock(timetestutil.NewClock(
					time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
				)),
			)
			closeDB()
			return filesOf(disk)
		}
		withNames, withoutNames := convert(named), convert(bare)
		for file := range withNames {
			if path.Base(file) == "meta.json" {
				Expect(withNames[file]).ToNot(Equal(withoutNames[file]))
				delete(withNames, file)
				delete(withoutNames, file)
			}
		}
		Expect(withNames).To(Equal(withoutNames))
	})

	It("Should read the samples of an old data file that only an old compaction's "+
		"N.domain_temp holds, at the first open and after a reopen",
		func(ctx SpecContext) {
			root := oldRootOf("two-writers")
			held := heldBy(ctx, root)
			disk := xfs.NewMem()
			Expect(oldlayout.Write(disk, root...)).To(Succeed())
			moved := 0
			for _, k := range keysOf(root) {
				dir := strconv.Itoa(int(k))
				for _, info := range MustSucceed(disk.List(dir)) {
					name := path.Join(dir, info.Name())
					if info.Name() == "index.domain" || path.Ext(name) != ".domain" {
						continue
					}
					Expect(disk.Rename(name, name+"_temp")).To(Succeed())
					moved++
				}
			}
			Expect(moved).To(BeNumerically(">", 0))
			db, closeDB := openConverted(ctx, disk)
			Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
			closeDB()
			db, closeDB = openConverted(ctx, disk)
			Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
			closeDB()
		})

	It("Should delete a time range and a channel of a converted root whose old data "+
		"files only an old compaction's N.domain_temp holds, and remove those files",
		func(ctx SpecContext) {
			root := oldRootOf("two-writers")
			keys := keysOf(root)
			stamps := telem.Series{
				DataType: telem.TimestampT,
				Data:     heldBy(ctx, root)[keys[0]],
			}
			tr := telem.TimeRange{
				Start: stamps.ValueAt[telem.TimeStamp](3),
				End:   stamps.ValueAt[telem.TimeStamp](-3),
			}
			disk := xfs.NewMem()
			Expect(oldlayout.Write(disk, root...)).To(Succeed())
			var (
				data  []cesium.ChannelKey
				temps []string
			)
			for _, k := range root {
				if k.Channel.Virtual {
					continue
				}
				dir := strconv.Itoa(int(k.Channel.Key))
				for _, info := range MustSucceed(disk.List(dir)) {
					name := path.Join(dir, info.Name())
					n, ok := strings.CutSuffix(info.Name(), ".domain")
					if _, err := strconv.Atoi(n); !ok || err != nil {
						continue
					}
					Expect(disk.Rename(name, name+"_temp")).To(Succeed())
					if !k.Channel.IsIndex {
						temps = append(temps, name+"_temp")
					}
				}
				if !k.Channel.IsIndex {
					data = append(data, k.Channel.Key)
				}
			}
			Expect(temps).ToNot(BeEmpty())
			Expect(len(data)).To(BeNumerically(">", 1))

			db, closeDB := openConverted(ctx, disk)
			want := bytesOf(ctx, db, keys[:1])
			maps.Copy(want, bytesOutside(ctx, db, keys[1:], tr))
			Expect(db.DeleteTimeRange(ctx, keys[1:], nil, tr)).To(Succeed())
			Expect(bytesOf(ctx, db, keys)).To(Equal(want))
			closeDB()
			db, closeDB = openConverted(ctx, disk)
			Expect(bytesOf(ctx, db, keys)).To(Equal(want))

			last := data[len(data)-1]
			Expect(db.Delete([]cesium.ChannelKey{last})).To(Succeed())
			Expect(
				db.DeleteTimeRange(ctx, data[:len(data)-1], nil, telem.TimeRangeMax),
			).
				To(Succeed())
			Eventually(func(g Gomega) {
				for _, name := range temps {
					g.Expect(disk.Exists(name)).To(BeFalse(), name)
					g.Expect(disk.Exists(strings.TrimSuffix(name, "_temp"))).
						To(BeFalse(), name)
				}
			}).WithTimeout(10 * time.Second).Should(Succeed())
			Expect(bytesOf(ctx, db, data[:len(data)-1])).To(HaveEach(BeEmpty()))
			closeDB()
		})

	It("Should convert the channels of a root with no samples", func(ctx SpecContext) {
		root := oldRootOf("no-samples")
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		db, closeDB := openConverted(ctx, disk)
		Expect(bytesOf(ctx, db, []cesium.ChannelKey{1, 2})).To(Equal(
			map[cesium.ChannelKey][]byte{1: {}, 2: {}},
		))
		closeDB()
		Expect(disk.Exists("3/meta.json")).To(BeTrue())
	})

	It("Should leave every old file as the old layout wrote it", func(
		ctx SpecContext,
	) {
		root := oldRootOf("two-writers")
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		_, closeDB := openConverted(ctx, disk)
		closeDB()
		Expect(slices.EqualFunc(
			root,
			MustSucceed(oldlayout.Read(disk)),
			sameOldFiles,
		)).To(BeTrue())
	})

	It("Should write after the converted samples", func(ctx SpecContext) {
		root := oldRootOf("two-writers")
		held := heldBy(ctx, root)
		keys := keysOf(root)
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		db, closeDB := openConverted(ctx, disk)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types:    typesOf(root),
			Clock:    keys[0],
			Start:    5000 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(5000, 5001),
			telem.NewSeriesV[int32](5000, 5001),
			telem.NewSeriesV("y", strings.Repeat("y", 2)),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		got := bytesOf(ctx, db, keys)
		for _, key := range keys {
			Expect(got[key]).To(HavePrefix(string(held[key])))
			Expect(len(got[key])).To(BeNumerically(">", len(held[key])))
		}
		closeDB()
	})

	It("Should delete a time range inside the converted samples of each data type, "+
		"and keep the samples outside it", func(ctx SpecContext) {
		root := oldRootOf("two-writers")
		keys := keysOf(root)
		stamps := telem.Series{
			DataType: telem.TimestampT,
			Data:     heldBy(ctx, root)[keys[0]],
		}
		tr := telem.TimeRange{
			Start: stamps.ValueAt[telem.TimeStamp](3),
			End:   stamps.ValueAt[telem.TimeStamp](-3),
		}
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		db, closeDB := openConverted(ctx, disk)
		want := bytesOf(ctx, db, keys[:1])
		maps.Copy(want, bytesOutside(ctx, db, keys[1:], tr))
		Expect(want[keys[1]]).ToNot(Equal(bytesOf(ctx, db, keys[1:2])[keys[1]]))
		Expect(db.DeleteTimeRange(ctx, keys[1:], nil, tr)).To(Succeed())
		Expect(bytesOf(ctx, db, keys)).To(Equal(want))
		closeDB()
	})

	It("Should recover a short segment file whose index is converted", func(
		ctx SpecContext,
	) {
		const idx, data, text, late cesium.ChannelKey = 1, 2, 3, 4
		stamps, values := make([]telem.TimeStamp, 20), make([]int64, 20)
		words := make([]string, 20)
		for i := range stamps {
			stamps[i], values[i] = telem.TimeStamp(i+1)*telem.SecondTS, int64(i+1)
			words[i] = strings.Repeat("w", i+1)
		}
		// oldKey returns the directory of ch in a v0.62 root that holds one commit of
		// s in data file 1.
		oldKey := func(ch oldlayout.Channel, s telem.Series) oldlayout.Key {
			ch.Index, ch.Version = idx, 3
			return oldlayout.Key{
				Channel: ch,
				Counter: 1,
				Pointers: []oldlayout.Pointer{{
					Start: stamps[0],
					End:   stamps[len(stamps)-1] + 1,
					File:  1,
					Size:  uint32(len(s.Data)),
				}},
				Files: map[uint16][]byte{1: s.Data},
			}
		}
		disk := xfs.NewMem()
		Expect(oldlayout.Write(
			disk,
			oldKey(oldlayout.Channel{
				Name: "time", Key: idx, IsIndex: true, DataType: telem.TimestampT,
			}, telem.NewSeries(stamps)),
			oldKey(oldlayout.Channel{
				Name: "data", Key: data, DataType: telem.Int64T,
			}, telem.NewSeries(values)),
			oldKey(oldlayout.Channel{
				Name: "text", Key: text, DataType: telem.StringT,
			}, telem.NewSeries(words)),
		)).To(Succeed())
		write := func(db *cesium.DB, start telem.TimeStamp, fr cesium.Frame) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: fr.KeysSlice(),
				Types: map[cesium.ChannelKey]telem.DataType{
					idx:  telem.TimestampT,
					data: telem.Int64T,
					text: telem.StringT,
					late: telem.Int64T,
				},
				Clock: idx,
				Start: start,
			}))
			MustSucceed2(w.Write(ctx, fr, nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
		}

		db, _ := openConverted(ctx, disk)
		write(db, 5*telem.SecondTS, telem.UnaryFrame(
			late, telem.NewSeriesV[int64](5, 6, 7, 8),
		))

		crashed := xfs.NewMem()
		Expect(xfs.CopyDir(disk, crashed, "")).To(Succeed())
		dir := MustSucceed(crashed.Sub(channelKeyToPath(late)))
		var torn int
		for _, info := range MustSucceed(dir.List("")) {
			if !strings.HasSuffix(info.Name(), ".seg") {
				continue
			}
			f := MustSucceed(dir.Open(info.Name(), os.O_RDWR))
			Expect(f.Truncate(0)).To(Succeed())
			Expect(f.Close()).To(Succeed())
			torn++
		}
		Expect(torn).To(Equal(1))

		var reported []error
		recovered, _ := openConverted(ctx, crashed, cesium.WithErrorHandler(
			func(err error) { reported = append(reported, err) },
		))
		for _, err := range reported {
			Expect(err).ToNot(MatchError(os.ErrNotExist))
		}
		// No replayed Commit gave late and the clock samples together, so the repair
		// cuts late alone.
		Expect(bytesOf(ctx, recovered, []cesium.ChannelKey{idx, data, text, late})).
			To(Equal(map[cesium.ChannelKey][]byte{
				idx:  telem.NewSeries(stamps).Data,
				data: telem.NewSeries(values).Data,
				text: telem.NewSeries(words).Data,
				late: {},
			}))
	})

	DescribeTable(
		"Should give no sample of an old file that the conversion left unread "+
			"after a write in a new type, and each other sample in its stored type",
		func(ctx SpecContext, unread string, first, second telem.Series, kept bool) {
			const index, data = cesium.ChannelKey(1), cesium.ChannelKey(2)
			var (
				stamps = map[uint16]telem.Series{
					1: telem.NewSeriesSecondsTSV(10, 11, 12),
					2: telem.NewSeriesSecondsTSV(20, 21, 22),
				}
				values = map[uint16]telem.Series{1: first, 2: second}
				root   = []oldlayout.Key{
					{Channel: oldlayout.Channel{
						Key: index, DataType: telem.TimestampT, IsIndex: true,
						Index: index, Version: 3,
					}},
					{Channel: oldlayout.Channel{
						Key: data, DataType: first.DataType, Index: index, Version: 3,
					}},
				}
			)
			for i, files := range []map[uint16]telem.Series{stamps, values} {
				// A data pointer that ends well past its last stamp makes the
				// conversion
				// count the samples of a variable type from their file.
				span := 2*telem.SecondTS + 1 + telem.TimeStamp(i)*telem.SecondTS
				root[i].Counter = 2
				root[i].Files = make(map[uint16][]byte, len(files))
				for n := uint16(1); n <= 2; n++ {
					start := telem.TimeStamp(n) * 10 * telem.SecondTS
					root[i].Files[n] = files[n].Data
					root[i].Pointers = append(root[i].Pointers, oldlayout.Pointer{
						TimeRange: start.Range(start + span),
						File:      n,
						Size:      uint32(len(files[n].Data)),
					})
				}
			}
			disk := xfs.NewMem()
			Expect(oldlayout.Write(disk, root...)).To(Succeed())
			db, closeDB := openConverted(ctx, unsteadyFS{FS: disk, name: unread})
			Expect(db.Identity().Unread).To(HaveExactElements(
				HaveField("Name", unread),
			))
			expect := func(want ...telem.Series) {
				GinkgoHelper()
				got := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
				Expect(got.Series).To(HaveLen(len(want)))
				for i, sr := range got.Series {
					Expect(sr.DataType).To(Equal(want[i].DataType))
					Expect(sr.Data).To(Equal(want[i].Data))
				}
			}
			var want []telem.Series
			if kept {
				want = append(want, first)
			}
			expect(want...)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index, data},
				Types: map[cesium.ChannelKey]telem.DataType{
					index: telem.TimestampT, data: telem.Float64T,
				},
				Clock: index,
				Start: 30 * telem.SecondTS,
			}))
			added := telem.NewSeriesV(7.25, 8.25)
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{index, data},
				[]telem.Series{telem.NewSeriesSecondsTSV(30, 31), added},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			want = append(want, added)
			expect(want...)
			closeDB()
			// The old file reads well from now on, and stays unread.
			for range 2 {
				db, closeDB = openConverted(ctx, disk)
				expect(want...)
				closeDB()
			}
		},
		Entry(
			"a data file of the index",
			"1/2.domain",
			telem.NewSeriesV[float32](1.5, 2.5, 3.5),
			telem.NewSeriesV[float32](4.5, 5.5, 6.5),
			true,
		),
		// The conversion never reads a data file of a fixed type.
		Entry(
			"a data file of the channel",
			"2/2.domain",
			telem.NewSeriesV("a", "bb", "ccc"),
			telem.NewSeriesV("d", "ee", "fff"),
			true,
		),
		Entry(
			"the index.domain of the channel",
			"2/index.domain",
			telem.NewSeriesV[float32](1.5, 2.5, 3.5),
			telem.NewSeriesV[float32](4.5, 5.5, 6.5),
			false,
		),
	)

	It("Should skip a channel directory with no meta.json and leave it in place "+
		"through a reopen", func(ctx SpecContext) {
		root := oldRootOf("two-writers")
		held := heldBy(ctx, root)
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		// A power loss can leave a channel directory with no meta.json.
		sub := MustSucceed(disk.Sub("7"))
		f := MustSucceed(sub.Open("1.domain", os.O_CREATE|os.O_RDWR))
		MustSucceed(f.Write([]byte{1, 2, 3, 4}))
		Expect(f.Close()).To(Succeed())
		db, closeDB := openConverted(ctx, disk)
		Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
		closeDB()
		db, closeDB = openConverted(ctx, disk)
		Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
		closeDB()
		Expect(xfs.ReadFile(disk, "7/1.domain")).To(Equal([]byte{1, 2, 3, 4}))
	})

	DescribeTable("Should keep a channel directory that the conversion skipped as "+
		"skipped, and report it, at each open", func(ctx SpecContext, write func(
		disk xfs.FS,
	),
	) {
		root := oldRootOf("two-writers")
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		write(disk)
		sub := MustSucceed(disk.Sub("7"))
		f := MustSucceed(sub.Open("1.domain", os.O_CREATE|os.O_RDWR))
		MustSucceed(f.Write([]byte{1, 2, 3, 4}))
		Expect(f.Close()).To(Succeed())
		files := filesOf(sub)
		expectSkippedDir := func() {
			GinkgoHelper()
			errs := make(chan error, 4)
			db, closeDB := openConverted(
				ctx,
				disk,
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			)
			Expect(errs).To(Receive(SatisfyAll(
				beMarked(cesium.ErrMetaInvalid),
				MatchError(ContainSubstring("old layout")),
			)))
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    10 * telem.SecondTS,
				Clock:    7,
				Channels: []cesium.ChannelKey{7},
				Types:    map[cesium.ChannelKey]telem.DataType{7: telem.TimestampT},
			})).Error().To(beSkipped())
			closeDB()
			Expect(errs).ToNot(Receive())
		}
		expectSkippedDir()
		expectSkippedDir()
		Expect(filesOf(sub)).To(Equal(files))
	},
		// A power loss during a create of the old layout can leave old data files
		// with no meta.json.
		Entry("with no meta.json", func(xfs.FS) {}),
		// A crash can leave an empty meta.json beside the old data files.
		Entry("with an empty meta.json", func(disk xfs.FS) {
			sub := MustSucceed(disk.Sub("7"))
			f := MustSucceed(sub.Open("meta.json", os.O_CREATE|os.O_RDWR))
			Expect(f.Close()).To(Succeed())
		}),
		Entry("of a data channel whose index has no meta.json", func(disk xfs.FS) {
			Expect(oldlayout.Write(disk, oldlayout.Key{Channel: oldlayout.Channel{
				Key:      7,
				DataType: telem.Float64T,
				Index:    9,
				Version:  3,
			}})).To(Succeed())
		}),
	)

	It("Should open a root whose old layout held a virtual channel with no error and "+
		"no stored size at each open", func(ctx SpecContext) {
		root := append(oldRootOf("two-writers"), oldlayout.Key{
			Channel: oldlayout.Channel{
				Key:      7,
				DataType: telem.StringT,
				Virtual:  true,
				Version:  3,
			},
		})
		held := heldBy(ctx, root)
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		for range 2 {
			errs := make(chan error, 4)
			db, closeDB := openConverted(
				ctx,
				disk,
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			)
			Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
			Expect(db.Keys()).To(ContainElement(cesium.StoredKey{Key: 7}))
			closeDB()
			Expect(errs).ToNot(Receive())
		}
	})

	It("Should convert again at the open after one that could not write the first head",
		func(ctx SpecContext) {
			root := oldRootOf("two-writers")
			keys := keysOf(root)
			disk := xfs.NewMem()
			Expect(oldlayout.Write(disk, root...)).To(Succeed())
			head := &failOnce{match: func(op, name string) bool {
				return op == "open" && strings.HasPrefix(name, checkpoint.Name(1))
			}}
			head.armed.Store(true)
			fs := failOnceFS{FS: disk, fails: []*failOnce{head}}
			Expect(
				cesium.Open(
					ctx,
					"",
					cesium.WithFS(fs),
					heldIdentity(fs),
				),
			).
				Error().
				To(MatchError(errInjected))
			Expect(head.armed.Load()).To(BeFalse())
			db, closeDB := openConverted(ctx, disk)
			Expect(bytesOf(ctx, db, keys)).To(Equal(heldBy(ctx, root)))
			closeDB()
		})

	It("Should keep an old data file whose segments a part holds until a delete takes "+
		"each segment that names it", func(ctx SpecContext) {
		const (
			bound = 4096
			n     = 2*bound + 1
		)
		var (
			keys   = []cesium.ChannelKey{1}
			stamps = make([]telem.TimeStamp, n)
			ptrs   = make([]oldlayout.Pointer, n)
			disk   = xfs.NewMem()
		)
		for i := range n {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			ptrs[i] = oldlayout.Pointer{
				Start:  stamps[i],
				End:    stamps[i] + 1,
				File:   1,
				Offset: uint32(8 * i),
				Size:   8,
			}
		}
		Expect(oldlayout.Write(disk, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "time",
				Key:      1,
				IsIndex:  true,
				DataType: telem.TimestampT,
				Version:  3,
			},
			Counter:  1,
			Pointers: ptrs,
			Files:    map[uint16][]byte{1: telem.NewSeriesV(stamps...).Data},
		})).To(Succeed())
		// The part size of 1 byte moves the three sealed segments to a part.
		_, closeDB := openConverted(ctx, disk, cesium.WithPartSize(1))
		_, first := MustSucceed2(checkpoint.Read(disk, 1))
		Expect(first.Channels[0].Len()).To(Equal(3))
		Eventually(func(g Gomega) {
			_, _, err := checkpoint.Read(disk, 2)
			g.Expect(err).ToNot(HaveOccurred())
		}).WithTimeout(10 * time.Second).Should(Succeed())
		closeDB()
		for deleted := bound; deleted < n; deleted += bound {
			db, closeDB := openConverted(ctx, disk)
			Expect(db.DeleteTimeRange(
				ctx,
				keys,
				nil, stamps[deleted-bound].Range(stamps[deleted]),
			)).To(Succeed())
			closeDB()
			Expect(disk.Exists("1/1.domain")).To(BeTrue())
			db, closeDB = openConverted(ctx, disk)
			Expect(bytesOf(ctx, db, keys)).To(Equal(map[cesium.ChannelKey][]byte{
				1: telem.NewSeriesV(stamps[deleted:]...).Data,
			}))
			closeDB()
		}
		db, closeDB := openConverted(ctx, disk)
		Expect(db.DeleteTimeRange(ctx, keys, nil, telem.TimeRangeMax)).To(Succeed())
		Eventually(disk.Exists).
			WithArguments("1/1.domain").
			WithTimeout(10 * time.Second).
			Should(BeFalse())
		closeDB()
	})

	It("Should split an old data file with more pointers than the seal bound into "+
		"segments, and keep the file until a delete takes each segment that names it",
		func(ctx SpecContext) {
			const n = 4097
			var (
				s    = telem.SecondTS
				ts   = make([]telem.TimeStamp, n)
				ptrs = make([]oldlayout.Pointer, 0, n+1)
			)
			for i := range n {
				ts[i] = telem.TimeStamp(i+1) * s
				if i == n-1 {
					ts[i]++
				}
				ptrs = append(ptrs, oldlayout.Pointer{
					Start:  ts[i],
					End:    ts[i] + 1,
					File:   1,
					Offset: uint32(8 * i),
					Size:   8,
				})
			}
			// The last pointer of file 1 sits after the one pointer of file 2.
			mid := telem.TimeStamp(n-1)*s + s/2
			ptrs = append(ptrs, oldlayout.Pointer{
				Start: mid,
				End:   mid + 1,
				File:  2,
				Size:  8,
			})
			slices.SortFunc(ptrs, func(a, b oldlayout.Pointer) int {
				return cmp.Compare(a.Start, b.Start)
			})
			disk := xfs.NewMem()
			Expect(oldlayout.Write(disk, oldlayout.Key{
				Channel: oldlayout.Channel{
					Name:     "time",
					Key:      1,
					IsIndex:  true,
					DataType: telem.TimestampT,
					Version:  3,
				},
				Counter:  2,
				Pointers: ptrs,
				Files: map[uint16][]byte{
					1: telem.NewSeriesV(ts...).Data,
					2: telem.NewSeriesV(mid).Data,
				},
			})).To(Succeed())
			keys := []cesium.ChannelKey{1}
			db, closeDB := openConverted(ctx, disk)
			Expect(bytesOf(ctx, db, keys)[1]).To(HaveLen(8 * (n + 1)))
			// The delete takes the first segment of file 1 and the segment of file 2,
			// whose files one unlink removes.
			Expect(db.DeleteTimeRange(ctx, keys, nil, telem.TimeRange{
				Start: ts[0],
				End:   ts[n-1],
			})).To(Succeed())
			Eventually(disk.Exists).
				WithArguments("1/2.domain").
				WithTimeout(10 * time.Second).
				Should(BeFalse())
			closeDB()
			Expect(disk.Exists("1/1.domain")).To(BeTrue())
			db, _ = openConverted(ctx, disk)
			Expect(bytesOf(ctx, db, keys)).To(Equal(map[cesium.ChannelKey][]byte{
				1: telem.NewSeriesV(ts[n-1]).Data,
			}))
			Expect(db.DeleteTimeRange(ctx, keys, nil, telem.TimeRangeMax)).To(Succeed())
			Eventually(disk.Exists).
				WithArguments("1/1.domain").
				WithTimeout(10 * time.Second).
				Should(BeFalse())
		})

	It("Should read each sample of a data file that a write goes on in inside a group "+
		"of equal stamps at its own stamp", func(ctx SpecContext) {
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "time",
				Key:      1,
				IsIndex:  true,
				DataType: telem.TimestampT,
				Version:  3,
			},
			Counter: 1,
			Pointers: []oldlayout.Pointer{
				{Start: 10, End: 51, File: 1, Size: 56},
			},
			Files: map[uint16][]byte{
				1: telem.NewSeriesV[telem.TimeStamp](10, 20, 30, 30, 30, 40, 50).Data,
			},
		}, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "data",
				Key:      2,
				Index:    1,
				DataType: telem.Uint8T,
				Version:  3,
			},
			Counter: 2,
			// File 2 goes on with the other two 30s, but its pointer starts at 31.
			Pointers: []oldlayout.Pointer{
				{Start: 10, End: 31, File: 1, Size: 3},
				{Start: 31, End: 51, File: 2, Size: 4},
			},
			Files: map[uint16][]byte{1: {1, 2, 3}, 2: {4, 5, 6, 7}},
		})).To(Succeed())
		db, _ := openConverted(ctx, disk)
		at := func(t telem.TimeStamp) []byte {
			GinkgoHelper()
			fr := MustSucceed(db.Read(ctx, telem.TimeRange{Start: t, End: t + 1}, 2))
			b := []byte{}
			for _, s := range fr.Get(2).Series {
				b = append(b, s.Data...)
			}
			return b
		}
		Expect(at(10)).To(Equal([]byte{1}))
		Expect(at(20)).To(Equal([]byte{2}))
		Expect(at(30)).To(Equal([]byte{3}))
		Expect(at(40)).To(Equal([]byte{6}))
		Expect(at(50)).To(Equal([]byte{7}))
	})
})
