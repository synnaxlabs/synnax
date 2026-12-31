// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channels of one time group in two projects", func() {
	const global, stand3, stand4 = "", "stand_3", "stand_4"
	// units holds the key of each project, and nil for the global channels.
	var units map[string]*project.Key
	BeforeEach(func(ctx SpecContext) {
		units = map[string]*project.Key{global: nil}
		for _, unit := range []string{stand3, stand4} {
			p := project.Project{Name: uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Project.NewWriter(tx).Create(ctx, &p)
			})).To(Succeed())
			units[unit] = &p.Key
		}
	})
	create := func(ctx SpecContext, dt telem.DataType, unit string) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{
			Handle:     UniqueChannelName(),
			DataType: dt,
			Project:  units[unit],
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch.Key()
	}
	move := func(ctx SpecContext, key channel.Key, unit string) {
		GinkgoHelper()
		act := channel.NewRemoveAction(channel.RemovePayload{Key: "project"})
		if p := units[unit]; p != nil {
			act = channel.NewSetAction(channel.SetPayload{
				Path:  []string{"project"},
				Value: *p,
			})
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := channelSvc.NewWriter(tx).Apply(ctx, key, act)
			return err
		})).To(Succeed())
	}
	// write stores one sample of stamps and value at the second at, on one clock.
	write := func(ctx SpecContext, stamps, value channel.Key, at telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
			Start:          at * telem.SecondTS,
			Keys:           channel.Keys{stamps, value},
			ControlSubject: testSubject,
		}))
		clock := w.Clocks()[value]
		Expect(w.Clocks()[stamps]).To(Equal(clock))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{clock, stamps, value},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(at),
				telem.NewSeriesSecondsTSV(at),
				telem.NewSeriesV(float32(at)),
			},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	}

	DescribeTable(
		"Should keep the time of a data channel without its timestamp channel",
		func(ctx SpecContext, stampsIn, valueIn, stampsTo, valueTo string) {
			stamps := create(ctx, telem.TimestampT, stampsIn)
			value := create(ctx, telem.Float32T, valueIn)
			write(ctx, stamps, value, 10)
			if stampsTo != stampsIn {
				move(ctx, stamps, stampsTo)
			}
			if valueTo != valueIn {
				move(ctx, value, valueTo)
			}
			write(ctx, stamps, value, 20)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, stamps, false)
			})).To(Succeed())
			it := MustSucceed(framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
				Keys:   channel.Keys{value},
				Bounds: telem.TimeRangeMax,
			}))
			var (
				times  []telem.TimeStamp
				values []float32
			)
			for ok := it.SeekFirst() && it.Next(telem.TimeSpanMax); ok; ok = it.Next(
				telem.TimeSpanMax,
			) {
				for _, s := range it.Value().TimeOf(value).Series {
					times = append(times, s.Unmarshal[telem.TimeStamp]()...)
				}
				for _, s := range it.Value().Get(value).Series {
					values = append(values, s.Unmarshal[float32]()...)
				}
			}
			Expect(it.Close()).To(Succeed())
			Expect(times).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS, 20 * telem.SecondTS,
			}))
			Expect(values).To(Equal([]float32{10, 20}))
		},
		Entry("when a data channel moves to Global", stand3, stand3, stand3, global),
		Entry("when a global data channel is new", stand3, global, stand3, global),
		Entry("when a timestamp channel moves into a project",
			global, global, stand3, global),
		Entry("when each is in a project of its own", stand4, stand3, stand4, stand3),
	)
})
