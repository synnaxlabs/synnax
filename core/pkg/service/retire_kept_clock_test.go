// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"fmt"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A read task writes daq_time, so the upgrade keeps it as a channel of its own, and its
// samples are also the times of the old samples of ai_0 and ai_1. The upgrade also
// keeps lone_time, as ai_2, the one channel that it timed, has no samples.
var _ = Describe("Time channels that the upgrade keeps", func() {
	var (
		n    testutil.Node
		l    *service.Layer
		kept channel.Key
		lone channel.Key
		data channel.Keys
		old  = []telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS}
	)
	reopen := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(l.Close(ctx)).To(Succeed())
		l = MustSucceed(layer.Open(ctx, n))
	}
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		names := []string{"daq_time", "ai_0", "ai_1", "lone_time", "ai_2"}
		stored := lo.Map(names, func(name string, i int) channelv1.Channel {
			key := hostKeyV062(n, distchannel.LocalKey(i+1))
			return channelv1.Channel{
				Name:        name,
				Leaseholder: key.Lease(),
				LocalKey:    key.LocalKey(),
				LocalIndex:  1,
				DataType:    telem.Float32T,
			}
		})
		stored[0].DataType, stored[0].IsIndex = telem.TimestampT, true
		stored[3].DataType, stored[3].IsIndex = telem.TimestampT, true
		stored[3].LocalIndex, stored[4].LocalIndex = 4, 4
		storeV062(ctx, n, nil, func([]channelv1.Channel) {})
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, lo.ToSlicePtr(stored)...)).To(Succeed())
		kept, lone = stored[0].Key(), stored[3].Key()
		data = channel.Keys{stored[1].Key(), stored[2].Key()}
		keys := []cesium.ChannelKey{uint32(kept), uint32(data[0]), uint32(data[1])}
		w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types: map[cesium.ChannelKey]telem.DataType{
				keys[0]: telem.TimestampT,
				keys[1]: telem.Float32T,
				keys[2]: telem.Float32T,
			},
			Clock: keys[0],
			Start: telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		w = MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{uint32(lone)},
			Types: map[cesium.ChannelKey]telem.DataType{
				uint32(lone): telem.TimestampT,
			},
			Clock: uint32(lone),
			Start: 20 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(
			uint32(lone), telem.NewSeriesSecondsTSV(20, 21),
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		markTaskChain(ctx, n.DB, "v62_task_drop_snapshot")
		task := uuid.New()
		Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](n.DB).Set(ctx, &taskv4.Task{
			Key:  task,
			Name: "Plant alive",
			Type: kafkaRead(false)(ctx, n.DB, task, kept, data[0]),
		})).To(Succeed())
		l = MustSucceed(layer.Open(ctx, n))
		DeferCleanup(func(ctx SpecContext) { Expect(l.Close(ctx)).To(Succeed()) })
	})
	// write writes values of key at 10 and 11 s and returns the clock of the samples.
	write := func(ctx SpecContext, key channel.Key, values telem.Series) channel.Key {
		GinkgoHelper()
		w := MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{key},
			Start:          10 * telem.SecondTS,
			ControlSubject: control.Subject{Name: "person"},
		}))
		clock := w.Clocks()[key]
		Expect(w.Write(frame.NewMulti(
			channel.Keys{clock, key},
			[]telem.Series{telem.NewSeriesSecondsTSV(10, 11), values},
		))).To(BeTrue())
		MustSucceed2(w.Commit())
		Expect(w.Close()).To(Succeed())
		return clock
	}

	DescribeTable("Should keep their samples", func(
		ctx SpecContext, change func(ctx SpecContext),
	) {
		reopen(ctx)
		change(ctx)
		Expect(readTimes(ctx, l, kept)).To(Equal(old))
		reopen(ctx)
		Expect(readTimes(ctx, l, kept)).To(Equal(old))
	},
		Entry("when new data comes", func(ctx SpecContext) {
			clock := write(ctx, data[0], telem.NewSeriesV[float32](4, 5))
			Expect(clock).ToNot(Equal(kept))
			Expect(timesOf(ctx, l, data[0])).
				To(HaveExactElements(old[0], old[1], old[2],
					10*telem.SecondTS, 11*telem.SecondTS))
		}),
		Entry("when new data comes after a change of their data type", func(
			ctx SpecContext,
		) {
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).
					ChangeDataType(ctx, kept, telem.Int64T)
			})).To(Succeed())
			reopen(ctx)
			Expect(write(ctx, data[0], telem.NewSeriesV[float32](4, 5))).
				ToNot(Equal(kept))
		}),
		Entry("when a delete takes the channels that they timed", func(
			ctx SpecContext,
		) {
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := l.Channel.NewWriter(tx)
				if err := w.Delete(ctx, data[0], false); err != nil {
					return err
				}
				return w.Delete(ctx, data[1], false)
			})).To(Succeed())
			// The next start does the storage deletes that a Core did not get to.
			reopen(ctx)
			Eventually(func(g Gomega) {
				stored, err := n.Storage.TS.Keys()
				g.Expect(err).ToNot(HaveOccurred())
				for _, s := range stored {
					g.Expect(data).ToNot(ContainElement(channel.Key(s.Key)))
				}
			}).Should(Succeed())
		}),
		Entry("when a delete takes a time range of the channels that they timed", func(
			ctx SpecContext,
		) {
			Expect(l.Framer.DeleteTimeRange(ctx, data, telem.TimeRange{
				Start: 2 * telem.SecondTS, End: 4 * telem.SecondTS,
			})).To(Succeed())
			Expect(timesOf(ctx, l, data[0])).To(Equal(old[:1]))
		}),
	)

	Describe("In a delete of more than 500 channels", func() {
		// size is the most channels that a delete takes from at once.
		const size = 500
		var others channel.Keys
		BeforeEach(func(ctx SpecContext) {
			chs := make([]channel.Channel, size)
			for i := range chs {
				chs[i] = channel.Channel{
					Name: fmt.Sprintf("other_%d", i), DataType: telem.Float32T,
				}
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(Succeed())
			others = channel.KeysFromChannels(chs)
		})

		It("Should lose their samples with those that they timed", func(
			ctx SpecContext,
		) {
			keys := slices.Concat(channel.Keys{kept}, others, data)
			Expect(l.Framer.DeleteTimeRange(ctx, keys, telem.TimeRangeMax)).
				To(Succeed())
			for _, key := range slices.Concat(channel.Keys{kept}, data) {
				Expect(timesOf(ctx, l, key)).To(BeEmpty())
			}
		})

		It("Should lose their samples with those of one on the stamps of another", func(
			ctx SpecContext,
		) {
			w := MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{lone},
				TimeOf:         data[0],
				Start:          telem.SecondTS,
				ControlSubject: control.Subject{Name: "person"},
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[lone], lone},
				[]telem.Series{
					telem.NewSeriesV(old...), telem.NewSeriesSecondsTSV(101, 102, 103),
				},
			))).To(BeTrue())
			MustSucceed2(w.Commit())
			Expect(w.Close()).To(Succeed())
			Expect(timesOf(ctx, l, lone)).To(Equal(slices.Concat(
				old, []telem.TimeStamp{20 * telem.SecondTS, 21 * telem.SecondTS},
			)))
			// The channels that are no clock leave room for one key in the first chunk.
			keys := slices.Concat(
				data, others[:size-1-len(data)], channel.Keys{kept, lone},
			)
			Expect(l.Framer.DeleteTimeRange(ctx, keys, telem.TimeRangeMax)).
				To(Succeed())
			for _, key := range slices.Concat(channel.Keys{kept, lone}, data) {
				Expect(timesOf(ctx, l, key)).To(BeEmpty())
			}
		})
	})

	It("Should take the samples that a task writes to them", func(ctx SpecContext) {
		reopen(ctx)
		clock := write(ctx, kept, telem.NewSeriesSecondsTSV(20, 21))
		Expect(clock).ToNot(Equal(kept))
		Expect(readTimes(ctx, l, kept)).To(HaveExactElements(
			old[0], old[1], old[2], 20*telem.SecondTS, 21*telem.SecondTS,
		))
		Expect(timesOf(ctx, l, kept)).To(HaveExactElements(
			old[0], old[1], old[2], 10*telem.SecondTS, 11*telem.SecondTS,
		))
		Expect(timesOf(ctx, l, data[0])).To(Equal(old))
	})
})
