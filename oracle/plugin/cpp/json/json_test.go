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

		It(
			"Should serialize type parameter fields through x::json",
			func() {
				source := `
					@cpp output "x/cpp/thing"

					Set struct<T> {
						value T
						eq    T?
						in    T[]?
						all   T[]
					}
				`
				resp := MustGenerate(source, "thing", loader, jsonPlugin)
				ExpectContent(resp, "json.gen.h").
					ToContain(
						`j["value"] = x::json::to_json(this->value);`,
						`if (this->eq.has_value()) j["eq"] = x::json::to_json(*this->eq);`,
						`if (this->in.has_value()) j["in"] = x::json::to_array(*this->in);`,
						`j["all"] = x::json::to_array(this->all);`,
					).
					ToNotContain("is_same_v")
			},
		)

		It("Should drop unknown values from a list of an enum", func() {
			source := `
				@cpp output "x/cpp/thing"

				Tag enum {
					alpha = "alpha"
					beta  = "beta"

					@unknown drop
				}

				Thing struct {
					tags Tag[]
					more Tag[]?
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				"std::erase_if(values, [](const std::string &v) { "+
					"return !is_tag(v); });",
				"if (values) std::erase_if(*values, [](const std::string &v) { "+
					"return !is_tag(v); });",
			)
		})

		It("Should refuse a value that breaks an lt rule on parse", func() {
			source := `
				@cpp output "x/cpp/thing"

				Range struct {
					lower float64 { @cpp validate lt upper }
					upper float64
				}

				Band struct {
					min float64 { @cpp validate lt max "min must be below max" }
					max float64
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				`Range result{`,
				"if (!(result.lower < result.upper))\n"+
					`        parser.field_err("lower", "must be less than upper");`,
				`parser.field_err("min", "min must be below max");`,
				"    return result;\n}",
			)
		})

		It("Should check an lt rule of a parent only in the parent's parse", func() {
			source := `
				@cpp output "x/cpp/thing"

				Range struct {
					lower float64 { @cpp validate lt upper }
					upper float64
				}

				Child struct extends Range {
					name string
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				`    static_cast<Range&>(result) = Range::parse(parser);
    result.name = parser.field<std::string>("name");
    return result;
}`,
			)
		})

		It("Should refuse a value that breaks an lt rule of an inline variant", func() {
			source := `
				@cpp output "x/cpp/thing"

				Shape union on type {
					span {
						lower float64 { @cpp validate lt upper }
						upper float64
					}
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				`    result.type = parser.field<std::string>("type");
    if (!(result.lower < result.upper))
        parser.field_err("lower", "must be less than upper");
    return result;
}`,
			)
		})

		It(
			"Should not check an lt rule that an inline variant keeps from its base",
			func() {
				source := `
				@cpp output "x/cpp/thing"

				Range struct {
					lower float64 { @cpp validate lt upper }
					upper float64
				}

				Shape union on type extends Range {
					span {
						lower float64 { @doc value "is the start." }
					}
				}
			`
				resp := MustGenerate(source, "thing", loader, jsonPlugin)
				var content string
				for _, f := range resp.Files {
					if strings.HasSuffix(f.Path, "json.gen.h") {
						content = string(f.Content)
					}
				}
				_, span, found := strings.Cut(content, "SpanShape::parse")
				Expect(found).To(BeTrue())
				span, _, _ = strings.Cut(span, "return result;")
				Expect(span).ToNot(ContainSubstring("result.lower < result.upper"))
			},
		)

		It("Should check an lt rule that a child restates with a new target", func() {
			source := `
				@cpp output "x/cpp/thing"

				Range struct {
					lower float64 { @cpp validate lt upper }
					upper float64
					max float64
				}

				Child struct extends Range {
					lower float64 { @cpp validate lt max }
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				`    static_cast<Range&>(result) = Range::parse(parser);
    result.lower = parser.field<double>("lower");
    if (!(result.lower < result.max))
        parser.field_err("lower", "must be less than max");
    return result;
}`,
			)
		})

		It("Should check the lt rule of a base that a variant flattens", func() {
			source := `
				@cpp output "x/cpp/thing"

				Range struct {
					lower float64 { @cpp validate lt upper }
					upper float64
					label string
				}

				Shape union on type extends Range {
					span {
						-label
					}
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			var content string
			for _, f := range resp.Files {
				if strings.HasSuffix(f.Path, "json.gen.h") {
					content = string(f.Content)
				}
			}
			_, span, found := strings.Cut(content, "SpanShape::parse")
			Expect(found).To(BeTrue())
			Expect(span).To(ContainSubstring(
				`    if (!(result.lower < result.upper))
        parser.field_err("lower", "must be less than upper");`,
			))
		})

		It("Should refuse a value that breaks a pattern rule on parse", func() {
			source := `
				@cpp output "x/cpp/thing"

				Device struct {
					name string { @validate pattern "^[a-z]+$" "lowercase only" }
					tag  string? { @validate pattern "^t" }
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				"#pragma GCC diagnostic ignored \"-Wmaybe-uninitialized\"\n"+
					"#endif\n#include <regex>\n#if defined(__GNUC__)",
				`Device result{`,
				`static const std::regex name_pattern(R"re(^[a-z]+$)re");`,
				`if (!parser.field_has_err("name") && `+
					"!std::regex_search(result.name, name_pattern))\n"+
					`        parser.field_err("name", "lowercase only");`,
				"if (result.tag.has_value() && !parser.field_has_err(\"tag\") && "+
					"!std::regex_search(*result.tag, tag_pattern))\n"+
					`        parser.field_err("tag", "must match ^t");`,
			)
		})

		It("Should check a pattern once, in the struct that declares it", func() {
			source := `
				@cpp output "x/cpp/thing"

				Base struct {
					name string { @validate pattern "^b" }
				}

				Unit struct extends Base {
					scale string { @validate pattern "^s" }
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			var content string
			for _, f := range resp.Files {
				if strings.HasSuffix(f.Path, "json.gen.h") {
					content = string(f.Content)
				}
			}
			Expect(
				strings.Count(content, "std::regex_search(result.name,"),
			).To(Equal(1))
			Expect(
				strings.Count(content, "std::regex_search(result.scale,"),
			).To(Equal(1))
			_, unit, found := strings.Cut(content, "Unit::parse")
			Expect(found).To(BeTrue())
			Expect(unit).To(ContainSubstring("Base::parse(parser);"))
			Expect(
				unit,
			).To(ContainSubstring(`parser.field_err("scale", "must match ^s");`))
		})

		It("Should check a pattern under its JSON key", func() {
			source := `
				@cpp output "x/cpp/thing"

				Node struct {
					nodeKey string { @validate pattern "^n" }
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				`!parser.field_has_err("node_key")`,
				`parser.field_err("node_key", "must match ^n");`,
			)
		})

		It("Should check a pattern on a field of an inline union variant", func() {
			source := `
				@cpp output "x/cpp/thing"

				Conn union on type {
					tcp {
						host string { @validate pattern "^h" }
					}
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				`static const std::regex host_pattern(R"re(^h)re");`,
				`parser.field_err("host", "must match ^h");`,
			)
		})

		It("Should check a number rule on a field of an inline union variant", func() {
			source := `
				@cpp output "x/cpp/thing"

				Conn union on type {
					tcp {
						port uint16 { @validate min 1 }
					}
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				`if (!parser.field_has_err("port") && result.port < 1)
        parser.field_err("port", "must be greater than or equal to 1");`,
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

		It("Should keep base rules on a restated flattened variant field", func() {
			source := `
				@cpp output "x/cpp/thing"

				Base struct {
					rate float64 = 10 { @validate gt 0 }
					label string
				}

				Conn union on type extends Base {
					fast {
						-label
						rate float64 = 50 { @validate max 100 }
					}
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			var content string
			for _, f := range resp.Files {
				if strings.HasSuffix(f.Path, "json.gen.h") {
					content = string(f.Content)
				}
			}
			_, fast, found := strings.Cut(content, "FastConn::parse")
			Expect(found).To(BeTrue())
			Expect(fast).To(ContainSubstring(
				`if (!parser.field_has_err("rate") && result.rate <= 0)
        parser.field_err("rate", "must be greater than 0");`,
			))
			Expect(fast).To(ContainSubstring(
				`if (!parser.field_has_err("rate") && result.rate > 100)
        parser.field_err("rate", "must be less than or equal to 100");`,
			))
		})

		It("Should check an inherited generic field in the child", func() {
			source := `
				@cpp output "x/cpp/thing"

				Host = string { @validate pattern "^h" }

				Tagged struct<T> {
					value T
				}

				Device struct extends Tagged<Host> {
					name string
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			var content string
			for _, f := range resp.Files {
				if strings.HasSuffix(f.Path, "json.gen.h") {
					content = string(f.Content)
				}
			}
			_, device, found := strings.Cut(content, "Device::parse")
			Expect(found).To(BeTrue())
			Expect(device).To(ContainSubstring(
				"!std::regex_search(result.value, value_pattern)",
			))
			Expect(strings.Count(content, "regex_search")).To(Equal(1))
		})

		It("Should declare each type parameter of a codec as a typename", func() {
			source := `
				@cpp output "x/cpp/pair"

				Pair struct<A, B> {
					first  A
					second B
				}
			`
			resp := MustGenerate(source, "pair", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").
				ToContain(
					"template <typename A, typename B>\n"+
						"Pair<A, B> Pair<A, B>::parse(x::json::Parser parser) {",
					"template <typename A, typename B>\n"+
						"x::json::json Pair<A, B>::to_json() const {",
				).
				ToNotContain("template <typename A, B>")
		})

		It("Should check a pattern in a generic struct", func() {
			source := `
				@cpp output "x/cpp/thing"

				Tagged struct<T> {
					tag   string { @validate pattern "^t" }
					value T
				}
			`
			resp := MustGenerate(source, "thing", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				"Tagged<T> result{",
				`static const std::regex tag_pattern(R"re(^t)re");`,
				`parser.field_err("tag", "must match ^t");`,
				"    return result;\n}",
			)
		})

		Context("field-level omit", func() {
			It("Should leave out a field omitted in cpp", func() {
				source := `
					@go output "core/pkg/service/auth"
					@cpp output "client/cpp/auth"

					Session struct {
						key     uint32
						hash    bytes { @cpp omit }
						subject string
					}
				`
				resp := MustGenerate(source, "auth", loader, jsonPlugin)
				ExpectContent(resp, "json.gen.h").
					ToContain(`"subject"`).
					ToNotContain("hash")
			})
		})

		Context("field names ending in a digit", func() {
			It(
				"Should keep the schema name as the JSON key",
				func() {
					source := `
					@cpp output "client/cpp/types"

					RTD struct {
						r0    float64 = 0
						x1    float64 = 0
						axis_1 float64 = 0
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)
					ExpectContent(resp, "json.gen.h").
						ToContain(
							`parser.field<double>("r0", 0)`,
							`parser.field<double>("x1", 0)`,
							`parser.field<double>("axis_1", 0)`,
						).
						ToNotContain(`"r_0"`, `"x_1"`)
				},
			)
		})

		DescribeTable(
			"Should start the JSON of a struct as an object",
			func(decls string) {
				source := `
				@cpp output "client/cpp/types"
			` + decls
				resp := MustGenerate(source, "types", loader, jsonPlugin)
				ExpectContent(resp, "json.gen.h").
					ToContain("x::json::json j = x::json::json::object();").
					ToNotContain("x::json::json j;")
			},
			Entry("for a plain struct", "Unit struct {\n name string?\n}"),
			Entry("for a generic struct", "Status struct<D> {\n details D?\n}"),
			Entry(
				"for a struct that extends another",
				"Base struct {\n name string?\n}\n"+
					"Unit struct extends Base {\n scale float64?\n}",
			),
		)

		Context("array alias fields (e.g., Params -> Param[])", func() {
			It(
				"Should generate correct parsing for array alias fields",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Param struct {
						name string
						value int32
					}

					Params Param[]

					FunctionProperties struct {
						inputs Params
						outputs Params
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)
					Expect(resp.Files).To(HaveLen(1))

					ExpectContent(resp, "json.gen.h").
						ToContain(
							// Should parse using the wrapper type which has its own
							// parse method
							`parser.field<Params>("inputs")`,
							`parser.field<Params>("outputs")`,
						)
				},
			)

			It(
				"Should generate correct to_json for array alias fields",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Param struct {
						name string
						value int32
					}

					Params Param[]

					FunctionProperties struct {
						inputs Params
						outputs Params
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							// Wrapper types have their own to_json() method
							`j["inputs"] = this->inputs.to_json()`,
							`j["outputs"] = this->outputs.to_json()`,
						)
				},
			)

			It("Should handle optional array alias fields", func() {
				source := `
					@cpp output "client/cpp/types"

					Param struct {
						name string
						value int32
					}

					Params Param[]

					FunctionProperties struct {
						inputs Params?
						outputs Params?
					}
				`
				resp := MustGenerate(source, "types", loader, jsonPlugin)

				ExpectContent(resp, "json.gen.h").
					ToContain(
						`parser.field<std::optional<Params>>("inputs")`,
						`parser.field<std::optional<Params>>("outputs")`,
						`if (this->inputs.has_value()) `+
							`j["inputs"] = this->inputs->to_json();`,
					)
			})
		})

		Context("self-referential types with indirect<T>", func() {
			It(
				"Should generate correct parsing for self-referential fields",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Node struct {
						name string
						left Node?
						right Node?
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)
					Expect(resp.Files).To(HaveLen(1))

					ExpectContent(resp, "json.gen.h").
						ToContain(
							// Self-referential fields use x::mem::indirect<T> with
							// implicit nullptr default
							`parser.field<x::mem::indirect<Node>>("left")`,
							`parser.field<x::mem::indirect<Node>>("right")`,
						)
				},
			)

			It(
				"Should generate correct to_json for self-referential fields",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Node struct {
						name string
						left Node?
						right Node?
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							// Should use has_value() and -> operator for indirect<T>
							`if (this->left.has_value()) j["left"] = this->left->to_json()`,
							`if (this->right.has_value()) j["right"] = this->right->to_json()`,
						)
				},
			)

			It("Should handle mutually recursive types", func() {
				source := `
					@cpp output "client/cpp/types"

					A struct {
						b B?
					}
					B struct {
						a A?
					}
				`
				resp := MustGenerate(source, "types", loader, jsonPlugin)

				ExpectContent(resp, "json.gen.h").
					ToContain(
						`parser.field<x::mem::indirect<B>>("b")`,
						`parser.field<x::mem::indirect<A>>("a")`,
						`if (this->b.has_value()) j["b"] = this->b->to_json()`,
						`if (this->a.has_value()) j["a"] = this->a->to_json()`,
					)
			})

			It(
				"Should handle cycles through a distinct struct wrapper",
				func() {
					source := `
					@cpp output "client/cpp/types"

					A struct {
						b BWrap?
					}
					B struct {
						a A?
					}
					BWrap B
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`parser.field<x::mem::indirect<BWrap>>("b")`,
							`parser.field<x::mem::indirect<A>>("a")`,
							`if (this->b.has_value()) j["b"] = this->b->to_json()`,
							`if (this->a.has_value()) j["a"] = this->a->to_json()`,
						)
				},
			)

			It(
				"Should handle nested self-references via type arguments",
				func() {
					source := `
					@cpp output "arc/cpp/types"

					Type struct {
						kind string
						name string
						elem Type?
						constraint Type?
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`parser.field<x::mem::indirect<Type>>("elem")`,
							`parser.field<x::mem::indirect<Type>>("constraint")`,
						)
				},
			)
		})

		Context("optional struct fields (non-self-referential)", func() {
			It(
				"Should generate correct to_json for optional struct fields",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Unit struct {
						name string
						scale float64
					}

					Type struct {
						name string
						unit Unit?
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							// Should use has_value() and -> operator for optional<T>
							`if (this->unit.has_value()) j["unit"] = this->unit->to_json()`,
						)
				},
			)

			It(
				"Should generate correct parsing for optional struct fields",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Unit struct {
						name string
						scale float64
					}

					Type struct {
						name string
						unit Unit?
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							// Optional struct fields use std::optional<T> with implicit
							// nullopt default
							`parser.field<std::optional<Unit>>("unit")`,
						)
				},
			)
		})

		Context("empty composite defaults", func() {
			It("Should fall back to an empty map", func() {
				source := `
					@cpp output "client/cpp/task"

					Task struct {
						metadata map<string, string> = {}
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)

				ExpectContent(resp, "json.gen.h").
					ToContain(`parser.field<std::unordered_map<std::string, std::string>>("metadata", std::unordered_map<std::string, std::string>{})`)
			})
			It("Should fall back to an empty struct", func() {
				source := `
					@cpp output "client/cpp/task"

					Ports struct {
						index uint32
					}

					Task struct {
						ports Ports = {}
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)

				ExpectContent(resp, "json.gen.h").
					ToContain(`parser.field<Ports>("ports", Ports{})`)
			})
			It("Should fall back to an empty struct alias", func() {
				source := `
					@cpp output "client/cpp/task"

					Ports struct {
						index uint32
					}

					Inputs = Ports

					Task struct {
						inputs Inputs = {}
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)

				ExpectContent(resp, "json.gen.h").
					ToContain(`parser.field<Inputs>("inputs", Inputs{})`)
			})
			It("Should fall back to an empty array wrapper", func() {
				source := `
					@cpp output "client/cpp/task"

					Param struct {
						name string
					}

					Params Param[]

					Task struct {
						params Params = []
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)

				ExpectContent(resp, "json.gen.h").
					ToContain(`parser.field<Params>("params", Params{})`)
			})
			It("Should fall back to a non-empty struct", func() {
				source := `
					@cpp output "client/cpp/task"

					Ports struct {
						index uint32
						rate  uint32
					}

					Task struct {
						ports Ports = { rate = 2, index = 1 }
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)

				ExpectContent(resp, "json.gen.h").ToContain(
					`parser.field<Ports>("ports", Ports{.index = 1, .rate = 2})`,
				)
			})
			It("Should keep a small float fallback exact", func() {
				source := `
					@cpp output "out"

					Task struct {
						tolerance float64 = 0.0000001
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)
				ExpectContent(resp, "json.gen.h").ToContain(
					`parser.field<double>("tolerance", 1e-07)`,
				)
			})
			It("Should qualify an int enum from another file in a list or map", func() {
				loader.Add("schemas/status", `
					@cpp output "x/cpp/status"

					Variant enum {
						off = 0
						on = 1
					}
				`)
				source := `
					import "schemas/status"

					@cpp output "client/cpp/task"

					Task struct {
						modes   status.Variant[]
						by_name map<string, status.Variant>
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)
				ExpectContent(resp, "json.gen.h").ToContain(
					`parser.field<std::vector<::x::status::Variant>>("modes", `+
						`std::vector<::x::status::Variant>{})`,
					`std::unordered_map<std::string, ::x::status::Variant>`,
				)
			})
			It("Should fall back to an int enum variant", func() {
				source := `
					@cpp output "client/cpp/task"

					Mode enum {
						off = 0
						on = 1
					}

					Task struct {
						mode Mode = off
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)

				ExpectContent(resp, "json.gen.h").
					ToContain(`parser.field<Mode>("mode", Mode::Off)`)
			})
			It("Should fall back to the current time", func() {
				loader.Add("schemas/telem", `
					@cpp output "x/cpp/telem"

					TimeStamp int64 {
						@cpp hand
						@cpp name "Timestamp"
					}
				`)
				source := `
					import "schemas/telem"

					@cpp output "client/cpp/task"

					Task struct {
						time telem.TimeStamp = now
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)

				ExpectContent(resp, "json.gen.h").ToContain(
					`"time", x::telem::Timestamp::now()`,
				)
			})
		})

		Context("map type handling", func() {
			It(
				"Should use std::unordered_map for Map types in json serialization",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Task struct {
						key uint64
						metadata map<string, string>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`parser.field<std::unordered_map<std::string, std::string>>("metadata")`,
						)
				},
			)
			It(
				"Should serialize each value of a map of structs",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Pair struct {
						left uint32
					}

					Task struct {
						pairs map<string, Pair>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`for (const auto& [key, item] : this->pairs) obj[key] = item.to_json();`,
							`j["pairs"] = obj;`,
						)
				},
			)
			It(
				"Should unwrap an optional map of structs",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Pair struct {
						left uint32
					}

					Task struct {
						pairs map<string, Pair>?
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`if (this->pairs.has_value()) {`,
							`for (const auto& [key, item] : *this->pairs) obj[key] = item.to_json();`,
						)
				},
			)
			It(
				"Should stringify the numeric keys of a map of structs",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Pair struct {
						left uint32
					}

					Task struct {
						pairs map<uint32, Pair>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`obj[std::to_string(key)] = item.to_json();`)
				},
			)
			It(
				"Should write the UUID keys of a map of structs as strings",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Pair struct {
						left uint32
					}

					Task struct {
						pairs map<uuid, Pair>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`obj[key.to_string()] = item.to_json();`)
				},
			)
			It(
				"Should assign a map of scalars with string keys directly",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Task struct {
						metadata map<string, uint32>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`j["metadata"] = this->metadata;`)
				},
			)
			It(
				"Should write a map of scalars with integer keys as an object",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Task struct {
						names map<uint32, string>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`for (const auto& [key, item] : this->names) obj[std::to_string(key)] = item;`,
							`j["names"] = obj;`,
							`parser.field<std::unordered_map<std::uint32_t, std::string>>("names")`,
						).
						ToNotContain(`j["names"] = this->names;`)
				},
			)
			It(
				"Should unwrap an optional map of scalars with integer keys",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Task struct {
						names map<uint16, uint8>?
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`if (this->names.has_value()) {`,
							`for (const auto& [key, item] : *this->names) obj[std::to_string(key)] = item;`,
						)
				},
			)
			It(
				"Should write the keys of a map keyed by a string enum as they are",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Port enum {
						ain0 = "AIN0"
					}

					Pair struct {
						command uint32
					}

					Task struct {
						channels map<Port, uint32>
						pairs    map<Port, Pair>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`j["channels"] = this->channels;`,
							`for (const auto& [key, item] : this->pairs) obj[key] = item.to_json();`,
							`parser.field<std::unordered_map<std::string, std::uint32_t>>("channels")`,
						)
				},
			)
			It("Should require a list with a positive min_length", func() {
				source := `
					@cpp output "client/cpp/task"

					Table struct {
						points float64[] @validate min_length 2
						extra  float64[]
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)
				ExpectContent(resp, "json.gen.h").ToContain(
					`.points = parser.required_field<std::vector<double>>("points"),`,
					`.extra = parser.field<std::vector<double>>("extra", std::vector<double>{}),`,
				)
			})
			It(
				"Should refuse the zero value of a required string or number",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Serial = uint32
					Name = string {
						@validate required
					}

					Device struct {
						key      uint32 {
							@key
							@validate required
						}
						name     string @validate required
						serial   Serial @validate required
						alias    Name
						label    string?
						identity string = ""
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)
					ExpectContent(resp, "json.gen.h").
						ToContain(
							`.key = parser.field<std::uint32_t>("key"),`,
							`.name = parser.required_field<std::string>("name"),`,
							`.serial = parser.required_field<Serial>("serial"),`,
							`.alias = parser.required_field<Name>("alias"),`,
							`.label = parser.field<std::optional<std::string>>("label"),`,
							`.identity = parser.field<std::string>("identity", ""),`,
						)
				},
			)
			It("Should require a field typed by a defaulted type parameter", func() {
				source := `
					@cpp output "client/cpp/task"

					Range struct<T extends numeric = float64> {
						lower T @validate required
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)
				ExpectContent(resp, "json.gen.h").
					ToContain(`.lower = parser.required_field<double>("lower"),`)
			})
			It(
				"Should skip an absent or null optional list of unions or of lists",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Plain struct { port uint16 }
					Tls struct { host string }
					Row = Plain[]

					Transport union on type {
						plain Plain
						tls   Tls
					}

					Cluster struct {
						transports Transport[]?
						grid       Row[]?
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)
					ExpectContent(resp, "json.gen.h").
						ToContain(
							`.transports = [&]() -> std::optional<std::vector<Transport>> {
        if (!parser.has("transports") || parser.field<x::json::json>("transports").is_null())
            return std::nullopt;`,
							`if (this->transports.has_value()) {
        auto arr = x::json::json::array();
        for (const auto& item : *this->transports)`,
							`if (this->grid.has_value()) {
        auto arr = x::json::json::array();
        for (const auto& inner : *this->grid)`,
						)
				},
			)
			It(
				"Should leave out a type argument bound to a defaulted type parameter",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Range struct<T extends numeric = float64> {
						lower T
					}

					Box struct<V, T extends numeric = float64> {
						value V
						lower T
					}

					Child struct<U extends numeric = float64> extends Range<U> {
						name string
					}

					Holder struct<U extends numeric = float64> {
						ranges map<string, Range<U>>
						boxes  map<string, Box<int32, U>>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)
					ExpectContent(resp, "json.gen.h").
						ToContain(
							"static_cast<Range&>(result) = Range::parse(parser);",
							"if (const auto parent = Range::to_json(); parent.is_object())",
							`parser.field<std::unordered_map<std::string, Range>>("ranges")`,
							`parser.field<std::unordered_map<std::string, Box<std::int32_t>>>("boxes")`,
						)
				},
			)
			It("Should parse and write the parent of a generic struct", func() {
				source := `
					@cpp output "client/cpp/task"

					Base struct { name string }
					Gen struct<T> extends Base { value T }
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)
				ExpectContent(resp, "json.gen.h").
					ToContain(
						`template <typename T>
Gen<T> Gen<T>::parse(x::json::Parser parser) {
    Gen<T> result;
    static_cast<Base&>(result) = Base::parse(parser);
    result.value = parser.field<T>("value");
    return result;
}`,
						`template <typename T>
x::json::json Gen<T>::to_json() const {
    x::json::json j = x::json::json::object();
    if (const auto parent = Base::to_json(); parent.is_object()) j.update(parent);
    j["value"] = x::json::to_json(this->value);
    return j;
}`,
					)
			})
			It("Should refuse an empty required list", func() {
				source := `
					@cpp output "client/cpp/task"

					Broker struct {
						host string
					}
					Plain struct { port uint16 }
					Tls struct { host string }

					Transport union on type {
						plain Plain
						tls   Tls
					}

					Cluster struct {
						hosts      string[] @validate required
						brokers    Broker[] @validate required
						transports Transport[] @validate required
						tags       string[]
					}
				`
				resp := MustGenerate(source, "task", loader, jsonPlugin)
				ExpectContent(resp, "json.gen.h").
					ToContain(
						`.hosts = parser.required_field<std::vector<std::string>>("hosts"),`,
						`.brokers = parser.required_field<std::vector<Broker>>("brokers"),`,
						`const auto before = parser.errors == nullptr ? 0 : parser.errors->size();`,
						`parser.field_err("transports", "This field is required");`,
						`.tags = parser.field<std::vector<std::string>>("tags", std::vector<std::string>{}),`,
					)
			})
			It(
				"Should write the UUID keys of a map of scalars as strings",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Task struct {
						names map<uuid, string>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`obj[key.to_string()] = item;`)
				},
			)
			It(
				"Should write a generic map of scalars as an object",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Names struct<K extends comparable> {
						values map<K, uint32>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`obj[x::json::map_key(key)] = item;`)
				},
			)
			It(
				"Should defer the key check of a generic map of structs",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Pair struct {
						left uint32
					}

					Pairs struct<K extends comparable> {
						values map<K, Pair>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`obj[x::json::map_key(key)] = item.to_json();`)
				},
			)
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
			It(
				"Should serialize a map of structs declared through an alias",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Pair struct {
						left uint32
					}

					Pairs = map<string, Pair>

					Task struct {
						pairs Pairs
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`for (const auto& [key, item] : this->pairs) obj[key] = item.to_json();`,
						)
				},
			)
			It(
				"Should merge a parent into a child without iterating a temporary",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Base struct {
						left uint32
					}

					Child struct extends Base {
						right uint32
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`if (const auto parent = Base::to_json(); parent.is_object()) j.update(parent);`)
				},
			)
			It(
				"Should assign a map of primitives directly",
				func() {
					source := `
					@cpp output "client/cpp/task"

					Task struct {
						metadata map<string, string>
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`j["metadata"] = this->metadata;`)
				},
			)
		})

		Context("complex type structure from arc/types", func() {
			It(
				"Should handle the complete Type structure with FunctionProperties",
				func() {
					source := `
					@cpp output "arc/cpp/types"

					Param struct {
						name string
						kind string
					}

					Params Param[]

					FunctionProperties struct {
						inputs Params?
						outputs Params?
						config Params?
					}

					Type struct extends FunctionProperties {
						kind string
						name string
						elem Type?
						constraint Type?
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)
					Expect(resp.Files).To(HaveLen(1))

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`parser.field<std::optional<Params>>("inputs")`,
							`parser.field<std::optional<Params>>("outputs")`,
							`parser.field<std::optional<Params>>("config")`,
							// Type fields should use indirect<T> with implicit nullptr
							// default
							`parser.field<x::mem::indirect<Type>>("elem")`,
							`parser.field<x::mem::indirect<Type>>("constraint")`,
						)
				},
			)
		})

		Context("primitive array handling", func() {
			It(
				"Should generate simple assignment for primitive arrays",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Data struct {
						values int32[]
						names string[]
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`parser.field<std::vector<std::int32_t>>("values", std::vector<std::int32_t>{})`,
							`parser.field<std::vector<std::string>>("names", std::vector<std::string>{})`,
							// Primitive arrays should use direct assignment in to_json
							`j["values"] = this->values`,
							`j["names"] = this->names`,
						)
				},
			)

			It(
				"Should serialize uuid arrays element by element",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Key = uuid

					Data struct {
						keys Key[]
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)
					ExpectContent(resp, "json.gen.h").
						ToContain("for (const auto& item : this->keys) arr.push_back(item.to_json());")
				},
			)
		})

		Context("struct arrays without alias", func() {
			It(
				"Should use to_array helper for struct array elements",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Item struct {
						name string
						value int32
					}

					Container struct {
						items Item[]
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`parser.field<std::vector<Item>>("items", std::vector<Item>{})`,
							`j["items"] = x::json::to_array(this->items)`,
						)
				},
			)
		})

		Context("array wrapper distinct types", func() {
			It(
				"Should generate parse/to_json for array wrappers with primitive elements",
				func() {
					source := `
					@cpp output "arc/cpp/types"

					Channels uint32[]
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							// parse method uses parser.field<std::vector<T>>()
							"inline Channels Channels::parse(x::json::Parser parser) {",
							"for (auto& item : parser.field<std::vector<std::uint32_t>>())",
							// to_json method
							"inline x::json::json Channels::to_json() const {",
							"x::json::json j = x::json::json::array()",
							"for (const auto& item : *this)",
						)
				},
			)

			It(
				"Should generate parse/to_json for array wrappers with struct elements",
				func() {
					source := `
					@cpp output "arc/cpp/types"

					Param struct {
						name string
					}

					Params Param[]
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							// parse method uses parser.field<std::vector<StructType>>()
							"inline Params Params::parse(x::json::Parser parser) {",
							"for (auto& item : parser.field<std::vector<Param>>())",
							// to_json method should call item.to_json() for each
							// element
							"inline x::json::json Params::to_json() const {",
							"j.push_back(item.to_json())",
						)
				},
			)

			DescribeTable(
				"Should generate parse/to_json for fixed-size array wrappers",
				func(decls string) {
					source := `
					@cpp output "arc/cpp/types"
				` + decls
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							"#include <algorithm>",
							"#include <string>",
							"inline Corners Corners::parse(x::json::Parser parser) {",
							"auto items = parser.field<std::vector<double>>();",
							"if (items.size() != result.size()) {",
							`"expected 4 elements, got " + std::to_string(`,
							"std::move(items.begin(), items.end(), result.begin());",
							"inline x::json::json Corners::to_json() const {",
						).
						ToNotContain("result.push_back")
				},
				Entry("over an array", "Corners float64[4]"),
				Entry("over an alias of an array", "Quad = float64[4]\nCorners Quad"),
			)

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

		Context("generic struct field type args", func() {
			It(
				"Should propagate type args to fields referencing generic structs",
				func() {
					source := `
					@cpp output "x/cpp/control"

					State struct<R> {
						resource R
					}

					Transfer struct<R> {
						from State<R>?
						to   State<R>?
					}

					Update struct<R> {
						transfers Transfer<R>[]
					}
				`
					resp := MustGenerate(source, "control", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`parser.field<std::optional<State<R>>>("from")`,
							`parser.field<std::optional<State<R>>>("to")`,
							`parser.field<std::vector<Transfer<R>>>("transfers", std::vector<Transfer<R>>{})`,
						)
				},
			)

			It(
				"Should skip defaulted type args for non-generic structs",
				func() {
					source := `
					@cpp output "x/cpp/task"

					Details struct<D? = record> {
						data D
					}

					Task struct {
						details Details
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`parser.field<Details>("details")`).
						ToNotContain(`Details<`)
				},
			)
		})

		Context("optional primitive defaults", func() {
			It(
				"Should parse optional primitives as std::optional",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Settings struct {
						count    uint32?
						ratio    float64?
						enabled  bool?
						label    string?
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`parser.field<std::optional<std::uint32_t>>("count")`,
							`parser.field<std::optional<double>>("ratio")`,
							`parser.field<std::optional<bool>>("enabled")`,
							`parser.field<std::optional<std::string>>("label")`,
						)
				},
			)

			It(
				"Should leave empty optional fields out of the JSON",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Units enum {
						volts = "Volts"
						amps  = "Amps"
					}

					Settings struct {
						key      uint32
						count    uint32?
						label    string?
						units    Units?
						data     record?
						metadata map<string, string>?
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							"\n    j[\"key\"] = this->key;\n",
							"\n    if (this->count.has_value()) j[\"count\"] = *this->count;\n",
							"\n    if (this->label.has_value()) j[\"label\"] = *this->label;\n",
							"\n    if (this->units.has_value()) j[\"units\"] = *this->units;\n",
							"\n    if (this->data.has_value()) j[\"data\"] = *this->data;\n",
							"\n    if (this->metadata.has_value()) j[\"metadata\"] = *this->metadata;\n",
						)
				},
			)

			It(
				"Should wrap telem-typed numeric defaults in their constructors",
				func() {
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

					@cpp output "out"

					Config struct {
						stream_rate telem.Rate = 5
						duration    telem.TimeSpan = 0
					}
				`
					resp := MustGenerate(source, "config", loader, jsonPlugin)
					ExpectContent(resp, "out/json.gen.h").
						ToContain(
							`parser.field<::x::telem::Rate>("stream_rate", ::x::telem::Rate(5))`,
							`parser.field<::x::telem::TimeSpan>("duration", ::x::telem::TimeSpan(0))`,
						)
				},
			)

			It("Should check the number rules of each field", func() {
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

					@cpp output "out"

					Config struct {
						gain float64 {
							@validate gt 0
							@validate max 10
							@validate finite
						}
						port uint32? @validate min 1
						period telem.TimeSpan {
							@validate min 1s
							@validate max 3600s
							@validate multiple_of 1ms
						}
						rate telem.Rate {
							@validate gt 0
							@validate max 1000000000
						}
					}
				`
				resp := MustGenerate(source, "config", loader, jsonPlugin)
				ExpectContent(resp, "out/json.gen.h").ToContain(
					"#include <cmath>",
					`if (!parser.field_has_err("gain") && result.gain <= 0)
        parser.field_err("gain", "must be greater than 0");`,
					`if (!parser.field_has_err("gain") && result.gain > 10)
        parser.field_err("gain", "must be less than or equal to 10");`,
					`if (!parser.field_has_err("gain") && !std::isfinite(result.gain))
        parser.field_err("gain", "must be finite");`,
					`if (result.port.has_value() && !parser.field_has_err("port") && *result.port < 1)`,
					`if (!parser.field_has_err("period") && result.period.nanoseconds() < 1000000000)
        parser.field_err("period", "must be greater than or equal to 1s");`,
					`if (!parser.field_has_err("period") && result.period.nanoseconds() % 1000000 != 0)
        parser.field_err("period", "must be a multiple of 1ms");`,
					`if (!parser.field_has_err("rate") && result.rate.hz() <= 0)
        parser.field_err("rate", "must be greater than 0");`,
					`parser.field_err("period", "must be less than or equal to 1h");`,
					`parser.field_err("rate", "must be less than or equal to 1e+09");`,
				)
			})

			It("Should check the list rules of each field", func() {
				source := `
					@cpp output "out"

					Read struct {
						key string
						channel uint32
					}

					Config struct {
						reads Read[] {
							@validate min_length 2
							@validate unique channel
							@validate unique key
						}
						points float64[]? @validate increasing
						steps Read[] @validate increasing channel
					}
				`
				resp := MustGenerate(source, "config", loader, jsonPlugin)
				ExpectContent(resp, "out/json.gen.h").ToContain(
					`if (!parser.field_has_err("reads") && result.reads.size() < 2)
        parser.field_err("reads", "must hold at least 2 items");`,
					`if (!parser.field_has_err("reads"))
        x::json::check_unique(parser, "reads", "channel", result.reads, [](const auto &item) { return item.channel; });`,
					`x::json::check_unique(parser, "reads", "key", result.reads, [](const auto &item) { return item.key; });`,
					`if (result.points.has_value() && !parser.field_has_err("points"))
        x::json::check_increasing(parser, "points", "", *result.points, [](const auto &item) { return item; });`,
					`x::json::check_increasing(parser, "steps", "channel", result.steps, [](const auto &item) { return item.channel; });`,
				)
			})

			It(
				"Should fit absent defaults to an lte rule in each struct and check a save once",
				func() {
					source := `
					@cpp output "out"

					Base struct {
						sample_rate float64 = 10
						stream_rate float64 = 5 { @validate lte sample_rate }
					}

					Child struct extends Base {
						sample_rate float64 = 50
						stream_rate float64 = 25
					}
				`
					resp := MustGenerate(source, "config", loader, jsonPlugin)
					const guard = `!parser.field_has_err("stream_rate") && ` +
						`!parser.field_has_err("sample_rate") && ` +
						`result.stream_rate > result.sample_rate)
        `
					const fit = `
    if (!parser.has("stream_rate") && ` + guard +
						`result.stream_rate = result.sample_rate;
    if (!parser.has("sample_rate") && ` + guard +
						`result.sample_rate = result.stream_rate;
    return result;`
					ExpectContent(resp, "out/json.gen.h").ToContain(
						`.stream_rate = parser.field<double>("stream_rate", 5),
    };`+fit,
						`result.stream_rate = parser.field<double>("stream_rate", 25);`+fit,
						`inline void Base::validate_save(x::json::Parser &parser) const {
    if (this->stream_rate > this->sample_rate) `+
							`parser.field_err("stream_rate", `+
							`"must be less than or equal to the sample rate");
}`,
					).
						ToNotContain("Child::validate_save")
				},
			)

			It("Should check the max_samples_per_read rule of a struct", func() {
				source := `
					@cpp output "out"

					Base struct {
						disabled bool = false
						port     uint16
					}

					Chan union on type extends Base {
						a {}
						b { -port }
					}

					Item struct {
						enabled bool = false
					}

					Config struct {
						sample_rate float64
						stream_rate float64
						channels    Chan[]

						@validate max_samples_per_read 100 sample_rate stream_rate channels unless disabled
					}

					On struct {
						sample_rate float64
						stream_rate float64
						items       Item[]

						@validate max_samples_per_read 100 sample_rate stream_rate items if enabled
					}

					All struct {
						sample_rate float64
						stream_rate float64
						items       Item[]

						@validate max_samples_per_read 100 sample_rate stream_rate items
					}
				`
				resp := MustGenerate(source, "config", loader, jsonPlugin)
				ExpectContent(resp, "out/json.gen.h").ToContain(
					`if (!parser.field_has_err("sample_rate") && !parser.field_has_err("stream_rate") && !parser.field_has_err("channels"))
        x::json::check_samples_per_read(parser, "sample_rate", result.sample_rate, result.stream_rate, result.channels, [](const auto &item) { return std::visit([](const auto &v) { return !v.disabled; }, item); }, 100, "must be at most 100 times the stream rate, divided by the number of channels that are not disabled, or by 1 when there are none");`,
					`result.items, [](const auto &item) { return item.enabled; }, 100,`,
					`result.items, [](const auto &) { return true; }, 100,`,
				)
			})

			It("Should check the length rules of each field", func() {
				loader.Add("schemas/telem", `
					@cpp output "x/cpp/telem"

					DataType string {
						@cpp hand
					}
				`)
				source := `
					import "schemas/telem"

					@cpp output "out"

					Config struct {
						name string {
							@validate min_length 3
							@validate max_length 8
							@validate max_bytes 16
						}
						label string? @validate min_length 1
						host string {
							@validate required
							@validate min_length 1
						}
						data_type telem.DataType @validate max_length 12
						fallback telem.DataType? @validate min_length 1
						key bytes @validate min_length 32
					}
				`
				resp := MustGenerate(source, "config", loader, jsonPlugin)
				content := ExpectContent(resp, "out/json.gen.h")
				content.ToContain(
					`if (!parser.field_has_err("name") && x::json::code_points(result.name) < 3)
        parser.field_err("name", "must be at least 3 characters long");`,
					`if (!parser.field_has_err("name") && x::json::code_points(result.name) > 8)
        parser.field_err("name", "must be at most 8 characters long");`,
					`if (!parser.field_has_err("name") && result.name.size() > 16)
        parser.field_err("name", "must be at most 16 bytes long");`,
					`if (result.label.has_value() && !parser.field_has_err("label") && result.label->empty())
        parser.field_err("label", "This field is required");`,
					`x::json::code_points(result.data_type.name()) > 12`,
					`if (result.fallback.has_value() && !parser.field_has_err("fallback") && result.fallback->name().empty())`,
					`if (!parser.field_has_err("key") && result.key.size() < 32)
        parser.field_err("key", "must be at least 32 bytes long");`,
				)
				content.ToNotContain("result.host.empty()")
			})

			It(
				"Should wrap distinct string defaults in their constructors",
				func() {
					loader.Add("schemas/telem", `
					@cpp output "x/cpp/telem"

					DataType string {
						@cpp hand
					}
				`)
					source := `
					import "schemas/telem"

					@cpp output "out"

					Config struct {
						data_type telem.DataType = "float32"
						label     string = "dflt"
					}
				`
					resp := MustGenerate(source, "config", loader, jsonPlugin)
					ExpectContent(resp, "out/json.gen.h").
						ToContain(
							`parser.field<::x::telem::DataType>("data_type", ::x::telem::DataType("float32"))`,
							`parser.field<std::string>("label", "dflt")`,
						)
				},
			)

			It(
				"Should end a hex escape before a hex digit in a string default",
				func() {
					source := `
					@cpp output "out"

					Config struct {
						sep string = "\u0001F"
					}
				`
					resp := MustGenerate(source, "config", loader, jsonPlugin)
					ExpectContent(resp, "out/json.gen.h").
						ToContain(`parser.field<std::string>("sep", "\x01""F")`)
				},
			)

			It(
				"Should parse a bytes field with the empty bytes as its default",
				func() {
					source := `
					@cpp output "out"

					Config struct {
						data bytes = ""
					}
				`
					resp := MustGenerate(source, "config", loader, jsonPlugin)
					ExpectContent(resp, "out/json.gen.h").
						ToContain(`parser.field<std::vector<std::uint8_t>>("data", {})`)
				},
			)

			It(
				"Should wrap distinct numeric defaults in their constructors",
				func() {
					loader.Add("schemas/telem", `
					@cpp output "x/cpp/telem"

					Size int64 {
						@cpp hand
					}

					Alignment uint64 {
						@cpp hand
					}
				`)
					source := `
					import "schemas/telem"

					@cpp output "out"

					Config struct {
						threshold telem.Size = 1024
						start     telem.Alignment = 0
						count     int32 = 7
					}
				`
					resp := MustGenerate(source, "config", loader, jsonPlugin)
					ExpectContent(resp, "out/json.gen.h").
						ToContain(
							`parser.field<::x::telem::Size>("threshold", ::x::telem::Size(1024))`,
							`parser.field<::x::telem::Alignment>("start", ::x::telem::Alignment(0))`,
							`parser.field<std::int32_t>("count", 7)`,
						)
				},
			)

			It(
				"Should parse optional uuid fields as std::optional",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Record struct {
						owner uuid?
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`parser.field<std::optional<x::uuid::UUID>>("owner")`)
				},
			)

			It(
				"Should parse optional signed integer fields as std::optional",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Reading struct {
						delta_small int8?
						delta_med   int16?
						delta_big   int64?
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							`parser.field<std::optional<std::int8_t>>("delta_small")`,
							`parser.field<std::optional<std::int16_t>>("delta_med")`,
							`parser.field<std::optional<std::int64_t>>("delta_big")`,
						)
				},
			)
		})

		Context("bytes", func() {
			It("Should write each bytes value through x::json::to_json", func() {
				source := `
					@cpp output "client/cpp/types"

					Entity struct {
						data     bytes
						maybe    bytes?
						list     bytes[]
						by_name  map<string, bytes>
					}
				`
				resp := MustGenerate(source, "types", loader, jsonPlugin)
				ExpectContent(resp, "json.gen.h").ToContain(
					`j["data"] = x::json::to_json(this->data);`,
					`if (this->maybe.has_value()) j["maybe"] = x::json::to_json(*this->maybe);`,
					`j["list"] = x::json::to_array(this->list);`,
					`obj[key] = x::json::to_json(item);`,
				)
			})
		})

		Context("uuid detection through distinct and alias chains", func() {
			It(
				"Should detect a distinct type wrapping uuid and call to_json()",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Key uuid

					Entity struct {
						id Key
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`j["id"] = this->id.to_json();`)
				},
			)

			It(
				"Should detect a uuid via an alias chain and call to_json()",
				func() {
					source := `
					@cpp output "client/cpp/types"

					Primary = uuid
					KeyRef  = Primary

					Entity struct {
						id KeyRef
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(`j["id"] = this->id.to_json();`)
				},
			)
		})

		Context("fixed-size uint8 array from another namespace", func() {
			It(
				"Should include the distinct-type-specific header, not json.gen.h, for a cross-namespace reference",
				func() {
					loader.Add("schemas/crypto", `
					@cpp output "x/cpp/crypto"

					Hash uint8[32]
				`)

					source := `
					import "schemas/crypto"

					@cpp output "client/cpp/types"

					Digest struct {
						hash crypto.Hash
					}
				`
					resp := MustGenerate(source, "types", loader, jsonPlugin)

					ExpectContent(resp, "json.gen.h").
						ToContain(
							// isFixedSizeUint8ArrayType drives typeRefToCpp to include
							// <output>/<snake_case name>.h rather than json.gen.h.
							`#include "x/cpp/crypto/hash.h"`,
							// Qualified type reference uses the derived namespace.
							`::x::crypto::Hash`,
						).
						ToNotContain(
							`#include "x/cpp/crypto/json.gen.h"`,
						)
				},
			)
		})

		Context("cross-namespace struct extension", func() {
			It(
				"Should qualify the base type by namespace and include the base's json header",
				func() {
					loader.Add("schemas/base", `
					@cpp output "x/cpp/base"

					BaseEntity struct {
						key string
					}
				`)

					source := `
					import "schemas/base"

					@cpp output "client/cpp/derived"

					Derived struct extends base.BaseEntity {
						name string
					}
				`
					resp := MustGenerate(source, "derived", loader, jsonPlugin)

					ExpectContent(resp, "derived/json.gen.h").
						ToContain(
							// resolveExtendsType emits the cross-namespace qualified
							// name and registers the base's json.gen.h include.
							`#include "x/cpp/base/json.gen.h"`,
							`::x::base::BaseEntity`,
						)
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

		Context("parent omitted in C++", func() {
			It("Should serialize an inline variant's inherited fields", func() {
				source := `
					@go output "core/pkg/service/auth"
					@cpp output "client/cpp/auth"

					Base struct {
						port string
					}

					Record struct {
						key  uint32
						name string
						@cpp omit
					}

					Chan union on type extends Base {
						ai extends Record {
							rate float64
						}
					}
				`
				resp := MustGenerate(source, "auth", loader, jsonPlugin)
				ExpectContent(resp, "auth/json.gen.h").
					ToContain(`"key"`, `"name"`, `"rate"`).
					ToNotContain("Record")
			})

			It("Should serialize the inherited fields", func() {
				source := `
					@go output "core/pkg/service/auth"
					@cpp output "client/cpp/auth"

					Record struct {
						key    uint32
						name   string
						secret string
						@cpp omit
					}

					Shape struct extends Record {
						-secret
					}
				`
				resp := MustGenerate(source, "auth", loader, jsonPlugin)
				ExpectContent(resp, "auth/json.gen.h").
					ToContain(`"key"`, `"name"`).
					ToNotContain("secret", "Record")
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

			It(
				"Should include types.gen.h for references into scalar-only packages",
				func() {
					loader.Add("schemas/node", `
					@cpp output "client/cpp/node"

					Key uint12
				`)

					source := `
					import "schemas/node"

					@cpp output "client/cpp/channel"

					Channel struct {
						leaseholder node.Key
					}
				`
					resp := MustGenerate(source, "channel", loader, jsonPlugin)

					ExpectContent(resp, "channel/json.gen.h").
						ToContain(`#include "client/cpp/node/types.gen.h"`).
						ToNotContain(`#include "client/cpp/node/json.gen.h"`)
				},
			)

			It(
				"Should include the header declared by @cpp include on a reference",
				func() {
					loader.Add("schemas/node", `
					@cpp output "client/cpp/node"

					Key uint32 {
						@cpp include "client/cpp/node/key.h"
					}
				`)

					source := `
					import "schemas/node"

					@cpp output "client/cpp/channel"

					Channel struct {
						leaseholder node.Key
					}
				`
					resp := MustGenerate(source, "channel", loader, jsonPlugin)

					ExpectContent(resp, "channel/json.gen.h").
						ToContain(`#include "client/cpp/node/key.h"`).
						ToNotContain(`#include "client/cpp/node/types.gen.h"`)
				},
			)
		})

		Context("cross-namespace union references", func() {
			BeforeEach(func() {
				loader.Add("schemas/scales", `
					@cpp output "x/cpp/scales"

					LinearParams struct { slope float64 }
					NoneParams struct {}

					Scale union on type {
						linear LinearParams
						none NoneParams
					}
				`)
			})

			It(
				"Should qualify parse and to_json for a cross-namespace union field",
				func() {
					source := `
					import "schemas/scales"

					@cpp output "client/cpp/channel"

					Channel struct {
						custom_scale scales.Scale
					}
				`
					resp := MustGenerate(source, "channel", loader, jsonPlugin)

					ExpectContent(resp, "channel/json.gen.h").
						ToContain(
							`#include "x/cpp/scales/json.gen.h"`,
							`::x::scales::parse_scale(parser.child("custom_scale"))`,
							`j["custom_scale"] = ::x::scales::to_json(this->custom_scale);`,
						)
				},
			)

			It(
				"Should qualify parse and to_json for arrays of a cross-namespace union",
				func() {
					source := `
					import "schemas/scales"

					@cpp output "client/cpp/channel"

					Channel struct {
						all scales.Scale[]
					}
				`
					resp := MustGenerate(source, "channel", loader, jsonPlugin)

					ExpectContent(resp, "channel/json.gen.h").
						ToContain(
							`#include "x/cpp/scales/json.gen.h"`,
							`result.push_back(::x::scales::parse_scale(p));`,
							`arr.push_back(::x::scales::to_json(item));`,
						)
				},
			)

			It(
				"Should derive the namespace from the union in a union-only package",
				func() {
					source := `
					import "schemas/scales"

					@cpp output "client/cpp/task"

					Config union on type {
						linear scales.LinearParams
						none scales.NoneParams
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "task/json.gen.h").
						ToContain(`parse_config(x::json::Parser parser) {`)
				},
			)
		})

		Context("cross-namespace alias targets", func() {
			It(
				"Should include the target's json header for an alias to a cross-namespace struct",
				func() {
					loader.Add("schemas/common", `
					@cpp output "client/cpp/common"

					Info struct {
						name string
					}
				`)
					source := `
					import "schemas/common"

					@cpp output "client/cpp/task"

					InfoRef = common.Info

					Task struct {
						info InfoRef
					}
				`
					resp := MustGenerate(source, "task", loader, jsonPlugin)

					ExpectContent(resp, "task/json.gen.h").
						ToContain(`#include "client/cpp/common/json.gen.h"`)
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
})

var _ = Describe("C++ JSON Union Generation", func() {
	var (
		loader     *MockFileLoader
		jsonPlugin *json.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		jsonPlugin = json.New(json.Options{FilenamePattern: "json.gen.h"})
	})

	It(
		"Should generate a parse dispatch and to_json overload for the union",
		func() {
			source := `
			@cpp output "out"

			LinearParams struct { slope float64 }
			NoneParams struct {}

			Scale union on type {
				linear LinearParams
				none NoneParams
			}
		`
			resp := MustGenerate(source, "ni", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").
				ToContain(
					`inline Scale parse_scale(x::json::Parser parser) {`,
					`const auto discriminator = parser.field<std::string>("type");`,
					`if (discriminator == "linear") return LinearScale::parse(parser);`,
					`if (discriminator == "none") return NoneScale::parse(parser);`,
					`parser.field_err("type", "unknown Scale type: " + discriminator);`,
					`return {};`,
					`inline x::json::json to_json(const Scale& value) {`,
					`return std::visit([](const auto& v) { return v.to_json(); }, value);`,
				)
		},
	)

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

	It(
		"Should fall back to the defaulted variant when the field is absent",
		func() {
			source := `
			@cpp output "out"

			LinearParams struct { slope float64 = 1 }
			NoneParams struct {}

			Scale union on type {
				linear LinearParams
				none NoneParams
			}

			Item struct { scale Scale = none }
		`
			resp := MustGenerate(source, "ni", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").ToContain(
				`parser.has("scale") ? parse_scale(parser.child("scale")) ` +
					`: Scale{std::in_place_type<NoneScale>}`,
			)
		},
	)

	It(
		"Should parse inline variant fields directly on the variant struct",
		func() {
			source := `
			@cpp output "out"

			TabBase struct { key string }

			Tab union on variant extends TabBase {
				view {
					type string
				}
				empty {}
			}
		`
			resp := MustGenerate(source, "panel", loader, jsonPlugin)
			content := ExpectContent(resp, "json.gen.h")
			content.ToContain(
				`if (discriminator == "view") return ViewTab::parse(parser);`,
				`if (discriminator == "empty") return EmptyTab::parse(parser);`,
			)
			content.ToNotContain("ViewTabPayload")
		},
	)

	It("Should generate per-variant parse/to_json bodies", func() {
		source := `
			@cpp output "out"

			LinearParams struct { slope float64 }
			NoneParams struct {}

			Scale union on type {
				linear LinearParams
				none NoneParams
			}
		`
		resp := MustGenerate(source, "ni", loader, jsonPlugin)
		ExpectContent(resp, "json.gen.h").
			ToContain(
				`inline LinearScale LinearScale::parse(x::json::Parser parser) {`,
				`static_cast<LinearParams&>(result) = LinearParams::parse(parser);`,
				`result.type = parser.field<std::string>("type");`,
				// A field-less struct never reads the parser, so the parameter is
				// left unnamed to avoid an unused-parameter warning.
				`inline NoneScale NoneScale::parse(x::json::Parser parser) {`,
			)
	})

	It(
		"Should parse through a union base struct from another namespace",
		func() {
			loader.Add("schemas/common", `
			@cpp output "x/cpp/common"

			BaseAIChan struct { port int32 }
		`)
			source := `
			import "schemas/common"

			@cpp output "client/cpp/ni"

			VoltageFields struct { minVal float64 }

			AIChannel union on type extends common.BaseAIChan {
				ai_voltage VoltageFields
			}
		`
			resp := MustGenerate(source, "ni", loader, jsonPlugin)
			ExpectContent(resp, "ni/json.gen.h").
				ToContain(
					`#include "x/cpp/common/json.gen.h"`,
					`static_cast<::x::common::BaseAIChan&>(result) = `+
						`::x::common::BaseAIChan::parse(parser);`,
					`static_cast<VoltageFields&>(result) = VoltageFields::parse(parser);`,
				)
		},
	)

	It(
		"Should dispatch a union-typed field through the free functions",
		func() {
			source := `
			@cpp output "out"

			LinearParams struct { slope float64 }
			NoneParams struct {}

			Scale union on type {
				linear LinearParams
				none NoneParams
			}

			Channel struct {
				customScale Scale
			}
		`
			resp := MustGenerate(source, "ni", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").
				ToContain(
					`.custom_scale = parse_scale(parser.child("custom_scale")),`,
					`j["custom_scale"] = ::synnax::out::to_json(this->custom_scale);`,
				)
		},
	)

	It(
		"Should parse an optional union field as std::optional, null as absent",
		func() {
			source := `
			@cpp output "out"

			LinearParams struct { slope float64 }
			NoneParams struct {}

			Scale union on type {
				linear LinearParams
				none NoneParams
			}

			Channel struct {
				customScale Scale?
			}
		`
			resp := MustGenerate(source, "ni", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").
				ToContain(
					`parser.has("custom_scale") && !parser.field<x::json::json>("custom_scale").is_null() ? std::optional<Scale>(parse_scale(parser.child("custom_scale"))) : std::nullopt`,
				)
		},
	)

	It(
		"Should parse defaulted fields with their schema defaults",
		func() {
			source := `
			@cpp output "out"

			Units enum {
				volts = "Volts"
				amps  = "Amps"
			}

			Config struct {
				enabled bool = false
				units   Units = volts
				label   string = ""
			}
		`
			resp := MustGenerate(source, "config", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").
				ToContain(
					`.enabled = parser.field<bool>("enabled", false),`,
					`.units = parser.field<std::string>("units", "Volts"),`,
					`.label = parser.field<std::string>("label", ""),`,
				)
		},
	)

	It(
		"Should parse record fields with an empty default as an empty object",
		func() {
			source := `
			@cpp output "out"

			Command struct {
				type string
				args record = {}
			}
		`
			resp := MustGenerate(source, "config", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").
				ToContain(
					`.args = parser.field<x::json::json::object_t>("args", x::json::json::object_t{}),`,
				)
		},
	)

	It(
		"Should parse defaulted distinct-typed fields with their schema defaults",
		func() {
			source := `
			@cpp output "out"

			Key string {}

			Config struct {
				device Key = ""
			}
		`
			resp := MustGenerate(source, "config", loader, jsonPlugin)
			ExpectContent(resp, "json.gen.h").
				ToContain(`.device = parser.field<Key>("device", Key("")),`)
		},
	)

	It(
		"Should wrap telem-typed numeric defaults in their constructors",
		func() {
			loader.Add("schemas/telem", `
			@cpp output "x/cpp/telem"

			TimeSpan int64 {
				@cpp hand
			}
		`)
			source := `
			import "schemas/telem"

			@cpp output "out"

			Config struct {
				duration telem.TimeSpan = 0
			}
		`
			resp := MustGenerate(source, "config", loader, jsonPlugin)
			ExpectContent(resp, "out/json.gen.h").
				ToContain(`.duration = parser.field<::x::telem::TimeSpan>("duration", ::x::telem::TimeSpan(0)),`)
		},
	)

	It("Should mint an id for create-defaulted string fields", func() {
		source := `
			@cpp output "out"

			Status struct {
				key  string = create
				name string = ""
			}
		`
		resp := MustGenerate(source, "config", loader, jsonPlugin)
		ExpectContent(resp, "json.gen.h").
			ToContain(
				`#include "x/cpp/uuid/uuid.h"`,
				`parser.field<std::string>("key", x::uuid::create().to_string())`,
				`.name = parser.field<std::string>("name", ""),`,
			)
	})

	It("Should mint a UUID for create-defaulted uuid fields", func() {
		source := `
			@cpp output "out"

			Key = uuid

			Record struct {
				key    uuid = create
				parent Key = create
			}
		`
		resp := MustGenerate(source, "config", loader, jsonPlugin)
		ExpectContent(resp, "json.gen.h").
			ToContain(
				`.key = parser.field<x::uuid::UUID>("key", x::uuid::create()),`,
				`.parent = parser.field<Key>("parent", x::uuid::create()),`,
			)
	})
})

var _ = Describe("C++ JSON Union Array Fields", func() {
	var (
		loader     *MockFileLoader
		jsonPlugin *json.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		jsonPlugin = json.New(json.Options{FilenamePattern: "json.gen.h"})
	})

	It("Should dispatch an array of unions element-by-element", func() {
		source := `
			@cpp output "out"

			LinearParams struct { slope float64 }
			NoneParams struct {}

			Scale union on type {
				linear LinearParams
				none NoneParams
			}

			Channel struct {
				scales Scale[]
			}
		`
		resp := MustGenerate(source, "ni", loader, jsonPlugin)
		ExpectContent(resp, "json.gen.h").
			ToContain(
				`if (parser.has("scales"))`,
				`parser.iter("scales", [&result](x::json::Parser& p) { result.push_back(parse_scale(p)); });`,
				`for (const auto& item : this->scales) arr.push_back(::synnax::out::to_json(item));`,
			)
	})
})
