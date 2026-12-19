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
	"maps"
	"path"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/testdata"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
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
				idx, data := GenerateChannelKey(), GenerateChannelKey()
				stamps := telem.NewSeriesSecondsTSV(1, 2, 3)
				values := telem.NewSeriesV[int64](1, 2, 3)
				key := func(ch oldlayout.Channel, s telem.Series) oldlayout.Key {
					return oldlayout.Key{
						Channel: ch,
						Counter: 1,
						Files:   map[uint16][]byte{1: s.Data},
						Pointers: []oldlayout.Pointer{{
							TimeRange: telem.SecondTS.Range(3*telem.SecondTS + 1),
							File:      1,
							Size:      uint32(len(s.Data)),
						}},
					}
				}
				Expect(oldlayout.Write(
					fs,
					key(oldlayout.Channel{
						Name:     "Time",
						DataType: telem.TimestampT,
						Key:      idx,
						Index:    idx,
						IsIndex:  true,
						Version:  3,
					}, stamps),
					key(oldlayout.Channel{
						Name:     "Faraday",
						DataType: telem.Int64T,
						Key:      data,
						Index:    idx,
						Version:  3,
					}, values),
				)).To(Succeed())
				db = MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(fs),
					cesium.WithInstrumentation(PanicLogger()),
				))
				stop := StartRun(db.Run)
				DeferCleanup(func(ctx SpecContext) {
					stop()
					Expect(db.Close(ctx)).To(Succeed())
				})
				frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
				Expect(SeriesAt(frame, 0)).To(MatchSeriesData(values))
			})
		})
	}
})
