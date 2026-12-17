// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Service", func() {
	DescribeTable("Should reject a config missing a required field",
		func(ctx SpecContext, field string, unset func(*sift.ServiceConfig)) {
			cfg := siftConfig
			unset(&cfg)
			Expect(sift.OpenService(ctx, cfg)).Error().
				To(MatchError(ContainSubstring(field + ": must be non-nil")))
		},
		Entry("db", "db", func(c *sift.ServiceConfig) { c.DB = nil }),
		Entry("status", "status", func(c *sift.ServiceConfig) { c.Status = nil }),
		Entry("secret", "secret", func(c *sift.ServiceConfig) { c.Secret = nil }),
		Entry("certificate", "certificate", func(c *sift.ServiceConfig) {
			c.Certificate = nil
		}),
		Entry("rack", "rack", func(c *sift.ServiceConfig) { c.Rack = nil }),
	)

	It("Should own the config stores of the Sift task types", func() {
		Expect(siftSvc.Stores()).To(HaveExactElements(
			WithTransform(config.Store.Type, Equal(sift.ScanTaskType)),
			WithTransform(config.Store.Type, Equal(sift.StreamTaskType)),
		))
	})

	It("Should bound an imported scan rate above 1 GHz by its version", func(
		ctx SpecContext,
	) {
		in := msgpack.EncodedJSON{"rate": 1e10}
		By("Refusing an import at the current version as a save refuses it")
		_, saveErr := siftSvc.Scan.Prepare(ctx, db, uuid.New(), "", in)
		Expect(saveErr).To(MatchError(ContainSubstring(
			"rate: must be less than or equal to 1e+09",
		)))
		current := MustSucceed(MustSucceed(siftSvc.Scan.Decode(
			ctx, siftSvc.Scan.Version(), in,
		)).Normalize(ctx, db))
		_, importErr := siftSvc.Scan.Prepare(ctx, db, uuid.New(), "", current)
		Expect(importErr).To(MatchError(saveErr.Error()))
		By("Lowering the rate of an older import to 1 GHz")
		older := MustSucceed(MustSucceed(siftSvc.Scan.Decode(
			ctx, siftSvc.Scan.Version()-1, in,
		)).Normalize(ctx, db))
		Expect(older["rate"]).To(BeNumerically("==", 1e9))
	})
})
