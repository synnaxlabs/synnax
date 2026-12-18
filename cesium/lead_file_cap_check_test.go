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
	"maps"
	"path"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// domainFileSizes returns the size of each data file under dir in fs, by path.
func domainFileSizes(fs xfs.FS, dir string) map[string]int64 {
	GinkgoHelper()
	sizes := map[string]int64{}
	for _, info := range MustSucceed(fs.List(dir)) {
		name := path.Join(dir, info.Name())
		if info.IsDir() {
			maps.Copy(sizes, domainFileSizes(fs, name))
			continue
		}
		base, ok := strings.CutSuffix(info.Name(), ".domain")
		if _, err := strconv.Atoi(base); ok && err == nil {
			sizes[name] = info.Size()
		}
	}
	return sizes
}

var _ = Describe("Check: a data writer that leads its index at each commit", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			It("Should start another data file once a file reaches the size cap",
				func(ctx SpecContext) {
					const (
						capBytes = 64
						commits  = 64
					)
					fs := openFS()
					db := mustOpenDBOnFS(
						ctx,
						fs,
						cesium.WithFileSizeCap(capBytes*telem.Byte),
					)
					index, data := GenerateChannelKey(), GenerateChannelKey()
					createWithIndex(ctx, db, index, data, telem.Int64T)
					iw := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{index},
						Clock:    index,
						Start:    10 * telem.SecondTS,
					}))
					dw := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{data},
						Clock:    index,
						Start:    10 * telem.SecondTS,
					}))
					By("Writing one sample ahead of the stamps of the index")
					MustSucceed2(dw.Write(ctx, telem.UnaryFrame(
						data,
						telem.NewSeriesV[int64](0),
					), nil))
					for i := range commits {
						stamp := 10*telem.SecondTS + telem.TimeStamp(i)*telem.SecondTS
						MustSucceed2(iw.Write(ctx, telem.UnaryFrame(
							index,
							telem.NewSeriesV(stamp),
						), nil))
						MustSucceed2(iw.Commit(ctx, nil))
						MustSucceed2(dw.Write(ctx, telem.UnaryFrame(
							data,
							telem.NewSeriesV(int64(i+1)),
						), nil))
						MustSucceed2(dw.Commit(ctx, nil))
					}
					sizes := domainFileSizes(fs, strconv.Itoa(int(data)))
					By(
						"Keeping each data file within the cap and the samples of one commit",
					)
					Expect(sizes).ToNot(BeEmpty())
					for name, size := range sizes {
						Expect(size).To(
							BeNumerically("<=", capBytes+2*8),
							"the size of the data file %s",
							name,
						)
					}
					Expect(len(sizes)).To(BeNumerically(">=", commits*8/(capBytes+2*8)))
				},
			)
		})
	}
})
