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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Repair check of a declined repair", func() {
	It("Should keep a newer head that is not complete when the repair is declined",
		func(ctx SpecContext) {
			fs := xfs.NewMem()
			opts := []cesium.Option{
				cesium.WithFS(fs),
				cesium.WithLogFileSize(minLogFileSize),
				heldIdentity(fs),
			}
			db := MustSucceed(cesium.Open(ctx, "", opts...))
			stop := StartRun(db.Run)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{idx, data}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    telem.SecondTS,
				Types: testutil.Types(
					testutil.Channel{
						Key:      idx,
						IsIndex:  true,
						DataType: telem.TimestampT,
					},
					testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
				),
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1),
				telem.NewSeriesV[int64](1),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			var newest uint64
			for _, name := range entryNames(fs, "") {
				if hex, ok := strings.CutSuffix(name, ".head"); ok {
					newest = max(newest, MustSucceed(strconv.ParseUint(hex, 16, 64)))
				}
			}
			Expect(newest).To(BeNumerically(">", 0))
			// A crash in the write of a head, before its header sector, leaves the head
			// with a zero header sector.
			cut := checkpoint.Name(newest + 1)
			Expect(xfs.WriteFile(fs, cut, make([]byte, 4096))).To(Succeed())
			Expect(checkpoint.Read(fs, newest+1)).Error().
				To(MatchError(checkpoint.ErrIncomplete))
			before := snapshotFS(fs)
			rep := MustSucceed(
				cesium.Repair(
					ctx,
					"",
					func(cesium.Report) bool { return false },
					opts...,
				),
			)
			Expect(rep.Repaired).To(BeFalse())
			Expect(snapshotFS(fs)).To(Equal(before))
		},
	)
})
