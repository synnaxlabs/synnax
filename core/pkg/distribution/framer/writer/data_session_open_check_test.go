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
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	xcontrol "github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a second session on a data channel that another session "+
	"writes without its index", func() {
	DescribeTable(
		"Should open the second session, give it control, and commit its "+
			"samples",
		func(ctx SpecContext, pointerLog bool, start telem.TimeStamp) {
			db := openTestDB(ctx, fs.NewMem(), pointerLog)
			idx, data := db.createIndexed(ctx, telem.Int64T)
			open := func(
				name string,
				key cesium.ChannelKey,
				authority xcontrol.Authority,
				start telem.TimeStamp,
			) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, storageConfig{
					ControlSubject: xcontrol.Subject{Key: name, Name: name},
					Channels:       []cesium.ChannelKey{key},
					Authorities:    []xcontrol.Authority{authority},
					Start:          start,
				})).w
			}
			stamps := make([]telem.TimeStamp, 20)
			for i := range stamps {
				stamps[i] = telem.TimeStamp(20 + i)
			}
			clock := open("clock", idx, 100, 20*telem.SecondTS)
			Expect(clock.Write(frame.NewUnary(
				channel.Key(idx),
				telem.NewSeriesSecondsTSV(stamps...),
			))).To(BeTrue())
			_, authorized := MustSucceed2(clock.Commit())
			Expect(authorized).To(BeTrue())
			values := func(v ...int64) frame.Frame {
				return frame.NewUnary(channel.Key(data), telem.NewSeriesV(v...))
			}
			driver := open("driver", data, 200, 20*telem.SecondTS)
			Expect(driver.Write(values(1, 2, 3))).To(BeTrue())
			console := open("console", data, 100, start)
			Expect(console.SetAuthority(writer.Config{
				Keys:           channel.Keys{channel.Key(data)},
				Authorities:    []xcontrol.Authority{250},
				ControlSubject: xcontrol.Subject{Key: "console", Name: "console"},
			})).To(Succeed())
			Expect(console.Write(values(7))).To(BeTrue())
			_, authorized = MustSucceed2(console.Commit())
			Expect(authorized).To(BeTrue())
			Expect(console.Close()).To(Succeed())
			Expect(driver.Close()).To(Succeed())
			Expect(clock.Close()).To(Succeed())
		},
		Entry("at the start of the first, on the old layout", false, 20*telem.SecondTS),
		Entry("at the start of the first, on the pointer log", true, 20*telem.SecondTS),
		Entry(
			"after the start of the first, on the old layout",
			false,
			30*telem.SecondTS,
		),
		Entry(
			"after the start of the first, on the pointer log",
			true,
			30*telem.SecondTS,
		),
		Entry(
			"inside the written stretch of the first, on the old layout",
			false,
			21*telem.SecondTS,
		),
		Entry(
			"inside the written stretch of the first, on the pointer log",
			true,
			21*telem.SecondTS,
		),
	)
})
