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
	) *config.Service[kafka.ScanConfig, *kafka.ScanConfig] {
		GinkgoHelper()
		return MustOpen(config.OpenService(
			ctx,
			config.ServiceConfig[kafka.ScanConfig, *kafka.ScanConfig]{
				DB:          rateDB,
				Type:        kafka.ScanTaskType,
				Ladder:      kafkaversions.ScanConfigLadder,
				SetEntryKey: (*kafka.ScanConfig).SetKey,
				PatchEntry:  (*kafka.ScanConfig).Patch,
				HashEntry:   (*kafka.ScanConfig).HashContent,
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
		openService(ctx)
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

	It("Should lower an imported rate above 1 GHz", func(ctx SpecContext) {
		svc := openService(ctx)
		decoded := MustSucceed(svc.Decode(
			ctx,
			svc.Version(),
			msgpack.EncodedJSON{"rate": 1e10},
		))
		out := MustSucceed(decoded.Normalize(ctx, rateDB))
		Expect(out["rate"]).To(BeNumerically("==", 1e9))
	})
})
