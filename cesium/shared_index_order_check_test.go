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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the index of a claim that two writers share, after a commit "+
	"that skips the data channel", func() {
	DescribeTable("Should read the same stamps over each time range, and keep the "+
		"index in order when a later writer opens inside the stamps of the claim",
		func(ctx SpecContext, opts ...cesium.Option) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem(), opts...)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			types := testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)
			keys := []cesium.ChannelKey{idx, data}
			open := func(start telem.TimeStamp) (*cesium.Writer, error) {
				return db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    start * telem.SecondTS,
					Types:    types,
				})
			}
			frame := func(second int64) cesium.Frame {
				return telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesV(telem.TimeStamp(second) * telem.SecondTS),
					telem.NewSeriesV(second),
				})
			}
			stamps := func(tr telem.TimeRange) []telem.TimeStamp {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, tr, idx))
				out := make([]telem.TimeStamp, 0, fr.Get(idx).Len())
				for _, s := range fr.Get(idx).Series {
					out = append(out, s.Unmarshal[telem.TimeStamp]()...)
				}
				return out
			}
			skipData := func(k cesium.ChannelKey) bool { return k == data }
			a := MustSucceed(open(1))
			b, err := open(1)
			if err != nil {
				// A layout that refuses to share the claim cannot reach the case.
				Expect(err).To(MatchError(ContainSubstring(
					"reaches the claim of another writer from",
				)))
				Expect(a.Close(ctx)).To(Succeed())
				return
			}
			MustSucceed2(a.Write(ctx, frame(1), nil))
			MustSucceed2(b.Write(ctx, frame(2), nil))
			MustSucceed2(b.Write(ctx, frame(3), nil))
			// A controls only the index at its commit, so the commit skips the data
			// that A holds.
			_, skipped := MustSucceed2(a.Commit(ctx, skipData))
			Expect(skipped).To(BeTrue())
			Expect(a.Close(ctx)).To(Succeed())
			Expect(b.Close(ctx)).To(Succeed())
			late := (2 * telem.SecondTS).Range(4 * telem.SecondTS)
			Expect(stamps(late)).To(Equal(slices.DeleteFunc(
				stamps(telem.TimeRangeMax),
				func(s telem.TimeStamp) bool { return !late.ContainsStamp(s) },
			)))
			// A writer at 2 s may open only when the index holds no stamp from 2 s on.
			if c, err := open(2); err == nil {
				MustSucceed2(c.Write(ctx, frame(2), nil))
				MustSucceed2(c.Commit(ctx, nil))
				Expect(c.Close(ctx)).To(Succeed())
			} else {
				Expect(err).To(MatchError(ContainSubstring(
					"there is already data in the writer's time range",
				)))
			}
			all := stamps(telem.TimeRangeMax)
			for i := 1; i < len(all); i++ {
				Expect(all[i]).To(BeNumerically(">", all[i-1]), "%v", all)
			}
		},
		Entry("in the old layout"),
		Entry("in the pointer log", cesium.WithPointerLog()),
	)
})
