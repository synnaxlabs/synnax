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
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Switch at open", func() {
	const (
		idx cesium.ChannelKey = 1
		i32 cesium.ChannelKey = 2
		n                     = 40
		// partSize is under the size of the sealed segment records of the converted
		// head, and over the size of each head after a switch.
		partSize = 512 * telem.Byte
		asked    = "asked for a switch that moves the sealed segment records of the " +
			"head to a part"
	)
	var (
		keys   = []cesium.ChannelKey{idx, i32}
		disk   *fault.FS
		stamps []telem.TimeStamp
		ints   []int32
	)
	BeforeEach(func() {
		disk = MustSucceed(fault.New(fault.Config{}))
		stamps, ints = make([]telem.TimeStamp, 0, n), make([]int32, 0, n)
		for i := range n {
			stamps = append(stamps, telem.TimeStamp(i+1)*telem.SecondTS)
			ints = append(ints, int32(i+1))
		}
		// A v0.62 root of commits of 5 samples in small files gives each key several
		// old files, and so several segments: one commit per file of the index, and
		// two per file of the data channel.
		index := oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "time",
				Key:      idx,
				IsIndex:  true,
				DataType: telem.TimestampT,
				Version:  3,
			},
			Files: map[uint16][]byte{},
		}
		data := oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "data",
				Key:      i32,
				Index:    idx,
				DataType: telem.Int32T,
				Version:  3,
			},
			Files: map[uint16][]byte{},
		}
		for c := 0; c < n; c += 5 {
			tr := stamps[c].Range(stamps[c+4] + 1)
			file := uint16(c/5 + 1)
			index.Files[file] = telem.NewSeries(stamps[c : c+5]).Data
			index.Pointers = append(index.Pointers, oldlayout.Pointer{
				TimeRange: tr,
				File:      file,
				Size:      40,
			})
			file = uint16(c/10 + 1)
			data.Pointers = append(data.Pointers, oldlayout.Pointer{
				TimeRange: tr,
				File:      file,
				Offset:    uint32(len(data.Files[file])),
				Size:      20,
			})
			data.Files[file] = append(
				data.Files[file],
				telem.NewSeries(ints[c:c+5]).Data...,
			)
		}
		index.Counter, data.Counter = uint32(len(index.Files)), uint32(len(data.Files))
		Expect(oldlayout.Write(disk, index, data)).To(Succeed())
		disk.Writeback()
	})

	// expected returns the bytes of each key after a write of the first count samples.
	expected := func(count int) map[cesium.ChannelKey][]byte {
		return map[cesium.ChannelKey][]byte{
			idx: telem.NewSeries(stamps[:count]).Data,
			i32: telem.NewSeries(ints[:count]).Data,
		}
	}
	// switched waits until the state of the DB on fs, which logs to logs, takes the
	// parts
	// of the head of generation. It checks that the sealed segment records of the head
	// are within the part size and that fs holds a part.
	switched := func(fs xfs.FS, logs *observer.ObservedLogs, generation uint64) {
		GinkgoHelper()
		(&heads{logs: logs}).await(generation)
		_, s := MustSucceed2(checkpoint.Read(fs, generation))
		_, over := checkpoint.Oversized(s, int(partSize))
		Expect(over).To(BeFalse())
		Expect(MustSucceed(fs.List(""))).To(ContainElement(WithTransform(
			func(info xfs.FileInfo) bool { return strings.HasSuffix(info.Name(), ".part") },
			BeTrue(),
		)))
	}

	It("Should move the sealed segment records of a converted head over the part "+
		"size to a part after the first open, and ask for no switch at a reopen",
		func(ctx SpecContext) {
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			db, closeDB := openConverted(
				ctx,
				disk,
				cesium.WithPartSize(partSize),
				cesium.WithInstrumentation(ins),
			)
			Expect(logs.FilterMessage(asked).All()).To(HaveExactElements(
				WithTransform(
					func(e observer.LoggedEntry) map[string]any { return e.ContextMap() },
					SatisfyAll(
						HaveLen(3),
						HaveKeyWithValue("head", uint64(1)),
						HaveKeyWithValue(
							"sealed_size",
							BeNumerically(">", int64(partSize)),
						),
						HaveKeyWithValue("restart", true),
					),
				),
			))
			switched(disk, logs, 2)
			Expect(bytesOf(ctx, db, keys)).To(Equal(expected(n)))
			closeDB()
			ins, logs = ObservedInstrumentation(zapcore.DebugLevel)
			db, closeDB = openConverted(
				ctx,
				disk,
				cesium.WithPartSize(partSize),
				cesium.WithInstrumentation(ins),
			)
			Expect(logs.FilterMessage(asked).Len()).To(BeZero())
			Expect(bytesOf(ctx, db, keys)).To(Equal(expected(n)))
			closeDB()
		})

	It("Should ask for the switch again at the open after a crash before the switch "+
		"of the first open", func(ctx SpecContext) {
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		db := openDBOnFS(
			ctx,
			disk,
			cesium.WithPartSize(partSize),
			cesium.WithInstrumentation(ins),
		)
		Expect(logs.FilterMessage(asked).Len()).To(Equal(1))
		// No Run, so no switch: the crash finds head 1 alone.
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(image.Exists(checkpoint.Name(1))).To(BeTrue())
		Expect(image.Exists(checkpoint.Name(2))).To(BeFalse())
		ins, logs = ObservedInstrumentation(zapcore.DebugLevel)
		db, closeDB := openConverted(
			ctx,
			image,
			cesium.WithPartSize(partSize),
			cesium.WithInstrumentation(ins),
		)
		Expect(logs.FilterMessage(asked).Len()).To(Equal(1))
		switched(image, logs, 2)
		Expect(bytesOf(ctx, db, keys)).To(Equal(expected(n)))
		closeDB()
	})

	It("Should ask for no switch at the open of a converted head within the part size",
		func(ctx SpecContext) {
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			db, closeDB := openConverted(ctx, disk, cesium.WithInstrumentation(ins))
			Expect(logs.FilterMessage(asked).Len()).To(BeZero())
			Expect(bytesOf(ctx, db, keys)).To(Equal(expected(n)))
			closeDB()
			Expect(disk.Exists(checkpoint.Name(2))).To(BeFalse())
		})

	It("Should log no Restart at an open with an open segment, so that a writer that "+
		"takes over the segment commits, and switch at its commit",
		func(ctx SpecContext) {
			var (
				mu   sync.Mutex
				errs []error
			)
			onError := cesium.WithErrorHandler(func(err error) {
				mu.Lock()
				defer mu.Unlock()
				errs = append(errs, err)
			})
			more := func(count int) {
				GinkgoHelper()
				for range count {
					stamps = append(
						stamps,
						telem.TimeStamp(len(stamps)+1)*telem.SecondTS,
					)
					ints = append(ints, int32(len(ints)+1))
				}
			}
			// A writer close leaves its segment open for the next writer.
			db, closeDB := openConverted(ctx, disk, onError)
			more(5)
			writePair(ctx, db, stamps[n:], ints[n:])
			closeDB()
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			db, closeDB = openConverted(
				ctx,
				disk,
				cesium.WithPartSize(partSize),
				cesium.WithInstrumentation(ins),
				onError,
			)
			Expect(logs.FilterMessage(asked).All()).To(HaveExactElements(
				WithTransform(
					func(e observer.LoggedEntry) map[string]any { return e.ContextMap() },
					SatisfyAll(
						HaveLen(3),
						HaveKeyWithValue("head", uint64(1)),
						HaveKeyWithValue(
							"sealed_size",
							BeNumerically(">", int64(partSize)),
						),
						HaveKeyWithValue("restart", false),
					),
				),
			))
			more(5)
			writePair(ctx, db, stamps[n+5:], ints[n+5:])
			switched(disk, logs, 2)
			Expect(bytesOf(ctx, db, keys)).To(Equal(expected(n + 10)))
			closeDB()
			mu.Lock()
			defer mu.Unlock()
			Expect(errors.Join(errs...)).To(Succeed())
		})
})

// writePair writes stamps to the index key 1 and ints to its data key 2 in commits of 5
// samples.
func writePair(
	ctx SpecContext,
	db *cesium.DB,
	stamps []telem.TimeStamp,
	ints []int32,
) {
	GinkgoHelper()
	keys := []cesium.ChannelKey{1, 2}
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    1,
		Start:    stamps[0],
		Types:    testutil.Types(withIndex(1, 2, telem.Int32T)...),
	}))
	for c := 0; c < len(stamps); c += 5 {
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps[c : c+5]),
			telem.NewSeries(ints[c : c+5]),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	Expect(w.Close(ctx)).To(Succeed())
}
