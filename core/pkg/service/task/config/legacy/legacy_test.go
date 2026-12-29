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
	"github.com/synnaxlabs/synnax/pkg/service/task/config/legacy"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

var _ = Describe("Rewrite", func() {
	DescribeTable("era normalization",
		func(r legacy.Rewrite, in, want msgpack.EncodedJSON) {
			Expect(r.Apply(in)).To(Equal(want))
		},
		Entry("flips data_saving",
			legacy.Rewrite{},
			msgpack.EncodedJSON{"data_saving": false},
			msgpack.EncodedJSON{"data_saving_disabled": true},
		),
		Entry("converts camelCase base keys",
			legacy.Rewrite{},
			msgpack.EncodedJSON{
				"autoStart":  true,
				"dataSaving": true,
				"sampleRate": float64(50),
				"streamRate": float64(25),
			},
			msgpack.EncodedJSON{
				"auto_start":           true,
				"data_saving_disabled": false,
				"sample_rate":          float64(50),
				"stream_rate":          float64(25),
			},
		),
		Entry("flips channel enabled",
			legacy.Rewrite{},
			msgpack.EncodedJSON{
				"channels": []any{map[string]any{"enabled": false}},
			},
			msgpack.EncodedJSON{
				"channels": []any{map[string]any{"disabled": true}},
			},
		),
		Entry("keys every channel a released client left unkeyed",
			legacy.Rewrite{},
			msgpack.EncodedJSON{
				"channels": []any{
					map[string]any{"key": "", "port": "AIN0"},
					map[string]any{"key": "", "port": "AIN1"},
					map[string]any{"key": "", "port": "AIN2"},
				},
			},
			msgpack.EncodedJSON{
				"channels": []any{
					map[string]any{"key": "0", "port": "AIN0"},
					map[string]any{"key": "1", "port": "AIN1"},
					map[string]any{"key": "2", "port": "AIN2"},
				},
			},
		),
		Entry("keys a nested list independently of its parent",
			legacy.Rewrite{},
			msgpack.EncodedJSON{
				"endpoints": []any{map[string]any{
					"key":    "",
					"fields": []any{map[string]any{"key": ""}},
				}},
			},
			msgpack.EncodedJSON{
				"endpoints": []any{map[string]any{
					"key":    "0",
					"fields": []any{map[string]any{"key": "0"}},
				}},
			},
		),
		Entry("keeps the keys a released Console wrote",
			legacy.Rewrite{},
			msgpack.EncodedJSON{
				"channels": []any{
					map[string]any{"key": "8hYJO9zt6eS"},
					map[string]any{"key": "DYFpBBDlpRt"},
				},
			},
			msgpack.EncodedJSON{
				"channels": []any{
					map[string]any{"key": "8hYJO9zt6eS"},
					map[string]any{"key": "DYFpBBDlpRt"},
				},
			},
		),
		Entry("leaves an element that carries no key alone",
			legacy.Rewrite{},
			msgpack.EncodedJSON{
				"headers": []any{map[string]any{"name": "Accept", "value": "json"}},
			},
			msgpack.EncodedJSON{
				"headers": []any{map[string]any{"name": "Accept", "value": "json"}},
			},
		),
		Entry("keeps a canonical config unchanged",
			legacy.Rewrite{},
			msgpack.EncodedJSON{
				"data_saving_disabled": true,
				"channels":             []any{map[string]any{"disabled": false}},
			},
			msgpack.EncodedJSON{
				"data_saving_disabled": true,
				"channels":             []any{map[string]any{"disabled": false}},
			},
		),
		Entry("converts camelCase channel keys",
			legacy.Rewrite{},
			msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"terminalA":  "PFI0",
					"terminalB":  "PFI1",
					"terminalZ":  "PFI2",
					"activeEdge": "Rising",
				}},
			},
			msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"terminal_a":  "PFI0",
					"terminal_b":  "PFI1",
					"terminal_z":  "PFI2",
					"active_edge": "Rising",
				}},
			},
		),
		Entry("keeps a config-level device",
			legacy.Rewrite{},
			msgpack.EncodedJSON{
				"device":   "dev-1",
				"channels": []any{map[string]any{"port": float64(0)}},
			},
			msgpack.EncodedJSON{
				"device":   "dev-1",
				"channels": []any{map[string]any{"port": float64(0)}},
			},
		),
		Entry("keeps a channel key named channel",
			legacy.Rewrite{},
			msgpack.EncodedJSON{
				"channels": []any{map[string]any{"channel": float64(7)}},
			},
			msgpack.EncodedJSON{
				"channels": []any{map[string]any{"channel": float64(7)}},
			},
		),
		Entry("splits an uppercase run entered from lowercase like the wire codec",
			legacy.Rewrite{},
			msgpack.EncodedJSON{"fooXY": float64(1)},
			msgpack.EncodedJSON{"foo_x_y": float64(1)},
		),
		Entry("keeps a leading uppercase run intact like the wire codec",
			legacy.Rewrite{},
			msgpack.EncodedJSON{"NS=1;ID=5": float64(1)},
			msgpack.EncodedJSON{"NS=1;ID=5": float64(1)},
		),
		Entry("prefers the snake_case spelling when both are present",
			legacy.Rewrite{},
			msgpack.EncodedJSON{"sampleRate": float64(1), "sample_rate": float64(2)},
			msgpack.EncodedJSON{"sample_rate": float64(2)},
		),
	)

	DescribeTable("Scan",
		func(in, want msgpack.EncodedJSON) {
			Expect(legacy.Scan.Apply(in)).To(Equal(want))
		},
		Entry("renames scan_rate and flips enabled",
			msgpack.EncodedJSON{"scan_rate": float64(0.5), "enabled": false},
			msgpack.EncodedJSON{"rate": float64(0.5), "disabled": true},
		),
		Entry("keeps other scan fields",
			msgpack.EncodedJSON{"enabled": true, "tcp_scan_multiplier": float64(5)},
			msgpack.EncodedJSON{"disabled": false, "tcp_scan_multiplier": float64(5)},
		),
		Entry("renames scan_rate alone",
			msgpack.EncodedJSON{"scan_rate": float64(1)},
			msgpack.EncodedJSON{"rate": float64(1)},
		),
	)

	It("Should run Pre on the original keys and Post on the converted ones", func() {
		var preKeys, postKeys []string
		r := legacy.Rewrite{
			Pre: func(config msgpack.EncodedJSON) {
				for k := range config {
					preKeys = append(preKeys, k)
				}
			},
			Post: func(config msgpack.EncodedJSON) {
				for k := range config {
					postKeys = append(postKeys, k)
				}
			},
		}
		r.Apply(msgpack.EncodedJSON{"sampleRate": float64(1)})
		Expect(preKeys).To(ConsistOf("sampleRate"))
		Expect(postKeys).To(ConsistOf("sample_rate"))
	})

	It("Should not mutate the input config", func() {
		in := msgpack.EncodedJSON{"data_saving": true}
		legacy.Rewrite{}.Apply(in)
		Expect(in).To(HaveKeyWithValue("data_saving", true))
	})

	It("Should not mutate the nested values of the input config in Pre", func() {
		in := msgpack.EncodedJSON{
			"endpoints": []any{map[string]any{"headers": map[string]any{"A": "1"}}},
		}
		out := legacy.Rewrite{Pre: func(config msgpack.EncodedJSON) {
			legacy.EachChild(config, "endpoints", func(ep msgpack.EncodedJSON) {
				legacy.RecordToList(ep, "headers", "name", "value")
			})
		}}.Apply(in)
		Expect(in).To(Equal(msgpack.EncodedJSON{
			"endpoints": []any{map[string]any{"headers": map[string]any{"A": "1"}}},
		}))
		Expect(out).To(Equal(msgpack.EncodedJSON{
			"endpoints": []any{map[string]any{
				"headers": []any{map[string]any{"name": "A", "value": "1"}},
			}},
		}))
	})
})

