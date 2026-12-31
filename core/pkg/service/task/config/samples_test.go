// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("FitSamplesPerRead", func() {
	DescribeTable(
		"Should raise the stream rate just enough to fit",
		func(sample, stream telem.Rate, channels int, want telem.Rate) {
			config.FitSamplesPerRead(sample, &stream, channels)
			Expect(stream).To(BeNumerically("~", want, float64(want)*1e-12))
			Expect(stream).To(BeNumerically(">=", want))
		},
		Entry("one channel", telem.Rate(1e9), telem.Rate(1), 1, telem.Rate(10)),
		Entry(
			"no channel counts as one",
			telem.Rate(1e9),
			telem.Rate(1),
			0,
			telem.Rate(10),
		),
		Entry("four channels", telem.Rate(1e9), telem.Rate(2), 4, telem.Rate(40)),
	)

	DescribeTable("Should keep a stream rate that fits",
		func(sample, stream telem.Rate, channels int) {
			before := stream
			config.FitSamplesPerRead(sample, &stream, channels)
			Expect(stream).To(Equal(before))
		},
		Entry("at the limit", telem.Rate(1e8), telem.Rate(1), 1),
		Entry("below the limit", telem.Rate(1e4), telem.Rate(10), 100),
		Entry("a zero stream rate", telem.Rate(1e12), telem.Rate(0), 1),
		Entry(
			"a sample rate above the bound",
			telem.Rate(1e12),
			telem.Rate(25),
			1,
		),
		Entry(
			"both rates above the bound",
			telem.Rate(1e13),
			telem.Rate(1e12),
			1,
		),
	)

	It("Should keep the stream rate at or below the sample rate", func() {
		sample, stream := telem.Rate(1e9), telem.Rate(1)
		config.FitSamplesPerRead(sample, &stream, config.SamplesPerReadLimit)
		Expect(stream).To(BeNumerically(">", 1))
		Expect(stream).To(BeNumerically("<=", sample))
	})

	It("Should leave a read that holds at most the limit", func() {
		stream := telem.Rate(3)
		config.FitSamplesPerRead(telem.Rate(7e8), &stream, 3)
		Expect(float64(int64(7e8/float64(stream))) * 3).To(BeNumerically("<=", 1e8))
	})
})

var _ = Describe("SamplesPerReadMigration", func() {
	It("Should raise the stream rate of each stored config that breaks the rule", func(
		ctx SpecContext,
	) {
		fresh := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(fresh.Run)
		over := opcua.ReadConfig{Key: uuid.New(), Channels: []opcua.ReadChannel{
			{Key: "a"},
			{Key: "b", Disabled: true},
		}}
		unary := opcua.Sampling{Variant: opcua.UnarySampling{}}
		over.SampleRate, over.StreamRate, over.Sampling = 1e9, 1, unary
		fits := opcua.ReadConfig{Key: uuid.New(), Sampling: unary}
		fits.SampleRate, fits.StreamRate = 50, 25
		Expect(gorp.NewCreate[uuid.UUID, *opcua.ReadConfig]().
			Entries(&[]*opcua.ReadConfig{&over, &fits}).
			Exec(ctx, fresh)).To(Succeed())
		Expect(over.Validate()).To(MatchError(ContainSubstring("sample_rate")))
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:        fresh,
			Namespace: "samples_per_read",
			Migrations: []gorp.Migration{config.SamplesPerReadMigration(
				"samples_per_read",
				func(c *opcua.ReadConfig) {
					config.FitSamplesPerRead(c.SampleRate, &c.StreamRate, 1)
				},
			)},
		})).To(Succeed())
		retrieve := func(key uuid.UUID) opcua.ReadConfig {
			GinkgoHelper()
			var got opcua.ReadConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *opcua.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *opcua.ReadConfig](key)), &got).
				Exec(ctx, fresh)).To(Succeed())
			return got
		}
		repaired := retrieve(over.Key)
		Expect(repaired.StreamRate).To(BeNumerically("~", 10, 1e-9))
		Expect(repaired.Validate()).To(Succeed())
		Expect(retrieve(fits.Key).StreamRate).To(BeNumerically("==", 25))
	})
})
