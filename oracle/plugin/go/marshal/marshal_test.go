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
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/marshal"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

func TestGoMarshal(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin Go Marshal Suite", SuiteConfig())
}

// unversionedOptions disables the versions/vN requirement for specs that exercise codec
// mechanics on ad-hoc unversioned schemas.
func unversionedOptions() marshal.Options {
	opts := marshal.DefaultOptions()
	opts.RequireVersioned = false
	return opts
}

// typeCheck type-checks the generated codec together with the declarations it attaches
// methods to.
func typeCheck(generated, declarations string) error {
	GinkgoHelper()
	fset := token.NewFileSet()
	gen := MustSucceed(parser.ParseFile(fset, "codec.gen.go", generated, 0))
	decl := MustSucceed(parser.ParseFile(fset, "types.gen.go", declarations, 0))
	cfg := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	_, err := cfg.Check("test", fset, []*ast.File{gen, decl}, nil)
	return err
}

var _ = Describe("Go Marshal Plugin", func() {
	var (
		loader        *MockFileLoader
		marshalPlugin *marshal.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		marshalPlugin = marshal.New(unversionedOptions())
	})

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, marshalPlugin)
	}, GoldenCases("testdata"))

	Describe("Generate", func() {
		Context("explicit tagging", func() {
			It("Should reject a field referencing an untagged struct", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Inner struct {
						value int32
					}

					Outer struct {
						inner Inner

						@go marshal
					}
				`
				req := MustGenerateRequest(source, "test", loader)
				Expect(marshalPlugin.Generate(req)).Error().To(MatchError(
					ContainSubstring("references Inner, which has no @go marshal"),
				))
			})

			It("Should reject an untagged struct reached through an array", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Item struct {
						value int32
					}

					List struct {
						items Item[]

						@go marshal
					}
				`
				req := MustGenerateRequest(source, "test", loader)
				Expect(marshalPlugin.Generate(req)).Error().To(MatchError(
					ContainSubstring("references Item, which has no @go marshal"),
				))
			})

			It("Should reject a union whose base does not resolve", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Circle struct {
						radius float64

						@go marshal
					}

					Shape union on variant {
						circle Circle

						@go marshal
					}
				`
				req := MustGenerateRequest(source, "test", loader)
				table := req.Resolutions
				for i, t := range table.Types {
					form, ok := t.Form.(resolution.UnionForm)
					if !ok {
						continue
					}
					form.Extends = []resolution.TypeRef{{Name: "test.Missing"}}
					table.Types[i].Form = form
				}
				Expect(marshalPlugin.Generate(req)).Error().To(MatchError(
					ContainSubstring("union Shape: unresolved base test.Missing"),
				))
			})

			It("Should reject a union variant referencing an untagged struct", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Circle struct {
						radius float64
					}

					Shape union on variant {
						circle Circle

						@go marshal
					}
				`
				req := MustGenerateRequest(source, "test", loader)
				Expect(marshalPlugin.Generate(req)).Error().To(MatchError(
					ContainSubstring("references Circle, which has no @go marshal"),
				))
			})
		})

		Context("fixed-size array fields", func() {
			const source = `
				@go output "core/pkg/test"
				@go marshal

				Quad = float64[4]

				Test struct {
					quad  float64[4]
					names string[2]?
					quads Quad[]
				}
			`

			It("Should generate a codec that compiles", func() {
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				Expect(typeCheck(
					MustContentOf(resp, "codec.gen.go"),
					`package test

type Quad = [4]float64

type Test struct {
	Quad  [4]float64
	Names *[2]string
	Quads []Quad
}
`,
				)).To(Succeed())
			})
		})

		Context("uint12 and uint20 fields", func() {
			const source = `
				@go output "core/pkg/test"
				@go marshal

				Test struct {
					small  uint12
					large  uint20?
					smalls uint12[]
				}
			`

			It("Should generate a codec that compiles", func() {
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				Expect(typeCheck(
					MustContentOf(resp, "codec.gen.go"),
					`package test

import "github.com/synnaxlabs/x/types"

type Test struct {
	Small  types.Uint12
	Large  *types.Uint20
	Smalls []types.Uint12
}
`,
				)).To(Succeed())
			})
		})

		Context("nested optional fields", func() {
			It(
				"Should generate a codec that compiles for an optional inside an optional",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal

					Inner struct<T = int32> {
						val T
						opt int32?
					}

					Outer struct {
						inner Inner?
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					Expect(typeCheck(
						MustContentOf(resp, "codec.gen.go"),
						`package test

type Inner struct {
	Val int32
	Opt *int32
}

type Outer struct {
	Inner *Inner
}
`,
					)).To(Succeed())
				},
			)
		})

		Context("lists and maps of a defaulted type param", func() {
			It("Should generate a codec that compiles", func() {
				resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Span struct<T extends numeric = int64> {
						start  T
						marks  T[]
						byName map<string, T>
						pair   T[2]?
					}
				`, "test", loader, marshalPlugin)
				Expect(typeCheck(
					MustContentOf(resp, "codec.gen.go"),
					`package test

type Span struct {
	Start  int64
	Marks  []int64
	ByName map[string]int64
	Pair   *[2]int64
}
`,
				)).To(Succeed())
			})

			It("Should encode the default beside a param with no default", func() {
				resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Span struct<T?, N extends numeric = int64> {
						value  T?
						marks  N[]
						byName map<string, N>
						pair   N[2]
					}
				`, "test", loader, marshalPlugin)
				codec := MustContentOf(resp, "codec.gen.go")
				Expect(typeCheck(codec, `package test

type Span[T any] struct {
	Value  *T
	Marks  []int64
	ByName map[string]int64
	Pair   [2]int64
}
`)).To(Succeed())
				Expect(codec).To(ContainSubstring("w.Int64(int64(s.Marks[i]))"))
				Expect(codec).To(ContainSubstring("w.Int64(int64(val))"))
				Expect(codec).To(ContainSubstring("w.Int64(int64(s.Pair[i]))"))
				// Only the value of T goes as JSON.
				Expect(codec).To(ContainSubstring("json.Marshal(s.Value)"))
				Expect(codec).ToNot(MatchRegexp(`json\.Marshal\((val|s\.[MP])`))
				Expect(codec).ToNot(ContainSubstring("orc.SelfEncoder"))
			})
		})

		Context("map field nil preservation", func() {
			It("Should generate a codec that compiles for a map of maps", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						nested map<string, map<string, int32>>
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				Expect(typeCheck(
					MustContentOf(resp, "codec.gen.go"),
					`package test

type Test struct {
	Nested map[string]map[string]int32
}
`,
				)).To(Succeed())
			})
		})

		Context("map of a type param", func() {
			It("Should generate a codec that compiles", func() {
				resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Index struct<K extends comparable, V> {
						byName map<string, V>
						byKey  map<K, string>
					}
				`, "test", loader, marshalPlugin)
				Expect(typeCheck(
					MustContentOf(resp, "codec.gen.go"),
					`package test

type Index[K comparable, V any] struct {
	ByName map[string]V
	ByKey  map[K]string
}
`,
				)).To(Succeed())
			})
		})

		Context("parent name a sibling parent's field shadows", func() {
			It("Should keep the shadowing parent inside its wrapper", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Meta struct {
						m string
					}

					Other struct {
						meta string
					}

					Child struct extends Meta, Other {
						c string
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				gen := MustContentOf(resp, "codec_gen_test.go")
				// A top-level Meta key would set the embedded Meta struct, so Other
				// cannot promote its meta field alongside Meta's own M.
				Expect(gen).To(ContainSubstring(`M: "test_1"`))
				Expect(gen).To(ContainSubstring(`Other: test.Other{Meta: "test_2"}`))
			})
		})
	})
})

var _ = Describe("Receiver Names", func() {
	DescribeTable(
		"should generate a codec that compiles when the receiver matches a name the body uses",
		func(schema, declarations string) {
			source := "@go output \"core/pkg/test\"\n@go marshal\n@pb\n" + schema
			resp := MustGenerate(
				source, "test", NewMockFileLoader(), marshal.New(unversionedOptions()),
			)
			Expect(typeCheck(
				MustContentOf(resp, "codec.gen.go"),
				"package test\n\n"+declarations,
			)).To(Succeed())
		},
		Entry(
			"an optional value temporary",
			"HighVoltage struct { level float64? }",
			"type HighVoltage struct{ Level *float64 }",
		),
		Entry(
			"a map key",
			"KeyEntryYear struct { labels map<string, string> }",
			"type KeyEntryYear struct{ Labels map[string]string }",
		),
		Entry(
			"a map value",
			"ValueAccumulatorList struct { labels map<string, string> }",
			"type ValueAccumulatorList struct{ Labels map[string]string }",
		),
		Entry(
			"the presence bit",
			"PeakRateEstimateSampleEntryNumberTotal struct { level float64? }",
			"type PeakRateEstimateSampleEntryNumberTotal struct{ Level *float64 }",
		),
		Entry(
			"the orc package",
			"OrderedReadChain struct { children OrderedReadChain[] }",
			"type OrderedReadChain struct{ Children []OrderedReadChain }",
		),
		Entry(
			"a Go keyword",
			"GraphOverlay struct { name string }",
			"type GraphOverlay struct{ Name string }",
		),
		Entry(
			"a Go builtin",
			"LabelEntryName struct { labels string[] }",
			"type LabelEntryName struct{ Labels []string }",
		),
		Entry(
			"the json package",
			"JustSomeOtherNode struct { data any }",
			"type JustSomeOtherNode struct{ Data any }",
		),
	)
})

var _ = Describe("Version-Laid-Out Packages", func() {
	var (
		loader        *MockFileLoader
		marshalPlugin *marshal.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		marshalPlugin = marshal.New(unversionedOptions())
	})

	It("Should reject a generic @go entry with no table name", func() {
		source := `
			@go output "out/versions/v3"
			@pb

			Entry struct<D> {
				key uuid @key
				details D
				@go entry
				@go marshal
			}
		`
		req := MustGenerateRequest(source, "test", loader)
		Expect(marshalPlugin.Generate(req)).Error().To(MatchError(
			ContainSubstring("generic @go entry Entry needs a table name"),
		))
	})
})

// The rt* fixtures mirror the exact shape the generator emits for a discriminated union
// wrapper codec (binary discriminator tag followed by the variant's base and payload
// codecs), locking the runtime semantics the golden files cannot: round-trip equality,
// the nil-variant encode error, and the unknown-tag decode error.
type rtBase struct{ Key string }

func (b rtBase) EncodeOrc(w *orc.Writer) error {
	w.String(b.Key)
	return nil
}

func (b *rtBase) DecodeOrc(r *orc.Reader) error {
	var err error
	if b.Key, err = r.String(); err != nil {
		return err
	}
	return nil
}

type rtTank struct{ Width float64 }

func (t rtTank) EncodeOrc(w *orc.Writer) error {
	w.Float64(t.Width)
	return nil
}

func (t *rtTank) DecodeOrc(r *orc.Reader) error {
	var err error
	if t.Width, err = r.Float64(); err != nil {
		return err
	}
	return nil
}

type rtValve struct{ Open bool }

func (v rtValve) EncodeOrc(w *orc.Writer) error {
	w.Bool(v.Open)
	return nil
}

func (v *rtValve) DecodeOrc(r *orc.Reader) error {
	var err error
	if v.Open, err = r.Bool(); err != nil {
		return err
	}
	return nil
}

type rtConfigVariant interface{ isRTConfigVariant() }

type rtConfigTank struct {
	rtBase
	rtTank
}

func (rtConfigTank) isRTConfigVariant() {}

type rtConfigValve struct {
	rtBase
	rtValve
}

func (rtConfigValve) isRTConfigVariant() {}

type rtConfig struct{ Variant rtConfigVariant }

func (c rtConfig) EncodeOrc(w *orc.Writer) error {
	switch v := c.Variant.(type) {
	case rtConfigTank:
		w.String("tank")
		if err := v.rtBase.EncodeOrc(w); err != nil {
			return err
		}
		if err := v.rtTank.EncodeOrc(w); err != nil {
			return err
		}
	case rtConfigValve:
		w.String("valve")
		if err := v.rtBase.EncodeOrc(w); err != nil {
			return err
		}
		if err := v.rtValve.EncodeOrc(w); err != nil {
			return err
		}
	default:
		return errors.Newf("rtConfig: nil or unknown variant %T", c.Variant)
	}
	return nil
}

func (c *rtConfig) DecodeOrc(r *orc.Reader) error {
	tag, err := r.StringBytes()
	if err != nil {
		return err
	}
	switch string(tag) {
	case "tank":
		var v rtConfigTank
		if err := v.rtBase.DecodeOrc(r); err != nil {
			return err
		}
		if err := v.rtTank.DecodeOrc(r); err != nil {
			return err
		}
		c.Variant = v
	case "valve":
		var v rtConfigValve
		if err := v.rtBase.DecodeOrc(r); err != nil {
			return err
		}
		if err := v.rtValve.DecodeOrc(r); err != nil {
			return err
		}
		c.Variant = v
	default:
		return errors.Newf("rtConfig: unknown variant %q", tag)
	}
	return nil
}

var _ = Describe("Union Codec Round Trip", func() {
	DescribeTable("should round-trip each variant through the orc wire form",
		func(in rtConfig) {
			w := orc.NewWriter(0)
			Expect(in.EncodeOrc(w)).To(Succeed())
			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			var out rtConfig
			Expect(out.DecodeOrc(r)).To(Succeed())
			Expect(out).To(Equal(in))
		},
		Entry("tank variant", rtConfig{Variant: rtConfigTank{
			rtBase{Key: "t1"}, rtTank{Width: 1.5},
		}}),
		Entry("valve variant", rtConfig{Variant: rtConfigValve{
			rtBase{Key: "v1"}, rtValve{Open: true},
		}}),
	)

	It("Should reject encoding a nil variant", func() {
		w := orc.NewWriter(0)
		Expect(
			rtConfig{}.EncodeOrc(w),
		).To(MatchError(ContainSubstring("nil or unknown variant")))
	})

	It("Should reject decoding an unknown discriminator tag", func() {
		w := orc.NewWriter(0)
		w.String("bogus")
		r := orc.NewReader(nil)
		r.ResetBytes(w.Bytes())
		var out rtConfig
		Expect(
			out.DecodeOrc(r),
		).To(MatchError(ContainSubstring(`unknown variant "bogus"`)))
	})
})

// rtNode mirrors the depth guard the generator emits for recursive types,
// locking the runtime semantics: input nested past orc.MaxDecodeDepth fails
// with ErrRecursionDepth instead of growing the stack without bound.
type rtNode struct{ Children []rtNode }

func (n rtNode) EncodeOrc(w *orc.Writer) error {
	w.Uint32(uint32(len(n.Children)))
	for _, c := range n.Children {
		if err := c.EncodeOrc(w); err != nil {
			return err
		}
	}
	return nil
}

func (n *rtNode) DecodeOrc(r *orc.Reader) error {
	if err := r.PushDepth(orc.MaxDecodeDepth); err != nil {
		return err
	}
	defer r.PopDepth()
	count, err := r.CollectionLen()
	if err != nil || count == 0 {
		return err
	}
	n.Children = make([]rtNode, count)
	for i := range n.Children {
		if err := n.Children[i].DecodeOrc(r); err != nil {
			return err
		}
	}
	return nil
}

var _ = Describe("Recursive Codec Depth Guard", func() {
	It("Should round-trip nesting within the depth limit", func() {
		in := rtNode{Children: []rtNode{{Children: []rtNode{{}}}, {}}}
		w := orc.NewWriter(0)
		Expect(in.EncodeOrc(w)).To(Succeed())
		r := orc.NewReader(nil)
		r.ResetBytes(w.Bytes())
		var out rtNode
		Expect(out.DecodeOrc(r)).To(Succeed())
		Expect(out).To(Equal(in))
	})

	It("Should reject input nested past the depth limit", func() {
		w := orc.NewWriter(0)
		for range orc.MaxDecodeDepth {
			w.Uint32(1)
		}
		w.Uint32(0)
		r := orc.NewReader(nil)
		r.ResetBytes(w.Bytes())
		var out rtNode
		Expect(out.DecodeOrc(r)).To(MatchError(orc.ErrRecursionDepth))
	})
})

var _ = Describe("Versioned codec requirement", func() {
	It(
		"Should reject a marshaled type outside a versions/vN package",
		func() {
			loader := NewMockFileLoader()
			source := `
			@go output "core/pkg/service/thing"
			Key = uuid
			Thing struct {
				key  Key {@key}
				name string
				@go marshal
			}
		`
			req := MustGenerateRequest(source, "thing", loader)
			Expect(marshal.New(marshal.DefaultOptions()).Generate(req)).
				Error().To(MatchError(ContainSubstring("must be versioned")))
		},
	)

	It(
		"Should accept a marshaled type in a versions/vN package",
		func() {
			loader := NewMockFileLoader()
			source := `
			@go output "core/pkg/service/thing/versions/v2"
			Thing struct {
				key  uuid @key
				name string
				@go marshal
			}
		`
			resp := MustGenerate(source, "thing", loader,
				marshal.New(marshal.DefaultOptions()))
			ExpectContent(resp, "core/pkg/service/thing/versions/v2/codec.gen.go").
				ToContain("Thing) EncodeOrc")
		},
	)
})

var _ = ShouldNotLeakGoroutinesPerSpec()
