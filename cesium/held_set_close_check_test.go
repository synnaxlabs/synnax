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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// The steps of a writer of the data channels d1 and d2 of a clock that a second writer
// writes. The clock writes its stamps before the first step and commits them at
// heldClockCommits.
const (
	// heldWriteBoth writes 1 and 2 to both channels.
	heldWriteBoth = "write 1 2"
	// heldWriteSkipD1 and heldWriteSkipD2 write 3 and 4 to both channels, with a skip
	// that holds d1 or d2.
	heldWriteSkipD1 = "write 3 4, skip d1"
	heldWriteSkipD2 = "write 3 4, skip d2"
	// heldWriteSkipBoth writes 3 and 4 to both channels, with a skip that holds both.
	heldWriteSkipBoth = "write 3 4, skip both"
	// heldCommit commits before the clock commits, and holds the commit.
	heldCommit = "held commit"
	// heldCommitSkipD2 commits before the clock commits, with a skip that holds d2.
	heldCommitSkipD2 = "held commit, skip d2"
	// heldClockCommits commits the stamps of the clock.
	heldClockCommits = "clock commits"
	// heldStampedCommit commits after the clock commits.
	heldStampedCommit = "stamped commit"
	// heldStampedCommitSkipD2 commits after the clock commits, with a skip that holds
	// d2.
	heldStampedCommitSkipD2 = "stamped commit, skip d2"
)

