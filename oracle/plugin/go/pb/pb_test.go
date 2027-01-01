// Copyright 2027 Synnax Labs, Inc.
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

	DescribePlugin(
		pb.New(pb.DefaultOptions()),
		"go/pb",
		[]string{"pb"},
		[]string{"go/types", "pb/types"},
	)

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, pbPlugin)
	}, GoldenCases("testdata"))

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

		It("Should translate a field that an embedded parent's name hides", func() {
			resp := MustGenerate(`
				@go output "core/pkg/test"
				@pb

				Meta struct { m string }
				Color enum {
					red = "red"
				}
				Other struct {
					meta Color
				}
				Child struct extends Meta, Other { c string }
				Mark struct { mark string? }
				Marked struct<T?> extends Mark {
					c     string
					value T?
				}
			`, "test", loader, pbPlugin)
			ExpectContent(resp, "translator.gen.go").
				ToBeValidGoSource().
				ToContain(
					"otherMetaVal, err := ColorToPB(r.Other.Meta)",
					"otherMetaVal,",
					"r.Other.Meta, err = ColorFromPB(pb.Meta)",
					"if r.Mark.Mark != nil",
					"pb.Mark = r.Mark.Mark",
					"r.Mark.Mark = pb.Mark",
				)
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
		})

		Context("slice translator name collisions", func() {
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
					loader.Add("schemas/thing", `
					@go output "core/pkg/service/thing"
					@pb

					Item struct {
						key string
					}

					Items struct {
						count int32
					}
				`)
					loader.Add("schemas/derived", `
					import "schemas/thing"

					@go output "core/pkg/service/derived"

					Special struct extends thing.Item {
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
						ToContain("thingpb.ItemListToPB(")
				},
			)
		})

		DescribeTable(
			"Should name the Go type of a nested array of a struct from another package",
			func(field string, expected ...string) {
				loader.Add("schemas/x/thing", `
					@go output "x/go/thing"
					@pb

					Thing struct {
						key string
					}

					Things = Thing[]

					Strata Things[]
				`)
				loader.Add("schemas/synnax/stage", `
					import "schemas/x/thing"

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
					ToNotContain("stage.Things", "stage.Strata")
			},
			Entry("a list of a list alias", "strata thing.Things[]",
				"func() ([]thing.Things, error) {",
				"vals, err := thingpb.ThingsFromPB(w.Values)",
			),
			Entry("a distinct list of lists", "strata thing.Strata",
				"func() (thing.Strata, error) {",
				"result := make(thing.Strata, len(pb.Strata))",
			),
		)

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
	})

	Describe("Generate edge cases", func() {
		Context("fixed-size uint8 array", func() {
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
				Entry("a distinct type", "hash Hash?",
					"pb.Hash = r.Hash.Bytes()",
					"val := crypto.FromBytes(pb.Hash)",
					"r.Hash = &val",
				),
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
