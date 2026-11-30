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
	xjson "github.com/synnaxlabs/x/json"
)

var _ = Describe("Rewrite", func() {
	DescribeTable("era normalization",
		func(r legacy.Rewrite, in, want xjson.Object) {
			Expect(r.Apply(in)).To(Equal(want))
		},
		Entry("flips data_saving",
			legacy.Rewrite{},
			xjson.Object{"data_saving": false},
			xjson.Object{"data_saving_disabled": true},
		),
		Entry("converts camelCase base keys",
			legacy.Rewrite{},
			xjson.Object{
				"autoStart":  true,
				"dataSaving": true,
				"sampleRate": float64(50),
				"streamRate": float64(25),
			},
			xjson.Object{
				"auto_start":           true,
				"data_saving_disabled": false,
				"sample_rate":          float64(50),
				"stream_rate":          float64(25),
			},
		),
		Entry("flips channel enabled",
			legacy.Rewrite{},
			xjson.Object{
				"channels": []any{map[string]any{"enabled": false}},
			},
			xjson.Object{
				"channels": []any{map[string]any{"disabled": true}},
			},
		),
		Entry("keys every channel a released client left unkeyed",
			legacy.Rewrite{},
			xjson.Object{
				"channels": []any{
					map[string]any{"key": "", "port": "AIN0"},
					map[string]any{"key": "", "port": "AIN1"},
					map[string]any{"key": "", "port": "AIN2"},
				},
			},
			xjson.Object{
				"channels": []any{
					map[string]any{"key": "0", "port": "AIN0"},
					map[string]any{"key": "1", "port": "AIN1"},
					map[string]any{"key": "2", "port": "AIN2"},
				},
			},
		),
		Entry("keys a nested list independently of its parent",
			legacy.Rewrite{},
			xjson.Object{
				"endpoints": []any{map[string]any{
					"key":    "",
					"fields": []any{map[string]any{"key": ""}},
				}},
			},
			xjson.Object{
				"endpoints": []any{map[string]any{
					"key":    "0",
					"fields": []any{map[string]any{"key": "0"}},
				}},
			},
		),
		Entry("keeps the keys a released Console wrote",
			legacy.Rewrite{},
			xjson.Object{
				"channels": []any{
					map[string]any{"key": "8hYJO9zt6eS"},
					map[string]any{"key": "DYFpBBDlpRt"},
				},
			},
			xjson.Object{
				"channels": []any{
					map[string]any{"key": "8hYJO9zt6eS"},
					map[string]any{"key": "DYFpBBDlpRt"},
				},
			},
		),
		Entry("leaves an element that carries no key alone",
			legacy.Rewrite{},
			xjson.Object{
				"headers": []any{map[string]any{"name": "Accept", "value": "json"}},
			},
			xjson.Object{
				"headers": []any{map[string]any{"name": "Accept", "value": "json"}},
			},
		),
		Entry("keeps a canonical config unchanged",
			legacy.Rewrite{},
			xjson.Object{
				"data_saving_disabled": true,
				"channels":             []any{map[string]any{"disabled": false}},
			},
			xjson.Object{
				"data_saving_disabled": true,
				"channels":             []any{map[string]any{"disabled": false}},
			},
		),
		Entry("converts camelCase channel keys",
			legacy.Rewrite{},
			xjson.Object{
				"channels": []any{map[string]any{
					"terminalA":  "PFI0",
					"terminalB":  "PFI1",
					"terminalZ":  "PFI2",
					"activeEdge": "Rising",
				}},
			},
			xjson.Object{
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
			xjson.Object{
				"device":   "dev-1",
				"channels": []any{map[string]any{"port": float64(0)}},
			},
			xjson.Object{
				"device":   "dev-1",
				"channels": []any{map[string]any{"port": float64(0)}},
			},
		),
		Entry("keeps a channel key named channel",
			legacy.Rewrite{},
			xjson.Object{
				"channels": []any{map[string]any{"channel": float64(7)}},
			},
			xjson.Object{
				"channels": []any{map[string]any{"channel": float64(7)}},
			},
		),
		Entry("splits an uppercase run entered from lowercase like the wire codec",
			legacy.Rewrite{},
			xjson.Object{"fooXY": float64(1)},
			xjson.Object{"foo_x_y": float64(1)},
		),
		Entry("keeps a leading uppercase run intact like the wire codec",
			legacy.Rewrite{},
			xjson.Object{"NS=1;ID=5": float64(1)},
			xjson.Object{"NS=1;ID=5": float64(1)},
		),
		Entry("prefers the snake_case spelling when both are present",
			legacy.Rewrite{},
			xjson.Object{"sampleRate": float64(1), "sample_rate": float64(2)},
			xjson.Object{"sample_rate": float64(2)},
		),
	)

	DescribeTable("Scan",
		func(in, want xjson.Object) {
			Expect(legacy.Scan.Apply(in)).To(Equal(want))
		},
		Entry("renames scan_rate and flips enabled",
			xjson.Object{"scan_rate": float64(0.5), "enabled": false},
			xjson.Object{"rate": float64(0.5), "disabled": true},
		),
		Entry("keeps other scan fields",
			xjson.Object{"enabled": true, "tcp_scan_multiplier": float64(5)},
			xjson.Object{"disabled": false, "tcp_scan_multiplier": float64(5)},
		),
		Entry("renames scan_rate alone",
			xjson.Object{"scan_rate": float64(1)},
			xjson.Object{"rate": float64(1)},
		),
	)

	It("Should run Pre on the original keys and Post on the converted ones", func() {
		var preKeys, postKeys []string
		r := legacy.Rewrite{
			Pre: func(config xjson.Object) {
				for k := range config {
					preKeys = append(preKeys, k)
				}
			},
			Post: func(config xjson.Object) {
				for k := range config {
					postKeys = append(postKeys, k)
				}
			},
		}
		r.Apply(xjson.Object{"sampleRate": float64(1)})
		Expect(preKeys).To(ConsistOf("sampleRate"))
		Expect(postKeys).To(ConsistOf("sample_rate"))
	})

	It("Should not mutate the input config", func() {
		in := xjson.Object{"data_saving": true}
		legacy.Rewrite{}.Apply(in)
		Expect(in).To(HaveKeyWithValue("data_saving", true))
	})
})

var _ = Describe("Helpers", func() {
	Describe("RenameKey", func() {
		It("Should move the value under the new key", func() {
			m := xjson.Object{"old": 1}
			legacy.RenameKey(m, "old", "new")
			Expect(m).To(Equal(xjson.Object{"new": 1}))
		})
		It("Should keep an existing value under the new key", func() {
			m := xjson.Object{"old": 1, "new": 2}
			legacy.RenameKey(m, "old", "new")
			Expect(m).To(Equal(xjson.Object{"new": 2}))
		})
		It("Should do nothing when the old key is absent", func() {
			m := xjson.Object{"other": 1}
			legacy.RenameKey(m, "old", "new")
			Expect(m).To(Equal(xjson.Object{"other": 1}))
		})
	})

	Describe("FlipBool", func() {
		It("Should negate the value under the new key", func() {
			m := xjson.Object{"enabled": true}
			legacy.FlipBool(m, "enabled", "disabled")
			Expect(m).To(Equal(xjson.Object{"disabled": false}))
		})
		It("Should drop a non-bool value", func() {
			m := xjson.Object{"enabled": "yes"}
			legacy.FlipBool(m, "enabled", "disabled")
			Expect(m).To(BeEmpty())
		})
		It("Should keep an existing value under the new key", func() {
			m := xjson.Object{"enabled": true, "disabled": true}
			legacy.FlipBool(m, "enabled", "disabled")
			Expect(m).To(Equal(xjson.Object{"disabled": true}))
		})
	})

	Describe("EachChild", func() {
		It("Should apply the function to every object element", func() {
			m := xjson.Object{"channels": []any{
				map[string]any{"a": 1},
				"not-an-object",
				map[string]any{"a": 2},
			}}
			var seen []any
			legacy.EachChild(m, "channels", func(ch xjson.Object) {
				seen = append(seen, ch["a"])
			})
			Expect(seen).To(Equal([]any{1, 2}))
		})
		It("Should do nothing when the key does not hold a list", func() {
			m := xjson.Object{"channels": "nope"}
			legacy.EachChild(m, "channels", func(xjson.Object) {
				Fail("should not be called")
			})
		})
	})

	Describe("RemapValue", func() {
		It("Should replace a mapped string value", func() {
			m := xjson.Object{"type": "coil_input"}
			legacy.RemapValue(m, "type", map[string]string{"coil_input": "coil"})
			Expect(m).To(Equal(xjson.Object{"type": "coil"}))
		})
		It("Should leave an unmapped string value alone", func() {
			m := xjson.Object{"type": "discrete_input"}
			legacy.RemapValue(m, "type", map[string]string{"coil_input": "coil"})
			Expect(m).To(Equal(xjson.Object{"type": "discrete_input"}))
		})
		It("Should leave a non-string value alone", func() {
			m := xjson.Object{"type": 3}
			legacy.RemapValue(m, "type", map[string]string{"coil_input": "coil"})
			Expect(m).To(Equal(xjson.Object{"type": 3}))
		})
		It("Should do nothing when the key is absent", func() {
			m := xjson.Object{}
			legacy.RemapValue(m, "type", map[string]string{"coil_input": "coil"})
			Expect(m).To(BeEmpty())
		})
	})

	Describe("RecordToList", func() {
		It("Should convert entries in sorted key order", func() {
			m := xjson.Object{
				"headers": map[string]any{"b": 2, "a": 1},
			}
			legacy.RecordToList(m, "headers", "name", "value")
			Expect(m["headers"]).To(Equal([]any{
				map[string]any{"name": "a", "value": 1},
				map[string]any{"name": "b", "value": 2},
			}))
		})
		It("Should leave a non-record value alone", func() {
			m := xjson.Object{"headers": []any{"already-a-list"}}
			legacy.RecordToList(m, "headers", "name", "value")
			Expect(m["headers"]).To(Equal([]any{"already-a-list"}))
		})
	})
})
