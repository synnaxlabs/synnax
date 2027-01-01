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
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kafkaversions "github.com/synnaxlabs/synnax/pkg/service/kafka/versions"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Rates", func() {
	var rateDB *gorp.DB
	BeforeEach(func() {
		rateDB = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(rateDB.Run)
	})
	openService := func(
		ctx SpecContext,
		upgrade func(*kafka.ScanConfig),
	) *config.Service[kafka.ScanConfig, *kafka.ScanConfig] {
		GinkgoHelper()
		return MustOpen(config.OpenService(
			ctx,
			config.ServiceConfig[kafka.ScanConfig, *kafka.ScanConfig]{
				DB:            rateDB,
				Type:          kafka.ScanTaskType,
				Ladder:        kafkaversions.ScanConfigLadder,
				SetEntryKey:   (*kafka.ScanConfig).SetKey,
				PatchEntry:    (*kafka.ScanConfig).Patch,
				HashEntry:     (*kafka.ScanConfig).HashContent,
				UpgradeEntry:  upgrade,
				ValidateEntry: (*kafka.ScanConfig).Validate,
				Rates: func(c *kafka.ScanConfig) []*telem.Rate {
					return []*telem.Rate{&c.Rate}
				},
			},
		))
	}

	It("Should lower a stored rate above 1 GHz and keep a valid one", func(
		ctx SpecContext,
	) {
		high := &kafka.ScanConfig{}
		high.Key, high.Rate = uuid.New(), 10*telem.MaxRate
		valid := &kafka.ScanConfig{}
		valid.Key, valid.Rate = uuid.New(), 5
		Expect(gorp.WrapWriter[uuid.UUID, *kafka.ScanConfig](rateDB).
			Set(ctx, high, valid)).To(Succeed())
		openService(ctx, nil)
		var stored []*kafka.ScanConfig
		Expect(gorp.NewRetrieve[uuid.UUID, *kafka.ScanConfig]().
			Entries(&stored).
			Exec(ctx, rateDB)).To(Succeed())
		rates := make(map[uuid.UUID]telem.Rate, len(stored))
		for _, c := range stored {
			rates[c.Key] = c.Rate
		}
		Expect(rates).To(Equal(map[uuid.UUID]telem.Rate{
			high.Key:  telem.MaxRate,
			valid.Key: 5,
		}))
	})

	It("Should refuse a current import above 1 GHz and lower an older one", func(
		ctx SpecContext,
	) {
		svc := openService(ctx, nil)
		in := msgpack.EncodedJSON{"rate": 1e10}
		By("Refusing an import at the current version as a save refuses it")
		_, saveErr := svc.Prepare(ctx, rateDB, uuid.New(), "", in)
		Expect(saveErr).To(MatchError(ContainSubstring(
			"rate: must be less than or equal to 1e+09",
		)))
		current := MustSucceed(MustSucceed(svc.Decode(ctx, svc.Format().Version, in)).
			Normalize(ctx, rateDB))
		Expect(current["rate"]).To(BeNumerically("==", 1e10))
		Expect(svc.Prepare(ctx, rateDB, uuid.New(), "", current)).
			Error().To(MatchError(saveErr.Error()))
		By("Lowering the rate of an older import to 1 GHz")
		older := MustSucceed(MustSucceed(svc.Decode(ctx, svc.Format().Version-1, in)).
			Normalize(ctx, rateDB))
		Expect(older["rate"]).To(BeNumerically("==", 1e9))
	})

	It("Should lower an older rate before the service upgrades the entry", func(
		ctx SpecContext,
	) {
		var upgraded telem.Rate
		svc := openService(ctx, func(c *kafka.ScanConfig) { upgraded = c.Rate })
		MustSucceed(svc.Decode(
			ctx,
			svc.Format().Version-1,
			msgpack.EncodedJSON{"rate": 1e10},
		))
		Expect(upgraded).To(Equal(telem.MaxRate))
	})
})
