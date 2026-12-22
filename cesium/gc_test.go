// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("GCConfig", func() {
	valid := cesium.GCConfig{
		MaxGoroutine: 1,
		TryInterval:  time.Second,
		Threshold:    0.2,
		Rate:         telem.Megabyte,
	}
	DescribeTable("Validate", func(change func(*cesium.GCConfig), field string) {
		cfg := valid
		change(&cfg)
		Expect(cfg.Validate()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(field)),
		))
	},
		Entry("should refuse a zero try interval",
			func(c *cesium.GCConfig) { c.TryInterval = 0 }, "gc_try_interval"),
		Entry("should refuse a zero threshold",
			func(c *cesium.GCConfig) { c.Threshold = 0 }, "gc_threshold"),
		Entry("should refuse zero goroutines",
			func(c *cesium.GCConfig) { c.MaxGoroutine = 0 }, "max_goroutine"),
		Entry("should refuse a zero rate",
			func(c *cesium.GCConfig) { c.Rate = 0 }, "gc_rate"),
		Entry("should refuse a negative rate",
			func(c *cesium.GCConfig) { c.Rate = -1 }, "gc_rate"),
	)

	It("Should accept a config with each field positive", func() {
		Expect(valid.Validate()).To(Succeed())
	})

	It("Should refuse to open a DB with a negative rate", func(ctx SpecContext) {
		Expect(cesium.Open(
			ctx,
			"",
			cesium.WithFS(xfs.NewMem()),
			cesium.WithPointerLog(),
			cesium.WithGCConfig(cesium.GCConfig{Rate: -1}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("gc_rate")),
		))
	})
})
