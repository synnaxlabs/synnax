// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package json_test

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/cpp/json"
	cpptypes "github.com/synnaxlabs/oracle/plugin/cpp/types"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("C++ JSON Plugin", func() {
	var (
		loader     *MockFileLoader
		jsonPlugin *json.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		jsonPlugin = json.New(json.Options{
			FilenamePattern: "json.gen.h",
		})
	})

	DescribePlugin(
		json.New(json.DefaultOptions()),
		"cpp/json",
		[]string{"cpp"},
		[]string{"cpp/types"},
	)

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, jsonPlugin)
	}, GoldenCases("testdata"))

	Describe("Generate", func() {
		It("Should generate the recursive Where of a filter", func() {
			AddFilterSchema(loader)
			resp := MustGenerate(ThingFilter, "thing", loader, jsonPlugin)
			ExpectContent(resp, "thing/json.gen.h").ToContain(
				`.and_ = parser.field<std::optional<std::vector<Where>>>("and"),`,
				`.not_ = parser.field<x::mem::indirect<Where>>("not"),`,
				`if (this->and_.has_value()) j["and"] = x::json::to_array(*this->and_);`,
				`if (this->not_.has_value()) j["not"] = this->not_->to_json();`,
			)
		})

		It("Should check the alias rules on each item of a collection", func() {
			loader.Add("schemas/telem", `
				@cpp output "x/cpp/telem"

				TimeSpan int64 {
					@cpp hand
				}

				Rate float64 {
					@cpp hand
				}
			`)
			source := `
				import "schemas/telem"

				@cpp output "x/cpp/thing"

				Port = int32 { @validate min 1 }
				Tag = string { @validate pattern "^[a-z]+$" }
				Ref = uuid { @validate required }
				Code = uint32 { @validate required }
				Word = string {
					@validate required
					@validate min_length 3
				}

				Name = string { @validate required }
				Period = telem.TimeSpan { @validate multiple_of 1ms }
				Speed = telem.Rate { @validate max 1000 }
				Gain = float64 {
					@validate max 10
					@validate finite
				}

				Thing struct {
					names Name[]
					periods Period[]
					speeds Speed[]
					gains Gain[]
					ports Port[]
					pair Port[2]
					named map<string, Port>
					tags Tag[]?
					refs Ref[]
					codes Code[]
					words Word[]
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			var content string
			for _, f := range resp.Files {
				if strings.HasSuffix(f.Path, "json.gen.h") {
					content = string(f.Content)
				}
			}
			call := func(field, value string) string {
				return fmt.Sprintf(
					`x::json::check_items(parser, "%s", %s, `+
						`[](const auto &item) -> const char * { `,
					field, value,
				)
			}
			Expect(content).To(ContainSubstring(
				`if (!parser.field_has_err("ports"))
        ` + call("ports", "result.ports") +
					`if (item < 1) return "must be greater than or equal to 1"; ` +
					`return nullptr; });`,
			))
			Expect(content).To(ContainSubstring(call("pair", "result.pair")))
			Expect(content).To(ContainSubstring(call("named", "result.named")))
			Expect(content).To(ContainSubstring(
				`static const std::regex tags_item_pattern(R"re(^[a-z]+$)re");
    if (result.tags.has_value() && !parser.field_has_err("tags"))
        ` + call("tags", "*result.tags") +
					`if (!std::regex_search(item, tags_item_pattern)) ` +
					`return "must match ^[a-z]+$"; return nullptr; });`,
			))
			Expect(content).To(ContainSubstring(
				`if (item.is_nil()) return "must be non-zero";`,
			))
			Expect(content).To(ContainSubstring(
				`if (item == 0) return "must be non-zero";`,
			))
			Expect(content).To(ContainSubstring(
				call("words", "result.words") +
					`if (x::json::code_points(item) < 3) ` +
					`return "must be at least 3 characters long"; return nullptr; });`,
			))
			Expect(content).To(ContainSubstring(
				call("names", "result.names") +
					`if (item.empty()) return "This field is required"; ` +
					`return nullptr; });`,
			))
			Expect(content).To(ContainSubstring(
				call("periods", "result.periods") +
					`if (item.nanoseconds() % 1000000 != 0) ` +
					`return "must be a multiple of 1ms"; return nullptr; });`,
			))
			Expect(content).To(ContainSubstring(
				call("speeds", "result.speeds") +
					`if (item.hz() > 1000) ` +
					`return "must be less than or equal to 1000"; return nullptr; });`,
			))
			Expect(content).To(ContainSubstring(
				call("gains", "result.gains") +
					`if (item > 10) return "must be less than or equal to 10"; ` +
					`if (!std::isfinite(item)) return "must be finite"; ` +
					`return nullptr; });`,
			))
		})

		Context("map type handling", func() {
			DescribeTable("Should reject a map with an unsupported key",
				func(key, value string) {
					req := MustGenerateRequest(`
					@cpp output "client/cpp/task"

					Units enum {
						volts = "Volts"
					}

					Pair struct {
						left uint32
					}

					Task struct {
						pairs map<`+key+`, `+value+`>
					}
				`, "task", loader)
					Expect(jsonPlugin.Generate(req)).Error().To(SatisfyAll(
						MatchError(ContainSubstring("Task.pairs")),
						MatchError(validate.ErrValidation),
					))
				},
				Entry("float with struct values", "float64", "Pair"),
				Entry("float with scalar values", "float64", "uint32"),
			)
		})

		Context("array wrapper distinct types", func() {
			It(
				"Should leave a fixed-size uint8 array to its hand-written header",
				func() {
					source := `
					@cpp output "arc/cpp/types"

					Hash uint8[32]
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)
					Expect(resp.Files).To(BeEmpty())
				},
			)
		})

		Context("schemas with the same filename", func() {
			It("Should qualify the codecs of a schema with the same filename", func() {
				loader.Add("schemas/x/color", `
					@cpp output "x/cpp/color"

					Base struct { key string }
					Solid struct { hex string }

					Fill union on type {
						solid Solid
					}
				`)
				loader.Add("schemas/synnax/color", `
					import "schemas/x/color"

					@cpp output "client/cpp/color"

					Named struct extends color.Base {
						fill color.Fill
					}
				`)
				resp := MustGenerateMulti(loader, jsonPlugin)
				ExpectContent(resp, "client/cpp/color/json.gen.h").
					ToContain(
						`#include "x/cpp/color/json.gen.h"`,
						"= ::x::color::Base::parse(parser);",
						`::x::color::parse_fill(parser.child("fill"))`,
						`j["fill"] = ::x::color::to_json(this->fill);`,
					)
			})
		})

		Context("package with nothing to serialize", func() {
			It(
				"Should request deletion of json.gen.h instead of emitting a file",
				func() {
					source := `
					@cpp output "client/cpp/node"

					Key uint12 {
						@doc value "is a 12-bit unsigned integer identifying a node."
					}
				`
					resp := MustGenerate(source, "node", loader, jsonPlugin)

					Expect(resp.Files).To(BeEmpty())
					Expect(resp.Deletions).To(ConsistOf("client/cpp/node/json.gen.h"))
				},
			)

			It(
				"Should request deletion for packages whose types are all omitted",
				func() {
					source := `
					@cpp output "x/cpp/telem"

					TimeRange struct {
						start uint64
						end   uint64

						@cpp hand
					}
				`
					resp := MustGenerate(source, "telem", loader, jsonPlugin)

					Expect(resp.Files).To(BeEmpty())
					Expect(resp.Deletions).To(ConsistOf("x/cpp/telem/json.gen.h"))
				},
			)
		})

		Context("invalid output paths", func() {
			It(
				"Should error when a struct's output path escapes the repository",
				func() {
					req := MustGenerateRequest(`
					@cpp output "../escape"

					Bad struct { name string }
				`, "types", loader)
					Expect(jsonPlugin.Generate(req)).Error().
						To(MatchError(ContainSubstring("path traversal")))
				},
			)

			It(
				"Should error when a distinct type's output path escapes the repository",
				func() {
					req := MustGenerateRequest(`
					@cpp output "../escape"

					Key uint32
				`, "types", loader)
					Expect(jsonPlugin.Generate(req)).Error().
						To(MatchError(ContainSubstring("path traversal")))
				},
			)

			It(
				"Should error when a union's output path escapes the repository",
				func() {
					loader.Add("schemas/scales", `
					@cpp output "x/cpp/scales"

					LinearParams struct { slope float64 }
					NoneParams struct {}
				`)
					req := MustGenerateRequest(`
					import "schemas/scales"

					@cpp output "../escape"

					Scale union on type {
						linear scales.LinearParams
						none scales.NoneParams
					}
				`, "types", loader)
					Expect(jsonPlugin.Generate(req)).Error().
						To(MatchError(ContainSubstring("path traversal")))
				},
			)

			It(
				"Should return the paths with JSON content from ContentPaths",
				func() {
					req := MustGenerateRequest(`
					@cpp output "client/cpp/types"

					Item struct { name string }
				`, "types", loader)
					paths := MustSucceed(json.ContentPaths(req))
					Expect(paths.Contains("client/cpp/types")).To(BeTrue())
				},
			)

			It(
				"Should propagate collection errors from ContentPaths",
				func() {
					req := MustGenerateRequest(`
					@cpp output "../escape"

					Bad struct { name string }
				`, "types", loader)
					Expect(json.ContentPaths(req)).Error().
						To(MatchError(ContainSubstring("path traversal")))
				},
			)

			It(
				"Should skip deletions for output paths outside the repository",
				func() {
					loader.Add("schemas/outside", `
					@cpp output "../outside"

					TimeRange struct {
						start uint64

						@cpp hand
					}
				`)
					source := `
					import "schemas/outside"

					@cpp output "client/cpp/channel"

					Channel struct {
						time_range outside.TimeRange
					}
				`
					resp := MustGenerate(source, "channel", loader, jsonPlugin)

					Expect(resp.Deletions).To(BeEmpty())
				},
			)
		})

		Context("plugin interface", func() {
			It("Should return default options with json.gen.h filename", func() {
				opts := json.DefaultOptions()
				Expect(opts.FilenamePattern).To(Equal("json.gen.h"))
			})
		})
	})
	It(
		"Should name the parse function as the types header declares it",
		func() {
			source := `
			@cpp output "out"

			Plain struct { port uint16 }
			Tls struct { host string }

			SetXValue union on type {
				plain Plain
				tls Tls
			}

			Holder struct {
				value  SetXValue
				values SetXValue[]
			}
		`
			resp := MustGenerate(source, "ni", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				`inline SetXValue parse_set_x_value(x::json::Parser parser) {`,
				`.value = parse_set_x_value(parser.child("value")),`,
				`result.push_back(parse_set_x_value(p));`,
			)
			typesResp := MustGenerate(
				source,
				"ni",
				loader,
				cpptypes.New(cpptypes.DefaultOptions()),
			)
			ExpectContent(typesResp, "types.gen.h").
				ToContain(`SetXValue parse_set_x_value(x::json::Parser parser);`)
		},
	)
})
