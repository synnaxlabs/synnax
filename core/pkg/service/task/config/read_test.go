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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ValidateReadSize", func() {
	DescribeTable(
		"Should bound the samples in one read",
		func(sampleRate, streamRate telem.Rate, channels int, valid bool) {
			v := validate.New()
			config.ValidateReadSize(v, sampleRate, streamRate, channels)
			if valid {
				Expect(v.Error()).ToNot(HaveOccurred())
			} else {
				Expect(v.Error()).To(MatchError(ContainSubstring(
					"sample_rate: must be at most 100000000 times the stream rate",
				)))
			}
		},
		Entry("at the bound", telem.Rate(1e7), telem.Rate(1), 10, true),
		Entry(
			"over the bound with channels",
			telem.Rate(1e7),
			telem.Rate(1),
			11,
			false,
		),
		Entry("a ratio over the bound", telem.Rate(1e17), telem.Rate(1), 1, false),
		Entry("no channels", telem.Rate(1e8), telem.Rate(1), 0, true),
		Entry("a zero stream rate", telem.Rate(1e17), telem.Rate(0), 1, true),
	)
})