var _ = Describe("Check: Close of a writer of two data channels after a held commit",
	func() {
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				var (
					db *cesium.DB
					// mu guards reports, the errors that the DB reported.
					mu      sync.Mutex
					reports []error
				)
				BeforeEach(func() {
					DeferCleanup(func() { db = nil })
				})
				BeforeEach(func(ctx SpecContext) {
					reports = nil
					db = openDBOnFS(ctx, openFS(), cesium.WithErrorHandler(
						func(err error) {
							mu.Lock()
							defer mu.Unlock()
							reports = append(reports, err)
						},
					))
					DeferCleanup(
						func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) },
					)
					StartRun(db.Run)
				})
				DescribeTable(
					"Should store at Close the samples that a held commit asked for and "+
						"the clock stamped, with no error, and report once the samples "+
						"that it asked for and the clock never stamped",
					func(
						ctx SpecContext,
						steps []string,
						stamps int,
						reportCount int,
						want1, want2 []int64,
					) {
						idx := GenerateChannelKey()
						d1, d2 := GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{Key: d1, Index: idx, DataType: telem.Int64T},
							cesium.Channel{Key: d2, Index: idx, DataType: telem.Int64T},
						)).To(Succeed())
						open := func(keys ...cesium.ChannelKey) *cesium.Writer {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: keys,
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
						}
						iw, dw := open(idx), open(d1, d2)
						seconds := make([]telem.TimeStamp, stamps)
						for i := range seconds {
							seconds[i] = telem.TimeStamp(10 + i)
						}
						MustSucceed2(iw.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{idx},
							[]telem.Series{telem.NewSeriesSecondsTSV(seconds...)},
						), nil))
						skipOf := func(key cesium.ChannelKey) func(cesium.ChannelKey) bool {
							return func(k cesium.ChannelKey) bool { return k == key }
						}
						write := func(skip func(cesium.ChannelKey) bool, v ...int64) {
							GinkgoHelper()
							MustSucceed2(dw.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{d1, d2},
								[]telem.Series{
									telem.NewSeriesV(v...),
									telem.NewSeriesV(v...),
								},
							), skip))
						}
						for _, step := range steps {
							By(step)
							switch step {
							case heldWriteBoth:
								write(nil, 1, 2)
							case heldWriteSkipD1:
								write(skipOf(d1), 3, 4)
							case heldWriteSkipD2:
								write(skipOf(d2), 3, 4)
							case heldWriteSkipBoth:
								write(
									func(cesium.ChannelKey) bool { return true },
									3,
									4,
								)
							case heldCommit:
								end, skipped := MustSucceed2(dw.Commit(ctx, nil))
								Expect(end).To(Equal(10 * telem.SecondTS))
								Expect(skipped).To(BeFalse())
							case heldCommitSkipD2:
								end, skipped := MustSucceed2(dw.Commit(ctx, skipOf(d2)))
								Expect(end).To(BeZero())
								Expect(skipped).To(BeTrue())
							case heldClockCommits:
								Expect(MustSucceed2(iw.Commit(ctx, nil))).To(Equal(
									telem.TimeStamp(10+stamps-1)*telem.SecondTS + 1,
								))
							case heldStampedCommit:
								Expect(MustSucceed2(dw.Commit(ctx, nil))).To(
									Equal(13*telem.SecondTS + 1),
								)
							case heldStampedCommitSkipD2:
								end, skipped := MustSucceed2(dw.Commit(ctx, skipOf(d2)))
								Expect(end).To(BeZero())
								Expect(skipped).To(BeTrue())
							default:
								Fail("unknown step " + step)
							}
						}
						Expect(dw.Close(ctx)).To(Succeed())
						Expect(iw.Close(ctx)).To(Succeed())
						mu.Lock()
						Expect(reports).To(HaveLen(reportCount), "the reports")
						mu.Unlock()
						stored := func(key cesium.ChannelKey) []int64 {
							GinkgoHelper()
							fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
							out := make([]int64, 0, 4)
							for _, s := range fr.Get(key).Series {
								out = append(out, s.Unmarshal[int64]()...)
							}
							return out
						}
						Expect(stored(d1)).To(Equal(want1), "the samples of d1")
						Expect(stored(d2)).To(Equal(want2), "the samples of d2")
					},
					Entry(
						"when a write skips d2 before the held commit, and the clock "+
							"stamps every sample",
						[]string{
							heldWriteBoth,
							heldWriteSkipD2,
							heldCommit,
							heldClockCommits,
						},
						4,
						0,
						[]int64{1, 2, 3, 4},
						[]int64{1, 2},
					),
					Entry(
						"when a write skips d2 before the held commit, and the clock "+
							"stamps only the samples of both channels",
						[]string{
							heldWriteBoth,
							heldWriteSkipD2,
							heldCommit,
							heldClockCommits,
						},
						2,
						1,
						[]int64{1, 2},
						[]int64{1, 2},
					),
					Entry(
						"when a write lands in d2 and skips d1 after the held commit, and "+
							"the clock stamps every sample",
						[]string{
							heldWriteBoth,
							heldCommit,
							heldWriteSkipD1,
							heldClockCommits,
						},
						4,
						0,
						[]int64{1, 2},
						[]int64{1, 2},
					),
					Entry(
						"when a write skips d2 before the held commit, and a commit after "+
							"the clock stamps every sample",
						[]string{
							heldWriteBoth,
							heldWriteSkipD2,
							heldCommit,
							heldClockCommits,
							heldStampedCommit,
						},
						4,
						0,
						[]int64{1, 2, 3, 4},
						[]int64{1, 2},
					),
					Entry(
						"when skip holds d2 at the held commit, and the clock stamps "+
							"every sample",
						[]string{heldWriteBoth, heldCommitSkipD2, heldClockCommits},
						4,
						0,
						[]int64{1, 2},
						[]int64{},
					),
					Entry(
						"when a write lands in d2 after the held commit, and a second "+
							"held commit promises d2 again",
						[]string{
							heldWriteBoth,
							heldCommit,
							heldWriteSkipD1,
							heldCommit,
							heldClockCommits,
						},
						4,
						0,
						[]int64{1, 2},
						[]int64{1, 2, 3, 4},
					),
					Entry(
						"when a write that skips both channels follows the held commit",
						[]string{
							heldWriteBoth,
							heldCommit,
							heldWriteSkipBoth,
							heldClockCommits,
						},
						4,
						0,
						[]int64{1, 2},
						[]int64{1, 2},
					),
					Entry(
						"when a write lands in d2 after the held commit, and a commit "+
							"after the clock skips d2",
						[]string{
							heldWriteBoth,
							heldCommit,
							heldWriteSkipD1,
							heldClockCommits,
							heldStampedCommitSkipD2,
						},
						4,
						0,
						[]int64{1, 2},
						[]int64{1, 2},
					),
				)
			})
		}
	},
)
