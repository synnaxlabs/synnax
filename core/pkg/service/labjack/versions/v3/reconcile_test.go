// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3_test

import (
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func v3Analog(port string, rng float64, negChan *uint16) v3.ReadChannel {
	return v3.ReadChannel{Variant: v3.AnalogReadChannel{
		BaseReadChannel: v3.BaseReadChannel{Key: port, Port: port},
		Range:           rng,
		NegChan:         negChan,
		Scale:           task.Scale{Variant: task.NoneScale{}},
	}}
}

var _ = Describe("ReadReconcileMigration", func() {
	It("Should reconcile and log each stored channel that breaks the rules", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		stored := v3.ReadConfig{Key: uuid.New(), Channels: []v3.ReadChannel{
			v3Analog("AIN0", 10, new(uint16(1))),
			v3Analog("AIN2", 10, new(uint16(127))),
			v3Analog("AIN3", 10, new(uint16(4))),
			v3Analog("AIN4", -1, nil),
		}}
		Expect(
			gorp.NewCreate[uuid.UUID, *v3.ReadConfig]().Entry(&stored).Exec(ctx, db),
		).
			To(Succeed())
		ins, logs := observe()
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: ins,
			DB:              db,
			Namespace:       "labjack_read_config",
			Migrations:      []gorp.Migration{v3.ReadReconcileMigration},
		})).To(Succeed())
		var got v3.ReadConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *v3.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *v3.ReadConfig](stored.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		Expect(got.Channels).To(Equal([]v3.ReadChannel{
			v3Analog("AIN0", 10, new(uint16(1))),
			v3Analog("AIN2", 10, new(uint16(3))),
			v3Analog("AIN3", 10, nil),
			v3Analog("AIN4", 10, nil),
		}))
		changed := logs.FilterMessage("reconciled a LabJack read channel").All()
		Expect(changed).To(HaveLen(3))
		Expect(changed[0].ContextMap()).To(And(
			HaveKeyWithValue("config", stored.Key.String()),
			HaveKeyWithValue("channel", "AIN2"),
		))
	})
})

var _ = Describe("PairOf", func() {
	DescribeTable("Should return the differential pair of a port",
		func(port string, pair uint16) {
			got, ok := v3.PairOf(port)
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(pair))
		},
		Entry("an even base port", "AIN2", uint16(3)),
		Entry("AIN12", "AIN12", uint16(13)),
		Entry("a Mux80 positive", "AIN64", uint16(72)),
		Entry("the last Mux80 positive", "AIN119", uint16(127)),
	)

	DescribeTable("Should report a port with no differential pair",
		func(port string) {
			_, ok := v3.PairOf(port)
			Expect(ok).To(BeFalse())
		},
		Entry("an odd base port", "AIN3"),
		Entry("AIN13", "AIN13"),
		Entry("a Mux80 negative", "AIN56"),
		Entry("a port without the AIN prefix", "DIO2"),
		Entry("digits that do not parse", "AINx"),
	)
})

var _ = Describe("ReconcileReadChannels", func() {
	It("Should return the indices of the channels it changes", func() {
		channels := []v3.ReadChannel{
			v3Analog("AIN0", 10, new(uint16(1))),
			v3Analog("AIN1", math.NaN(), nil),
			v3Analog("AIN2", math.Inf(1), nil),
			{Variant: v3.ThermocoupleReadChannel{
				BaseReadChannel: v3.BaseReadChannel{Key: "tc", Port: "AIN4"},
				NegChan:         new(uint16(9)),
				Scale:           task.Scale{Variant: task.NoneScale{}},
			}},
			{Variant: v3.DigitalReadChannel{
				BaseReadChannel: v3.BaseReadChannel{Key: "di", Port: "DIO0"},
			}},
		}
		Expect(v3.ReconcileReadChannels(channels)).To(Equal([]int{1, 2, 3}))
		Expect(channels[1].Variant).To(HaveField("Range", BeNumerically("==", 10)))
		Expect(channels[2].Variant).To(HaveField("Range", BeNumerically("==", 10)))
		Expect(negChanOf(channels[3])).To(HaveValue(BeEquivalentTo(5)))
	})
})
