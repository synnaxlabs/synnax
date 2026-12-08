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
	"bytes"
	"context"
	"io"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// headComplete reports whether the head of generation 2 has its header sector.
func headComplete(fs xfs.FS) (bool, error) {
	f, err := fs.Open("0000000000000002.head", os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	b := make([]byte, 8)
	_, err = f.ReadAt(b, 0)
	if err = errors.Combine(err, f.Close()); errors.Is(err, io.EOF) {
		return false, nil
	}
	return bytes.Equal(b, []byte("CSCHKPT\x00")), err
}

// switchLog commits synced samples of clock in db until the head of log 2 is complete
// in fs. It commits at once to three quarters of log 1, where the log switches, then
// one sample per poll, as commits on a memory file system outrun the write of the head.
// The logs of db must be size bytes.
func switchLog(
	ctx context.Context,
	db *cesium.DB,
	fs xfs.FS,
	clock cesium.ChannelKey,
	size int64,
) {
	GinkgoHelper()
	w, commit := openClock(ctx, db, clock)
	second := telem.TimeStamp(1)
	for ; int64(second) < size/4*3/log.BlockSize; second++ {
		Expect(commit(second)).To(Succeed())
	}
	Eventually(func() (bool, error) {
		if err := commit(second); err != nil {
			return false, err
		}
		second++
		return headComplete(fs)
	}).WithTimeout(time.Minute).Should(BeTrue())
	Expect(w.Close()).To(Succeed())
}

var _ = Describe("Delete on the pointer log, broken by a head", func() {
	It("Should close a writer after a reopen that replays a Tombstone over a sealed "+
		"segment of the head", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db, closeDB := breakOpen(ctx, fs, cesium.WithLogFileSize(log.FileSize))
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: breakIdx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key: breakData, Index: breakIdx, DataType: telem.Int64T,
			},
		)).To(Succeed())
		breakWrite(ctx, db, 10, 11)
		breakWrite(ctx, db, 20, 21, 22)
		switchLog(ctx, db, fs, 1_000, log.FileSize)
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{breakData},
			(0 * telem.SecondTS).Range(15*telem.SecondTS),
		)).To(Succeed())
		closeDB()
		db, closeDB = breakOpen(ctx, fs, cesium.WithLogFileSize(log.FileSize))
		Expect(breakValues(ctx, db)).To(Equal([]int64{20, 21, 22}))
		keys := []cesium.ChannelKey{breakIdx, breakData}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    breakIdx,
			Start:    30 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(30, 31),
			telem.NewSeriesV[int64](30, 31),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		Expect(breakValues(ctx, db)).To(Equal([]int64{20, 21, 22, 30, 31}))
		closeDB()
	})

	It("Should keep the cuts of a Tombstone that the head of the next log covers",
		func(ctx SpecContext) {
			fs := xfs.NewMem()
			db, closeDB := breakOpen(ctx, fs, cesium.WithLogFileSize(log.FileSize))
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{
					Key: breakIdx, IsIndex: true,
					DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key: breakData, Index: breakIdx,
					DataType: telem.Int64T,
				},
			)).To(Succeed())
			breakWrite(ctx, db, 10, 11, 12, 13, 14, 15, 16)
			breakWrite(ctx, db, 20, 21, 22)
			keys := []cesium.ChannelKey{breakIdx, breakData}
			Expect(db.DeleteTimeRange(
				ctx, keys, (12 * telem.SecondTS).Range(15*telem.SecondTS),
			)).To(Succeed())
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{breakData},
				(21 * telem.SecondTS).Range(22*telem.SecondTS),
			)).To(Succeed())
			switchLog(ctx, db, fs, 1_000, log.FileSize)
			closeDB()
			db, closeDB = breakOpen(ctx, fs, cesium.WithLogFileSize(log.FileSize))
			Expect(breakValues(ctx, db)).
				To(Equal([]int64{10, 11, 15, 16, 20, 22}))
			Expect(db.DeleteTimeRange(
				ctx, keys, (11 * telem.SecondTS).Range(16*telem.SecondTS),
			)).To(Succeed())
			breakWrite(ctx, db, 12, 13)
			Expect(breakValues(ctx, db)).
				To(Equal([]int64{10, 12, 13, 16, 20, 22}))
			closeDB()
			db, closeDB = breakOpen(ctx, fs, cesium.WithLogFileSize(log.FileSize))
			Expect(breakValues(ctx, db)).
				To(Equal([]int64{10, 12, 13, 16, 20, 22}))
			closeDB()
		})
})
