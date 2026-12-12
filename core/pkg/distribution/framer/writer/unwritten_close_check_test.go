// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xcontrol "github.com/synnaxlabs/x/control"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: the close of a writer that never had control of a channel",
	func() {
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				DescribeTable(
					"Should store none of the samples that the holder wrote and did not "+
						"commit, and return no error, when the holder closes in control",
					func(ctx SpecContext, neverFirst bool) {
						db := mustOpenDBOnFS(ctx, openFS())
						idx, data := GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							cesium.Channel{
								Key:      data,
								DataType: telem.Int64T,
								Index:    idx,
							},
						)).To(Succeed())
						keys := []cesium.ChannelKey{idx, data}
						open := func(name string, auth xcontrol.Authority) *storageWriter {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, storageConfig{
								ControlSubject: xcontrol.Subject{Key: name, Name: name},
								Start:          10 * telem.SecondTS,
								Channels:       keys,
								Authorities:    []xcontrol.Authority{auth},
							}))
						}
						stored := func() []telem.Series {
							GinkgoHelper()
							fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
							return append(fr.Get(idx).Series, fr.Get(data).Series...)
						}
						holder := open("holder", 2)
						never := open("never", 1)
						MustSucceed(holder.Write(ctx, telem.MultiFrame(
							keys,
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11),
								telem.NewSeriesV[int64](1, 2),
							},
						)))
						first, second := holder, never
						if neverFirst {
							first, second = never, holder
						}
						Expect(first.Close()).To(Succeed())
						afterFirst := stored()
						Expect(second.Close()).To(Succeed())
						Expect(afterFirst).To(BeEmpty(), "after the first close")
						Expect(stored()).To(BeEmpty(), "after the second close")
					},
					Entry("when the writer without control closes first", true),
					Entry("when the holder closes first", false),
				)
			})
		}
	},
)
