// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package marshal_test

import (
	"go/parser"
	"go/token"
	"path"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/marshal"
	gotypes "github.com/synnaxlabs/oracle/plugin/go/types"
	. "github.com/synnaxlabs/oracle/testutil"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

const shadowHeader = "@go output \"core/pkg/test\"\n@go marshal\n@pb\n"

var _ = Describe("Shadowed Fields", func() {
	DescribeTable(
		"Should reach a field that an embedded parent's name hides",
		func(schema, encode, decode, fixture string) {
			source := shadowHeader + schema
			loader := NewMockFileLoader()
			types := MustGenerate(
				source, "test", loader, gotypes.New(gotypes.DefaultOptions()),
			)
			resp := MustGenerate(
				source,
				"test",
				loader,
				marshal.New(unversionedOptions()),
			)
			codec := MustContentOf(resp, "codec.gen.go")
			Expect(typeCheck(codec, MustContentOf(types, "types.gen.go"))).To(Succeed())
			Expect(codec).To(ContainSubstring(encode))
			Expect(codec).To(ContainSubstring(decode))
			Expect(MustContentOf(resp, "codec_gen_test.go")).
				To(ContainSubstring(fixture))
		},
		Entry(
			"through a sibling parent",
			`
				Meta struct { m string }
				Other struct { meta string }
				Child struct extends Meta, Other { c string }
			`,
			"w.String(c.Other.Meta)",
			"c.Other.Meta, err = r.String()",
			`Other: test.Other{Meta: "test_2"}`,
		),
		Entry(
			"through the parent that it belongs to",
			`
				Meta struct { meta string }
				Child struct extends Meta { c string }
			`,
			"w.String(c.Meta.Meta)",
			"c.Meta.Meta, err = r.String()",
			`Meta: test.Meta{Meta: "test_1"}`,
		),
		Entry(
			"through two parents, when a sibling's parent hides it",
			`
				Meta struct { m string }
				First struct extends Meta { f string }
				Base struct { meta string }
				Second struct extends Base { s string }
				Child struct extends First, Second { c string }
			`,
			"w.String(c.Second.Base.Meta)",
			"c.Second.Base.Meta, err = r.String()",
			`Second: test.Second{Meta: "test_3", S: "test_4"}`,
		),
		Entry(
			"in a generic struct",
			`
				Meta struct { m string }
				Other struct { meta string }
				Child struct<T?> extends Meta, Other {
					c string
					t T?
				}
			`,
			"w.String(c.Other.Meta)",
			"c.Other.Meta, err = r.String()",
			`Other: test.Other{Meta: "test_2"}`,
		),
		Entry(
			"in a value of a generic struct with a generic parent",
			`
				Meta struct { m string }
				Other struct<T?> {
					meta  string
					value T?
				}
				Child struct<T?> extends Meta, Other<T> { c string }
				Holder struct { child Child<Meta> }
			`,
			"w.String(c.Other.Meta)",
			"c.Other.Meta, err = r.String()",
			`Other: test.Other[test.Meta]{Meta: `,
		),
	)
})

var _ = Describe("Codec Imports", func() {
	It("Should not import the element type of a fixed-size array", func() {
		resp := MustGenerate(
			shadowHeader+`Test struct { pair record[2] }`,
			"test",
			NewMockFileLoader(),
			marshal.New(unversionedOptions()),
		)
		Expect(MustContentOf(resp, "codec.gen.go")).
			ToNot(ContainSubstring("x/encoding/msgpack"))
	})
})

var _ = Describe("Codec Test Imports", func() {
	It("Should import two packages named types under two names", func() {
		loader := NewMockFileLoader()
		loader.Add("schemas/types", `
			@go output "core/proto/types"
			@go marshal
			@pb

			Kind struct { name string }
		`)
		resp := MustGenerate(`
			import "schemas/types"

			@go output "core/pkg/test"
			@go marshal
			@pb

			Entry struct {
				key uint32 { @key }
				limits uint12[]
				kind types.Kind

				@go entry
			}
		`, "test", loader, marshal.New(unversionedOptions()))
		content := MustContentOf(resp, "codec_gen_test.go")
		file := MustSucceed(parser.ParseFile(
			token.NewFileSet(), "codec_gen_test.go", content, parser.ImportsOnly,
		))
		var names []string
		for _, spec := range file.Imports {
			name := path.Base(MustSucceed(strconv.Unquote(spec.Path.Value)))
			if spec.Name != nil {
				name = spec.Name.Name
			}
			if name != "." {
				names = append(names, name)
			}
		}
		Expect(names).To(ContainElement("types"))
		Expect(set.New(names...)).To(HaveLen(len(names)))
		Expect(content).To(ContainSubstring("types.Name[test.Entry]()"))
		Expect(content).To(ContainSubstring("Kind: prototypes.Kind{"))
	})
})

var _ = Describe("Zero Fixtures", func() {
	DescribeTable(
		"Should write out a value that a decode does not leave nil",
		func(schema, absent string, fixtures ...string) {
			resp := MustGenerate(
				shadowHeader+schema,
				"test",
				NewMockFileLoader(),
				marshal.New(unversionedOptions()),
			)
			content := MustContentOf(resp, "codec_gen_test.go")
			Expect(content).ToNot(ContainSubstring(absent))
			for _, fixture := range fixtures {
				Expect(content).To(ContainSubstring(fixture))
			}
		},
		Entry(
			"each record of a fixed-size array",
			`Test struct { pair record[2] }`,
			`[2]msgpack.EncodedJSON{}`,
			`[2]msgpack.EncodedJSON{msgpack.EncodedJSON{"key_1": "value_1"}, `+
				`msgpack.EncodedJSON{"key_1": "value_1"}}`,
			`[2]msgpack.EncodedJSON{msgpack.EncodedJSON{}, msgpack.EncodedJSON{}}`,
		),
		Entry(
			"each struct of a fixed-size array that holds a record",
			`
				Item struct { data record }
				Test struct { pair Item[2] }
			`,
			`[2]test.Item{}`,
			`[2]test.Item{test.Item{Data: msgpack.EncodedJSON{"key_2": "value_2"}}, `+
				`test.Item{Data: msgpack.EncodedJSON{"key_3": "value_3"}}}`,
			`[2]test.Item{test.Item{Data: msgpack.EncodedJSON{}}, `+
				`test.Item{Data: msgpack.EncodedJSON{}}}`,
		),
		Entry(
			"the record of a struct cut at the nesting limit",
			`
				D struct { data record }
				C struct { d D }
				B struct { c C }
				A struct { b B }
				Test struct { a A }
			`,
			`test.D{}`,
			`D: test.D{Data: msgpack.EncodedJSON{}}`,
		),
		Entry(
			"the record of a union variant cut at the nesting limit",
			`
				V struct { data record }
				U union on type {
					v V
				}
				C struct { u U }
				B struct { c C }
				A struct { b B }
				Test struct { a A }
			`,
			`test.VU{}`,
			`U: test.U{Variant: test.VU{V: test.V{Data: msgpack.EncodedJSON{}}}}`,
		),
		Entry(
			"nothing of a fixed-size array whose zero value reads back the same",
			`Test struct { pair string[2] }`,
			`[2]string{"", ""}`,
			`Pair: [2]string{"test_1"}`,
			`Pair: [2]string{}`,
		),
	)
})
