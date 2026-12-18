// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package oldlayout_test

import (
	"context"
	"path"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// files returns the bytes of each file under fs by its path.
func files(fs xfs.FS) map[string][]byte {
	GinkgoHelper()
	out := make(map[string][]byte)
	var walk func(dir string)
	walk = func(dir string) {
		for _, info := range MustSucceed(fs.List(dir)) {
			name := path.Join(dir, info.Name())
			if info.IsDir() {
				walk(name)
				continue
			}
			out[name] = MustSucceed(xfs.ReadFile(fs, name))
		}
	}
	walk("")
	return out
}

// fixture returns a root that Cesium at core/v0.62.0 wrote. one-writer holds an index
// (1), an int32 key (2), and a string key (3) timed by it, with a file size cap of 48
// bytes: 40 samples of one writer in commits of 5, where sample i has the stamp i + 1
// seconds, the int32 i + 1, and a string of i % 7 + 1 bytes of x. three-samples holds
// an index (1) and a float64 key (2) timed by it, with one commit of three samples:
// the stamps 1, 2, and 3 seconds and the values 1, 2, and 3. no-samples holds an index
// (1) and a float64 key (2) timed by it with no samples, and a virtual key (3).
func fixture(name string) xfs.FS {
	GinkgoHelper()
	return MustSucceed(xfs.Default.Sub(path.Join("testdata/v0.62.0", name)))
}

// open opens a DB on the old layout in fs.
func open(ctx context.Context, fs xfs.FS, opts ...cesium.Option) *cesium.DB {
	GinkgoHelper()
	return MustSucceed(cesium.Open(ctx, "", append(opts, cesium.WithFS(fs))...))
}

// writeOneWriter writes the samples of one-writer through the old open path of Cesium
// to fs.
func writeOneWriter(ctx context.Context, fs xfs.FS) {
	GinkgoHelper()
	db := open(ctx, fs, cesium.WithFileSizeCap(48*telem.Byte))
	Expect(db.CreateChannel(
		ctx,
		cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: 2, Index: 1, DataType: telem.Int32T},
		cesium.Channel{Key: 3, Index: 1, DataType: telem.StringT},
	)).To(Succeed())
	const n = 40
	var (
		stamps = make([]telem.TimeStamp, n)
		ints   = make([]int32, n)
		strs   = make([]string, n)
	)
	for i := range n {
		stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
		ints[i] = int32(i + 1)
		strs[i] = strings.Repeat("x", i%7+1)
	}
	keys := []cesium.ChannelKey{1, 2, 3}
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Start:    stamps[0],
	}))
	for c := 0; c < n; c += 5 {
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps[c : c+5]),
			telem.NewSeries(ints[c : c+5]),
			telem.NewSeries(strs[c : c+5]),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	Expect(w.Close(ctx)).To(Succeed())
	Expect(db.Close(ctx)).To(Succeed())
}

// writeNoSamples writes the channels of no-samples that Cesium still creates, all but
// the virtual key, through the old open path of Cesium to fs.
func writeNoSamples(ctx context.Context, fs xfs.FS) {
	GinkgoHelper()
	db := open(ctx, fs)
	Expect(db.CreateChannel(
		ctx,
		cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: 2, Index: 1, DataType: telem.Float64T},
	)).To(Succeed())
	Expect(db.Close(ctx)).To(Succeed())
}

// writeThreeSamples writes the samples of three-samples through the old open path of
// Cesium to fs.
func writeThreeSamples(ctx context.Context, fs xfs.FS) {
	GinkgoHelper()
	db := open(ctx, fs)
	Expect(db.CreateChannel(
		ctx,
		cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: 2, Index: 1, DataType: telem.Float64T},
	)).To(Succeed())
	keys := []cesium.ChannelKey{1, 2}
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Start:    telem.SecondTS,
	}))
	MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
		telem.NewSeriesSecondsTSV(1, 2, 3),
		telem.NewSeriesV(1.0, 2.0, 3.0),
	}), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
	Expect(db.Close(ctx)).To(Succeed())
}