var _ = Describe("Helpers", func() {
	DescribeTable("CamelToSnake",
		func(str, expected string) {
			Expect(legacy.CamelToSnake(str)).To(Equal(expected))
		},
		Entry("one capital", "pumpFlow", "pump_flow"),
		Entry("a capital after a digit", "Pump1Flow", "Pump1_flow"),
		Entry("two capitals in a row", "tankPV", "tank_p_v"),
		Entry("capitals at the start of a word", "NS=2;S=PV", "NS=2;S=PV"),
		Entry("no capital", "tank_level", "tank_level"),
		Entry("no characters", "", ""),
	)

	DescribeTable("SnakeToCamel",
		func(str, expected string) {
			Expect(legacy.SnakeToCamel(str)).To(Equal(expected))
		},
		Entry("one word break", "pump_flow", "pumpFlow"),
		Entry("a break after a capital", "NS=2;S=PV_tank", "NS=2;S=PVTank"),
		Entry("a break before a digit", "PLC_1", "PLC_1"),
		Entry("a break before a capital", "Motor_Speed", "motor_Speed"),
		Entry("two underscores", "tank__level", "tank_Level"),
		Entry("two capitals at the start", "PVTank", "PVTank"),
		Entry("one capital", "P", "p"),
		Entry("no characters", "", ""),
	)

	Describe("RenameKey", func() {
		It("Should move the value under the new key", func() {
			m := msgpack.EncodedJSON{"old": 1}
			legacy.RenameKey(m, "old", "new")
			Expect(m).To(Equal(msgpack.EncodedJSON{"new": 1}))
		})
		It("Should keep an existing value under the new key", func() {
			m := msgpack.EncodedJSON{"old": 1, "new": 2}
			legacy.RenameKey(m, "old", "new")
			Expect(m).To(Equal(msgpack.EncodedJSON{"new": 2}))
		})
		It("Should do nothing when the old key is absent", func() {
			m := msgpack.EncodedJSON{"other": 1}
			legacy.RenameKey(m, "old", "new")
			Expect(m).To(Equal(msgpack.EncodedJSON{"other": 1}))
		})
	})

	Describe("FlipBool", func() {
		It("Should negate the value under the new key", func() {
			m := msgpack.EncodedJSON{"enabled": true}
			legacy.FlipBool(m, "enabled", "disabled")
			Expect(m).To(Equal(msgpack.EncodedJSON{"disabled": false}))
		})
		It("Should drop a non-bool value", func() {
			m := msgpack.EncodedJSON{"enabled": "yes"}
			legacy.FlipBool(m, "enabled", "disabled")
			Expect(m).To(BeEmpty())
		})
		It("Should keep an existing value under the new key", func() {
			m := msgpack.EncodedJSON{"enabled": true, "disabled": true}
			legacy.FlipBool(m, "enabled", "disabled")
			Expect(m).To(Equal(msgpack.EncodedJSON{"disabled": true}))
		})
	})

	Describe("EachChild", func() {
		It("Should apply the function to every object element", func() {
			m := msgpack.EncodedJSON{"channels": []any{
				map[string]any{"a": 1},
				"not-an-object",
				map[string]any{"a": 2},
			}}
			var seen []any
			legacy.EachChild(m, "channels", func(ch msgpack.EncodedJSON) {
				seen = append(seen, ch["a"])
			})
			Expect(seen).To(Equal([]any{1, 2}))
		})
		It("Should do nothing when the key does not hold a list", func() {
			m := msgpack.EncodedJSON{"channels": "nope"}
			legacy.EachChild(m, "channels", func(msgpack.EncodedJSON) {
				Fail("should not be called")
			})
		})
	})

	Describe("RemapValue", func() {
		It("Should replace a mapped string value", func() {
			m := msgpack.EncodedJSON{"type": "coil_input"}
			legacy.RemapValue(m, "type", map[string]string{"coil_input": "coil"})
			Expect(m).To(Equal(msgpack.EncodedJSON{"type": "coil"}))
		})
		It("Should leave an unmapped string value alone", func() {
			m := msgpack.EncodedJSON{"type": "discrete_input"}
			legacy.RemapValue(m, "type", map[string]string{"coil_input": "coil"})
			Expect(m).To(Equal(msgpack.EncodedJSON{"type": "discrete_input"}))
		})
		It("Should leave a non-string value alone", func() {
			m := msgpack.EncodedJSON{"type": 3}
			legacy.RemapValue(m, "type", map[string]string{"coil_input": "coil"})
			Expect(m).To(Equal(msgpack.EncodedJSON{"type": 3}))
		})
		It("Should do nothing when the key is absent", func() {
			m := msgpack.EncodedJSON{}
			legacy.RemapValue(m, "type", map[string]string{"coil_input": "coil"})
			Expect(m).To(BeEmpty())
		})
	})

	Describe("RecordToList", func() {
		It("Should convert entries in sorted key order", func() {
			m := msgpack.EncodedJSON{
				"headers": map[string]any{"b": 2, "a": 1},
			}
			legacy.RecordToList(m, "headers", "name", "value")
			Expect(m["headers"]).To(Equal([]any{
				map[string]any{"name": "a", "value": 1},
				map[string]any{"name": "b", "value": 2},
			}))
		})
		It("Should leave a non-record value alone", func() {
			m := msgpack.EncodedJSON{"headers": []any{"already-a-list"}}
			legacy.RecordToList(m, "headers", "name", "value")
			Expect(m["headers"]).To(Equal([]any{"already-a-list"}))
		})
	})
})
