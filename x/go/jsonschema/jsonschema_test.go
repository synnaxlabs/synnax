// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package jsonschema_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/jsonschema"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("JSON Schema", func() {
	DescribeTable("Should write a schema and read it back", func(
		s jsonschema.Schema, text string,
	) {
		Expect(string(MustSucceed(json.Marshal(s)))).To(Equal(text))
		var back jsonschema.Schema
		Expect(json.Unmarshal([]byte(text), &back)).To(Succeed())
		Expect(back).To(Equal(s))
	},
		Entry("that accepts every value", jsonschema.Schema{}, `{}`),
		Entry("that accepts no value", jsonschema.Schema{Never: true}, `false`),
		Entry(
			"with one type",
			jsonschema.Schema{Types: jsonschema.Types{jsonschema.TypeString}},
			`{"type":"string"}`,
		),
		Entry(
			"with more than one type",
			jsonschema.Schema{Types: jsonschema.Types{
				jsonschema.TypeString, jsonschema.TypeInteger,
			}},
			`{"type":["string","integer"]}`,
		),
		Entry(
			"of a string",
			jsonschema.Schema{
				Const:     jsontext.Value(`"a"`),
				Enum:      []jsontext.Value{jsontext.Value(`"a"`)},
				Default:   jsontext.Value(`""`),
				Format:    "uuid",
				Pattern:   "^a$",
				MinLength: new(int64(1)),
				MaxLength: new(int64(2)),
			},
			`{"const":"a","enum":["a"],"default":"","format":"uuid",`+
				`"pattern":"^a$","minLength":1,"maxLength":2}`,
		),
		Entry(
			"of a number",
			jsonschema.Schema{
				Minimum:          new(0.0),
				ExclusiveMinimum: new(-1.0),
				Maximum:          new(4294967295.0),
				MultipleOf:       new(0.5),
			},
			`{"minimum":0,"exclusiveMinimum":-1,"maximum":4294967295,`+
				`"multipleOf":0.5}`,
		),
		Entry(
			"of an array",
			jsonschema.Schema{
				Items:    &jsonschema.Schema{Ref: "#/$defs/a"},
				Contains: &jsonschema.Schema{Required: []string{"b"}},
				MinItems: new(int64(1)),
				MaxItems: new(int64(2)),
			},
			`{"items":{"$ref":"#/$defs/a"},"contains":{"required":["b"]},`+
				`"minItems":1,"maxItems":2}`,
		),
		Entry(
			"of an object, with the fields sorted",
			jsonschema.Schema{
				Dialect:     jsonschema.Draft202012,
				Title:       "Log",
				Description: "A log.",
				Properties: map[string]*jsonschema.Schema{
					"b": {}, "a": {Never: true}, "c": {},
				},
				Required:             []string{"b"},
				AdditionalProperties: &jsonschema.Schema{Never: true},
				AllOf: []*jsonschema.Schema{{
					If:   &jsonschema.Schema{Required: []string{"c"}},
					Then: &jsonschema.Schema{Required: []string{"b"}},
				}},
				Defs: map[string]*jsonschema.Schema{"y": {}, "x": {}},
			},
			`{"$schema":"https://json-schema.org/draft/2020-12/schema",`+
				`"title":"Log","description":"A log.",`+
				`"properties":{"a":false,"b":{},"c":{}},"required":["b"],`+
				`"additionalProperties":false,`+
				`"allOf":[{"if":{"required":["c"]},"then":{"required":["b"]}}],`+
				`"$defs":{"x":{},"y":{}}}`,
		),
	)

	It("Should read true as the schema that accepts every value", func() {
		s := jsonschema.Schema{Title: "Log"}
		Expect(json.Unmarshal([]byte(`true`), &s)).To(Succeed())
		Expect(s).To(Equal(jsonschema.Schema{}))
	})

	It("Should refuse a keyword that it does not know", func() {
		var s jsonschema.Schema
		Expect(json.Unmarshal([]byte(`{"items":{"not":{}}}`), &s)).
			To(MatchError(ContainSubstring(`unknown object member name "not"`)))
	})

	Describe("DefRef", func() {
		DescribeTable(
			"Should name a schema that DefName finds",
			func(name, ref string) {
				Expect(jsonschema.DefRef(name)).To(Equal(ref))
				Expect(
					MustBeOK((&jsonschema.Schema{Ref: ref}).DefName()),
				).To(Equal(name))
			},
			Entry("with a plain name", "color.Ref", "#/$defs/color.Ref"),
			Entry(
				"with characters that a pointer escapes", "a/b~c", "#/$defs/a~1b~0c",
			),
			Entry(
				"with characters that an address escapes",
				"status.Status<a b>",
				"#/$defs/status.Status%3Ca%20b%3E",
			),
		)
	})

	Describe("DefName", func() {
		DescribeTable("Should be false for", func(ref string) {
			_, ok := (&jsonschema.Schema{Ref: ref}).DefName()
			Expect(ok).To(BeFalse())
		},
			Entry("a schema that names no other", ""),
			Entry("an address in another document", "https://example.com/a"),
			Entry("an address with a wrong escape", "#/$defs/%zz"),
		)
	})

	Describe("Value", func() {
		It("Should return the JSON of a value, with the fields sorted", func() {
			Expect(string(MustSucceed(jsonschema.Value(map[string]int{
				"b": 1, "a": 2, "c": 3,
			})))).To(Equal(`{"a":2,"b":1,"c":3}`))
		})

		It("Should return an error for a value with no JSON form", func() {
			Expect(jsonschema.Value(make(chan int))).Error().
				To(MatchError(ContainSubstring("value of a schema")))
		})
	})
})
