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
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units", func() {
	// units returns the unit of each stored series of key.
	units := func(ctx context.Context, db *testDB, key channel.Key) []uint16 {
		GinkgoHelper()
		k := cesium.ChannelKey(key)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, k))
		return lo.Map(fr.Get(k).Series, func(s telem.Series, _ int) uint16 {
			return s.Unit
		})
	}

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
		db.setUnit(pressure, 7)
		db.setUnit(force, 3)
		write(10)
		db.setUnit(pressure, 8)
		write(20)
		Expect(units(ctx, db, pressure)).To(Equal([]uint16{7, 8}))
		Expect(units(ctx, db, force)).To(HaveEach(uint16(3)))
		Expect(units(ctx, db, count)).To(HaveEach(BeZero()))
		Expect(units(ctx, db, clock)).To(HaveEach(BeZero()))
	},
		Entry("through the shared writer of a session", writer.ModePersistStream),
		Entry("through the writer of each clock", writer.ModePersistOnly),
	)

	It("Should store the samples of a writer that waits for a change of the unit in "+
		"the new unit", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		key := channel.Key(db.createStored(ctx, telem.Float64T))
		release := MustSucceed(db.svc.ClaimUnit(key))
		opened := make(chan *writer.Writer, 1)
		go func() {
			defer GinkgoRecover()
			opened <- MustSucceed(db.svc.Open(
				context.WithoutCancel(ctx),
				writer.Config{
					ControlSubject:   testSubject,
					Keys:             channel.Keys{key},
					Start:            10 * telem.SecondTS,
					EnableAutoCommit: new(false),
					Sync:             new(true),
				},
			))
		}()
		Consistently(opened).ShouldNot(Receive())
		db.setUnit(key, 7)
		release()
		w := receive(ctx, opened)
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[key], key},
			[]telem.Series{telem.NewSeriesSecondsTSV(10), telem.NewSeriesV(1.5)},
		))).To(BeTrue())
		MustCommit(w)
		Expect(w.Close()).To(Succeed())
		Expect(units(ctx, db, key)).To(Equal([]uint16{7}))
	})
})
