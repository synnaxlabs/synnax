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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units", func() {
	DescribeTable("Should store the samples of each channel in the unit that the "+
		"channel has when the writer opens", func(ctx SpecContext, mode writer.Mode) {
		var (
			db       = mustOpenDBOnFS(ctx, fs.NewMem())
			pressure = channel.Key(db.createStored(ctx, telem.Float64T))
			force    = channel.Key(db.createStored(ctx, telem.Float64T))
			count    = channel.Key(db.createStored(ctx, telem.Float64T))
			keys     = channel.Keys{pressure, force, count}
			clock    channel.Key
		)
		setUnit := func(key channel.Key, unit uint16) {
			db.mu.Lock()
			defer db.mu.Unlock()
			ch := db.stored[key]
			ch.Unit = unit
			db.stored[key] = ch
		}
		write := func(second telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject:   testSubject,
				Keys:             keys,
				Start:            second * telem.SecondTS,
				Mode:             mode,
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			clock = w.Clocks()[pressure]
			value := telem.NewSeriesV(float64(second))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{clock, pressure, force, count},
				[]telem.Series{telem.NewSeriesSecondsTSV(second), value, value, value},
			))).To(BeTrue())
			MustCommit(w)
			Expect(w.Close()).To(Succeed())
		}
		units := func(key channel.Key) []uint16 {
			GinkgoHelper()
			k := cesium.ChannelKey(key)
			var out []uint16
			for _, s := range MustSucceed(
				db.Read(ctx, telem.TimeRangeMax, k),
			).Get(k).Series {
				out = append(out, s.Unit)
			}
			return out
		}
		setUnit(pressure, 7)
		setUnit(force, 3)
		write(10)
		setUnit(pressure, 8)
		write(20)
		Expect(units(pressure)).To(Equal([]uint16{7, 8}))
		Expect(units(force)).To(HaveEach(uint16(3)))
		Expect(units(count)).To(HaveEach(BeZero()))
		Expect(units(clock)).To(HaveEach(BeZero()))
	},
		Entry("through the shared writer of a session", writer.ModePersistStream),
		Entry("through the writer of each clock", writer.ModePersistOnly),
	)
})
