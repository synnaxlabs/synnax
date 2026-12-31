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
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// largePart is a length of a part file above which the part is not packed, so that the
// part does not tell the clock of a key without a read of its records.
const largePart = 70_000

var _ = Describe("Users of the stored keys", func() {
	const clock1, clock2, timed = 2000, 3000, 450
	var (
		disk          *FaultyFS
		faults        chan error
		db            *cesium.DB
		closeDB       func()
		users, users2 []cesium.ChannelKey
	)
	open := func(ctx SpecContext) {
		db, closeDB = openConverted(
			ctx,
			disk,
			cesium.WithPartSize(telem.Byte),
			// The check pass logs a record of each key that it checked. At this rate
			// it ends no check, so only the part names the keys.
			cesium.WithGCConfig(rewrite.GCConfig{Rate: telem.Byte}),
			cesium.WithErrorHandler(func(err error) {
				select {
				case faults <- err:
				default:
				}
			}),
		)
	}
	of := func(clock cesium.ChannelKey) []cesium.ChannelKey {
		GinkgoHelper()
		for _, k := range MustSucceed(db.Keys()) {
			if k.Key == clock {
				return k.Users
			}
		}
		Fail("storage does not hold the clock")
		return nil
	}
	// old returns the old files of a channel with samples at 1 and 2 seconds.
	old := func(key, index cesium.ChannelKey) oldlayout.Key {
		data := telem.NewSeriesSecondsTSV(1, 2)
		if key != index {
			data = telem.NewSeriesV[int64](1, 2)
		}
		return oldlayout.Key{
			Channel: oldlayout.Channel{
				Key:      key,
				Index:    index,
				IsIndex:  key == index,
				DataType: data.DataType,
				Version:  3,
			},
			Counter: 1,
			Files:   map[uint16][]byte{1: data.Data},
			Pointers: []oldlayout.Pointer{{
				TimeRange: telem.SecondTS.Range(2*telem.SecondTS + 1),
				File:      1,
				Size:      uint32(len(data.Data)),
			}},
		}
	}
	BeforeEach(func(ctx SpecContext) {
		disk, faults = WrapFaultyFS(xfs.NewMem()), make(chan error, 64)
		users = make([]cesium.ChannelKey, 0, timed)
		users2 = make([]cesium.ChannelKey, 0, timed)
		root := make([]oldlayout.Key, 0, 2*timed+2)
		root = append(root, old(clock1, clock1), old(clock2, clock2))
		for i := range cesium.ChannelKey(timed) {
			// The keys of the two clocks lie between each other.
			users, users2 = append(users, 2*i+1), append(users2, 2*i+2)
			root = append(root, old(2*i+1, clock1), old(2*i+2, clock2))
		}
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		open(ctx)
		// The conversion leaves records above the part size, which move to a part.
		Eventually(func(g Gomega) {
			var length int64
			for _, info := range MustSucceed(disk.List("")) {
				if strings.HasSuffix(info.Name(), ".part") {
					length = max(length, info.Size())
				}
			}
			g.Expect(length).To(BeNumerically(">", largePart))
		}).WithTimeout(EventuallyTimeout).Should(Succeed())
	})

	It("Should name the keys that a clock times, and no other key of a large part",
		func(ctx SpecContext) {
			Expect(of(clock1)).To(Equal(users))
			Expect(of(clock2)).To(Equal(users2))
			Expect(of(users[0])).To(BeEmpty())
			closeDB()
			open(ctx)
			Expect(of(clock1)).To(Equal(users))
			Expect(of(clock2)).To(Equal(users2))
			Expect(faults).ToNot(Receive())
		})

	It("Should find the clocks of a delete of many keys with few reads of a part",
		func(ctx SpecContext) {
			closeDB()
			// The DB keeps the parts that it wrote in memory, and a new one reads them.
			open(ctx)
			db.SetRecordedClocks(nil)
			var reads atomic.Int64
			disk.SetOptions(WithFailWhere(FaultOpReadAt, func(name string) bool {
				if strings.HasSuffix(name, ".part") {
					reads.Add(1)
				}
				return false
			}))
			Expect(db.Clocks(ctx, slices.Concat(users, users2), telem.TimeRangeMax)).
				To(Equal([]cesium.ChannelKey{clock1, clock2}))
			Expect(reads.Load()).To(BeNumerically("<", timed/4))
		})

	It("Should leave out a key whose samples a delete removed", func(ctx SpecContext) {
		Expect(db.DeleteTimeRange(
			ctx, users[:1], nil, telem.TimeRangeMax,
		)).To(Succeed())
		Expect(of(clock1)).To(Equal(users[1:]))
		Expect(of(clock2)).To(Equal(users2))
	})

	It("Should report a part that it cannot read, and leave out the keys that only "+
		"it names", func(ctx SpecContext) {
		closeDB()
		// The DB keeps the parts that it wrote in memory, and a new one reads them.
		open(ctx)
		disk.SetOptions(WithFailReadAt(partNames(disk)...))
		Expect(of(clock1)).To(BeEmpty())
		Eventually(faults).Should(Receive(SatisfyAll(
			MatchError(ErrFault),
			MatchError(cesium.ErrPartReadFailed),
		)))
		disk.SetOptions()
		Expect(of(clock1)).To(Equal(users))
	})
})
