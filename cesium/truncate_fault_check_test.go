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
	"strconv"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: an Open on a disk that fails the truncation of channels to "+
	"their index", func() {
	const idx = cesium.ChannelKey(1)
	data := []cesium.ChannelKey{2, 3}

	// truncateFailed matches the error of a failed truncation of the channel with key,
	// caused by cause.
	truncateFailed := func(key cesium.ChannelKey, cause error) types.GomegaMatcher {
		return SatisfyAll(
			beMarked(cesium.ErrTruncateFailed),
			beMarked(cause),
			WithTransform(func(err error) []cesium.ChannelKey {
				var keys []cesium.ChannelKey
				named, ok := xerrors.AsType[cesium.ChannelError](err)
				for ok {
					keys = append(keys, named.Key)
					named, ok = xerrors.AsType[cesium.ChannelError](named.Err)
				}
				return keys
			}, Equal([]cesium.ChannelKey{key})),
		)
	}

	// read reads the data channels from 10 s to end.
	read := func(ctx SpecContext, db *cesium.DB, end telem.TimeStamp) cesium.Frame {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, (10 * telem.SecondTS).Range(end), data...))
	}

	DescribeTable("Should open with the channels untruncated, report each channel at "+
		"each Open, and truncate them at the first Open that can",
		func(ctx SpecContext, fail func(*fault.FS), cause error) {
			disk := crashBeforeIndexSave(ctx, idx, data...)
			failingOpen := func() {
				GinkgoHelper()
				fail(disk)
				db, errs := openCollecting(ctx, disk)
				disk.Free()
				Expect(disk.Arm(fault.Config{})).To(Succeed())
				Expect(errs()).To(ConsistOf(
					truncateFailed(data[0], cause),
					truncateFailed(data[1], cause),
				))
				f := read(ctx, db, 12*telem.SecondTS+1)
				Expect(f.Count()).To(Equal(len(data)))
				for s := range f.Series() {
					Expect(s).To(MatchSeriesData(telem.NewSeriesV[int64](10, 11, 12)))
				}
				for _, key := range data {
					Expect(filesEnding(disk, key, ".tmp")).To(BeEmpty())
					Expect(filesEnding(disk, key, ".truncated")).To(BeEmpty())
				}
				Expect(db.Close(ctx)).To(Succeed())
			}
			failingOpen()
			failingOpen()
			db, errs := openCollecting(ctx, disk)
			Expect(errs()).To(BeEmpty())
			f := read(ctx, db, 16*telem.SecondTS)
			Expect(f.Count()).To(Equal(len(data)))
			for s := range f.Series() {
				Expect(s.TimeRange).To(Equal(
					(10 * telem.SecondTS).Range(12*telem.SecondTS + 1),
				))
				Expect(s).To(MatchSeriesData(telem.NewSeriesV[int64](10, 11, 12)))
			}
			for _, key := range data {
				Expect(filesEnding(disk, key, ".tmp")).To(BeEmpty())
				quarantined := filesEnding(disk, key, ".truncated")
				Expect(quarantined).To(HaveLen(1))
				Expect(xfs.ReadFile(
					disk,
					strconv.Itoa(int(key))+"/"+quarantined[0],
				)).To(Equal(telem.NewSeriesV[int64](13, 14, 15).Data))
			}
			Expect(db.Close(ctx)).To(Succeed())
		},
		Entry("on a full disk", func(disk *fault.FS) { disk.Fill(0) }, syscall.ENOSPC),
		Entry("on a disk whose syncs fail", func(disk *fault.FS) {
			Expect(disk.Arm(fault.Config{SyncErrorRate: 1})).To(Succeed())
		}, syscall.EIO),
	)
})
