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
	"github.com/synnaxlabs/synnax/pkg/service/ni/versions/legacy"
	configlegacy "github.com/synnaxlabs/synnax/pkg/service/task/config/legacy"
	xjson "github.com/synnaxlabs/x/json"
)

var _ = Describe("AnalogRead", func() {
	DescribeTable("legacy shapes",
		func(in, want xjson.Object) {
			Expect(legacy.AnalogRead.Apply(in)).To(Equal(want))
		},
		Entry("copies the v0 config-level device onto channels",
			xjson.Object{
				"device": "dev-1",
				"channels": []any{
					map[string]any{"port": float64(0)},
					map[string]any{"port": float64(1), "device": "dev-2"},
				},
			},
			xjson.Object{
				"channels": []any{
					map[string]any{"port": float64(0), "device": "dev-1"},
					map[string]any{"port": float64(1), "device": "dev-2"},
				},
			},
		),
		Entry("treats an empty channel device as missing during fan-out",
			xjson.Object{
				"device": "dev-1",
				"channels": []any{
					map[string]any{"port": float64(0), "device": ""},
					map[string]any{"port": float64(1), "device": "dev-2"},
				},
			},
			xjson.Object{
				"channels": []any{
					map[string]any{"port": float64(0), "device": "dev-1"},
					map[string]any{"port": float64(1), "device": "dev-2"},
				},
			},
		),
		Entry("drops an empty config-level device without fanning it out",
			xjson.Object{
				"device": "",
				"channels": []any{
					map[string]any{"port": float64(0), "device": "dev-2"},
				},
			},
			xjson.Object{
				"channels": []any{
					map[string]any{"port": float64(0), "device": "dev-2"},
				},
			},
		),
		Entry("replaces the renamed AI type alias",
			xjson.Object{
				"channels": []any{map[string]any{"type": "ai_frequency_voltage"}},
			},
			xjson.Object{
				"channels": []any{map[string]any{"type": "ai_freq_voltage"}},
			},
		),
		Entry("rewrites the coulomb charge units",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ai_charge",
					"units": "C",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ai_charge",
					"units": "Coulombs",
				}},
			},
		),
		Entry("rewrites the micro-coulomb charge units to pico-coulombs",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ai_charge",
					"units": "uC",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ai_charge",
					"units": "PicoCoulombs",
				}},
			},
		),
		Entry("leaves a non-charge channel's celsius units alone",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ai_rtd",
					"units": "C",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ai_rtd",
					"units": "C",
				}},
			},
		),
		Entry("rewrites kebab-case strain bridge names to the DAQmx spellings",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":          "ai_strain_gauge",
					"strain_config": "half-bridge-II",
					"units":         "strain",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":          "ai_strain_gauge",
					"strain_config": "HalfBridgeII",
				}},
			},
		),
		Entry("leaves canonical strain bridge names alone",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":          "ai_strain_gauge",
					"strain_config": "QuarterBridgeI",
					"units":         "Strain",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":          "ai_strain_gauge",
					"strain_config": "QuarterBridgeI",
				}},
			},
		),
		Entry("leaves a non-strain channel's strain-like values alone",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ai_bridge",
					"units": "strain",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ai_bridge",
					"units": "strain",
				}},
			},
		),
		Entry("collapses the constant cold-junction source",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":      "ai_thermocouple",
					"cjcSource": "ConstVal",
					"cjcVal":    float64(25),
					"cjcPort":   float64(3),
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type": "ai_thermocouple",
					"cjc":  map[string]any{"source": "const_val", "val": float64(25)},
				}},
			},
		),
		Entry("collapses the cold-junction reference channel",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":       "ai_thermocouple",
					"cjc_source": "Chan",
					"cjc_val":    float64(25),
					"cjc_port":   float64(3),
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type": "ai_thermocouple",
					"cjc":  map[string]any{"source": "chan", "port": float64(3)},
				}},
			},
		),
		Entry("gives a thermocouple with no cold-junction source the built-in one",
			xjson.Object{
				"channels": []any{map[string]any{"type": "ai_thermocouple"}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type": "ai_thermocouple",
					"cjc":  map[string]any{"source": "built_in"},
				}},
			},
		),
		Entry("leaves a non-thermocouple channel's cold junction alone",
			xjson.Object{
				"channels": []any{map[string]any{"type": "ai_voltage"}},
			},
			xjson.Object{
				"channels": []any{map[string]any{"type": "ai_voltage"}},
			},
		),
		Entry("keeps a canonical config unchanged",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":   "ai_thermocouple",
					"device": "dev-1",
					"cjc":    map[string]any{"source": "built_in"},
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":   "ai_thermocouple",
					"device": "dev-1",
					"cjc":    map[string]any{"source": "built_in"},
				}},
			},
		),
	)
})

