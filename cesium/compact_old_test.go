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
	"maps"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// oldFilesOf returns the paths of the old data files under fs.
func oldFilesOf(fs xfs.FS) []string {
	GinkgoHelper()
	var olds []string
	for name := range filesOf(fs) {
		n, ok := strings.CutSuffix(path.Base(name), ".domain")
		if _, err := strconv.ParseUint(n, 10, 16); ok && err == nil {
			olds = append(olds, name)
		}
	}
	slices.Sort(olds)
	return olds
}

var _ = Describe("Copies of old data files", func() {
	const (
		oldIndex cesium.ChannelKey = 1
		oldData  cesium.ChannelKey = 2
		// oldSamples is a count whose Float64 samples take 8 blocks.
		oldSamples = 8 * blockSamples
	)
	var (
		disk xfs.FS
		errs *errorLog
	)
	BeforeEach(func() { disk, errs = xfs.NewMem(), &errorLog{} })
	roomy := func() telem.Size { return math.MaxInt64 }
	// open opens disk with fast copies, and with the option when room is not nil.
	open := func(
		ctx context.Context,
		room func() telem.Size,
		opts ...cesium.Option,
	) (*cesium.DB, func()) {
		GinkgoHelper()
		opts = append(
			[]cesium.Option{
				cesium.WithGCConfig(cesium.GCConfig{Rate: math.MaxInt64}),
				errs.handler(),
			},
			opts...,
		)
		if room != nil {
			opts = append(opts, cesium.WithVersion0Rewritable(room))
		}
		return openConverted(ctx, disk, opts...)
	}
	stamp := func(i int) telem.TimeStamp { return telem.TimeStamp(i+1) * telem.SecondTS }
	// write writes to disk, in the old layout, the index and the data channel with a
	// sample at each of n seconds from second 1 on, each channel in one file.
	write := func(n int) {
		GinkgoHelper()
		stamps, values := make([]telem.TimeStamp, n), make([]float64, n)
		for i := range n {
			stamps[i], values[i] = stamp(i), float64(i)
		}
		ptrs := []oldlayout.Pointer{{
			Start: stamp(0), End: stamp(n-1) + 1, File: 1, Size: uint32(8 * n),
		}}
		Expect(oldlayout.Write(disk, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "time",
				Key:      oldIndex,
				IsIndex:  true,
				DataType: telem.TimestampT,
				Version:  3,
			},
			Counter:  1,
			Pointers: ptrs,
			Files:    map[uint16][]byte{1: telem.NewSeries(stamps).Data},
		}, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "data",
				Key:      oldData,
				Index:    oldIndex,
				DataType: telem.Float64T,
				Version:  3,
			},
			Counter:  1,
			Pointers: ptrs,
			Files:    map[uint16][]byte{1: telem.NewSeries(values).Data},
		})).To(Succeed())
	}
	keys := []cesium.ChannelKey{oldIndex, oldData}

	It("Should replace each old data file with files of new data and keep each sample",
		func(ctx SpecContext) {
			write(oldSamples)
			db, closeDB := open(ctx, nil)
			held := bytesOf(ctx, db, keys)
			closeDB()
			Expect(oldFilesOf(disk)).To(Equal([]string{"1/1.domain", "2/1.domain"}))
			db, closeDB = open(ctx, roomy)
			Eventually(func() []string { return oldFilesOf(disk) }).Should(BeEmpty())
			Expect(bytesOf(ctx, db, keys)).To(Equal(held))
			closeDB()
			db, closeDB = open(ctx, roomy)
			Expect(bytesOf(ctx, db, keys)).To(Equal(held))
			closeDB()
			Expect(errs.sent()).To(BeEmpty())
		})

	It("Should change no file of the old layout without the option",
		func(ctx SpecContext) {
			write(oldSamples)
			before := filesOf(disk)
			db, closeDB := open(ctx, nil)
			Expect(db.DeleteTimeRange(
				ctx,
				keys,
				nil,
				stamp(0).Range(stamp(oldSamples/2)),
			)).To(Succeed())
			closeDB()
			_, closeDB = open(ctx, nil)
			closeDB()
			after := filesOf(disk)
			maps.DeleteFunc(after, func(name string, _ []byte) bool {
				_, old := before[name]
				return !old
			})
			Expect(after).To(Equal(before))
		})

	It("Should give back the space of a delete from an old data file",
		func(ctx SpecContext) {
			write(oldSamples)
			db, closeDB := open(ctx, nil)
			Expect(db.DeleteTimeRange(
				ctx,
				keys,
				nil,
				stamp(0).Range(stamp(oldSamples/2)),
			)).To(Succeed())
			held := bytesOf(ctx, db, keys)
			before := MustSucceed(db.DiskSize(ctx))
			closeDB()
			db, _ = open(ctx, roomy)
			Eventually(func() []string { return oldFilesOf(disk) }).Should(BeEmpty())
			Expect(bytesOf(ctx, db, keys)).To(Equal(held))
			Eventually(func() telem.Size { return MustSucceed(db.DiskSize(ctx)) }).
				Should(BeNumerically("<", before*3/4))
		})
})
