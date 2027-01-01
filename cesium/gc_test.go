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
	"github.com/synnaxlabs/cesium/internal/rewrite"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("GCConfig", func() {
	valid := rewrite.GCConfig{
		TryInterval:      time.Second,
		Threshold:        0.2,
		Rate:             telem.Megabyte,
		MaxRate:          telem.Megabyte,
		Waiting:          telem.Megabyte,
		EncodingDisabled: new(false),
	}
	DescribeTable("Validate", func(change func(*rewrite.GCConfig), field string) {
		cfg := valid
		change(&cfg)
		Expect(cfg.Validate()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(field)),
		))
	},
		Entry("should refuse a zero try interval",
			func(c *rewrite.GCConfig) { c.TryInterval = 0 }, "gc_try_interval"),
		Entry("should refuse a zero threshold",
			func(c *rewrite.GCConfig) { c.Threshold = 0 }, "gc_threshold"),
		Entry("should refuse a zero rate",
			func(c *rewrite.GCConfig) { c.Rate = 0 }, "gc_rate"),
		Entry("should refuse a negative rate",
			func(c *rewrite.GCConfig) { c.Rate = -1 }, "gc_rate"),
		Entry("should refuse a zero top rate",
			func(c *rewrite.GCConfig) { c.MaxRate = 0 }, "gc_max_rate"),
		Entry("should refuse a negative top rate",
			func(c *rewrite.GCConfig) { c.MaxRate = -1 }, "gc_max_rate"),
		Entry("should refuse zero memory for the segments that wait",
			func(c *rewrite.GCConfig) { c.Waiting = 0 }, "gc_waiting"),
		Entry("should refuse encoding that is not on or off",
			func(c *rewrite.GCConfig) { c.EncodingDisabled = nil },
			"gc_encoding_disabled"),
	)

	It("Should accept a config with each field positive", func() {
		Expect(valid.Validate()).To(Succeed())
	})

	DescribeTable("Should refuse to open a DB with a negative rate",
		func(ctx SpecContext, opt cesium.Option, field string) {
			Expect(cesium.Open(ctx, "", cesium.WithFS(xfs.NewMem()), opt)).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("normal",
			cesium.WithGCConfig(rewrite.GCConfig{Rate: -1}), "gc_rate"),
		Entry("top", cesium.WithMaxRewriteRate(-1), "gc_max_rate"),
	)
})
