// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package json_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/cpp/json"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("C++ JSON Plugin containers", func() {
	It("Should parse and write each item of a list and each value of a map", func() {
		ExpectGolden("testdata/containers", json.New(json.DefaultOptions()))
	})

	DescribeTable(
		"Should fail on a map key that JSON cannot hold exactly",
		func(key, value string) {
			req := MustGenerateRequest(`
				@cpp output "x/cpp/containers"

				Circle struct {
					radius float64
				}

				Shape union on type {
					circle Circle
				}

				Box struct<T> {
					items map<`+key+`, `+value+`>
				}
			`, "containers", NewMockFileLoader())
			Expect(json.New(json.DefaultOptions()).Generate(req)).Error().To(
				MatchError(ContainSubstring(
					"containers.Box.items: C++ cannot serialize a map keyed by " + key,
				)),
			)
		},
		Entry("a union value", "float64", "Shape"),
		Entry("a UUID value", "bool", "uuid"),
		Entry("a type parameter value", "float64", "T"),
	)
})
