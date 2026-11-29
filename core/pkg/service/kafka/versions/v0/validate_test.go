// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v0 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v0"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Validate", func() {
	DescribeTable(
		"Should reject a pointer that is not a JSON Pointer",
		func(v interface{ Validate() error }, field string) {
			Expect(v.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry(
			"a read pointer with no leading slash",
			v0.ReadField{Pointer: "a"},
			"pointer",
		),
		Entry(
			"a value pointer with a bad escape",
			v0.Record{ValuePointer: "/a~"},
			"value_pointer",
		),
		Entry(
			"a channel pointer with no leading slash",
			v0.Record{
				ValuePointer:   "/value",
				ChannelPointer: new(payload.Pointer("a")),
			},
			"channel_pointer",
		),
		Entry(
			"a timestamp pointer with no leading slash",
			v0.Record{
				ValuePointer:     "/value",
				TimestampPointer: new(payload.Pointer("t")),
			},
			"timestamp_pointer",
		),
	)
})
