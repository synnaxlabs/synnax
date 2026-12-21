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
	"path"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a writer that holds a segment that a delete emptied", func() {
	DescribeTable(
		"Should seal the segment at the close of the writer, so its files go "+
			"with no switch of the log",
		func(ctx SpecContext, failSync bool) {
			// Only segment syncs fail: the log can sync the mark of the delete after
			// the close starts, and a fault on that sync fails the log instead.
			var faults syncFaults
			fs := MustSucceed(fault.New(fault.Config{}))
			faulty := syncFaultFS{FS: fs, faults: &faults}
			db := openDBOnFS(ctx, faulty, cesium.WithPointerLog())
			stop := StartRun(db.Run)
			keys := []cesium.ChannelKey{metaIndexCh.Key, metaDataCh.Key}
			types := testutil.Types(metaIndexCh, metaDataCh)
			// segments returns the segment files in the directories of keys.
			segments := func() []string {
				GinkgoHelper()
				var out []string
				for _, key := range keys {
					dir := channelKeyToPath(key)
					for _, name := range entryNames(fs, dir) {
						if strings.HasSuffix(name, ".seg") {
							out = append(out, path.Join(dir, name))
						}
					}
				}
				return out
			}
			values := func() []float64 {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
				series := fr.Get(metaDataCh.Key).Series
				out := make([]float64, 0, len(series))
				for _, s := range series {
					out = append(out, s.Unmarshal[float64]()...)
				}
				return out
			}
			open := func(start telem.TimeStamp) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    metaIndexCh.Key,
					Start:    start * telem.SecondTS,
					Types:    types,
				}))
			}
			first := open(10)
			MustSucceed2(first.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV(1.0, 2.0, 3.0),
			}), nil))
			MustSucceed2(first.Commit(ctx, nil))
			Expect(first.Close(ctx)).To(Succeed())
			written := segments()
			Expect(written).ToNot(BeEmpty())
			// The next writer takes over the open segments of the first, which a delete
			// then empties.
			next := open(20)
			Expect(db.DeleteTimeRange(ctx, keys, nil, telem.NewRangeSeconds(0, 15))).
				To(Succeed())
			Expect(values()).To(BeEmpty())
			if !failSync {
				Expect(next.Close(ctx)).To(Succeed())
			} else {
				MustSucceed2(next.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(20, 21),
					telem.NewSeriesV(4.0, 5.0),
				}), nil))
				faults.segmentSyncs.Store(true)
				Expect(next.Close(ctx)).To(MatchError(errSyncFault))
				faults.segmentSyncs.Store(false)
			}
			Eventually(segments).
				ShouldNot(ContainElement(BeElementOf(written)))
			Expect(values()).To(BeEmpty())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			db = openDBOnFS(ctx, fs, cesium.WithPointerLog())
			Expect(values()).To(BeEmpty())
			Expect(db.Close(ctx)).To(Succeed())
		},
		Entry("when the next writer writes nothing", false),
		Entry(
			"when the sync of the samples that the next writer does not commit fails "+
				"at its close",
			true,
		),
	)
})