var _ = Describe("Old layout", func() {
	It("Should read a key with no data file and a virtual key of the fixture",
		func() {
			keys := MustSucceed(oldlayout.Read(fixture("no-samples")))
			Expect(keys).To(HaveLen(3))
			for _, k := range keys {
				Expect(k.Counter).To(BeZero())
				Expect(k.Pointers).To(BeEmpty())
				Expect(k.Files).To(BeEmpty())
				Expect(k.Leftovers).To(BeEmpty())
			}
			Expect(keys[2].Channel.Virtual).To(BeTrue())
		})

	DescribeTable("Should refuse to write a virtual key that holds data", func(
		k oldlayout.Key,
	) {
		k.Channel = oldlayout.Channel{Key: 3, Virtual: true, DataType: telem.Float64T}
		mem := xfs.NewMem()
		Expect(oldlayout.Write(mem, k)).
			To(MatchError("virtual key 3 holds a counter, pointers, or data files"))
		Expect(files(mem)).To(BeEmpty())
	},
		Entry("a counter", oldlayout.Key{Counter: 1}),
		Entry("pointers", oldlayout.Key{Pointers: []oldlayout.Pointer{{File: 1}}}),
		Entry("data files", oldlayout.Key{Files: map[uint16][]byte{1: {1}}}),
	)

	It("Should read each other file of a virtual key as a leftover", func() {
		mem := xfs.NewMem()
		virtual := oldlayout.Key{
			Channel: oldlayout.Channel{Key: 3, Virtual: true, DataType: telem.Float64T},
			Files:   map[uint16][]byte{},
			Leftovers: map[string][]byte{
				"1.domain":       {1},
				"counter.domain": {1, 0, 0, 0},
				"index.domain":   {2},
			},
		}
		Expect(oldlayout.Write(mem, virtual)).To(Succeed())
		Expect(oldlayout.Read(mem)).To(Equal([]oldlayout.Key{virtual}))
	})

	It("Should read the channels, counters, pointers, and files of the fixture",
		func(ctx SpecContext) {
			keys := MustSucceed(oldlayout.Read(fixture("one-writer")))
			Expect(keys).To(HaveLen(3))
			idx, i32 := keys[0], keys[1]
			Expect(idx.Channel).To(Equal(oldlayout.Channel{
				Name:     "time",
				DataType: telem.TimestampT,
				Key:      1,
				Index:    1,
				IsIndex:  true,
				Version:  3,
			}))
			Expect(idx.Counter).To(Equal(uint32(5)))
			Expect(idx.Pointers).To(HaveLen(4))
			Expect(idx.Pointers[0]).To(Equal(oldlayout.Pointer{
				Start: telem.SecondTS,
				End:   10*telem.SecondTS + 1,
				File:  1,
				Size:  80,
			}))
			Expect(idx.Files).To(HaveLen(5))
			Expect(idx.Files[5]).To(BeEmpty())
			Expect(i32.Channel.Index).To(Equal(cesium.ChannelKey(1)))
			Expect(i32.Pointers).To(HaveLen(3))
			Expect(i32.Pointers[2].Size).To(Equal(uint32(40)))
		})

	DescribeTable("Should write each fixture again byte for byte", func(
		ctx SpecContext,
		name string,
	) {
		mem := xfs.NewMem()
		keys := MustSucceed(oldlayout.Read(fixture(name)))
		Expect(oldlayout.Write(mem, keys...)).To(Succeed())
		Expect(files(mem)).To(Equal(files(fixture(name))))
	},
		Entry("one writer", "one-writer"),
		Entry("three samples", "three-samples"),
		Entry("no samples", "no-samples"),
	)

	DescribeTable("Should write the root of the old open path byte for byte, which "+
		"differs from v0.62.0 only in its names and delete-intents", func(
		ctx SpecContext,
		name string,
		write func(context.Context, xfs.FS),
	) {
		old := xfs.NewMem()
		write(ctx, old)
		got := files(old)
		// The old open path also writes delete-intents, which v0.62 lacks.
		Expect(got).To(HaveKey("delete-intents"))
		delete(got, "delete-intents")
		// Cesium no longer stores the name of a channel, so the old open path writes
		// meta.json with no name. The writer writes the same root once the names of
		// the fixture are cleared.
		keys := MustSucceed(oldlayout.Read(fixture(name)))
		for i := range keys {
			keys[i].Channel.Name = ""
		}
		// Cesium no longer creates a virtual channel, so the old open path writes none.
		keys = slices.DeleteFunc(keys, func(k oldlayout.Key) bool {
			return k.Channel.Virtual
		})
		mem := xfs.NewMem()
		Expect(oldlayout.Write(mem, keys...)).To(Succeed())
		Expect(got).To(Equal(files(mem)))
		for file, b := range files(fixture(name)) {
			if path.Base(file) != "meta.json" {
				Expect(got).To(HaveKeyWithValue(file, b))
			}
		}
	},
		Entry("one writer", "one-writer", writeOneWriter),
		Entry("three samples", "three-samples", writeThreeSamples),
		Entry("no samples", "no-samples", writeNoSamples),
	)

	It("Should write meta.json with no name when the channel has none", func() {
		mem := xfs.NewMem()
		Expect(oldlayout.Write(mem, oldlayout.Key{Channel: oldlayout.Channel{
			DataType: telem.TimestampT,
			Key:      1,
			Index:    1,
			IsIndex:  true,
			Version:  3,
		}})).To(Succeed())
		Expect(xfs.ReadFile(mem, "1/meta.json")).To(Equal([]byte(
			`{"data_type":"timestamp","key":1,"index":1,"is_index":true,` +
				`"virtual":false,"concurrency":0,"version":3}`,
		)))
	})

	It("Should write the leftovers of an old compaction again byte for byte",
		func(ctx SpecContext) {
			old, mem := xfs.NewMem(), xfs.NewMem()
			keys := MustSucceed(oldlayout.Read(fixture("one-writer")))
			keys[1].Leftovers["2.domain_temp"] = keys[1].Files[2]
			keys[1].Leftovers["2.domain_gc"] = []byte{1, 2, 3}
			delete(keys[1].Files, 2)
			Expect(oldlayout.Write(old, keys...)).To(Succeed())
			again := MustSucceed(oldlayout.Read(old))
			Expect(again[1].Leftovers).To(HaveLen(2))
			Expect(again[1].Files).ToNot(HaveKey(uint16(2)))
			Expect(oldlayout.Write(mem, again...)).To(Succeed())
			Expect(files(mem)).To(Equal(files(old)))
		})

	It("Should keep the meta.json that a directory holds, as the old layout writes it "+
		"once", func(ctx SpecContext) {
		mem := xfs.NewMem()
		keys := MustSucceed(oldlayout.Read(fixture("one-writer")))
		Expect(oldlayout.Write(mem, keys...)).To(Succeed())
		renamed := keys[0]
		renamed.Channel.Name = "other"
		Expect(oldlayout.Write(mem, renamed)).To(Succeed())
		Expect(files(mem)).To(Equal(files(fixture("one-writer"))))
	})

	DescribeTable("Should refuse a torn file of a key", func(file, msg string) {
		mem := xfs.NewMem()
		keys := MustSucceed(oldlayout.Read(fixture("one-writer")))
		Expect(oldlayout.Write(mem, keys...)).To(Succeed())
		name := path.Join("2", file)
		b := MustSucceed(xfs.ReadFile(mem, name))
		Expect(xfs.WriteFile(mem, name, b[:len(b)-1])).To(Succeed())
		Expect(oldlayout.Read(mem)).Error().To(MatchError(msg))
	},
		Entry(
			"counter.domain",
			"counter.domain",
			"counter.domain of key 2 holds 3 bytes, not 4",
		),
		Entry(
			"index.domain",
			"index.domain",
			"index.domain of key 2 holds 77 bytes, not whole pointers of 26",
		),
	)

	It("Should sync nothing, so a crash can lose every write", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		keys := MustSucceed(oldlayout.Read(fixture("one-writer")))
		// The directory of each key is durable, so only a sync could keep a write.
		for _, k := range keys {
			MustSucceed(disk.Sub(strconv.FormatUint(uint64(k.Channel.Key), 10)))
		}
		disk.Writeback()
		Expect(oldlayout.Write(disk, keys...)).To(Succeed())
		image := MustSucceed(disk.Crash(fault.CrashConfig{RunKey: 1}))
		Expect(files(image)).To(BeEmpty())
		disk.Writeback()
		Expect(files(MustSucceed(disk.Crash(fault.CrashConfig{RunKey: 1})))).
			To(Equal(files(fixture("one-writer"))))
	})
})
