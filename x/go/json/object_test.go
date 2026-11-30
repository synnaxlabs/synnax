// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package json_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"reflect"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	msgpacktestutil "github.com/synnaxlabs/x/encoding/msgpack/testutil"
	"github.com/synnaxlabs/x/errors"
	xjson "github.com/synnaxlabs/x/json"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/vmihailenco/msgpack/v5"
)

var _ = Describe("Object", func() {
	Describe("NewObject", func() {
		It("Should encode a struct by its JSON tags", func() {
			type result struct {
				Topics []string `json:"topics"`
				Count  int      `json:"count"`
			}
			encoded := MustSucceed(xjson.NewObject(
				result{Topics: []string{"plant/line1"}, Count: 2},
			))
			Expect(encoded).To(Equal(xjson.Object{
				"topics": []any{"plant/line1"},
				"count":  2.0,
			}))
			var decoded result
			Expect(encoded.Unmarshal(&decoded)).To(Succeed())
			Expect(decoded.Count).To(Equal(2))
		})
		It("Should reject a value that is not a JSON object", func() {
			Expect(xjson.NewObject(3)).Error().
				To(MatchError(ContainSubstring("int does not marshal to a JSON object")))
		})
	})

	It("Should round-trip through msgpack encoding and decoding", func() {
		original := xjson.Object{"key": "value", "count": int64(42)}
		b := MustSucceed(msgpack.Marshal(original))
		var result xjson.Object
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(original))
	})
	It("Should decode a JSON string for backwards compatibility", func() {
		jsonStr := `{"key":"value","count":42}`
		b := MustSucceed(msgpack.Marshal(jsonStr))
		var result xjson.Object
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(xjson.Object{"key": "value", "count": 42.0}))
	})
	It(
		"Should decode a struct field from a JSON string for backwards compatibility",
		func() {
			type oldConfig struct {
				Name   string `msgpack:"name"`
				Schema string `msgpack:"schema"`
			}
			type newConfig struct {
				Name   string       `msgpack:"name"`
				Schema xjson.Object `msgpack:"schema"`
			}
			old := oldConfig{
				Name:   "test",
				Schema: `{"field":"value"}`,
			}
			b := MustSucceed(msgpack.Marshal(old))
			var result newConfig
			Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
			Expect(result).To(Equal(newConfig{
				Name:   "test",
				Schema: xjson.Object{"field": "value"},
			}))
		},
	)
	It("Should decode nil to nil", func() {
		b := MustSucceed(msgpack.Marshal(nil))
		var result xjson.Object
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(BeNil())
	})
	It("Should handle map[any]any with string keys", func() {
		m := map[string]any{"key": "value"}
		b := MustSucceed(msgpack.Marshal(m))
		dec := msgpack.NewDecoder(bytes.NewReader(b))
		dec.SetMapDecoder(func(dec *msgpack.Decoder) (any, error) {
			return dec.DecodeUntypedMap()
		})
		var result xjson.Object
		Expect(result.DecodeMsgpack(dec)).To(Succeed())
		Expect(result["key"]).To(Equal("value"))
	})
	It("Should work as a struct field with map data", func() {
		type config struct {
			Name   string       `msgpack:"name"`
			Schema xjson.Object `msgpack:"schema"`
		}
		original := config{
			Name:   "test",
			Schema: xjson.Object{"field": "value"},
		}
		b := MustSucceed(msgpack.Marshal(original))
		var result config
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(original))
	})
	It("Should decode an empty string to an empty map", func() {
		b := MustSucceed(msgpack.Marshal(""))
		var result xjson.Object
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(BeEmpty())
	})
	It("Should decode an empty string struct field to an empty map", func() {
		type oldConfig struct {
			Name   string `msgpack:"name"`
			Schema string `msgpack:"schema"`
		}
		type newConfig struct {
			Name   string       `msgpack:"name"`
			Schema xjson.Object `msgpack:"schema"`
		}
		old := oldConfig{Name: "test", Schema: ""}
		b := MustSucceed(msgpack.Marshal(old))
		var result newConfig
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(newConfig{
			Name:   "test",
			Schema: xjson.Object{},
		}))
	})
	It("Should replace a lone surrogate in a stored record with U+FFFD", func() {
		// A workspace as a 0.49.5 Core stored it, with a JSON string layout.
		b := MustSucceed(hex.DecodeString(
			"84a36b6579c41060b8f07d72ec4200b8b4d7acbfd9d3aca46e616d65a9737572726f" +
				"67617465a6617574686f72c41091232286a84b472497b6f871dbbddb58a66c61796f" +
				"7574bc7b226e6f7465223a2254616e6b205c7564383364206c6576656c227d",
		))
		var result struct {
			Layout xjson.Object `msgpack:"layout"`
		}
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result.Layout).To(Equal(xjson.Object{"note": "Tank � level"}))
	})
	It("Should replace invalid UTF-8 in a JSON string with U+FFFD", func() {
		b := MustSucceed(msgpack.Marshal("{\"note\":\"Tank \xff level\"}"))
		var result xjson.Object
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(xjson.Object{"note": "Tank � level"}))
	})
	It("Should keep the last value of a duplicate key in a JSON string", func() {
		b := MustSucceed(msgpack.Marshal(`{"note":"first","note":"last"}`))
		var result xjson.Object
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(xjson.Object{"note": "last"}))
	})
	It("Should return an error for an invalid JSON string", func() {
		b := MustSucceed(msgpack.Marshal("not valid json"))
		var result xjson.Object
		Expect(
			msgpack.Unmarshal(b, &result),
		).To(MatchError(ContainSubstring("failed to unmarshal JSON string")))
	})
	It("Should return an error for unsupported types", func() {
		b := MustSucceed(msgpack.Marshal(42))
		var result xjson.Object
		Expect(
			msgpack.Unmarshal(b, &result),
		).To(MatchError(ContainSubstring("unsupported type")))
	})
	It("Should return an error for non-string map keys", func() {
		m := map[int]string{1: "a"}
		b := MustSucceed(msgpack.Marshal(m))
		dec := msgpack.NewDecoder(bytes.NewReader(b))
		dec.SetMapDecoder(func(dec *msgpack.Decoder) (any, error) {
			return dec.DecodeUntypedMap()
		})
		var result xjson.Object
		Expect(
			result.DecodeMsgpack(dec),
		).To(MatchError(ContainSubstring("non-string key")))
	})
	Describe("Unmarshal", func() {
		It("Should unmarshal into a typed struct", func() {
			type config struct {
				Name    string `json:"name"`
				Count   int    `json:"count"`
				Enabled bool   `json:"enabled"`
			}
			m := xjson.Object{
				"name":    "test",
				"count":   float64(42),
				"enabled": true,
			}
			var cfg config
			Expect(m.Unmarshal(&cfg)).To(Succeed())
			Expect(cfg).To(Equal(config{
				Name:    "test",
				Count:   42,
				Enabled: true,
			}))
		})
		It("Should handle nil map", func() {
			var m xjson.Object
			type config struct {
				Name string `json:"name"`
			}
			var cfg config
			Expect(m.Unmarshal(&cfg)).To(Succeed())
			Expect(cfg).To(Equal(config{}))
		})
		It("Should return an error for incompatible types", func() {
			m := xjson.Object{"count": "not a number"}
			type config struct {
				Count int `json:"count"`
			}
			semErr := MustBeOk(
				errors.AsType[*json.SemanticError](m.Unmarshal(&config{})),
			)
			Expect(semErr.JSONPointer).To(Equal(jsontext.Pointer("/count")))
			Expect(semErr.GoType).To(Equal(reflect.TypeFor[int]()))
		})
	})
	It("Should work with Codec", func() {
		jsonStr := `{"name":"test","value":123}`
		b := MustSucceed(msgpacktestutil.Codec.Encode(jsonStr))
		var result xjson.Object
		Expect(msgpacktestutil.Codec.Decode(b, &result)).To(Succeed())
		Expect(result).To(Equal(xjson.Object{"name": "test", "value": 123.0}))
	})
})
