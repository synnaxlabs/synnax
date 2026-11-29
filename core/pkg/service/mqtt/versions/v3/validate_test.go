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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v1"
	v3 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v3"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Validate", func() {
	DescribeTable(
		"Should reject an empty topic or a topic with a wildcard",
		func(topic string) {
			for _, v := range []interface{ Validate() error }{
				v3.PlainReadEntry{Topic: topic},
				v3.PlainWriteTarget{Topic: topic},
			} {
				Expect(v.Validate()).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("topic")),
				))
			}
		},
		Entry("empty", ""),
		Entry("a multi-level wildcard", "plant/#"),
		Entry("a single-level wildcard", "plant/+/temp"),
	)

	It("Should accept a topic with no wildcard", func() {
		entry := v3.PlainReadEntry{Topic: "plant/line_1/temp", Qos: v1.QoSAtMostOnce}
		Expect(entry.Validate()).To(Succeed())
	})
})
