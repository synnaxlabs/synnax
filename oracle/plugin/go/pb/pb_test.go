// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/pb"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestGoPB(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin Go PB Suite", SuiteConfig())
}

var _ = Describe("Go PB Plugin", func() {
	var (
		loader   *MockFileLoader
		pbPlugin *pb.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		pbPlugin = pb.New(pb.DefaultOptions())
	})

	Describe("Plugin Interface", func() {
		It("Should have correct name", func() {
			Expect(pbPlugin.Name()).To(Equal("go/pb"))
		})

		It("Should filter on pb domain", func() {
			Expect(pbPlugin.Domains()).To(Equal([]string{"pb"}))
		})

		It("Should require go/types and pb/types", func() {
			Expect(pbPlugin.Requires()).To(Equal([]string{"go/types", "pb/types"}))
		})
	})

	Describe("Generate", func() {
		It("Should translate the recursive Where of a filter", func() {
			AddFilterSchema(loader)
			resp := MustGenerate(ThingFilter, "thing", loader, pbPlugin)
			ExpectContent(resp, "thing/pb/translator.gen.go").
				ToBeValidGoSource().
				ToContain(
					"vals, err := WheresToPB(r.And)",
					"pb.And = &WhereList{Values: vals}",
					"pb.Not, err = WhereToPB(*r.Not)",
					"vals, err := WheresFromPB(pb.And.Values)",
					"val, err := WhereFromPB(pb.Not)",
					"r.Not = &val",
				)
		})

		DescribeTable("Should keep an empty optional list present", func(
			field, backward string,
		) {
			resp := MustGenerate(`
				@go output "core/pkg/service/thing"
				@pb

				Thing struct {
					key uuid
					`+field+`
				}
			`, "thing", loader, pbPlugin)
			ExpectContent(resp, "translator.gen.go").
				ToBeValidGoSource().
				ToContain(`xpb "github.com/synnaxlabs/x/pb"`, backward)
		},
			Entry(
				"a list it copies",
				"names string[]?",
				"r.Names = xpb.ListValues(pb.Names.Values)",
			),
			Entry("a list it converts", "ids uuid[]?", "r.IDs = xpb.ListValues(vals)"),
		)

		It(
			"Should convert each element of a list that protobuf retypes",
			func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Thing struct {
						key   uuid
						ports uint12[]
						sizes uint20[]
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"lo.Map(r.Ports, func(v types.Uint12, _ int) uint32 { "+
							"return uint32(v) })",
						"if result[i], err = xpb.Narrow[types.Uint12](v); "+
							"err != nil {",
						"lo.Map(r.Sizes, func(v types.Uint20, _ int) uint32 { "+
							"return uint32(v) })",
						"lo.Map(pb.Sizes, func(v uint32, _ int) types.Uint20 { "+
							"return types.Uint20(v) })",
					)
			},
		)

		It(
			"Should translate a type-parameter field as the array it defaults to",
			func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Box struct<T = string[]> {
						key   uuid
						value T?
					}

					Bytes struct<T = uint8[]> {
						key   uuid
						value T
					}

					Pair struct<T = uint8[2]> {
						key   uuid
						value T
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"pb.Value = &StringList{Values: r.Value}",
						"r.Value = xpb.ListValues(pb.Value.Values)",
						"Value: lo.Map(r.Value, func(v uint8, _ int) uint32 { "+
							"return uint32(v) }),",
						"r.Value, err = func() ([]uint8, error) {",
						"if result[i], err = xpb.Narrow[uint8](v); err != nil {",
						"Value: r.Value[:],",
						"r.Value = func() (a [2]uint8) { copy(a[:], pb.Value); "+
							"return a }()",
					)
			},
		)

		It(
			"Should translate each generic use over a plain value through its own message",
			func() {
				AddFilterSchema(loader)
				resp := MustGenerate(ThingFilter, "thing", loader, pbPlugin)
				ExpectContent(resp, "thing/pb/translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"func UuidSetToPB(r filter.Set[uuid.UUID]) (*UuidSet, error) {",
						"func UuidSetFromPB(pb *UuidSet) (filter.Set[uuid.UUID], error) {",
						"pb.In = &UuidList{Values: lo.Map(r.In,",
						"pb.Key, err = UuidSetToPB(*r.Key)",
						"val, err := UuidSetFromPB(pb.Key)",
					).
					ToNotContain("filterpb.SetToPB")
			},
		)

		It("Should translate each element of a list of a generic use", func() {
			AddFilterSchema(loader)
			resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"
				@pb

				Thing struct {
					key   uuid
					sets  filter.Set<uuid>[]
					ids   filter.Set<uuid>[]?
					names filter.Set<string>[]?
				}
			`, "thing", loader, pbPlugin)
			ExpectContent(resp, "translator.gen.go").
				ToBeValidGoSource().
				ToContain(
					"func UuidSetsToPB(rs []filter.Set[uuid.UUID]) ([]*UuidSet, error) {",
					"func StringSetsFromPB(pbs []*StringSet) ([]filter.Set[string], error) {",
					"setsVal, err := UuidSetsToPB(r.Sets)",
					"r.Sets, err = UuidSetsFromPB(pb.Sets)",
					"pb.Ids = &UuidSetList{Values: vals}",
					"pb.Names = &StringSetList{Values: vals}",
					"vals, err := StringSetsFromPB(pb.Names.Values)",
				).
				ToNotContain("SetsToPB[", "FilterSetList")
		})

		It("Should translate each value of a map of a generic use", func() {
			AddFilterSchema(loader)
			resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"
				@pb

				Thing struct {
					key  uuid
					sets map<string, filter.Set<uuid>>
				}
			`, "thing", loader, pbPlugin)
			ExpectContent(resp, "translator.gen.go").
				ToBeValidGoSource().
				ToContain(
					"make(map[string]*UuidSet, len(r.Sets))",
					"make(map[string]filter.Set[uuid.UUID], len(pb.Sets))",
					"UuidSetToPB(v)",
					"UuidSetFromPB(v)",
				).
				ToNotContain("filterpb.SetToPB", "filterpb.SetFromPB")
		})

		Context("field-level omit", func() {
			It("Should not translate a field omitted in pb", func() {
				source := `
					@go output "core/pkg/service/auth"
					@pb

					Session struct {
						key     string
						hash    bytes { @pb omit }
						subject string
					}
				`
				resp := MustGenerate(source, "auth", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToContain("Subject").
					ToNotContain("Hash")
			})
		})

		Context("schema defaults", func() {
			It(
				"Should start a translated struct from its defaults and keep them for an "+
					"omitted message",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					Spec struct {
						type string = "valve"
					}

					Source union on value_type {
						boolean Spec
					}

					Config struct {
						name   string
						source Source = boolean
					}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToContain(
							`"github.com/synnaxlabs/x/defaults"`,
							"\tdefaults.Prefill(&r)\n",
							"\tif pb.Source != nil {\n"+
								"\t\tr.Source, err = SourceFromPB(pb.Source)\n",
							"\tdefaults.FillGroups(&r)\n\treturn r, nil\n}",
						)
				},
			)

			It(
				"Should not fill defaults for a struct that has none",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					Spec struct {
						type string
					}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToNotContain("defaults.Prefill", "x/defaults")
				},
			)
		})

		Context("protoc Go names", func() {
			It("Should keep an underscore that a digit follows", func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Body struct {
						r float64
					}

					Auth union on mechanism {
						scram_sha_256 Body
					}

					Thing struct {
						a_1 string
						ai0_value string
						auth Auth
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"A_1: r.A1,",
						"r.A1 = pb.A_1",
						"Ai0Value: r.AI0Value,",
						"pb.Variant = &Auth_ScramSha_256{ScramSha_256: inner}",
						"case *Auth_ScramSha_256:",
						"inner, err := BodyFromPB(v.ScramSha_256)",
					)
			})

			It(
				"Should add an underscore to a name that protoc-gen-go reserves",
				func() {
					resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Body struct {
						r float64
					}

					Auth union on mechanism {
						marshal       Body
						proto_reflect Body
					}

					Thing struct {
						reset      uint32
						descriptor string
						name       string
						auth       Auth
					}
				`, "thing", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(
							"Reset_: r.Reset,",
							"r.Reset = pb.Reset_",
							"Descriptor_: r.Descriptor,",
							"r.Descriptor = pb.Descriptor_",
							"Name: r.Name,",
							"pb.Variant = &Auth_Marshal_{Marshal_: inner}",
							"case *Auth_Marshal_:",
							"inner, err := BodyFromPB(v.Marshal_)",
							"pb.Variant = &Auth_ProtoReflect{ProtoReflect: inner}",
							"inner, err := BodyFromPB(v.ProtoReflect)",
						)
				},
			)
		})

		Context("union translation", func() {
			It(
				"Should generate oneof translators for a discriminated union",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					Spec struct {
						type string
						props record
					}

					Source union on value_type {
						boolean Spec
						number Spec
					}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"func SourceToPB(r schematic.Source) (*Source, error)",
							"if r.Variant == nil {",
							"case schematic.BooleanSource:",
							"inner, err := SpecToPB(v.Spec)",
							"pb.Variant = &Source_Boolean{Boolean: inner}",
							`errors.Newf("Source: unknown variant %T", r.Variant)`,
							"func SourceFromPB(pb *Source) (schematic.Source, error)",
							"case *Source_Number:",
							"r.Variant = schematic.NumberSource{Spec: inner}",
							"func SourcesToPB(rs []schematic.Source) ([]*Source, error)",
						)
				},
			)

			It("Should translate an optional union field of a generic struct", func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/schematic"
					@pb

					Spec struct {
						type string
					}

					Source union on value_type {
						boolean Spec
					}

					Box struct<T> {
						value  T
						source Source?
					}
				`, "schematic", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"pb.Source, err = SourceToPB(*r.Source)",
						"val, err := SourceFromPB(pb.Source)",
						"r.Source = &val",
					).
					ToNotContain("r.Source = SourceFromPB(pb.Source)")
			})

			It("Should refuse a union message with no variant set", func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/schematic"
					@pb

					Spec struct {
						type string
					}

					Source union on value_type {
						boolean Spec
					}
				`, "schematic", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"if pb == nil {\n\t\treturn r, nil",
						"default:\n\t\treturn r, errors.Wrap(validate.ErrValidation, "+
							`"Source: no variant set")`,
						`"github.com/synnaxlabs/x/validate"`,
					)
			})

			It(
				"Should route union-typed fields through the union translators",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					Spec struct {
						type string
					}

					Source union on value_type {
						boolean Spec
					}

					Config struct {
						source Source
						sources Source[]
					}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"sourceVal, err := SourceToPB(r.Source)",
							"r.Source, err = SourceFromPB(pb.Source)",
							"SourcesToPB(r.Sources)",
							"SourcesFromPB(pb.Sources)",
						)
				},
			)

			It(
				"Should camelize multi-word variant values in oneof wrapper names",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					Body struct {
						width float64
					}

					Shape union on variant {
						isoCap Body
						tJunction Body
					}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"case schematic.ISOCapShape:",
							"pb.Variant = &Shape_IsoCap{IsoCap: inner}",
							"case *Shape_TJunction:",
							"r.Variant = schematic.TJunctionShape{Body: inner}",
						)
				},
			)

			It(
				"Should suffix oneof wrapper names that collide with protoc methods",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					Spec struct {
						type string
					}

					Sink union on value_type {
						string Spec
					}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"pb.Variant = &Sink_String_{String_: inner}",
							"case *Sink_String_:",
						)
				},
			)

			It(
				"Should convert record array fields through shared helpers",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					Config struct {
						overrides record[]
					}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"overridesVal, err := recordsToPB(r.Overrides)",
							"r.Overrides = recordsFromPB(pb.Overrides)",
							"func recordsToPB(rs []msgpack.EncodedJSON) ([]*structpb.Struct, error)",
							"func recordsFromPB(pbs []*structpb.Struct) []msgpack.EncodedJSON",
						)
				},
			)

			It(
				"Should convert union map values through union translators",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					Spec struct {
						type string
					}

					Source union on value_type {
						boolean Spec
					}

					Config struct {
						sources map<string, Source>
					}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"SourceToPB(v)",
							"SourceFromPB(v)",
						)
				},
			)

			It(
				"Should deref optional typedef fields for conversion",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					Key uint32 {
						@doc value "is a channel key."
					}

					Config struct {
						state_channel Key?
					}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"v := uint32(*r.StateChannel)",
							"pb.StateChannel = &v",
						)
				},
			)

			DescribeTable(
				"Should parse optional uuid fields through their pointee",
				func(decl string, expected ...string) {
					source := `
					@go output "core/pkg/service/library"
					@pb

					` + decl + `

					Field struct {
						enumeration EntryKey?
					}
				`
					resp := MustGenerate(source, "library", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(expected...)
				},
				Entry("an alias", "EntryKey = uuid",
					"v := r.Enumeration.String()",
					"pb.Enumeration = &v",
					"v, err := uuid.Parse(*pb.Enumeration)",
					"r.Enumeration = &v",
				),
				Entry("a typedef", "EntryKey uuid",
					"v := uuid.UUID(*r.Enumeration).String()",
					"pb.Enumeration = &v",
					"v, err := uuid.Parse(*pb.Enumeration)",
					"r.Enumeration = new(library.EntryKey(v))",
				),
			)

			It(
				"Should translate union extends bases through the bases' own translators",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					Base struct {
						key string
					}

					Body struct {
						width float64
					}

					Shape union on variant extends Base {
						square Body
					}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(
							"pb.Base, err = BaseToPB(v.Base)",
							"m := schematic.SquareShape{Body: inner}",
							"m.Base, err = BaseFromPB(pb.Base)",
							"r.Variant = m",
						)
				},
			)

			It(
				"Should translate inline variants against the variant member",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					Base struct {
						key string
					}

					Shape union on variant extends Base {
						square {
							width float64
						}
						empty {}
					}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(
							"func SquareShapeToPB(r schematic.SquareShape) (*ShapeSquarePayload, error)",
							"inner, err := SquareShapeToPB(v)",
							"m := inner",
							"m.Base, err = BaseFromPB(pb.Base)",
						)
				},
			)

			It(
				"Should translate inline variants inherited through union composition",
				func() {
					source := `
					@go output "core/pkg/service/schematic"
					@pb

					NodeConfig union on variant {
						box {
							width float64
						}
					}

					EdgeConfig union on variant {
						pipe {
							length float64
						}
					}

					ElementConfig union on variant extends NodeConfig, EdgeConfig {}
				`
					resp := MustGenerate(source, "schematic", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(
							"func BoxNodeConfigToPB(r schematic.BoxNodeConfig) (*NodeConfigBoxPayload, error)",
							"func BoxElementConfigToPB(r schematic.BoxElementConfig) (*NodeConfigBoxPayload, error)",
							"func PipeElementConfigToPB(r schematic.PipeElementConfig) (*EdgeConfigPipePayload, error)",
							"pb.Variant = &ElementConfig_Box{Box: inner}",
						).
						ToNotContain("NodeConfigBoxPayloadToPB")
				},
			)
		})

		Context("simple struct translation", func() {
			It("Should generate ToPB and FromPB functions", func() {
				source := `
					@go output "core/pkg/service/user"
					@pb

					User struct {
						key uuid
						name string
						age int32
					}
				`
				resp := MustGenerate(source, "user", loader, pbPlugin)
				Expect(resp.Files).To(HaveLen(1))

				ExpectContent(resp, "translator.gen.go").
					ToContain(
						"// Code generated by oracle. DO NOT EDIT.",
						"package pb",
						"func UserToPB(r user.User) (*User, error)",
						"func UserFromPB(pb *User) (user.User, error)",
					).
					ToPreserveOrder(
						"func UserToPB",
						"func UserFromPB",
					)
			})

			It("Should generate slice translators", func() {
				source := `
					@go output "core/pkg/service/user"
					@pb

					User struct {
						key uuid
						name string
					}
				`
				resp := MustGenerate(source, "user", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain(
						"func UsersToPB(rs []user.User) ([]*User, error)",
						"func UsersFromPB(pbs []*User) ([]user.User, error)",
					)
			})

			It(
				"Should use List suffix for already-plural type names",
				func() {
					source := `
					@go output "arc/go/ir"
					@pb

					Authorities struct {
						default uint8?
					}
				`
					resp := MustGenerate(source, "ir", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"func AuthoritiesListToPB(",
							"func AuthoritiesListFromPB(",
						)
				},
			)
		})

		Context("primitive field conversions", func() {
			DescribeTable(
				"Should narrow a proto integer with an error",
				func(field string, expected ...string) {
					resp := MustGenerate(`
						@go output "core/test"
						@pb

						Index uint16

						Test struct {
							`+field+`
						}
					`, "test", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(expected...)
				},
				Entry("a scalar", "index uint16",
					"Index: uint32(r.Index),",
					"r.Index, err = xpb.Narrow[uint16](pb.Index)",
				),
				Entry("a signed scalar", "offset int8",
					"r.Offset, err = xpb.Narrow[int8](pb.Offset)",
				),
				Entry("an optional scalar", "index int16?",
					"v, err := xpb.Narrow[int16](*pb.Index)",
					"r.Index = &v",
				),
				Entry("a distinct type", "index Index",
					"r.Index, err = xpb.Narrow[test.Index](pb.Index)",
				),
				Entry("an array", "data uint8[]",
					"r.Data, err = func() ([]uint8, error) {",
					"if result[i], err = xpb.Narrow[uint8](v); err != nil {",
				),
				Entry("an optional array", "data uint16[]?",
					"vals, err := func() ([]uint16, error) {",
					"r.Data = xpb.ListValues(vals)",
				),
				Entry("a map value", "items map<string, Index>",
					"converted, err := xpb.Narrow[test.Index](v)",
				),
			)

			DescribeTable(
				"Should refuse a proto integer that overflows a uint12",
				func(field string, expected ...string) {
					resp := MustGenerate(`
						@go output "core/test"
						@pb

						Node uint12

						Test struct {
							`+field+`
						}
					`, "test", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(expected...)
				},
				Entry("a scalar", "port uint12",
					"Port: uint32(r.Port),",
					"r.Port, err = xpb.Narrow[types.Uint12](pb.Port)",
				),
				Entry("an optional scalar", "port uint12?",
					"v, err := xpb.Narrow[types.Uint12](*pb.Port)",
				),
				Entry("a distinct type", "node Node",
					"Node: uint32(r.Node),",
					"r.Node, err = xpb.Narrow[test.Node](pb.Node)",
				),
				Entry("an optional distinct type", "node Node?",
					"v, err := xpb.Narrow[test.Node](*pb.Node)",
				),
				Entry("an array", "ports uint12[]",
					"r.Ports, err = func() ([]types.Uint12, error) {",
					"if result[i], err = xpb.Narrow[types.Uint12](v); err != nil {",
				),
				Entry("an array of a distinct type", "nodes Node[]",
					"r.Nodes, err = func() ([]test.Node, error) {",
					"if result[i], err = xpb.Narrow[test.Node](v); err != nil {",
				),
				Entry("a map value", "items map<string, uint12>",
					"r.Items = make(map[string]types.Uint12, len(pb.Items))",
					"converted, err := xpb.Narrow[types.Uint12](v)",
				),
				Entry("a map value of a distinct type", "items map<string, Node>",
					"converted, err := xpb.Narrow[test.Node](v)",
				),
				Entry("a map key", "items map<uint12, uint32>",
					"r.Items = make(map[types.Uint12]uint32, len(pb.Items))",
					"key, err := xpb.Narrow[types.Uint12](k)",
				),
			)

			DescribeTable(
				"should convert primitive types correctly",
				func(fieldDecl, expectedForward, expectedBackward string) {
					source := `
						@go output "core/test"
						@pb

						Test struct {
							` + fieldDecl + `
						}
					`
					resp := MustGenerate(source, "test", loader, pbPlugin)
					content := MustContentOf(resp, "translator.gen.go")
					Expect(content).To(ContainSubstring(expectedForward))
					Expect(content).To(ContainSubstring(expectedBackward))
				},
				Entry("uuid to string",
					"key uuid",
					"Key: r.Key.String()",
					"r.Key, err = uuid.Parse(pb.Key)",
				),
				Entry("string passthrough",
					"name string",
					"Name: r.Name",
					"r.Name = pb.Name",
				),
				Entry("bool passthrough",
					"active bool",
					"Active: r.Active",
					"r.Active = pb.Active",
				),
				Entry("int32 passthrough",
					"count int32",
					"Count: r.Count",
					"r.Count = pb.Count",
				),
				Entry("int64 passthrough",
					"count int64",
					"Count: r.Count",
					"r.Count = pb.Count",
				),
				Entry("uint32 passthrough",
					"count uint32",
					"Count: r.Count",
					"r.Count = pb.Count",
				),
				Entry("uint64 passthrough",
					"count uint64",
					"Count: r.Count",
					"r.Count = pb.Count",
				),
				Entry("float32 passthrough",
					"value float32",
					"Value: r.Value",
					"r.Value = pb.Value",
				),
				Entry("float64 passthrough",
					"value float64",
					"Value: r.Value",
					"r.Value = pb.Value",
				),
				Entry("bytes passthrough",
					"data bytes",
					"Data: r.Data",
					"r.Data = pb.Data",
				),
			)
		})

		Context("array field conversions", func() {
			It("Should handle uuid array to string array", func() {
				source := `
					@go output "core/test"
					@pb

					Test struct {
						keys uuid[]
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("Keys: lo.Map(r.Keys").
					ToContain("r.Keys, err = func() ([]uuid.UUID, error)")
			})

			It(
				"Should handle an array of a distinct type over uuid",
				func() {
					source := `
					@go output "core/test"
					@pb

					Key uuid

					Test struct {
						keys Key[]
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"Keys: lo.Map(r.Keys, func(u test.Key, _ int) string { return uuid.UUID(u).String() })",
							"r.Keys, err = func() ([]test.Key, error)",
							"result[i] = test.Key(parsed)",
						)
				},
			)

			It(
				"Should translate an enum array element by element",
				func() {
					source := `
					@go output "core/test"
					@pb

					Variant enum {
						success = "success"
						error = "error"
					}

					Test struct {
						variants Variant[]
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"lo.MapErr(r.Variants, func(v test.Variant, _ int) (Variant, error) { return VariantToPB(v) })",
							"lo.MapErr(pb.Variants, func(v Variant, _ int) (test.Variant, error) { return VariantFromPB(v) })",
							"func VariantToPB(",
						)
				},
			)

			It(
				"Should hold an enum that drops unknown values as strings",
				func() {
					source := `
					@go output "core/test"
					@pb

					Variant enum {
						success = "success"

						@unknown drop
					}

					Test struct {
						variants Variant[]
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"lo.Map(r.Variants, func(v test.Variant, _ int) string { return string(v) })",
							"xpb.KnownEnums[test.Variant](pb.Variants)",
						).
						ToNotContain("func VariantToPB(")
				},
			)

			It("Should handle string array passthrough", func() {
				source := `
					@go output "core/test"
					@pb

					Test struct {
						tags string[]
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("Tags: r.Tags").
					ToContain("r.Tags = pb.Tags")
			})
		})

		Context("enum translation", func() {
			It("Should translate an enum value that a platform macro names", func() {
				source := `
					@go output "core/test"
					@pb

					Parity enum {
						none = "none"
						even = "even"
					}

					Port struct {
						parity Parity
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToContain("Parity_PARITY_NONE_VALUE", "Parity_PARITY_EVEN_VALUE")
			})

			It(
				"Should generate enum ToPB and FromPB functions that return errors",
				func() {
					source := `
					@go output "core/status"
					@pb

					Status enum {
						unknown = 0
						pending = 1
						active = 2
					}

					Task struct {
						key uuid
						status Status
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"func StatusToPB(v status.Status) (Status, error)",
							"func StatusFromPB(v Status) (status.Status, error)",
						).
						ToContain(
							"case status.StatusUnknown:",
							"case status.StatusPending:",
							"case status.StatusActive:",
						)
				},
			)

			It(
				"Should return an error for unrecognized enum values",
				func() {
					source := `
					@go output "core/status"
					@pb

					Status enum {
						unknown = 0
						active = 1
					}

					Task struct {
						key uuid
						status Status
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)
					content := MustContentOf(resp, "translator.gen.go")

					// ToPB default case should return error, not a silent default
					Expect(
						content,
					).ToNot(ContainSubstring("default:\n\t\treturn Status_STATUS_"))
					Expect(content).To(ContainSubstring("default:"))
					Expect(content).To(ContainSubstring("errors.Newf"))

					// FromPB default case should return error, not a silent default
					Expect(
						content,
					).ToNot(ContainSubstring("default:\n\t\treturn status.Status"))
					// An unset field reads as the zero member, which only the default
					// case handles.
					Expect(content).ToNot(ContainSubstring("STATUS_UNSPECIFIED"))
				},
			)

			It(
				"Should propagate enum errors in struct ToPB fields",
				func() {
					source := `
					@go output "core/status"
					@pb

					Status enum {
						active = 0
						inactive = 1
					}

					Task struct {
						key uuid
						status Status
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)
					content := MustContentOf(resp, "translator.gen.go")

					// Enum conversion in struct should handle the error return
					Expect(content).To(ContainSubstring("StatusToPB(r.Status)"))
					Expect(content).To(ContainSubstring("if err != nil"))
				},
			)

			It(
				"Should propagate enum errors in struct FromPB fields",
				func() {
					source := `
					@go output "core/status"
					@pb

					Status enum {
						active = 0
						inactive = 1
					}

					Task struct {
						key uuid
						status Status
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)
					content := MustContentOf(resp, "translator.gen.go")

					// Enum conversion in struct should handle the error return
					Expect(content).To(ContainSubstring("StatusFromPB(pb.Status)"))
					Expect(content).To(ContainSubstring("if err != nil"))
				},
			)
		})

		It("Should translate an enum member by its @go name", func() {
			source := `
					@go output "core/ranger"
					@pb

					Stage enum {
						to_do = "to_do" {
							@go name "ToDo"
						}
						done = "done"
					}

					Range struct {
						key uuid
						stage Stage
					}
				`
			resp := MustGenerate(source, "ranger", loader, pbPlugin)
			ExpectContent(resp, "translator.gen.go").
				ToContain("case ranger.StageToDo:").
				ToNotContain("StageToDO")
		})

		It("Should use the translator of an enum that has another output", func() {
			resp := MustGenerate(`
				@go output "core/pkg/service/thing"
				@pb

				Level enum {
					low  = "low"
					high = "high"
				}
				Request struct {
					level Level?

					@go output "core/pkg/api/thing"
				}
				Thing struct {
					level Level
				}
			`, "thing", loader, pbPlugin)
			ExpectContent(resp, "core/pkg/api/thing/pb/translator.gen.go").
				ToContain("thingpb.LevelToPB(*r.Level)", "thingpb.LevelFromPB(*pb.Level)").
				ToNotContain("func LevelToPB(")
		})

		It("Should preserve enum declaration order", func() {
			source := `
					@go output "core/status"
					@pb

					Alpha enum {
						unknown = 0
						active = 1
					}

					Beta enum {
						unknown = 0
						active = 1
					}

					Charlie enum {
						unknown = 0
						active = 1
					}

					Task struct {
						key uuid
						alpha Alpha
						beta Beta
						charlie Charlie
					}
				`
			resp := MustGenerate(source, "status", loader, pbPlugin)

			ExpectContent(resp, "translator.gen.go").
				ToPreserveOrder(
					"func AlphaToPB",
					"func AlphaFromPB",
					"func BetaToPB",
					"func BetaFromPB",
					"func CharlieToPB",
					"func CharlieFromPB",
				)
		})

		Context("optional fields", func() {
			It(
				"Should handle optional primitive with nil check",
				func() {
					source := `
					@go output "core/test"
					@pb

					Test struct {
						key uuid
						name string?
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("if r.Name != nil {").
						ToContain("if pb.Name != nil {")
				},
			)

			It(
				"Should deref the pointer on forward and rebind on backward for optional string enums",
				func() {
					// Regression: a optional enum field was emitting
					// `pb.Type, err = TickTypeToPB(r.Type)` even though r.Type
					// is *TickType and TickTypeToPB takes a value. Backward
					// emitted `r.Type = TickTypeFromPB(pb.Type)` ignoring both
					// the returned error and the pointer target type. The fix
					// derefs in the forward call and uses the same val/&val
					// dance the optional struct branch already had.
					source := `
					@go output "core/test"
					@pb

					TickType enum {
						linear = "linear"
						time   = "time"
					}

					Axis struct {
						key   string
						type  TickType?
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					content := ExpectContent(resp, "translator.gen.go")
					content.ToContain("val, err := TickTypeToPB(*r.Type)")
					content.ToContain("pb.Type = &val")
					content.ToContain("val, err := TickTypeFromPB(*pb.Type)")
					content.ToContain("r.Type = &val")
					content.ToNotContain("TickTypeToPB(r.Type)")
					content.ToNotContain("pb.Type, err = TickTypeToPB")
					content.ToNotContain("TickTypeFromPB(pb.Type)")
				},
			)

			It(
				"Should deref the pointer on forward and rebind on backward for optional integer enums",
				func() {
					source := `
					@go output "core/test"
					@pb

					Level enum {
						low    = 0
						medium = 1
						high   = 2
					}

					Item struct {
						key   string
						level Level?
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					content := ExpectContent(resp, "translator.gen.go")
					content.ToContain("val, err := LevelToPB(*r.Level)")
					content.ToContain("pb.Level = &val")
					content.ToContain("val, err := LevelFromPB(*pb.Level)")
					content.ToContain("r.Level = &val")
					content.ToNotContain("LevelToPB(r.Level)")
					content.ToNotContain("pb.Level, err = LevelToPB")
					content.ToNotContain("LevelFromPB(pb.Level)")
				},
			)
		})

		Context("generic struct with all-defaulted type params", func() {
			It(
				"Should emit a non-generic translator call when every type param is defaulted and no args are provided",
				func() {
					// Regression: a field whose type is a generic struct with a
					// fully-defaulted parameter list (e.g. Bounds<T extends
					// numeric = float64>) used to short-circuit to a raw
					// `pb.Bounds = r.Bounds` assignment because the generic
					// branch required at least one explicit type arg, and the
					// non-generic branch was guarded behind an early return.
					// The fix falls through to the regular non-generic
					// translator call, which matches the Go pb shape that
					// itself emits a concrete BoundsToPB signature for the
					// defaulted instantiation.
					source := `
					@go output "core/test"
					@pb

					Bounds struct<T extends numeric = float64> {
						lower T
						upper T
					}

					Axis struct {
						key    string
						bounds Bounds
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					content := ExpectContent(resp, "translator.gen.go")
					content.ToContain("BoundsToPB(r.Bounds)")
					content.ToContain("BoundsFromPB(pb.Bounds)")
					content.ToNotContain("pb.Bounds = r.Bounds")
					content.ToNotContain("r.Bounds = pb.Bounds")
				},
			)
		})

		Context("struct reference fields", func() {
			It("Should call nested struct translators", func() {
				source := `
					@go output "core/task"
					@pb

					Status struct {
						code int32
						message string
					}

					Task struct {
						key uuid
						status Status
					}
				`
				resp := MustGenerate(source, "task", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("StatusToPB(r.Status)").
					ToContain("StatusFromPB(pb.Status)")
			})

			It("Should handle array of struct references", func() {
				source := `
					@go output "core/task"
					@pb

					Item struct {
						key uuid
						name string
					}

					Container struct {
						key uuid
						items Item[]
					}
				`
				resp := MustGenerate(source, "task", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("ItemsToPB(r.Items)").
					ToContain("ItemsFromPB(pb.Items)")
			})

			It(
				"Should use List suffix for array of already-plural struct references",
				func() {
					source := `
					@go output "arc/go/ir"
					@pb

					Authorities struct {
						default uint8?
					}

					Function struct {
						key uuid
						authorities Authorities[]
					}
				`
					resp := MustGenerate(source, "ir", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("AuthoritiesListToPB(r.Authorities)").
						ToContain("AuthoritiesListFromPB(pb.Authorities)")
				},
			)
		})

		Context("slice translator name collisions", func() {
			It("Should use List suffix when the plural names another struct", func() {
				source := `
					@go output "core/pkg/service/ni/device"
					@pb

					AnalogInputPorts struct {
						index uint32
					}

					AnalogInputPort struct {
						port uint16
					}

					Device struct {
						analog_input  AnalogInputPorts
						analog_inputs AnalogInputPort[]
					}
				`
				resp := MustGenerate(source, "device", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain(
						"func AnalogInputPortsToPB(r device.AnalogInputPorts)",
						"func AnalogInputPortListToPB(rs []device.AnalogInputPort)",
						"func AnalogInputPortListFromPB(pbs []*AnalogInputPort)",
						"AnalogInputPortListToPB(r.AnalogInputs)",
						"AnalogInputPortListFromPB(pb.AnalogInputs)",
					).
					ToNotContain("func AnalogInputPortsToPB(rs []")
			})

			It("Should use List suffix for an array of a union", func() {
				source := `
					@go output "core/pkg/service/schematic"
					@pb

					Spec struct {
						type string
					}

					Source union on value_type {
						boolean Spec
					}

					Sources struct {
						count int32
					}

					Config struct {
						all     Sources
						sources Source[]
					}
				`
				resp := MustGenerate(source, "schematic", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain(
						"func SourceListToPB(rs []schematic.Source) ([]*Source, error)",
						"SourceListToPB(r.Sources)",
						"SourceListFromPB(pb.Sources)",
					).
					ToNotContain("func SourcesToPB(rs []")
			})

			It("Should use List suffix for an array of a generic struct", func() {
				source := `
					@go output "core/test"
					@pb

					Bound struct<T extends numeric = float64> {
						lower T
					}

					Bounds struct {
						count int32
					}

					Axis struct {
						all    Bounds
						bounds Bound[]
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain(
						"func BoundListToPB(",
						"BoundListToPB(r.Bounds)",
						"BoundListFromPB(pb.Bounds)",
					).
					ToNotContain("func BoundsToPB(rs []", "func BoundsToPB[")
			})

			It("Should use List suffix for a nested array of a struct", func() {
				source := `
					@go output "arc/go/ir"
					@pb

					Member struct {
						key string
					}

					Members struct {
						count int32
					}

					Row = Member[]

					Strata Row[]

					Stage struct {
						all    Members
						strata Strata
					}
				`
				resp := MustGenerate(source, "ir", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain(
						"func MemberListToPB(rs []ir.Member)",
						"vals, err := MemberListToPB(inner)",
					).
					ToNotContain("func MembersToPB(rs []")
			})

			It("Should use List suffix when the plural names a struct typedef", func() {
				source := `
					@go output "core/pkg/service/user"
					@pb

					User struct {
						key uuid
					}

					Users User

					Group struct {
						users User[]
					}
				`
				resp := MustGenerate(source, "user", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain(
						"func UsersToPB(",
						"func UserListToPB(rs []user.User)",
						"UserListToPB(r.Users)",
					).
					ToNotContain("func UsersToPB(rs []")
			})

			It("Should use List suffix for an array of a generic use", func() {
				AddFilterSchema(loader)
				resp := MustGenerate(`
					import "schemas/x/filter"

					@go output "core/pkg/service/thing"
					@pb

					UuidSets struct {
						count int32
					}

					Thing struct {
						all  UuidSets
						sets filter.Set<uuid>[]
					}
				`, "thing", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain(
						"func UuidSetListToPB(rs []filter.Set[uuid.UUID])",
						"UuidSetListToPB(r.Sets)",
						"UuidSetListFromPB(pb.Sets)",
					).
					ToNotContain("func UuidSetsToPB(rs []")
			})

			It(
				"Should ignore a type of another output with the same namespace",
				func() {
					loader.Add("schemas/x/color", `
					@go output "x/go/color"
					@pb

					Stops struct {
						count int32
					}
				`)
					loader.Add("schemas/synnax/color", `
					@go output "core/pkg/service/color"
					@pb

					Stop struct {
						position float64
					}

					Gradient struct {
						stops Stop[]
					}
				`)
					resp := MustGenerateMulti(loader, pbPlugin)

					ExpectContent(resp, "core/pkg/service/color/pb/translator.gen.go").
						ToContain(
							"func StopsToPB(rs []color.Stop)",
							"StopsToPB(r.Stops)",
						).
						ToNotContain("StopList")
				},
			)

			Context("two pb packages with the same namespace", func() {
				BeforeEach(func() {
					loader.Add("schemas/x/color", `
					@go output "x/go/color"
					@pb

					Color struct {
						r uint8
					}
				`)
					loader.Add("schemas/synnax/color", `
					@go output "core/pkg/service/color"
					@pb

					Stop struct {
						position float64
					}
				`)
				})

				It("Should import each pb package under its own alias", func() {
					resp := MustGenerate(`
					import "schemas/x/color"
					import "schemas/synnax/color"

					@go output "core/pkg/service/vis"
					@pb

					Gradient struct {
						key   uint32
						color color.Color
						stop  color.Stop
					}
				`, "vis", loader, pbPlugin)
					ExpectContent(resp, "core/pkg/service/vis/pb/translator.gen.go").
						ToBeValidGoSource().
						ToContain(
							`colorpb "github.com/synnaxlabs/synnax/x/go/color/pb"`,
							`servicecolorpb "github.com/synnaxlabs/synnax/core/pkg/service/color/pb"`,
							"colorpb.ColorToPB(r.Color)",
							"servicecolorpb.StopToPB(r.Stop)",
							"servicecolorpb.StopFromPB(pb.Stop)",
						)
				})

				It("Should refuse two Go packages that take the same alias", func() {
					req := MustGenerateRequest(`
					import "schemas/x/color"
					import "schemas/synnax/color"

					@go output "core/pkg/service/vis"
					@pb

					Gradient struct {
						key    uint32
						colors map<string, color.Color>
						stops  map<string, color.Stop>
					}
				`, "vis", loader)
					Expect(pbPlugin.Generate(req)).Error().
						To(MatchError(ContainSubstring("import alias conflicts")))
				})
			})

			It(
				"Should call a hand-written translator without an error",
				func() {
					loader.Add("schemas/x/color", `
					@go output "x/go/color"
					@pb

					Color struct {
						r uint8
						@pb hand
					}
				`)
					loader.Add("schemas/synnax/color", `
					import "schemas/x/color"

					@go output "core/pkg/service/color"
					@pb

					Fixed struct {
						name     string = "fixed"
						value    color.Color
						optional color.Color?
						byKey    map<string, color.Color>
						stops    color.Color[]
					}
				`)
					resp := MustGenerateMulti(loader, pbPlugin)

					ExpectContent(resp, "core/pkg/service/color/pb/translator.gen.go").
						ToContain(
							"Value: colorpb.ColorToPB(r.Value)",
							"\tif pb.Value != nil {\n"+
								"\t\tr.Value = colorpb.ColorFromPB(pb.Value)\n",
							"pb.Optional = colorpb.ColorToPB(*r.Optional)",
							"val := colorpb.ColorFromPB(pb.Optional)",
							"pb.ByKey[k] = colorpb.ColorToPB(v)",
							"r.ByKey[k] = colorpb.ColorFromPB(v)",
							"Stops: lo.Map(r.Stops, func(v ",
							"*colorpb.Color { return colorpb.ColorToPB(v) })",
							"r.Stops = lo.Map(pb.Stops, func(v *colorpb.Color, _ int) ",
							"{ return colorpb.ColorFromPB(v) })",
						).
						ToNotContain("err := colorpb.Color", "err = colorpb.Color")
				},
			)

			It(
				"Should call a hand-written translator without an error in a union, "+
					"a typedef, and a nested array",
				func() {
					loader.Add("schemas/x/color", `
					@go output "x/go/color"
					@pb

					Color struct {
						r uint8
						@pb hand
					}
				`)
					loader.Add("schemas/synnax/paint", `
					import "schemas/x/color"

					@go output "core/pkg/service/paint"
					@pb

					Base struct {
						key string
					}

					Body struct {
						width float64
					}

					Fill union on variant extends Base {
						solid color.Color
						plain Body
					}

					Tinted union on variant extends color.Color {
						plain Body
					}

					Accent color.Color

					Row = color.Color[]

					Grid struct {
						rows Row[]
					}
				`)
					resp := MustGenerateMulti(loader, pbPlugin)

					ExpectContent(resp, "core/pkg/service/paint/pb/translator.gen.go").
						ToBeValidGoSource().
						ToContain(
							"\t\tvar err error\n\t\tinner := colorpb.ColorToPB(v.Color)\n"+
								"\t\tpb.Base, err = BaseToPB(v.Base)",
							"\t\tvar err error\n\t\tinner := colorpb.ColorFromPB(v.Solid)\n",
							"\t\tpb.Color = colorpb.ColorToPB(v.Color)\n",
							"m.Color = colorpb.ColorFromPB(pb.Color)",
							"return color_pb.ColorToPB(color.Color(r)), nil",
							"return paint.Accent(color_pb.ColorFromPB(pb)), nil",
							"*RowWrapper { return &RowWrapper{Values: lo.Map(inner, ",
						).
						ToNotContain(
							"err := colorpb.Color",
							"err = colorpb.Color",
							"ColorsToPB",
						)
				},
			)

			It(
				"Should name an ancestor's slice translators by the ancestor's output",
				func() {
					loader.Add("schemas/base", `
					@go output "core/pkg/service/base"
					@pb

					Item struct {
						key string
					}

					Items struct {
						count int32
					}
				`)
					loader.Add("schemas/derived", `
					import "schemas/base"

					@go output "core/pkg/service/derived"

					Special struct extends base.Item {
						extra string
					}
				`)
					loader.Add("schemas/holder", `
					import "schemas/derived"

					@go output "core/pkg/service/holder"
					@pb

					Holder struct {
						items derived.Special[]
					}
				`)
					resp := MustGenerateMulti(loader, pbPlugin)

					ExpectContent(resp, "core/pkg/service/holder/pb/translator.gen.go").
						ToContain("basepb.ItemListToPB(")
				},
			)
		})

		Context("nested array of struct", func() {
			It(
				"Should delegate to generated helpers via IIFE when inner element is a struct",
				func() {
					source := `
					@go output "arc/go/ir"
					@pb

					Member struct {
						key string
						value int32
					}

					Members = Member[]

					Strata Members[]

					Stage struct {
						key string
						strata Strata
					}
				`
					resp := MustGenerate(source, "ir", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							// Outer type matches the distinct named wrapper
							"func() (ir.Strata, error) {",
							"result := make(ir.Strata, len(pb.Strata))",
							// Forward IIFE delegates to MembersToPB per inner slice
							"func() ([]*MembersWrapper, error) {",
							"result := make([]*MembersWrapper, len(r.Strata))",
							"for i, inner := range r.Strata {",
							"vals, err := MembersToPB(inner)",
							"result[i] = &MembersWrapper{Values: vals}",
							// Backward IIFE delegates to MembersFromPB
							"for i, w := range pb.Strata {",
							"vals, err := MembersFromPB(w.Values)",
						).
						ToNotContain(
							// Must not fall back to the broken primitive lo.Map form
							"lo.Map(r.Strata, func(inner []string",
							"lo.Map(pb.Strata, func(w *MembersWrapper",
						)
				},
			)
		})

		DescribeTable(
			"Should return the error of an optional nested array",
			func(field, result string) {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Pair struct {
						value uint32
					}

					Pairs = Pair[]
					IDs = uuid[]

					Thing struct {
						key uuid
						`+field+`
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"if pb.Items != nil {\n\t\tval, err := func() ("+result+", error) {",
						"r.Items = val",
					).
					ToNotContain("r.Items = func()")
			},
			Entry("of structs", "items Pairs[]?", "[]thing.Pairs"),
			Entry("of UUIDs", "items IDs[]?", "[]thing.IDs"),
		)

		DescribeTable(
			"Should translate a distinct type over a struct through the struct",
			func(field string, expected ...string) {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Pair struct {
						value uint32
					}

					Wrapped Pair

					Thing struct {
						key uuid
						`+field+`
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(expected...).
					ToNotContain("Items: r.Items", "r.Items = pb.Items", "pb.Items = r.Items")
			},
			Entry("a required field", "items Wrapped",
				"itemsVal, err := PairToPB(thing.Pair(r.Items))",
				"r.Items, err = func() (thing.Wrapped, error) { "+
					"b, err := PairFromPB(pb.Items); return thing.Wrapped(b), err }()",
			),
			Entry("an optional field", "items Wrapped?",
				"pb.Items, err = PairToPB(thing.Pair(*r.Items))",
				"r.Items = &val",
			),
			Entry("an array", "items Wrapped[]",
				"lo.MapErr(r.Items, func(v thing.Wrapped, _ int) (*Pair, error) { "+
					"return PairToPB(thing.Pair(v)) })",
				"lo.MapErr(pb.Items, func(v *Pair, _ int) (thing.Wrapped, error) { "+
					"b, err := PairFromPB(v); return thing.Wrapped(b), err })",
			),
			Entry("a map value", "items map<string, Wrapped>",
				"pb.Items = make(map[string]*Pair",
				"converted, err := PairToPB(thing.Pair(v))",
				"r.Items = make(map[string]thing.Wrapped",
			),
		)

		DescribeTable(
			"Should translate a distinct type over a hand-translated struct with no error",
			func(field string, expected ...string) {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Pair struct {
						value uint32
						@pb hand
					}

					Wrapped Pair

					Thing struct {
						key uuid
						`+field+`
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(expected...).
					ToNotContain("Items: r.Items", "r.Items = pb.Items", "pb.Items = r.Items")
			},
			Entry("a required field", "items Wrapped",
				"Items: PairToPB(thing.Pair(r.Items))",
				"r.Items = thing.Wrapped(PairFromPB(pb.Items))",
			),
			Entry("an optional field", "items Wrapped?",
				"pb.Items = PairToPB(thing.Pair(*r.Items))",
				"val := thing.Wrapped(PairFromPB(pb.Items))",
			),
			Entry("an array", "items Wrapped[]",
				"lo.Map(r.Items, func(v thing.Wrapped, _ int) *Pair { "+
					"return PairToPB(thing.Pair(v)) })",
				"lo.Map(pb.Items, func(v *Pair, _ int) thing.Wrapped { "+
					"return thing.Wrapped(PairFromPB(v)) })",
			),
			Entry("a map value", "items map<string, Wrapped>",
				"pb.Items = make(map[string]*Pair",
				"PairToPB(thing.Pair(v))",
				"thing.Wrapped(PairFromPB(v))",
			),
		)

		DescribeTable(
			"Should name the Go type of a nested array of a struct from another package",
			func(field string, expected ...string) {
				loader.Add("schemas/x/member", `
					@go output "x/go/member"
					@pb

					Member struct {
						key string
					}

					Members = Member[]

					Strata Members[]
				`)
				loader.Add("schemas/synnax/stage", `
					import "schemas/x/member"

					@go output "core/pkg/service/stage"
					@pb

					Stage struct {
						key string
						`+field+`
					}
				`)
				resp := MustGenerateMulti(loader, pbPlugin)
				ExpectContent(resp, "core/pkg/service/stage/pb/translator.gen.go").
					ToBeValidGoSource().
					ToContain(expected...).
					ToNotContain("stage.Members", "stage.Strata")
			},
			Entry("a list of a list alias", "strata member.Members[]",
				"func() ([]member.Members, error) {",
				"vals, err := memberpb.MembersFromPB(w.Values)",
			),
			Entry("a distinct list of lists", "strata member.Strata",
				"func() (member.Strata, error) {",
				"result := make(member.Strata, len(pb.Strata))",
			),
		)

		Context("nested array of primitive", func() {
			It("Should map each inner array as its own Go type", func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Row = float64[]
					Col int32[]

					Thing struct {
						key uuid
						rows Row[]
						cols Col[]
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"lo.Map(r.Rows, func(inner thing.Row, _ int) *RowWrapper {",
						"lo.Map(pb.Rows, func(w *RowWrapper, _ int) thing.Row {",
						"lo.Map(r.Cols, func(inner thing.Col, _ int) *ColWrapper {",
						"lo.Map(pb.Cols, func(w *ColWrapper, _ int) thing.Col {",
					).
					ToNotContain("[]string")
			})

			It(
				"Should narrow each element of a nested array of a narrow integer",
				func() {
					resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Row = int16[]

					Thing struct {
						key uuid
						rows Row[]
					}
				`, "thing", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(
							"lo.Map(r.Rows, func(inner thing.Row, _ int) *RowWrapper {",
							"return &RowWrapper{Values: lo.Map(inner, func(v int16, _ int) int32",
							"func() ([]thing.Row, error) {",
							"for i, w := range pb.Rows {",
							"xpb.Narrow[int16](v)",
						)
				},
			)

			It("Should parse each element of a nested array of uuid", func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Row = uuid[]

					Thing struct {
						key uuid
						rows Row[]
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"func(u uuid.UUID, _ int) string { return uuid.UUID(u).String() }",
						"uuid.Parse(s)",
						"func() ([]thing.Row, error) {",
					)
			})

			It("Should cast each element of a nested array of a distinct type", func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Key uint32
					Row = Key[]

					Thing struct {
						key uuid
						rows Row[]
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"lo.Map(inner, func(v thing.Key, _ int) uint32 { return uint32(v) })",
						"lo.Map(w.Values, func(v uint32, _ int) thing.Key { return thing.Key(v) })",
					)
			})

			It(
				"Should return the error of each element of a nested enum array",
				func() {
					resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Status enum {
						success = "success"
						error = "error"
					}
					Row = Status[]

					Thing struct {
						key uuid
						rows Row[]
					}
				`, "thing", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(
							"func() ([]*RowWrapper, error) {",
							"func() ([]thing.Row, error) {",
							"lo.MapErr(inner, func(v thing.Status, _ int) (Status, error) { return StatusToPB(v) })",
							"lo.MapErr(w.Values, func(v Status, _ int) (thing.Status, error) { return StatusFromPB(v) })",
							"result[i] = &RowWrapper{Values: vals}",
							"result[i] = vals",
						)
				},
			)

			It("Should keep the type arguments of a generic inner array", func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Row<T> = T[]

					Thing struct {
						key uuid
						rows Row<string>[]
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"func(inner thing.Row[string], _ int) *",
						"_ int) thing.Row[string] { return w.Values }",
					)
			})
		})

		Context("generic struct translation", func() {
			It("Should generate generic translator functions", func() {
				source := `
					@go output "core/container"
					@pb

					Container struct<T> {
						key uuid
						value T
					}
				`
				resp := MustGenerate(source, "container", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain(
						"func ContainerToPB[T any](",
						"translateT func(T) (*anypb.Any, error)",
					)
			})

			It("Should import anypb for generic types", func() {
				source := `
					@go output "core/container"
					@pb

					Container struct<T> {
						value T
					}
				`
				resp := MustGenerate(source, "container", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("google.golang.org/protobuf/types/known/anypb")
			})

			It(
				"Should propagate comparable constraint to translator functions",
				func() {
					source := `
					@go output "core/control"
					@pb

					State struct<R> {
						resource R
					}

					Transfer struct<R extends comparable> {
						from State<R>?
						to   State<R>?
					}
				`
					resp := MustGenerate(source, "control", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("func TransferToPB[R comparable](").
						ToContain("func TransferFromPB[R comparable](").
						ToContain("func TransfersToPB[R comparable](").
						ToContain("func TransfersFromPB[R comparable](").
						ToContain("StateToPB(*r.From, translateR)").
						ToContain("StateFromPB(pb.From, translateR)").
						ToContain("translateR")
				},
			)

			It(
				"Should forward type param args for array fields of generic structs",
				func() {
					source := `
					@go output "core/control"
					@pb

					Transfer struct<R extends comparable> {
						key uuid
					}

					Update struct<R extends comparable> {
						transfers Transfer<R>[]
					}
				`
					resp := MustGenerate(source, "control", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("TransfersToPB[R](r.Transfers, translateR)").
						ToContain("TransfersFromPB[R](pb.Transfers, translateR)")
				},
			)
		})

		Context("naming conventions", func() {
			It("Should convert snake_case to PascalCase", func() {
				source := `
					@go output "core/test"
					@pb

					Test struct {
						created_at int64
						time_range string
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("CreatedAt:").
					ToContain("r.CreatedAt").
					ToContain("TimeRange:")
			})
		})

		Context("import management", func() {
			It("Should not import context package", func() {
				source := `
					@go output "core/test"
					@pb

					Test struct {
						key uuid
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToNotContain(`"context"`)
			})

			It(
				"Should import uuid package when uuid fields present",
				func() {
					source := `
					@go output "core/test"
					@pb

					Test struct {
						key uuid
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(`"uuid"`)
				},
			)

			It(
				"Should import lo package when array conversions needed",
				func() {
					source := `
					@go output "core/test"
					@pb

					Test struct {
						keys uuid[]
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(`"github.com/samber/lo"`)
				},
			)
		})

		Context("omit directive", func() {
			It("Should skip structs with @pb omit", func() {
				source := `
					@go output "core/test"
					@pb

					Internal struct {
						secret string

						@pb omit
					}

					Public struct {
						key uuid
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("func PublicToPB").
					ToNotContain("InternalToPB")
			})
		})

		Context("multiple structs", func() {
			It("Should generate translators for all structs", func() {
				source := `
					@go output "core/test"
					@pb

					User struct {
						key uuid
						name string
					}

					Group struct {
						key uuid
						name string
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("func UserToPB").
					ToContain("func UserFromPB").
					ToContain("func GroupToPB").
					ToContain("func GroupFromPB")
			})

			It("Should preserve declaration order", func() {
				source := `
					@go output "core/test"
					@pb

					First struct { key uuid }
					Second struct { key uuid }
					Third struct { key uuid }
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToPreserveOrder(
						"func FirstToPB",
						"func SecondToPB",
						"func ThirdToPB",
					)
			})
		})

		Context("no pb directive", func() {
			It("Should not generate file when @pb is absent", func() {
				source := `
					@go output "core/test"

					User struct {
						key uuid
						name string
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)
				Expect(resp.Files).To(BeEmpty())
			})
		})

		Context("output path", func() {
			It(
				"Should generate file in pb subdirectory of go output",
				func() {
					source := `
					@go output "core/pkg/service/user"
					@pb

					User struct {
						key uuid
					}
				`
					resp := MustGenerate(source, "user", loader, pbPlugin)
					Expect(resp.Files).To(HaveLen(1))
					Expect(
						resp.Files[0].Path,
					).To(Equal("core/pkg/service/user/pb/translator.gen.go"))
				},
			)
		})

		Context("timestamp and timespan conversions with telem import", func() {
			BeforeEach(func() {
				loader.Add("schemas/telem", `
					@go output "x/go/telem"
					@pb

					TimeStamp uint64
					TimeSpan int64
				`)
			})

			It("Should convert timestamp typedef via uint64", func() {
				source := `
					import "schemas/telem"

					@go output "core/test"
					@pb

					Test struct {
						created_at telem.TimeStamp
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("uint64(r.CreatedAt)").
					ToContain("telem.TimeStamp(pb.CreatedAt)")
			})

			It("Should convert timespan typedef via int64", func() {
				source := `
					import "schemas/telem"

					@go output "core/test"
					@pb

					Test struct {
						duration telem.TimeSpan
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("int64(r.Duration)").
					ToContain("telem.TimeSpan(pb.Duration)")
			})
		})

		Context("typedef (distinct type) conversions", func() {
			It("Should convert typedef with numeric base", func() {
				source := `
					@go output "core/test"
					@pb

					Key uint32

					Test struct {
						rack Key
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("uint32(r.Rack)").
					ToContain("test.Key(pb.Rack)")
			})

			It("Should convert typedef with uuid base", func() {
				source := `
					@go output "core/test"
					@pb

					ResourceKey uuid

					Test struct {
						resource_key ResourceKey
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("uuid.UUID(r.ResourceKey).String()").
					ToContain("uuid.Parse(pb.ResourceKey)").
					ToContain("r.ResourceKey = test.ResourceKey(parsedResourceKey)")
			})

			DescribeTable(
				"Should convert a field of a primitive or a distinct type over one",
				func(field string, expected ...string) {
					source := `
					@go output "core/test"
					@pb

					Ident uuid
					Doc record
					Blob bytes
					Thing any

					Test struct {
						` + field + `
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").ToContain(expected...)
				},
				Entry("a distinct record", "doc Doc",
					"docVal, err := structpb.NewStruct(r.Doc)",
					"r.Doc = test.Doc(pb.Doc.AsMap())",
				),
				Entry("distinct bytes", "blob Blob",
					"Blob: r.Blob,",
					"r.Blob = test.Blob(pb.Blob)",
				),
				Entry("a distinct any", "thing Thing",
					"thingVal, err := json.Marshal(r.Thing)",
					"r.Thing = test.Thing(func() any {",
				),
				Entry("an optional uuid", "key uuid?",
					"v := r.Key.String()",
					"pb.Key = &v",
					"v, err := uuid.Parse(*pb.Key)",
					"r.Key = &v",
				),
				Entry("an optional distinct uuid", "owner Ident?",
					"v := uuid.UUID(*r.Owner).String()",
					"v, err := uuid.Parse(*pb.Owner)",
					"r.Owner = new(test.Ident(v))",
				),
				Entry("an optional any", "thing any?",
					"v, err := json.Marshal(*r.Thing)",
					"pb.Thing = v\n",
					"r.Thing = &v",
				),
				Entry("an optional distinct any", "thing Thing?",
					"v, err := json.Marshal(*r.Thing)",
					"v := test.Thing(func() any {",
				),
				Entry("an optional distinct record", "doc Doc?",
					"pb.Doc, err = structpb.NewStruct(r.Doc)",
					"r.Doc = test.Doc(pb.Doc.AsMap())",
				),
				Entry("optional distinct bytes", "blob Blob?",
					"pb.Blob = r.Blob\n",
					"r.Blob = test.Blob(pb.Blob)",
				),
			)

			It("Should convert an optional field of a generic struct through its value",
				func() {
					source := `
					@go output "core/test"
					@pb

					Ident uuid

					Container struct<T> {
						item  T
						owner Ident?
						thing any?
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").ToContain(
						"translateT func(T) (*anypb.Any, error)",
						"v, err := json.Marshal(*r.Thing)",
						"pb.Thing = v\n",
						"r.Owner = new(test.Ident(v))",
					)
				},
			)

			It("Should translate optional and list fields of a type parameter",
				func() {
					source := `
					@go output "core/test"
					@pb

					Set struct<T> {
						eq  T?
						all T[]
						in  T[]?
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").ToContain(
						"translateT(*r.Eq)",
						"lo.MapErr(r.All, func(v T, _ int) (*anypb.Any, error) { "+
							"return translateT(v) })",
						"lo.MapErr(pb.All, func(v *anypb.Any, _ int) (T, error) { "+
							"return translateT(v) })",
						"lo.MapErr(pb.In.Values, func(v *anypb.Any, _ int) (T, error) { "+
							"return translateT(v) })",
					)
				},
			)
		})

		Context("key domain with numeric types", func() {
			It(
				"Should convert key field with numeric key domain",
				func() {
					source := `
					@go output "core/test"
					@pb

					Key uint32

					Test struct {
						rack Key { @key }
						name string
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("uint32(r.Rack)").
						ToContain("test.Key(pb.Rack)")
				},
			)

			It("Should narrow a narrow numeric key field with an error", func() {
				resp := MustGenerate(`
					@go output "core/test"
					@pb

					Test struct {
						key uint16 { @key }
						name string
					}
				`, "test", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(
						"Key: uint32(r.Key),",
						"r.Key, err = xpb.Narrow[uint16](pb.Key)",
					)
			})
		})

		Context("int8 conversion", func() {
			It("Should widen int8 to int32", func() {
				source := `
					@go output "core/test"
					@pb

					Test struct {
						priority int8
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("int32(r.Priority)").
					ToContain("r.Priority, err = xpb.Narrow[int8](pb.Priority)")
			})
		})

		Context("@go name and @pb name annotations", func() {
			It("Should use custom Go name in translator", func() {
				source := `
					@go output "core/test"
					@go name "CustomName"
					@pb

					Test struct {
						key uuid
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("test.CustomName")
			})

			It(
				"Should use custom PB name in translator function",
				func() {
					source := `
					@go output "core/test"
					@pb name "ProtoTest"

					Test struct {
						key uuid
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("func ProtoTestToPB").
						ToContain("func ProtoTestFromPB")
				},
			)
		})

		Context("@go hand enum handling", func() {
			It(
				"Should generate against hand-written enum values when @go hand",
				func() {
					source := `
					@go output "core/status"
					@go hand
					@pb

					Status enum {
						active = 0
						inactive = 1
					}

					Task struct {
						key uuid
						status Status
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("status.StatusActive").
						ToContain("status.StatusInactive")
				},
			)
		})

		Context("@go omit handling", func() {
			It(
				"Should generate no translator for a type omitted in Go",
				func() {
					source := `
					@go output "core/status"
					@pb

					Status enum {
						@go omit
						active = 0
						inactive = 1
					}

					Task struct {
						key uuid
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("func TaskToPB").
						ToNotContain("Status")
				},
			)
		})

		Context("uint8 primitive conversion", func() {
			It(
				"Should dereference optional uint8 pointer for conversion",
				func() {
					source := `
					@go output "arc/go/ir"
					@pb

					Authorities struct {
						default  uint8?
						channels map<uint32, uint8>?
					}
				`
					resp := MustGenerate(source, "ir", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("uint32(*r.Default)").
						ToContain("v, err := xpb.Narrow[uint8](*pb.Default)").
						ToContain("pb.Channels = make(map[uint32]uint32").
						ToContain("pb.Channels[k] = uint32(v)").
						ToContain("r.Channels = make(map[uint32]uint8").
						ToContain("converted, err := xpb.Narrow[uint8](v)").
						ToContain("r.Channels[k] = converted")
				},
			)
		})

		Context("record field conversion", func() {
			It("Should handle record fields with structpb", func() {
				source := `
					@go output "core/test"
					@pb

					Test struct {
						data record
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("structpb.NewStruct(r.Data)").
					ToContain("pb.Data.AsMap()")
			})
		})

		Context("map with record value conversion", func() {
			It(
				"Should generate error-returning forward loop for map<K, record>",
				func() {
					source := `
					@go output "core/test"
					@pb

					Test struct {
						bags map<uint32, record>?
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("pb.Bags = make(map[uint32]*structpb.Struct").
						ToContain("converted, err := structpb.NewStruct(v)").
						ToContain("pb.Bags[k] = converted").
						ToContain("r.Bags = make(map[uint32]msgpack.EncodedJSON").
						ToContain("r.Bags[k] = msgpack.EncodedJSON(v.AsMap())")
				},
			)
		})

		Context("map with struct value conversion", func() {
			It(
				"Should generate error-returning loops in both directions for map<K, Struct>",
				func() {
					source := `
					@go output "core/test"
					@pb

					Inner struct {
						value uint32
					}

					Outer struct {
						items map<uint32, Inner>?
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("pb.Items = make(map[uint32]*Inner").
						ToContain("converted, err := InnerToPB(v)").
						ToContain("pb.Items[k] = converted").
						ToContain("r.Items = make(map[uint32]test.Inner").
						ToContain("converted, err := InnerFromPB(v)").
						ToContain("r.Items[k] = converted")
				},
			)
		})

		DescribeTable(
			"Should convert the UUID keys and values of a map through strings",
			func(field string, expected ...string) {
				resp := MustGenerate(`
					@go output "core/test"
					@pb

					Ident uuid

					Pair struct {
						value uint32
					}

					Test struct {
						`+field+`
					}
				`, "test", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(expected...).
					ToNotContain("Items: r.Items", "r.Items = pb.Items", "map[uuid]")
			},
			Entry("a UUID key", "items map<uuid, string>",
				"pb.Items = make(map[string]string",
				"pb.Items[uuid.UUID(k).String()] = v",
				"r.Items = make(map[uuid.UUID]string",
				"key, err := uuid.Parse(k)",
				"r.Items[key] = v",
			),
			Entry("a UUID key with a struct value", "items map<uuid, Pair>",
				"pb.Items = make(map[string]*Pair",
				"pb.Items[uuid.UUID(k).String()] = converted",
				"r.Items = make(map[uuid.UUID]test.Pair",
				"key, err := uuid.Parse(k)",
			),
			Entry("a UUID value", "items map<string, uuid>",
				"pb.Items[k] = uuid.UUID(v).String()",
				"r.Items = make(map[string]uuid.UUID",
				"converted, err := uuid.Parse(v)",
			),
			Entry("a distinct UUID key and value", "items map<Ident, Ident>?",
				"pb.Items[uuid.UUID(k).String()] = uuid.UUID(v).String()",
				"r.Items = make(map[test.Ident]test.Ident",
				"key, err := func() (test.Ident, error) { "+
					"u, err := uuid.Parse(k); return test.Ident(u), err }()",
			),
		)

		DescribeTable(
			"Should convert each enum value of a map through the enum translators",
			func(field string, expected ...string) {
				resp := MustGenerate(`
					@go output "core/test"
					@pb

					Mode enum {
						fast = "fast"
						slow = "slow"
					}

					Level enum {
						low = 1
						high = 2
					}

					Test struct {
						`+field+`
					}
				`, "test", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(expected...).
					ToNotContain("Items: r.Items", "r.Items = pb.Items")
			},
			Entry("a string enum value", "items map<string, Mode>",
				"pb.Items = make(map[string]Mode",
				"converted, err := ModeToPB(v)",
				"r.Items = make(map[string]test.Mode",
				"converted, err := ModeFromPB(v)",
				"func ModeFromPB(v Mode) (test.Mode, error)",
			),
			Entry("an int enum value", "items map<uint32, Level>",
				"pb.Items = make(map[uint32]Level",
				"converted, err := LevelToPB(v)",
				"r.Items = make(map[uint32]test.Level",
				"converted, err := LevelFromPB(v)",
			),
			Entry("an enum key and value", "items map<Mode, Mode>",
				"pb.Items[string(k)] = converted",
				"r.Items = make(map[test.Mode]test.Mode",
				"key, err := xpb.Enum[test.Mode](k)",
				"converted, err := ModeFromPB(v)",
			),
		)

		DescribeTable(
			"Should convert the keys and values of a map element-wise",
			func(field string, expected ...string) {
				source := `
					@go output "core/test"
					@pb

					Key uint32
					Small uint8
					Name string
					Port = uint16
					Doc record

					Pair struct {
						value uint32
					}

					Test struct {
						` + field + `
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").ToContain(expected...)
			},
			Entry("a narrow key with a direct value", "items map<uint16, uint32>",
				"pb.Items = make(map[uint32]uint32",
				"pb.Items[uint32(k)] = v",
				"r.Items = make(map[uint16]uint32",
				"key, err := xpb.Narrow[uint16](k)",
				"r.Items[key] = v",
			),
			Entry("a narrow key with a distinct value", "items map<uint8, Key>",
				"pb.Items = make(map[uint32]uint32",
				"pb.Items[uint32(k)] = uint32(v)",
				"r.Items = make(map[uint8]test.Key",
				"key, err := xpb.Narrow[uint8](k)",
				"r.Items[key] = test.Key(v)",
			),
			Entry("a signed narrow key", "items map<int16, int32>",
				"pb.Items = make(map[int32]int32",
				"pb.Items[int32(k)] = v",
				"r.Items = make(map[int16]int32",
				"key, err := xpb.Narrow[int16](k)",
			),
			Entry("a narrow key through an alias", "items map<Port, uint32>",
				"pb.Items[uint32(k)] = v",
				"key, err := xpb.Narrow[uint16](k)",
			),
			Entry("a narrow key with a struct value", "items map<uint8, Pair>",
				"pb.Items = make(map[uint32]*Pair",
				"converted, err := PairToPB(v)",
				"pb.Items[uint32(k)] = converted",
				"r.Items = make(map[uint8]test.Pair",
				"key, err := xpb.Narrow[uint8](k)",
				"r.Items[key] = converted",
			),
			Entry(
				"a narrow key with a value through an alias",
				"items map<uint16, Port>",
				"pb.Items = make(map[uint32]uint32",
				"pb.Items[uint32(k)] = uint32(v)",
				"r.Items = make(map[uint16]uint16",
				"converted, err := xpb.Narrow[uint16](v)",
				"r.Items[key] = converted",
			),
			Entry("a wide key with a distinct value", "items map<uint32, Key>",
				"pb.Items = make(map[uint32]uint32",
				"pb.Items[k] = uint32(v)",
				"r.Items[k] = test.Key(v)",
			),
			Entry("a distinct key with a direct value", "items map<Key, string>",
				"pb.Items = make(map[uint32]string",
				"pb.Items[uint32(k)] = v",
				"r.Items = make(map[test.Key]string",
				"key := test.Key(k)",
				"r.Items[key] = v",
			),
			Entry("a narrow distinct key", "items map<Small, uint32>",
				"pb.Items = make(map[uint32]uint32",
				"pb.Items[uint32(k)] = v",
				"r.Items = make(map[test.Small]uint32",
				"key, err := xpb.Narrow[test.Small](k)",
				"r.Items[key] = v",
			),
			Entry("a distinct key with a struct value", "items map<Key, Pair>",
				"pb.Items = make(map[uint32]*Pair",
				"pb.Items[uint32(k)] = converted",
				"r.Items = make(map[test.Key]test.Pair",
				"key := test.Key(k)",
				"r.Items[key] = converted",
			),
			Entry("a distinct key with a bytes value", "items map<Key, bytes>",
				"pb.Items = make(map[uint32][]byte",
				"pb.Items[uint32(k)] = v",
				"r.Items = make(map[test.Key][]byte",
				"key := test.Key(k)",
			),
			Entry("a narrow key with a bytes value", "items map<uint8, bytes>",
				"pb.Items = make(map[uint32][]byte",
				"pb.Items[uint32(k)] = v",
				"r.Items = make(map[uint8][]byte",
				"key, err := xpb.Narrow[uint8](k)",
			),
			Entry("a distinct string key", "items map<Name, Key>",
				"pb.Items = make(map[string]uint32",
				"pb.Items[string(k)] = uint32(v)",
				"r.Items = make(map[test.Name]test.Key",
				"key := test.Name(k)",
				"r.Items[key] = test.Key(v)",
			),
		)

		DescribeTable(
			"Should convert a string enum map key through a string",
			func(field string, expected ...string) {
				source := `
					@go output "core/test"
					@pb

					Port enum {
						dio0 = "DIO0"
						dio1 = "DIO1"
					}

					Alias = Port

					Pair struct {
						value uint32
					}

					Test struct {
						` + field + `
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").ToContain(expected...)
			},
			Entry("a direct value", "items map<Port, uint32>",
				"pb.Items = make(map[string]uint32",
				"pb.Items[string(k)] = v",
				"r.Items = make(map[test.Port]uint32",
				"key, err := xpb.Enum[test.Port](k)",
				"r.Items[key] = v",
			),
			Entry("a key through an alias", "items map<Alias, uint32>",
				"pb.Items = make(map[string]uint32",
				"key, err := xpb.Enum[test.Alias](k)",
			),
			Entry("a struct value", "items map<Port, Pair>",
				"pb.Items = make(map[string]*Pair",
				"pb.Items[string(k)] = converted",
				"r.Items = make(map[test.Port]test.Pair",
				"key, err := xpb.Enum[test.Port](k)",
				"r.Items[key] = converted",
			),
		)

		It("Should not cast a map value of a distinct record", func() {
			source := `
				@go output "core/test"
				@pb

				Doc record

				Test struct {
					items map<uint32, Doc>
				}
			`
			resp := MustGenerate(source, "test", loader, pbPlugin)
			ExpectContent(resp, "translator.gen.go").ToNotContain("record(v)")
		})

		DescribeTable(
			"Should convert each element that proto holds as a Struct or as bytes",
			func(field string, expected ...string) {
				source := `
					@go output "core/test"
					@pb

					Doc record
					Blob bytes
					Val any

					Test struct {
						` + field + `
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)
				ExpectContent(resp, "translator.gen.go").
					ToBeValidGoSource().
					ToContain(expected...)
			},
			Entry("a list of a distinct record", "items Doc[]",
				"lo.MapErr(r.Items, func(v test.Doc, _ int) (*structpb.Struct, error) "+
					"{ return structpb.NewStruct(v) })",
				"lo.Map(pb.Items, func(v *structpb.Struct, _ int) test.Doc "+
					"{ return test.Doc(v.AsMap()) })",
			),
			Entry("a list of a distinct bytes", "items Blob[]",
				"lo.Map(r.Items, func(v test.Blob, _ int) []byte { return v })",
				"lo.Map(pb.Items, func(v []byte, _ int) test.Blob "+
					"{ return test.Blob(v) })",
			),
			Entry("a list of a distinct any", "items Val[]",
				"lo.MapErr(r.Items, func(v test.Val, _ int) ([]byte, error) "+
					"{ return json.Marshal(v) })",
				"lo.Map(pb.Items, func(v []byte, _ int) test.Val { return test.Val("+
					"func() (a any) { _ = json.Unmarshal(v, &a); return a }()) })",
			),
			Entry("a list of any", "items any[]",
				"lo.MapErr(r.Items, func(v any, _ int) ([]byte, error) "+
					"{ return json.Marshal(v) })",
				"lo.Map(pb.Items, func(v []byte, _ int) any "+
					"{ return func() (a any) { _ = json.Unmarshal(v, &a); return a }() })",
			),
			Entry("an optional list of a distinct record", "items Doc[]?",
				"pb.Items = &DocList{Values: vals}",
				"r.Items = xpb.ListValues(lo.Map(pb.Items.Values, "+
					"func(v *structpb.Struct, _ int) test.Doc "+
					"{ return test.Doc(v.AsMap()) }))",
			),
			Entry("a map value of a distinct record", "items map<uint32, Doc>",
				"pb.Items = make(map[uint32]*structpb.Struct",
				"converted, err := structpb.NewStruct(v)",
				"r.Items = make(map[uint32]test.Doc",
				"r.Items[k] = test.Doc(v.AsMap())",
			),
			Entry("a map value of a distinct bytes", "items map<string, Blob>",
				"pb.Items = make(map[string][]byte",
				"pb.Items[k] = v",
				"r.Items = make(map[string]test.Blob",
				"r.Items[k] = test.Blob(v)",
			),
			Entry("a map value of a distinct any", "items map<string, Val>",
				"pb.Items = make(map[string][]byte",
				"converted, err := json.Marshal(v)",
				"r.Items[k] = test.Val("+
					"func() (a any) { _ = json.Unmarshal(v, &a); return a }())",
			),
			Entry("a map value of any", "items map<string, any>",
				"pb.Items = make(map[string][]byte",
				"converted, err := json.Marshal(v)",
				"r.Items = make(map[string]any",
				"r.Items[k] = func() (a any) { _ = json.Unmarshal(v, &a); return a }()",
			),
		)

		Context("any field conversion", func() {
			It("Should handle any fields with json.Marshal", func() {
				source := `
					@go output "core/test"
					@pb

					Test struct {
						value any
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("json.Marshal").
					ToContain("json.Unmarshal")
			})
		})
	})

	Describe("Check", func() {
	})

	Describe("primitive type conversions", func() {
		It("Should widen uint8 to uint32", func() {
			source := `
				@go output "core/test"
				@pb

				Test struct {
					priority uint8
				}
			`
			resp := MustGenerate(source, "test", loader, pbPlugin)

			ExpectContent(resp, "translator.gen.go").
				ToContain("uint32(r.Priority)").
				ToContain("r.Priority, err = xpb.Narrow[uint8](pb.Priority)")
		})

		It("Should convert uint12 with types import", func() {
			source := `
				@go output "core/test"
				@pb

				Test struct {
					value uint12
				}
			`
			resp := MustGenerate(source, "test", loader, pbPlugin)

			ExpectContent(resp, "translator.gen.go").
				ToContain("uint32(r.Value)").
				ToContain("r.Value, err = xpb.Narrow[types.Uint12](pb.Value)")
		})

		It("Should convert uint20 with types import", func() {
			source := `
				@go output "core/test"
				@pb

				Test struct {
					value uint20
				}
			`
			resp := MustGenerate(source, "test", loader, pbPlugin)

			ExpectContent(resp, "translator.gen.go").
				ToContain("uint32(r.Value)").
				ToContain("types.Uint20(pb.Value)")
		})

		It("Should convert record field with structpb import", func() {
			source := `
				@go output "core/test"
				@pb

				Test struct {
					metadata record
				}
			`
			resp := MustGenerate(source, "test", loader, pbPlugin)

			ExpectContent(resp, "translator.gen.go").
				ToContain("structpb.NewStruct(r.Metadata)").
				ToContain("pb.Metadata.AsMap()")
		})
	})

	Describe("typedef delegation", func() {
		Context("typedef wrapping a struct", func() {
			It(
				"Should generate delegation translator for typedef that wraps struct",
				func() {
					source := `
					@go output "core/test"
					@pb

					Base struct {
						key uuid
						name string
					}

					Custom = Base
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("func BaseToPB")
				},
			)
		})

		Context("cross-namespace typedef with numeric base", func() {
			BeforeEach(func() {
				loader.Add("schemas/ids", `
					@go output "core/ids"
					@pb

					NodeID uint32
				`)
			})

			It(
				"Should convert cross-namespace typedef with correct prefix",
				func() {
					source := `
					import "schemas/ids"

					@go output "core/cluster"
					@pb

					Cluster struct {
						node_id ids.NodeID
					}
				`
					resp := MustGenerate(source, "cluster", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("uint32(r.NodeID)").
						ToContain("ids.NodeID(pb.NodeId)")
				},
			)
		})
	})

	Describe("optional fields", func() {
		It(
			"Should handle optional struct reference with pointer",
			func() {
				source := `
				@go output "core/test"
				@pb

				Info struct {
					name string
				}

				Test struct {
					key uuid
					info Info?
				}
			`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("InfoToPB").
					ToContain("InfoFromPB")
			},
		)

		It(
			"Should wrap an optional struct array in a nullable wrapper message",
			func() {
				source := `
				@go output "core/test"
				@pb

				Info struct {
					name string
				}

				Test struct {
					key uuid
					infos Info[]?
				}
			`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("if r.Infos != nil").
					ToContain("pb.Infos = &InfoList{Values:").
					ToContain("if pb.Infos != nil").
					ToContain("InfoListFromPB(pb.Infos.Values)")
			},
		)

		It(
			"Should wrap an optional array in a generic struct translator",
			func() {
				source := `
				@go output "core/test"
				@pb

				Info struct {
					name string
				}

				Test struct {
					key uuid
					infos Info[]?
				}
			`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("pb.Infos = &InfoList{Values:").
					ToContain("InfoListFromPB(pb.Infos.Values)")
			},
		)
	})

	Describe("Generate edge cases", func() {
		Context("type alias to struct", func() {
			It("Should handle alias pointing to struct type", func() {
				source := `
					@go output "core/test"
					@pb

					User struct {
						key uuid
						name string
					}

					Person = User

					Container struct {
						key uuid
						person Person
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("func UserToPB").
					ToContain("func ContainerToPB")
			})
		})

		Context("struct with extends", func() {
			It("Should handle struct that extends another", func() {
				source := `
					@go output "core/test"
					@pb

					Base struct {
						key uuid
						name string
					}

					Derived struct extends Base {
						extra string
					}
				`
				resp := MustGenerate(source, "test", loader, pbPlugin)

				ExpectContent(resp, "translator.gen.go").
					ToContain("func BaseToPB").
					ToContain("func DerivedToPB").
					ToContain("Extra: r.Extra")
			})
		})

		Context("struct array references", func() {
			It(
				"Should use slice translator for struct array with error handling",
				func() {
					source := `
					@go output "core/test"
					@pb

					Item struct {
						key uuid
					}

					List struct {
						key uuid
						items Item[]
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("ItemsToPB(r.Items)").
						ToContain("if err != nil")
				},
			)
		})

		Context("generic struct with type args", func() {
			It(
				"Should generate generic translator with converter functions",
				func() {
					source := `
					@go output "core/test"
					@pb

					Wrapper struct<T> {
						key uuid
						data T
					}

					User struct {
						key uuid
					}

					UserWrapper = Wrapper<User>
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("func WrapperToPB[T any]").
						ToContain("translateT func")
				},
			)
		})

		Context("optional fields", func() {
			It(
				"Should round-trip an optional scalar through a pointer",
				func() {
					source := `
					@go output "core/test"
					@pb

					Test struct {
						key uuid
						name string?
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"if r.Name != nil {",
							"pb.Name = r.Name",
							"if pb.Name != nil {",
							"r.Name = pb.Name",
						)
				},
			)

			It(
				"Should round-trip an optional struct as a nullable wire field",
				func() {
					// A struct field with a "?" is nullable: its Go type is a
					// pointer and the proto field is `optional`. The translator
					// guards both directions on the pointer, converting only when
					// the value is present.
					source := `
					@go output "core/test"
					@pb

					Side enum {
						left  = "left"
						right = "right"
					}

					Anchor struct {
						side Side
					}

					Test struct {
						key    uuid
						anchor Anchor?
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"if r.Anchor != nil {",
							"pb.Anchor, err = AnchorToPB(*r.Anchor)",
							"if pb.Anchor != nil {",
							"val, err := AnchorFromPB(pb.Anchor)",
							"r.Anchor = &val",
						).
						ToNotContain(
							"if r.Anchor != (test.Anchor{}) {",
						)
				},
			)
		})

		Context("cross-namespace struct reference", func() {
			BeforeEach(func() {
				loader.Add("schemas/common", `
					@go output "core/common"
					@pb

					Info struct {
						key uuid
						description string
					}
				`)
			})

			It(
				"Should import pb package for cross-namespace struct",
				func() {
					source := `
					import "schemas/common"

					@go output "core/test"
					@pb

					Test struct {
						key uuid
						info common.Info
					}
				`
					resp := MustGenerate(source, "test", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("InfoToPB(r.Info)").
						ToContain("InfoFromPB(pb.Info)")
				},
			)
		})

		Context("enum in different namespace", func() {
			BeforeEach(func() {
				loader.Add("schemas/status", `
					@go output "core/status"
					@pb

					Status enum {
						unknown = 0
						active = 1
					}
				`)
			})

			It(
				"Should import pb package for cross-namespace enum",
				func() {
					source := `
					import "schemas/status"

					@go output "core/task"
					@pb

					Task struct {
						key uuid
						status status.Status
					}
				`
					resp := MustGenerate(source, "task", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain("StatusToPB(r.Status)")
				},
			)
		})

		Context("distinct type wrapping a primitive", func() {
			It(
				"Should cast in and out of the distinct Go type via protoType",
				func() {
					source := `
					@go output "core/task"
					@pb

					Priority uint16

					Task struct {
						key uuid
						priority Priority
					}
				`
					resp := MustGenerate(source, "task", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							// uint16 → uint32 on the wire, same-package alias prefix.
							"uint32(r.Priority)",
							"r.Priority, err = xpb.Narrow[task.Priority](pb.Priority)",
						)
				},
			)

			It(
				"Should use uuid.Parse when distinct wraps a uuid",
				func() {
					source := `
					@go output "core/task"
					@pb

					TaskID uuid

					Task struct {
						id TaskID
						name string
					}
				`
					resp := MustGenerate(source, "task", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							// A defined type has none of uuid.UUID's methods, so the
							// forward converts to uuid.UUID first.
							"uuid.UUID(r.ID).String()",
							"uuid.Parse(pb.Id)",
							"task.TaskID",
						)
				},
			)

			It(
				"Should emit lo.Map casts for array of same-namespace distinct primitive",
				func() {
					source := `
					@go output "core/task"
					@pb

					Priority uint16

					Task struct {
						priorities Priority[]
					}
				`
					resp := MustGenerate(source, "task", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"lo.Map(r.Priorities, func(v task.Priority, _ int) uint32 { return uint32(v) })",
							"r.Priorities, err = func() ([]task.Priority, error) {",
							"if result[i], err = xpb.Narrow[task.Priority](v); err != nil {",
						)
				},
			)

			It(
				"Should emit lo.Map casts with package alias for array of cross-namespace distinct primitive",
				func() {
					loader.Add("schemas/channel", `
					@go output "core/channel"
					@pb

					Key uint32
				`)

					source := `
					import "schemas/channel"

					@go output "core/series"
					@pb

					Series struct {
						keys channel.Key[]
					}
				`
					resp := MustGenerate(source, "series", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"lo.Map(r.Keys, func(v channel.Key, _ int) uint32 { return uint32(v) })",
							"lo.Map(pb.Keys, func(v uint32, _ int) channel.Key { return channel.Key(v) })",
						)
				},
			)
		})

		Context("fixed-size uint8 array", func() {
			It(
				"Should delegate to the distinct type's Bytes/FromBytes helpers",
				func() {
					source := `
					@go output "core/crypto"
					@pb

					Hash uint8[32]

					Digest struct {
						hash Hash
					}
				`
					resp := MustGenerate(source, "crypto", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"r.Hash.Bytes()",
							".FromBytes(pb.Hash)",
						)
				},
			)

			DescribeTable(
				"Should translate an optional one as optional bytes",
				func(field string, expected ...string) {
					resp := MustGenerate(`
						@go output "core/crypto"
						@pb

						Hash uint8[32]

						Digest struct {
							`+field+`
						}
					`, "crypto", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(expected...).
						ToNotContain("Uint8List", "HashList")
				},
				Entry("an inline array", "hash uint8[32]?",
					"pb.Hash = r.Hash[:]",
					"val := func() (a [32]uint8) { copy(a[:], pb.Hash); return a }()",
					"r.Hash = &val",
				),
				Entry("a distinct type", "hash Hash?",
					"pb.Hash = r.Hash.Bytes()",
					"val := crypto.FromBytes(pb.Hash)",
					"r.Hash = &val",
				),
			)
		})

		Context("delegation translator (distinct wrapping a struct)", func() {
			It(
				"Should generate a delegating translator that calls the base type's ToPB/FromPB",
				func() {
					loader.Add("schemas/ranger", `
					@go output "core/ranger"
					@pb output "core/ranger/pb"

					Range struct {
						key  uuid
						name string
					}
				`)

					source := `
					import "schemas/ranger"

					@go output "core/ranger/ts"
					@pb output "core/ranger/ts/pb"

					TSRange ranger.Range
				`
					resp := MustGenerate(source, "tsranger", loader, pbPlugin)

					// Delegation translator lives in the TSRange output path and
					// calls through to the base ranger.Range translator.
					ExpectContent(resp, "core/ranger/ts/pb/translator.gen.go").
						ToContain(
							"ranger_pb.RangeToPB(ranger.Range(r))",
							"ranger_pb.RangeFromPB",
							"ts.TSRange(result)",
						)
				},
			)

			It(
				"Should call the struct's own translators when it is in the same file",
				func() {
					resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Pair struct {
						value uint32
					}

					Wrapped Pair
				`, "thing", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(
							"func WrappedToPB(\n\tr thing.Wrapped,\n) (*Pair, error) {",
							"return PairToPB(thing.Pair(r))",
							"result, err := PairFromPB(pb)",
						).
						ToNotContain("service/thing/pb\"", "_pb.")
				},
			)
		})

		Context("struct with @key numeric field", func() {
			It(
				"Should cast through the Key type via protoType and namespace alias",
				func() {
					loader.Add("schemas/ids", `
					@go output "core/ids"
					@pb

					Key uint32 {
						@doc value "is an identifier"
					}
				`)

					source := `
					import "schemas/ids"

					@go output "core/node"
					@pb

					Node struct {
						id ids.Key {
							@key
						}
						name string
					}
				`
					resp := MustGenerate(source, "node", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"uint32(r.ID)",
							"ids.Key(pb.Id)",
						)
				},
			)

			DescribeTable(
				"Should convert a bare numeric @key field as its primitive",
				func(keyType string, expected ...string) {
					resp := MustGenerate(`
					@go output "core/node"
					@pb

					Node struct {
						id `+keyType+` {
							@key
						}
						name string
					}
				`, "node", loader, pbPlugin)
					ExpectContent(resp, "translator.gen.go").
						ToBeValidGoSource().
						ToContain(expected...).
						ToNotContain("node.Key")
				},
				Entry("a wide integer", "uint32", "Id: r.ID,", "r.ID = pb.Id"),
				Entry("a wide signed integer", "int64", "Id: r.ID,", "r.ID = pb.Id"),
			)
		})

		Context("generic struct instantiated with any", func() {
			It(
				"Should translate the values through the x/pb Any helpers",
				func() {
					source := `
					@go output "core/control"
					@pb

					Status struct<D?> {
						key     string
						details D
					}

					Response struct {
						status   Status<any>?
						statuses Status<any>[]
					}
				`
					resp := MustGenerate(source, "control", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							`xpb "github.com/synnaxlabs/x/pb"`,
							"StatusToPB(*r.Status, xpb.AnyToPBAny)",
							"StatusFromPB(pb.Status, xpb.AnyFromPBAny)",
							"StatusesToPB[any](r.Statuses, xpb.AnyToPBAny)",
							"StatusesFromPB[any](pb.Statuses, xpb.AnyFromPBAny)",
						)
				},
			)
		})

		Context("generic struct instantiated with a struct type arg", func() {
			It(
				"Should translate a nil type argument with the nil Any helpers",
				func() {
					source := `
					@go output "core/control"
					@pb

					Status struct<D?> {
						key     string
						details D
					}

					ChannelStatus = Status<nil>

					Channel struct {
						status ChannelStatus?
					}
				`
					resp := MustGenerate(source, "control", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"StatusToPB(*r.Status, xpb.NilToPBAny)",
							"StatusFromPB(pb.Status, xpb.NilFromPBAny)",
						)
				},
			)

			It(
				"Should convert the struct type argument through its JSON form",
				func() {
					source := `
					@go output "core/control"
					@pb

					Details struct {
						label string
					}

					Status struct<D> {
						key     string
						details D
					}

					Channel struct {
						status Status<Details>
					}
				`
					resp := MustGenerate(source, "control", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							`xpb "github.com/synnaxlabs/x/pb"`,
							// The argument and converters pin the instantiation.
							"StatusToPB(r.Status, xpb.ToAny[control.Details])",
							"StatusFromPB(pb.Status, xpb.FromAny[control.Details])",
						).
						ToNotContain("ToPBAny", "FromPBAny", "protojson")
				},
			)

			It(
				"Should translate an imported struct type argument in its own package",
				func() {
					loader.Add("schemas/common", `
					@go output "core/common"
					@pb

					Details struct {
						label string
					}
				`)
					source := `
					import "schemas/common"

					@go output "core/control"
					@pb

					Pair struct<A, B?> {
						first  A
						second B
					}

					Channel struct {
						pair Pair<common.Details, nil>
					}
				`
					resp := MustGenerate(source, "control", loader, pbPlugin)

					ExpectContent(resp, "translator.gen.go").
						ToContain(
							"PairToPB(r.Pair, xpb.ToAny[common.Details], "+
								"xpb.NilToPBAny)",
							"PairFromPB(pb.Pair, xpb.FromAny[common.Details], "+
								"xpb.NilFromPBAny)",
						)
				},
			)
		})

		Context("cross-schema namespace collision", func() {
			It(
				"Should not emit a non-@pb enum into another schema's pb translator when both schemas derive the same namespace",
				func() {
					// schemas/text.oracle and schemas/arc/text.oracle both
					// derive namespace "text" via DeriveNamespace. The first
					// declares Level without @pb. The second is @pb with its
					// own type. Level must not bleed into arc/text/pb because
					// its declaring file is not opted into pb.
					loader.Add("schemas/text", `
					@go output "x/go/text"

					Level enum {
						h1 = "h1"
						h2 = "h2"
					}
				`)
					loader.Add("schemas/arc/text", `
					@go output "arc/go/text"
					@pb

					Text struct {
						content string
					}
				`)
					resp := MustGenerateMulti(loader, pbPlugin)

					translatorFiles := make([]string, 0, len(resp.Files))
					for _, f := range resp.Files {
						translatorFiles = append(translatorFiles, f.Path)
						if strings.HasSuffix(f.Path, "/translator.gen.go") {
							Expect(string(f.Content)).ToNot(
								ContainSubstring("Level"),
								"non-@pb Level enum bled into pb output at %s",
								f.Path,
							)
						}
					}
					Expect(
						translatorFiles,
					).To(ConsistOf("arc/go/text/pb/translator.gen.go"))
				},
			)

			It(
				"Should import enum translators from a schema with the same filename",
				func() {
					loader.Add("schemas/x/color", `
					@go output "x/go/color"
					@pb

					Kind enum {
						solid    = 0
						gradient = 1
					}
				`)
					loader.Add("schemas/synnax/color", `
					import "schemas/x/color"

					@go output "core/pkg/service/color"
					@pb

					Named struct {
						kind color.Kind
					}
				`)
					resp := MustGenerateMulti(loader, pbPlugin)
					ExpectContent(resp, "core/pkg/service/color/pb/translator.gen.go").
						ToContain(
							`colorpb "github.com/synnaxlabs/synnax/x/go/color/pb"`,
							"colorpb.KindToPB(r.Kind)",
							"colorpb.KindFromPB(pb.Kind)",
						).
						ToNotContain("func KindToPB(")
				},
			)
		})

		Context("enum-only @pb schema", func() {
			It(
				"Should emit a translator file for a schema that declares only @pb enums",
				func() {
					// Without this, a dependent schema's @pb struct that
					// references the enum has no foreign translator to call.
					loader.Add("schemas/text", `
					@go output "x/go/text"
					@pb

					Level enum {
						h1    = "h1"
						h2    = "h2"
						small = "small"
					}
				`)
					resp := MustGenerateMulti(loader, pbPlugin)

					Expect(resp.Files).To(HaveLen(1))
					Expect(
						resp.Files[0].Path,
					).To(Equal("x/go/text/pb/translator.gen.go"))
					content := string(resp.Files[0].Content)
					Expect(content).To(ContainSubstring("func LevelToPB"))
					Expect(content).To(ContainSubstring("func LevelFromPB"))
					Expect(content).To(ContainSubstring("text.LevelH1"))
				},
			)

			It(
				"Should call the foreign translator when an @pb struct references a cross-namespace @pb enum",
				func() {
					loader.Add("schemas/text", `
					@go output "x/go/text"
					@pb

					Level enum {
						h1 = "h1"
						h2 = "h2"
					}
				`)
					loader.Add("schemas/lineplot", `
					import "schemas/text"

					@go output "core/lineplot"
					@pb

					Title struct {
						level text.Level
					}
				`)
					resp := MustGenerateMulti(loader, pbPlugin)

					var lineplotTranslator string
					for _, f := range resp.Files {
						if f.Path == "core/lineplot/pb/translator.gen.go" {
							lineplotTranslator = string(f.Content)
						}
					}
					Expect(lineplotTranslator).ToNot(BeEmpty())
					Expect(lineplotTranslator).To(ContainSubstring("textpb.LevelToPB"))
					Expect(
						lineplotTranslator,
					).To(ContainSubstring("textpb.LevelFromPB"))
					Expect(lineplotTranslator).ToNot(ContainSubstring("func LevelToPB"))
				},
			)
		})
	})
})

var _ = ShouldNotLeakGoroutinesPerSpec()
