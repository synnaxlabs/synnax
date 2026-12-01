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
	"github.com/synnaxlabs/synnax/pkg/service/labjack/versions/legacy"
	xjson "github.com/synnaxlabs/x/json"
)

var _ = Describe("Read", func() {
	DescribeTable("legacy shapes",
		func(in, want xjson.Object) {
			Expect(legacy.Read.Apply(in)).To(Equal(want))
		},
		Entry("rebuilds a thermocouple's port from the pos_chan it read",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":     "TC",
					"port":     "AIN0",
					"pos_chan": float64(3),
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type": "thermocouple",
					"port": "AIN3",
				}},
			},
		),
		Entry("keeps a canonical thermocouple's port",
			xjson.Object{
				"channels": []any{map[string]any{
					"type": "thermocouple",
					"port": "AIN6",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type": "thermocouple",
					"port": "AIN6",
				}},
			},
		),
		Entry("keeps an analog channel's port and drops its pos_chan",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":     "AI",
					"port":     "AIN2",
					"pos_chan": float64(5),
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{"type": "analog", "port": "AIN2"}},
			},
		),
		Entry("keeps a digital channel unchanged",
			xjson.Object{
				"channels": []any{map[string]any{"type": "DI", "port": "DIO6"}},
			},
			xjson.Object{
				"channels": []any{map[string]any{"type": "digital", "port": "DIO6"}},
			},
		),
	)
})

var _ = Describe("Write", func() {
	DescribeTable("legacy shapes",
		func(in, want xjson.Object) {
			Expect(legacy.Write.Apply(in)).To(Equal(want))
		},
		Entry("renames the v0 cmdKey and stateKey",
			xjson.Object{
				"channels": []any{map[string]any{
					"cmdKey":   float64(7),
					"stateKey": float64(8),
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"cmd_channel":   float64(7),
					"state_channel": float64(8),
				}},
			},
		),
		Entry("renames the stored snake spellings",
			xjson.Object{
				"channels": []any{map[string]any{
					"cmd_key":   float64(7),
					"state_key": float64(8),
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"cmd_channel":   float64(7),
					"state_channel": float64(8),
				}},
			},
		),
		Entry("keeps a canonical config unchanged",
			xjson.Object{
				"channels": []any{map[string]any{
					"cmd_channel":   float64(7),
					"state_channel": float64(8),
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"cmd_channel":   float64(7),
					"state_channel": float64(8),
				}},
			},
		),
	)
})
