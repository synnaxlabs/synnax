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
	"slices"
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// crashBeforeIndexSave returns the disk that a crash leaves between the saves of the
// data channels and their index idx: each data channel holds the int64 samples 10 to 15
// at 10 s to 15 s, and idx has stamps only to 12 s.
func crashBeforeIndexSave(
	ctx SpecContext,
	idx cesium.ChannelKey,
	data ...cesium.ChannelKey,
) *fault.FS {
	GinkgoHelper()
	keys := append([]cesium.ChannelKey{idx}, data...)
	frame := func(seconds ...telem.TimeStamp) cesium.Frame {
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			values[i] = int64(s)
		}
		series := make([]telem.Series, 0, 1+len(data))
		// NewSeriesSecondsTSV scales seconds in place, so it runs after the copy.
		series = append(series, telem.NewSeriesSecondsTSV(seconds...))
		for range data {
			series = append(series, telem.NewSeriesV(values...))
		}
		return telem.MultiFrame(keys, series)
	}
	disk := MustSucceed(fault.New(fault.Config{}))
	db := openDBOnFS(ctx, disk)
	stop := StartRun(db.Run)
	chs := make([]cesium.Channel, 0, 1+len(data))
	chs = append(
		chs,
		cesium.Channel{Key: idx, DataType: telem.TimestampT, IsIndex: true},
	)
	for _, key := range data {
		chs = append(
			chs,
			cesium.Channel{Key: key, DataType: telem.Int64T, Index: idx},
		)
	}
	Expect(db.CreateChannel(ctx, chs...)).To(Succeed())
	Expect(db.Write(ctx, 1*telem.SecondTS, frame(1, 2))).To(Succeed())
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Start:    10 * telem.SecondTS,
		Mode:     cesium.WriterModePersistStream,
	}))
	mustWrite(ctx, w, frame(10, 11, 12))
	mustCommit(ctx, w)
	// A delete saves the domains of the channels that it names.
	Expect(db.DeleteTimeRange(
		ctx,
		keys,
		(1 * telem.SecondTS).Range(2*telem.SecondTS),
	)).To(Succeed())
	mustWrite(ctx, w, frame(13, 14, 15))
	mustCommit(ctx, w)
	Expect(db.DeleteTimeRange(
		ctx,
		data,
		(2 * telem.SecondTS).Range(3*telem.SecondTS),
	)).To(Succeed())
	disk.Writeback()
	image := MustSucceed(disk.Crash(fault.CrashConfig{}))
	Expect(w.Close()).To(Succeed())
	stop()
	Expect(db.Close()).To(Succeed())
	return image
}

// openCollecting opens a DB on disk, and returns a function that returns each error
// that its error handler got.
func openCollecting(ctx SpecContext, disk xfs.FS) (*cesium.DB, func() []error) {
	GinkgoHelper()
	var (
		mu   sync.Mutex
		errs []error
	)
	db := openDBOnFS(ctx, disk, cesium.WithErrorHandler(func(err error) {
		mu.Lock()
		defer mu.Unlock()
		errs = append(errs, err)
	}))
	return db, func() []error {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(errs)
	}
}

// filesEnding returns the names in the directory of key that end in suffix.
func filesEnding(disk xfs.FS, key cesium.ChannelKey, suffix string) []string {
	GinkgoHelper()
	var names []string
	for _, info := range MustSucceed(disk.List(strconv.Itoa(int(key)))) {
		if strings.HasSuffix(info.Name(), suffix) {
			names = append(names, info.Name())
		}
	}
	return names
}