var _ = Describe("CounterRead", func() {
	DescribeTable("legacy shapes",
		func(in, want xjson.Object) {
			Expect(legacy.CounterRead.Apply(in)).To(Equal(want))
		},
		Entry("copies the task-level device onto channels without one",
			xjson.Object{
				"device": "dev-ctr",
				"channels": []any{
					map[string]any{"type": "ci_frequency", "device": ""},
					map[string]any{"type": "ci_edge_count", "device": "dev-2"},
				},
			},
			xjson.Object{
				"channels": []any{
					map[string]any{"type": "ci_frequency", "device": "dev-ctr"},
					map[string]any{"type": "ci_edge_count", "device": "dev-2"},
				},
			},
		),
		Entry("rewrites the Python frequency measurement method spelling",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":        "ci_frequency",
					"meas_method": "DynAvg",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":        "ci_frequency",
					"meas_method": "DynamicAvg",
				}},
			},
		),
		Entry("rewrites the Python external count direction to the direction it ran",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":            "ci_edge_count",
					"count_direction": "ExtControlled",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":            "ci_edge_count",
					"count_direction": "CountUp",
				}},
			},
		),
		Entry("rewrites the Python linear velocity units",
			xjson.Object{
				"channels": []any{
					map[string]any{
						"type":  "ci_velocity_linear",
						"units": "MetersPerSecond",
					},
					map[string]any{
						"type":  "ci_velocity_linear",
						"units": "InchesPerSecond",
					},
				},
			},
			xjson.Object{
				"channels": []any{
					map[string]any{"type": "ci_velocity_linear", "units": "m/s"},
					map[string]any{"type": "ci_velocity_linear", "units": "in/s"},
				},
			},
		),
		Entry("rewrites the Python angular velocity degrees to degrees per second",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ci_velocity_angular",
					"units": "Degrees",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ci_velocity_angular",
					"units": "Degrees/s",
				}},
			},
		),
		Entry("keeps a canonical frequency channel unchanged",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":        "ci_frequency",
					"meas_method": "DynamicAvg",
					"units":       "Ticks",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":        "ci_frequency",
					"meas_method": "DynamicAvg",
					"units":       "Ticks",
				}},
			},
		),
		Entry("rewrites seconds to hertz on a frequency channel",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ci_frequency",
					"units": "Seconds",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ci_frequency",
					"units": "Hz",
				}},
			},
		),
		Entry("keeps seconds on a period channel",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ci_period",
					"units": "Seconds",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":  "ci_period",
					"units": "Seconds",
				}},
			},
		),
		Entry("rewrites the measurement method spelling on a period channel",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":        "ci_period",
					"meas_method": "DynAvg",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":        "ci_period",
					"meas_method": "DynamicAvg",
				}},
			},
		),
		Entry("leaves other counter channel types alone",
			xjson.Object{
				"channels": []any{map[string]any{
					"type":        "ci_pulse_width",
					"meas_method": "DynAvg",
				}},
			},
			xjson.Object{
				"channels": []any{map[string]any{
					"type":        "ci_pulse_width",
					"meas_method": "DynAvg",
				}},
			},
		),
	)
})

var _ = Describe("Range", func() {
	ranged := func() xjson.Object {
		return xjson.Object{"channels": []any{map[string]any{
			"range": map[string]any{"lower": float64(-2), "upper": float64(3)},
		}}}
	}
	flat := xjson.Object{"channels": []any{map[string]any{
		"min_val": float64(-2), "max_val": float64(3),
	}}}
	DescribeTable("Should spell a current range as the flat pair",
		func(rewrite configlegacy.Rewrite) {
			Expect(rewrite.Apply(ranged())).To(Equal(flat))
		},
		Entry("an analog read config", legacy.AnalogRead),
		Entry("an analog write config", legacy.AnalogWrite),
		Entry("a counter read config", legacy.CounterRead),
	)
})
