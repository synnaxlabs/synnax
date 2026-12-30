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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Check: a rewrite whose Replace the log refuses", func() {
	It("Should read every live sample after the restart that the failed log needs",
		func(ctx SpecContext) {
			const (
				idx  cesium.ChannelKey = 1
				data cesium.ChannelKey = 2
				n                      = 1 << 19
			)
			mem := xfs.NewMem()
			var (
				faults syncFaults
				errs   errorLog
			)
			fs := syncFaultFS{FS: mem, faults: &faults}
			fake := timetestutil.NewClock(time.Unix(0, 0))
			open := func(fs xfs.FS) *cesium.DB {
				GinkgoHelper()
				return MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(fs),
					heldIdentity(fs),
					cesium.WithClock(fake),
					errs.handler(),
					cesium.WithGCConfig(rewrite.GCConfig{Rate: 1 << 20}),
				))
			}
			stamp := func(i int) telem.TimeStamp {
				return telem.TimeStamp(i+1) * telem.SecondTS
			}
			db := open(fs)
			stop := GoRun(ctx, db.Run)
			types := testutil.Types(withIndex(idx, data, telem.Int64T)...)
			write := func(first int, values []int64) {
				GinkgoHelper()
				stamps := make([]telem.TimeStamp, len(values))
				for i := range stamps {
					stamps[i] = stamp(first + i)
				}
				keys := []cesium.ChannelKey{idx, data}
				Expect(commitOn(
					ctx, db, idx, stamp(first), types,
					telem.MultiFrame(
						keys,
						[]telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						},
					),
				)).To(Succeed())
			}
			values := make([]int64, n)
			for i := range values {
				values[i] = int64(i)
			}
			// The second write seals the segment of the first.
			write(0, values)
			write(1<<22, []int64{-1})
			// The compactor first encodes the sealed clock, a second of the clock for
			// each MiB it reads. The delete waits until the encode replaces the file of
			// the clock, so that the Replace the log refuses is the one of data.
			sealed := segments(mem, 1)[0]
			Eventually(func() bool {
				fake.Advance(time.Second)
				return MustSucceed(mem.Exists(sealed))
			}).Should(BeFalse())
			// The switch timer is the one timer before the delete. The delete leaves
			// the
			// segment above the dead share, and its rewrite takes three jobs of 1 MiB,
			// each of which waits a second of the clock.
			Eventually(fake.Pending).Should(Equal(1))
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data},
				nil,
				stamp(0).Range(stamp(1<<17)),
			)).To(Succeed())
			Eventually(fake.Pending).Should(Equal(2))
			faults.logSyncs.Store(true)
			Eventually(func() []error {
				fake.Advance(time.Second)
				return errs.sent()
			}).Should(ContainElement(MatchError(cesium.ErrLogSyncFailed)))
			// The log fails at the sync of the entry of the Replace, after the write of
			// its frame.
			failure := SatisfyAll(
				MatchError(ContainSubstring(
					"log 1 failed, and no entry is durable until a restart",
				)),
				MatchError(errSyncFault),
			)
			Expect(stop()).To(failure)
			Expect(db.Close(ctx)).To(failure)
			// A restart reads the log as the failed sync left it.
			re := open(mem)
			stop = GoRun(ctx, re.Run)
			Expect(
				readValues[int64](ctx, re, data),
			).To(Equal(append(values[1<<17:], -1)))
			Expect(stop()).To(Succeed())
			Expect(re.Close(ctx)).To(Succeed())
		})
})
