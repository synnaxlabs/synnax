// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package migrate_test

import (
	"fmt"
	"maps"
	"path"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/testdata"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// telemetry returns the contents of every file under dir in fs other than channel
// metadata.
func telemetry(fs xfs.FS, dir string) map[string][]byte {
	GinkgoHelper()
	files := make(map[string][]byte)
	for _, info := range MustSucceed(fs.List(dir)) {
		name := path.Join(dir, info.Name())
		if info.IsDir() {
			maps.Copy(files, telemetry(fs, name))
		} else if info.Name() != "meta.json" {
			files[name] = MustSucceed(xfs.ReadFile(fs, name))
		}
	}
	return files
}

var _ = Describe("Migration Test", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var (
				db *cesium.DB
				fs xfs.FS
			)
			BeforeEach(func() { fs = openFS() })
			Specify("V1 to current", func(ctx SpecContext) {
				By("Making a copy of an unversioned database")
				sourceFS := MustSucceed(xfs.Default.Sub("../testdata/v1/db-data"))
				destFS := fs
				Expect(xfs.CopyDir(sourceFS, destFS, "")).To(Succeed())
				before := telemetry(fs, "")

				By("Opening the V1 database in V2")
				db = MustSucceed(
					cesium.Open(
						ctx,
						"",
						cesium.WithFS(fs),
						cesium.WithInstrumentation(PanicLogger()),
					),
				)

				By("Asserting that the version got migrated and the format is correct")
				for _, ch := range testdata.Channels {
					chInDB, err := db.RetrieveChannel(ctx, ch.Key)
					// Cesium opens nothing in the directory of a virtual channel.
					if ch.Key == testdata.LegacyRateKey || ch.Virtual {
						Expect(err).To(MatchError(query.ErrNotFound))
						continue
					} else {
						Expect(err).ToNot(HaveOccurred())
					}
					Expect(chInDB.Version).To(Equal(channel.VersionCurrent))
					Expect(chInDB.IsIndex).To(Equal(ch.IsIndex))
				}

				Expect(db.Close(ctx)).To(Succeed())

				By("Asserting that the migration left the telemetry untouched")
				after := telemetry(fs, "")
				for name, data := range before {
					Expect(after).To(HaveKeyWithValue(name, data), name)
				}
			})

			Specify("Should read a channel whose meta file holds a name", func(
				ctx SpecContext,
			) {
				open := func() *cesium.DB {
					GinkgoHelper()
					return MustSucceed(cesium.Open(
						ctx,
						"",
						cesium.WithFS(fs),
						cesium.WithInstrumentation(PanicLogger()),
					))
				}
				db = open()
				idx, data := GenerateChannelKey(), GenerateChannelKey()
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
					cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
				)).To(Succeed())
				keys := []cesium.ChannelKey{idx, data}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    telem.SecondTS,
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV[int64](1, 2, 3),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(db.Close(ctx)).To(Succeed())
				old := fmt.Sprintf(
					`{"name":"Faraday","data_type":"int64","key":%d,"index":%d,`+
						`"is_index":false,"virtual":false,"concurrency":0,"version":3}`,
					data,
					idx,
				)
				Expect(xfs.WriteFile(
					MustSucceed(fs.Sub(strconv.Itoa(int(data)))),
					"meta.json",
					[]byte(old),
				)).To(Succeed())

				db = DeferCloseContext(open())
				frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
				Expect(SeriesAt(frame, 0)).
					To(MatchSeriesData(telem.NewSeriesV[int64](1, 2, 3)))
			})
		})
	}
})
