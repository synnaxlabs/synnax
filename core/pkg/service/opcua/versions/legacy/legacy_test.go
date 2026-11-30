// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package legacy_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/versions/legacy"
	tasklegacy "github.com/synnaxlabs/synnax/pkg/service/task/config/legacy"
	xjson "github.com/synnaxlabs/x/json"
)

// The write store wires no rewrite, so its released camelCase shape converts through
// the bare era pass; these specs pin the OPC spellings against each path.
var _ = Describe("Era normalization", func() {
	It("Should convert the released read channel shape", func() {
		in := xjson.Object{
			"dataSaving": true,
			"channels": []any{map[string]any{
				"nodeId":     "NS=2;S=fixture.node",
				"nodeName":   "Fixture Node",
				"dataType":   "float32",
				"useAsIndex": false,
				"enabled":    false,
			}},
		}
		Expect(legacy.Read.Apply(in)).To(Equal(xjson.Object{
			"data_saving_disabled": false,
			"channels": []any{map[string]any{
				"node_id":   "NS=2;S=fixture.node",
				"node_name": "Fixture Node",
				"data_type": "float32",
				"is_index":  false,
				"disabled":  true,
			}},
		}))
	})

	It("Should convert the released write channel shape", func() {
		in := xjson.Object{
			"channels": []any{map[string]any{
				"nodeId":     "NS=3;I=42",
				"cmdChannel": float64(101),
				"dataType":   "int32",
			}},
		}
		Expect(tasklegacy.Rewrite{}.Apply(in)).To(Equal(xjson.Object{
			"channels": []any{map[string]any{
				"node_id":     "NS=3;I=42",
				"cmd_channel": float64(101),
				"data_type":   "int32",
			}},
		}))
	})
})

var _ = Describe("Read", func() {
	It("Should write a present sampling over the flat array fields", func() {
		in := xjson.Object{
			"array_mode": false,
			"array_size": 3,
			"sampling":   map[string]any{"type": "array", "size": float64(24)},
		}
		Expect(legacy.Read.Apply(in)).To(Equal(xjson.Object{
			"array_mode": true,
			"array_size": float64(24),
		}))
	})

	It("Should write a present unary sampling as no array mode", func() {
		in := xjson.Object{
			"array_mode": true,
			"array_size": 3,
			"sampling":   map[string]any{"type": "unary"},
		}
		Expect(legacy.Read.Apply(in)).To(Equal(xjson.Object{
			"array_mode": false,
		}))
	})

	DescribeTable("Should reject a sampling of an unknown type",
		func(sampling any) {
			Expect(legacy.Read.Validate(xjson.Object{"sampling": sampling})).
				To(MatchError(ContainSubstring("sampling: unknown type")))
		},
		Entry("an unknown type", map[string]any{"type": "burst"}),
		Entry("no type", map[string]any{"size": 5}),
		Entry("a sampling that is not an object", "array"),
	)

	It("Should accept a config with or without a known sampling", func() {
		Expect(legacy.Read.Validate(xjson.Object{})).To(Succeed())
		Expect(legacy.Read.Validate(xjson.Object{
			"sampling": map[string]any{"type": "array", "size": 24},
		})).To(Succeed())
	})

	It("Should keep the flat array fields without a sampling", func() {
		in := xjson.Object{"array_mode": true, "array_size": 3}
		Expect(legacy.Read.Apply(in)).To(Equal(xjson.Object{
			"array_mode": true,
			"array_size": 3,
		}))
	})
})

var _ = Describe("Scan", func() {
	It("Should rename the driver scan fields", func() {
		in := xjson.Object{"scan_rate": 0.5, "enabled": false}
		Expect(legacy.Scan.Apply(in)).To(Equal(xjson.Object{
			"rate":     0.5,
			"disabled": true,
		}))
	})
})
