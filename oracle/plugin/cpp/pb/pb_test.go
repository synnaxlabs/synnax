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
	"github.com/synnaxlabs/oracle/plugin/cpp/pb"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestCppPB(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin Cpp PB Suite", SuiteConfig())
}

var _ = Describe("C++ PB Plugin", func() {
	var (
		loader   *MockFileLoader
		pbPlugin *pb.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		pbPlugin = pb.New(pb.Options{
			FilenamePattern: "proto.gen.h",
		})
	})

	Describe("Plugin Interface", func() {
		It("Should have correct name", func() {
			Expect(pbPlugin.Name()).To(Equal("cpp/pb"))
		})

		It("Should filter on cpp and pb domains", func() {
			Expect(pbPlugin.Domains()).To(Equal([]string{"cpp", "pb"}))
		})

		It("Should require cpp/types and pb/types", func() {
			Expect(pbPlugin.Requires()).To(Equal([]string{"cpp/types", "pb/types"}))
		})
	})

	Describe("DefaultOptions", func() {
		It("Should return options with default file pattern", func() {
			opts := pb.DefaultOptions()
			Expect(opts.FilenamePattern).To(Equal("proto.gen.h"))
		})
	})

	Describe("Check", func() {
	})

	Describe("Generate", func() {
		It("Should translate the recursive Where of a filter", func() {
			AddFilterSchema(loader)
			resp := MustGenerate(ThingFilter, "thing", loader, pbPlugin)
			ExpectContent(resp, "thing/proto.gen.h").ToContain(
				"auto* wrapper = pb.mutable_and_();\n        for (const auto& item : *this->and_) {",
				"auto [v, err] = this->not_->to_proto();",
				"cpp.and_.emplace();",
				"x::pb::from_proto_repeated<Where>(*cpp.and_, pb.and_().values())",
				"auto [v, err] = Where::from_proto(pb.not_());",
			)
		})

		It(
			"Should translate each generic use over a plain value through free functions",
			func() {
				AddFilterSchema(loader)
				resp := MustGenerate(ThingFilter, "thing", loader, pbPlugin)
				ExpectContent(resp, "thing/proto.gen.h").
					ToContain(
						"inline std::pair<::service::thing::pb::UuidSet, x::errors::Error> "+
							"uuid_set_to_proto(const ::x::filter::Set<x::uuid::UUID>& self) {",
						"if (self.eq.has_value()) pb.set_eq(self.eq->to_string());",
						"for (const auto& item : *self.in) {",
						"inline std::pair<::x::filter::Set<x::uuid::UUID>, x::errors::Error> "+
							"uuid_set_from_proto(const ::service::thing::pb::UuidSet& pb) {",
						"auto [v, err] = uuid_set_to_proto(*this->key);",
						"auto [v, err] = uuid_set_from_proto(pb.key());",
					).
					ToNotContain("this->key->to_proto()")
			},
		)

		It("Should skip an unknown value of an enum that drops unknown values", func() {
			source := `
				@cpp output "client/cpp/thing"
				@pb

				Tag enum {
					alpha = "alpha"

					@unknown drop
				}

				Thing struct {
					tags Tag[]
					@go output "core/pkg/service/thing"
				}
			`
			resp := MustGenerate(source, "thing", loader, pbPlugin)
			ExpectContent(resp, "thing/proto.gen.h").
				ToContain("is_tag(item)) ").
				ToNotContain("tag_from_pb(")
		})

		It(
			"Should give a generic use the protobuf namespace of the struct that uses it",
			func() {
				AddFilterSchema(loader)
				source := `
				import "schemas/x/filter"

				@cpp output "client/cpp/thing"
				@pb

				Kind struct {
					name string
					@go output "core/pkg/api/thing"
				}
				Thing struct {
					keys filter.Set<uuid>?
					@go output "core/pkg/service/thing"
				}
			`
				resp := MustGenerate(source, "thing", loader, pbPlugin)
				ExpectContent(resp, "thing/proto.gen.h").
					ToContain(
						"inline std::pair<::service::thing::pb::UuidSet, x::errors::Error> " +
							"uuid_set_to_proto(const ::x::filter::Set<x::uuid::UUID>& self) {",
					).
					ToNotContain("::api::thing::pb::UuidSet")
			},
		)

		It(
			"Should declare every generic use translator before any definition",
			func() {
				source := `
				@cpp output "client/cpp/thing"
				@pb

				First struct<T> {
					value  T
					second Second<T>?
				}
				Second struct<T> {
					value T
					first First<T>?
				}
				Thing struct {
					first First<string>
				}
			`
				resp := MustGenerate(source, "thing", loader, pbPlugin)
				ExpectContent(resp, "thing/proto.gen.h").ToContain(
					"inline std::pair<pb::StringFirst, x::errors::Error> " +
						"string_first_to_proto(const First<std::string>& self);\n" +
						"inline std::pair<First<std::string>, x::errors::Error> " +
						"string_first_from_proto(const pb::StringFirst& pb);\n\n" +
						"inline std::pair<pb::StringSecond, x::errors::Error> " +
						"string_second_to_proto(const Second<std::string>& self) {",
				)
			},
		)

		It(
			"Should translate each element of an array of a generic use",
			func() {
				AddFilterSchema(loader)
				source := `
				import "schemas/x/filter"

				@cpp output "client/cpp/thing"
				@pb

				Thing struct {
					sets  filter.Set<uuid>[]
					maybe filter.Set<uuid>[]?
				}
			`
				resp := MustGenerate(source, "thing", loader, pbPlugin)
				ExpectContent(resp, "thing/proto.gen.h").
					ToContain(
						"for (const auto& item : this->sets) {\n"+
							"        auto [v, err] = uuid_set_to_proto(item);",
						"*pb.add_sets() = v;",
						"for (const auto& item : pb.sets()) {\n"+
							"        auto [v, err] = uuid_set_from_proto(item);",
						"cpp.sets.push_back(std::move(v));",
						"for (const auto& item : *this->maybe) {\n"+
							"            auto [v, err] = uuid_set_to_proto(item);",
						"for (const auto& item : pb.maybe().values()) {\n"+
							"            auto [v, err] = uuid_set_from_proto(item);",
						"cpp.maybe->push_back(std::move(v));",
					).
					ToNotContain("item.to_proto()", "from_proto_repeated")
			},
		)

		It(
			"Should translate each value of a map of a generic use",
			func() {
				AddFilterSchema(loader)
				source := `
				import "schemas/x/filter"

				@cpp output "client/cpp/thing"
				@pb

				Thing struct {
					sets map<string, filter.Set<uuid>>
				}
			`
				resp := MustGenerate(source, "thing", loader, pbPlugin)
				ExpectContent(resp, "thing/proto.gen.h").
					ToContain(
						"auto [pb_v, err] = uuid_set_to_proto(v);",
						"auto [cpp_v, err] = uuid_set_from_proto(v);",
					).
					ToNotContain("v.to_proto()", "::from_proto(v)")
			},
		)

		It(
			"Should translate a generic use over an optional enum value",
			func() {
				AddFilterSchema(loader)
				source := `
				import "schemas/x/filter"

				@cpp output "client/cpp/thing"
				@pb

				Kind enum {
					a = "a"
				}
				Level enum {
					low = 1
				}
				Thing struct {
					kind  filter.Set<Kind>?
					level filter.Set<Level>?
				}
			`
				resp := MustGenerate(source, "thing", loader, pbPlugin)
				ExpectContent(resp, "thing/proto.gen.h").ToContain(
					"kind_set_to_proto(const ::x::filter::Set<std::string>& self) {",
					"if (self.eq.has_value()) {\n        auto [v, err] = kind_to_pb(*self.eq);",
					"if (pb.has_eq()) {\n        auto [v, err] = kind_from_pb(pb.eq());",
					"auto [v, err] = level_to_pb(*self.eq);",
					"auto [v, err] = level_from_pb(pb.eq());",
				)
			},
		)

		Context("field-level omit", func() {
			DescribeTable(
				"Should leave out a field omitted in cpp or pb",
				func(lang string) {
					source := `
					@go output "core/pkg/service/auth"
					@cpp output "client/cpp/auth"
					@pb output "core/pkg/service/auth/pb"

					Session struct {
						key     uint32
						hash    bytes { @` + lang + ` omit }
						subject string
					}
				`
					resp := MustGenerate(source, "auth", loader, pbPlugin)
					ExpectContent(resp, "proto.gen.h").
						ToContain("subject").
						ToNotContain("hash")
				},
				Entry("cpp", "cpp"),
				Entry("pb", "pb"),
			)
		})

		Context("array alias fields (e.g., Params -> Param[])", func() {
			It(
				"Should use add_* for repeated fields in forward conversion",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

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
					resp := MustGenerate(source, "types", loader, pbPlugin)
					Expect(resp.Files).To(HaveLen(1))

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Should use add_* for repeated fields, not set_*
							"pb.add_inputs()",
							"pb.add_outputs()",
							// Should iterate over the array
							"for (const auto& item : this->inputs)",
							"for (const auto& item : this->outputs)",
						).
						ToNotContain(
							// Should NOT use set_* for repeated fields
							"pb.set_inputs(",
							"pb.set_outputs(",
						)
				},
			)

			It(
				"Should generate correct backward conversion for array aliases",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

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
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Should use from_proto_repeated helper for struct arrays
							// with explicit element type
							"x::pb::from_proto_repeated<Param>(cpp.inputs, pb.inputs())",
							"x::pb::from_proto_repeated<Param>(cpp.outputs, pb.outputs())",
						)
				},
			)

			It(
				"Should call to_proto/from_proto for struct element types",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Param struct {
						name string
						value int32
					}

					Params Param[]

					FunctionProperties struct {
						inputs Params
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Forward: call to_proto() on each struct element
							"item.to_proto()",
							// Backward: use from_proto_repeated helper
							"from_proto_repeated",
						)
				},
			)
		})

		Context("direct array fields (non-alias)", func() {
			It(
				"Should use add_* for direct array fields with struct elements",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Item struct {
						name string
						value int32
					}

					Container struct {
						items Item[]
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"for (const auto& item : this->items)",
							"pb.add_items()",
							"item.to_proto()",
						)
				},
			)

			It("Should use add_* for primitive arrays", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Data struct {
						values int32[]
						names string[]
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").
					ToContain(
						"pb.add_values(item)",
						"pb.add_names(item)",
					)
			})

			It("Should convert uuid arrays element by element", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Key = uuid

					Data struct {
						keys Key[]
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)
				ExpectContent(resp, "proto.gen.h").
					ToContain(
						"pb.add_keys(item.to_string());",
						"auto [v, err] = x::uuid::UUID::parse(item);",
						"cpp.keys.push_back(v);",
					)
			})

			It(
				"Should convert arrays of a hand-written type element by element",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					DataType string {
						@cpp hand
					}

					Data struct {
						data_types DataType[]
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)
					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"pb.add_data_types(item.to_proto());",
							"cpp.data_types.push_back(DataType::from_proto(item));",
						)
				},
			)

			It(
				"Should translate string enum arrays element by element",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Variant enum {
						success = "success"
						error = "error"
					}

					Data struct {
						variants Variant[]
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)
					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"auto [v, err] = variant_to_pb(item);",
							"pb.add_variants(v);",
							"variant_from_pb(static_cast<",
							"cpp.variants.push_back(v);",
						)
				},
			)
		})

		Context("optional struct fields", func() {
			It(
				"Should use has_value() and mutable_* for optional structs with error propagation",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Unit struct {
						name string
						scale float64
					}

					Type struct {
						name string
						unit Unit?
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Forward: check has_value(), call to_proto(), propagate
							// error
							"if (this->unit.has_value())",
							"this->unit->to_proto()",
							"*pb.mutable_unit() = v",
							// Backward: check has_* and use inline error handling
							"if (pb.has_unit())",
							"Unit::from_proto(pb.unit())",
							"if (err) return {{}, err}",
						)
				},
			)
		})

		Context("self-referential types", func() {
			It(
				"Should handle self-referential optional struct fields",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Node struct {
						name string
						left Node?
						right Node?
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Should use has_value() for indirect<T> fields
							"if (this->left.has_value())",
							"if (this->right.has_value())",
							// Should use -> to access to_proto()
							"this->left->to_proto()",
							"this->right->to_proto()",
						)
				},
			)
		})

		Context("complex type structure from arc/types", func() {
			It(
				"Should handle the complete Type structure with FunctionProperties and self-refs",
				func() {
					source := `
					@cpp output "arc/cpp/types"
					@pb output "arc/go/types/pb"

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
					resp := MustGenerate(source, "types", loader, pbPlugin)
					Expect(resp.Files).To(HaveLen(1))

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Optional distinct arrays go through a list wrapper
							// message.
							"auto* wrapper = pb.mutable_inputs();",
							"auto* wrapper = pb.mutable_outputs();",
							"auto* wrapper = pb.mutable_config();",
							// Self-referential fields should use has_value() and ->
							"if (this->elem.has_value())",
							"if (this->constraint.has_value())",
							"this->elem->to_proto()",
							"this->constraint->to_proto()",
						)
				},
			)
		})

		Context("enum handling", func() {
			It(
				"Should generate string enum translators that return errors",
				func() {
					source := `
					@cpp output "client/cpp/status"
					@pb output "core/pkg/service/status/pb"

					Variant enum {
						success = "success"
						error = "error"
					}

					Status struct {
						variant Variant
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"variant_to_pb",
							"variant_from_pb",
							"static const std::unordered_map",
							"kMap.find(cpp)",
							// Should return pair with error type
							"x::errors::Error",
						)
				},
			)

			It(
				"Should translate a standalone pb enum beside pb structs that never reference it",
				func() {
					source := `
					@cpp output "client/cpp/status"
					@pb output "core/pkg/service/status/pb"

					Variant enum {
						success = "success"
						error = "error"
					}

					Status struct {
						name string
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain("variant_to_pb", "variant_from_pb")
				},
			)

			It("Should pair escaped C++ and protobuf enum value names", func() {
				source := `
					@cpp output "client/cpp/serial"
					@pb output "core/pkg/service/serial/pb"

					Parity enum {
						none = "none"
					}

					BaudRate enum {
						b9600 = 9600
					}

					Port struct {
						parity Parity
						baud_rate BaudRate
					}
				`
				resp := MustGenerate(source, "serial", loader, pbPlugin)
				ExpectContent(resp, "proto.gen.h").ToContain(
					"{PARITY_NONE_, pb::PARITY_NONE_VALUE}",
					"case BaudRate::B9600_: return {pb::BAUD_RATE_B_9600",
				)
			})

			It(
				"Should return error for unrecognized string enum values",
				func() {
					source := `
					@cpp output "client/cpp/status"
					@pb output "core/pkg/service/status/pb"

					Variant enum {
						success = "success"
						error = "error"
					}

					Status struct {
						variant Variant
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)
					content := MustContentOf(resp, "proto.gen.h")

					// ToPB should not silently return a default for unknown values
					Expect(content).ToNot(ContainSubstring(
						"it->second : ",
					))
					// FromPB should not silently return a default in the switch default
					// case
					Expect(content).ToNot(MatchRegexp(
						`default: return "`,
					))
				},
			)

			It(
				"Should translate an int enum by name and refuse other values",
				func() {
					source := `
					@cpp output "client/cpp/status"
					@pb output "core/pkg/service/status/pb"

					Kind enum {
						unknown = 0
						known = 1
					}

					Item struct {
						kind Kind
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)
					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"kind_to_pb(const Kind cpp) {",
							"case Kind::Known: return {pb::KIND_KNOWN,",
							"std::pair<Kind, x::errors::Error> kind_from_pb(",
							"case pb::KIND_UNKNOWN: return {Kind::Unknown,",
							"\"unrecognized Kind protobuf value\"",
							"auto [v, err] = kind_from_pb(pb.kind());",
						).
						ToNotContain("static_cast<Kind>", "unordered_map")
				},
			)

			It(
				"Should propagate string enum errors in struct from_proto",
				func() {
					source := `
					@cpp output "client/cpp/status"
					@pb output "core/pkg/service/status/pb"

					Variant enum {
						success = "success"
						error = "error"
					}

					Status struct {
						variant Variant
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)
					content := MustContentOf(resp, "proto.gen.h")

					// from_proto should check for errors from enum conversion
					Expect(content).To(ContainSubstring("variant_from_pb"))
					Expect(content).To(ContainSubstring("if (err)"))
				},
			)

			It(
				"Should propagate string enum errors in struct to_proto",
				func() {
					source := `
					@cpp output "client/cpp/status"
					@pb output "core/pkg/service/status/pb"

					Variant enum {
						success = "success"
						error = "error"
					}

					Status struct {
						variant Variant
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)
					content := MustContentOf(resp, "proto.gen.h")

					// to_proto should return pair and check for errors from enum
					// conversion
					Expect(content).To(ContainSubstring("std::pair<"))
					Expect(content).To(ContainSubstring("to_proto() const"))
					Expect(content).To(ContainSubstring("variant_to_pb"))
					Expect(content).To(ContainSubstring("return {pb, x::errors::NIL}"))
				},
			)
		})

		Context("any type handling", func() {
			It("Should use json dump/parse for any type fields", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Param struct {
						name string
						value any
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").
					ToContain(
						"pb.set_value(this->value.dump())",
						"x::json::json::parse(pb.value()",
					)
			})

			It("Should handle optional any type fields", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Param struct {
						name string
						value any?
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").
					ToContain(
						"if (this->value.has_value())",
						"(*this->value).dump()",
						"if (pb.has_value())",
						"x::json::json::parse(pb.value()",
					)
			})
		})

		Context("json type handling", func() {
			It(
				"Should use x::json::to_struct/from_struct for json type fields",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Config struct {
						name string
						metadata record
						extra record?
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Forward: use mutable_* and to_struct, propagating the
							// conversion error.
							"auto [v, err] = x::json::to_struct(this->metadata)",
							"*pb.mutable_metadata() = v;",
							"if (this->extra.has_value())",
							"auto [v, err] = x::json::to_struct(*this->extra)",
							"*pb.mutable_extra() = v;",
							// Backward: use inline error handling with from_struct
							"x::json::from_struct(pb.metadata())",
							"if (err) return {{}, err}",
						).
						ToNotContain(
							// Should NOT use set_metadata for json type
							"pb.set_metadata(",
							// The conversion error must never be dropped.
							"x::json::to_struct(this->metadata).first",
							"x::json::to_struct(*this->extra).first",
						)
				},
			)
		})

		Context("Narrow integer handling", func() {
			const header = `
				@cpp output "client/cpp/types"
				@pb output "core/pkg/service/types/pb"

				Port uint16
				Row = uint8[]

				Ports struct {
			`
			DescribeTable(
				"Should range-check a narrow integer on decode",
				func(field string, expected ...string) {
					resp := MustGenerate(header+field+"\n}", "types", loader, pbPlugin)
					ExpectContent(resp, "proto.gen.h").ToContain(expected...)
				},
				Entry("a field", "length int8",
					"pb.set_length(this->length)",
					"auto [v, err] = x::pb::narrow<std::int8_t>(pb.length());",
					"if (err) return {{}, err};",
					"cpp.length = v;",
				),
				Entry("an optional field", "mask uint8?",
					"if (this->mask.has_value()) pb.set_mask(*this->mask)",
					"if (pb.has_mask()) {",
					"auto [v, err] = x::pb::narrow<std::uint8_t>(pb.mask());",
					"cpp.mask = v;",
				),
				Entry("a distinct field", "port Port",
					"auto [v, err] = x::pb::narrow<std::uint16_t>(pb.port());",
					"cpp.port = v;",
				),
				Entry("a uint12 field", "node uint12",
					"auto [v, err] = x::pb::narrow<std::uint16_t>(pb.node());",
				),
				Entry("an array", "ports Port[]",
					"pb.add_ports(item);",
					"auto [v, err] = x::pb::narrow<std::uint16_t>(item);",
					"cpp.ports.push_back(v);",
				),
				Entry("an optional array", "levels int16[]?",
					"wrapper->add_values(item);",
					"auto [v, err] = x::pb::narrow<std::int16_t>(item);",
					"cpp.levels->push_back(v);",
				),
				Entry("a nested array", "rows Row[]",
					"auto& inner = cpp.rows.emplace_back();",
					"auto [n, err] = x::pb::narrow<std::uint8_t>(v);",
					"inner.push_back(n);",
				),
				Entry("a map value", "items map<string, uint8>",
					"auto [cpp_v, err] = x::pb::narrow<std::uint8_t>(v);",
					"cpp.items[k] = cpp_v;",
				),
				Entry("a distinct map key", "items map<Port, string>",
					"auto [key, key_err] = x::pb::narrow<std::uint16_t>(k);",
					"cpp.items[key] = v;",
				),
			)

			It("Should range-check each element of an array wrapper on decode", func() {
				resp := MustGenerate(`
					@cpp output "client/cpp/types"
					@go output "core/types"
					@pb

					Levels uint8[] {
						@pb name "Levels"
					}
				`, "types", loader, pbPlugin)
				ExpectContent(resp, "proto.gen.h").ToContain(
					"pb.add_values(item)",
					"auto [v, err] = x::pb::narrow<std::uint8_t>(item);",
					"cpp.push_back(v);",
				)
			})
		})

		Context("Map type handling", func() {
			DescribeTable(
				"Should range-check a narrow map key on decode",
				func(field, keyType, assign, forward string) {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Pair struct {
						value uint32
					}

					Ports struct {
						` + field + `
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)
					ExpectContent(resp, "proto.gen.h").ToContain(
						"auto [key, key_err] = x::pb::narrow<"+keyType+">(k);",
						"if (key_err) return {{}, key_err};",
						assign,
						forward,
					)
				},
				Entry(
					"a primitive value",
					"items map<uint8, uint32>",
					"std::uint8_t",
					"cpp.items[key] = v;",
					"(*pb.mutable_items())[k] =",
				),
				Entry("a struct value", "items map<uint16, Pair>",
					"std::uint16_t", "cpp.items[key] = cpp_v;",
					"(*pb.mutable_items())[k] ="),
				Entry(
					"a signed key",
					"items map<int16, string>",
					"std::int16_t",
					"cpp.items[key] = v;",
					"(*pb.mutable_items())[k] =",
				),
				Entry("a bytes value", "items map<uint16, bytes>",
					"std::uint16_t", "cpp.items[key].assign(v.begin(), v.end());",
					"(*pb.mutable_items())[k].assign(v.begin(), v.end())"),
			)

			DescribeTable(
				"Should convert the UUID keys and values of a map through strings",
				func(field string, expected ...string) {
					resp := MustGenerate(`
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Ident uuid

					Pair struct {
						value uint32
					}

					Items struct {
						`+field+`
					}
				`, "types", loader, pbPlugin)
					ExpectContent(resp, "proto.gen.h").
						ToContain(expected...).
						ToNotContain("(*pb.mutable_items())[k] = v;")
				},
				Entry("a UUID key", "items map<uuid, string>",
					"(*pb.mutable_items())[k.to_string()] = v",
					"auto [key, key_err] = x::uuid::UUID::parse(k);",
					"cpp.items[key] = v;",
				),
				Entry("a UUID key with a struct value", "items map<uuid, Pair>",
					"(*pb.mutable_items())[k.to_string()] = pb_v;",
					"auto [key, key_err] = x::uuid::UUID::parse(k);",
					"cpp.items[key] = cpp_v;",
				),
				Entry("a UUID key with a bytes value", "items map<uuid, bytes>",
					"(*pb.mutable_items())[k.to_string()].assign(v.begin(), v.end())",
					"auto [key, key_err] = x::uuid::UUID::parse(k);",
					"cpp.items[key].assign(v.begin(), v.end());",
				),
				Entry("a UUID value", "items map<string, uuid>",
					"(*pb.mutable_items())[k] = v.to_string()",
					"auto [cpp_v, err] = x::uuid::UUID::parse(v);",
					"cpp.items[k] = cpp_v;",
				),
				Entry("a distinct UUID key and value", "items map<Ident, Ident>?",
					"(*pb.mutable_items())[k.to_string()] = v.to_string()",
					"auto [key, key_err] = x::uuid::UUID::parse(k);",
					"(*cpp.items)[key] = cpp_v;",
				),
			)

			It("Should convert each enum value of a map", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Mode enum {
						fast = "fast"
						slow = "slow"
					}

					Modes struct {
						items map<string, Mode>
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)
				ExpectContent(resp, "proto.gen.h").ToContain(
					"auto [pb_v, err] = mode_to_pb(v);",
					"(*pb.mutable_items())[k] = pb_v;",
					"auto [cpp_v, err] = mode_from_pb(v);",
					"cpp.items[k] = cpp_v;",
				).ToNotContain("(*pb.mutable_items())[k] = v")
			})

			It("Should check a string enum map key on decode", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Port enum {
						dio0 = "DIO0"
						dio1 = "DIO1"
					}

					Alias = Port

					Ports struct {
						items   map<Port, uint32>
						aliased map<Alias, uint32>
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)
				check := `if (auto key_err = x::pb::member(k, {"DIO0", "DIO1"}); key_err) return {{}, key_err};`
				ExpectContent(resp, "proto.gen.h").ToContain(
					check,
					"cpp.items[k] = v;",
					"cpp.aliased[k] = v;",
					"(*pb.mutable_items())[k] =",
				)
				Expect(strings.Count(MustContentOf(resp, "proto.gen.h"), check)).
					To(Equal(2))
			})

			It("Should guard an optional map field", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Pair struct {
						value uint32
					}

					Ports = map<string, uint32>

					Channels struct {
						read    map<uint32, string>?
						pairs   map<uint8, Pair>?
						aliased Ports?
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)
				ExpectContent(resp, "proto.gen.h").
					ToContain(
						"if (this->read.has_value()) {",
						"for (const auto& [k, v] : *this->read) "+
							"(*pb.mutable_read())[k] = v;",
						"if (!pb.read().empty()) {",
						"cpp.read = std::decay_t<decltype(*cpp.read)>{};",
						"for (const auto& [k, v] : pb.read()) (*cpp.read)[k] = v;",
						"if (this->pairs.has_value()) {",
						"for (const auto& [k, v] : *this->pairs) {",
						"auto [key, key_err] = x::pb::narrow<std::uint8_t>(k);",
						"(*cpp.pairs)[key] = cpp_v;",
						"for (const auto& [k, v] : *this->aliased)",
						"(*cpp.aliased)[k] = v;",
					).
					ToNotContain("cpp.read[k]", " : this->read)")
			})

			It("Should assign a recursive optional map field", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Node struct {
						children map<string, Node>?
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)
				ExpectContent(resp, "proto.gen.h").
					ToContain(
						"if (!pb.children().empty()) {",
						"cpp.children = std::decay_t<decltype(*cpp.children)>{};",
						"(*cpp.children)[k] = cpp_v;",
						"#include <type_traits>",
					).
					ToNotContain("emplace()")
			})

			It("Should iterate and insert for map fields", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Channels struct {
						read map<uint32, string>
						write map<uint32, string>
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").
					ToContain(
						// Forward: iterate over map and insert into mutable_*
						"for (const auto& [k, v] : this->read)",
						"(*pb.mutable_read())[k] = v",
						"for (const auto& [k, v] : this->write)",
						"(*pb.mutable_write())[k] = v",
						// Backward: iterate over pb map and insert into cpp map
						"for (const auto& [k, v] : pb.read())",
						"cpp.read[k] = v",
						"for (const auto& [k, v] : pb.write())",
						"cpp.write[k] = v",
					).
					ToNotContain(
						// Should NOT use set_* for map fields
						"pb.set_read(",
						"pb.set_write(",
					)
			})

			It(
				"Should use to_struct/from_struct for record map values",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Graph struct {
						configs map<string, record>
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							`#include "x/cpp/json/struct.h"`,
							"for (const auto& [k, v] : this->configs)",
							"auto [pb_v, err] = x::json::to_struct(v)",
							"(*pb.mutable_configs())[k] = pb_v",
							"for (const auto& [k, v] : pb.configs())",
							"auto [cpp_v, err] = x::json::from_struct(v)",
							"cpp.configs[k] = cpp_v",
						).
						ToNotContain(
							"(*pb.mutable_configs())[k] = v;",
							"cpp.configs[k] = v;",
						)
				},
			)
		})

		DescribeTable(
			"Should convert each element that proto holds as a Struct or as bytes",
			func(field string, expected ...string) {
				resp := MustGenerate(`
					@cpp output "client/cpp/thing"
					@pb output "core/pkg/service/thing/pb"

					Doc record
					Blob bytes
					Val any

					Thing struct {
						`+field+`
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "proto.gen.h").
					ToContain(expected...).
					ToNotContain("pb.add_items(item)", "cpp.items.push_back(item)",
						"(*pb.mutable_items())[k] = v;", "cpp.items[k] = v;")
			},
			Entry("an array of records", "items record[]",
				`#include "x/cpp/json/struct.h"`,
				"auto [v, err] = x::json::to_struct(item);",
				"*pb.add_items() = v;",
				"auto [v, err] = x::json::from_struct(item);",
				"cpp.items.push_back(v);",
			),
			Entry("an array of a distinct record", "items Doc[]",
				"auto [v, err] = x::json::to_struct(item);",
				"*pb.add_items() = v;",
				"cpp.items.push_back(v);",
			),
			Entry("an optional array of a distinct record", "items Doc[]?",
				"*wrapper->add_values() = v;",
				"cpp.items->push_back(v);",
			),
			Entry("an array of any", "items any[]",
				"pb.add_items(item.dump());",
				"cpp.items.push_back(x::json::json::parse(item, nullptr, false));",
			),
			Entry("an array of a distinct any", "items Val[]",
				"pb.add_items(item.dump());",
				"cpp.items.push_back(x::json::json::parse(item, nullptr, false));",
			),
			Entry("a map value of a distinct record", "items map<string, Doc>",
				"auto [pb_v, err] = x::json::to_struct(v);",
				"auto [cpp_v, err] = x::json::from_struct(v);",
			),
			Entry("a map value of any", "items map<string, any>",
				"(*pb.mutable_items())[k] = v.dump()",
				"cpp.items[k] = x::json::json::parse(v, nullptr, false);",
			),
			Entry("a map value of a distinct any", "items map<string, Val>",
				"(*pb.mutable_items())[k] = v.dump()",
				"cpp.items[k] = x::json::json::parse(v, nullptr, false);",
			),
			Entry("a map value of bytes", "items map<string, bytes>",
				"(*pb.mutable_items())[k].assign(v.begin(), v.end())",
				"cpp.items[k].assign(v.begin(), v.end());",
			),
			Entry("a map value of a distinct bytes", "items map<string, Blob>",
				"(*pb.mutable_items())[k].assign(v.begin(), v.end())",
				"cpp.items[k].assign(v.begin(), v.end());",
			),
		)

		DescribeTable(
			"Should convert a container of a distinct type over a struct as the struct",
			func(field string, expected ...string) {
				resp := MustGenerate(`
					@cpp output "client/cpp/thing"
					@pb output "core/pkg/service/thing/pb"

					Pair struct {
						value uint32
					}

					Wrapped Pair

					Thing struct {
						`+field+`
					}
				`, "thing", loader, pbPlugin)
				ExpectContent(resp, "proto.gen.h").
					ToContain(expected...).
					ToNotContain("pb.add_items(item)", "cpp.items.push_back(item)",
						"(*pb.mutable_items())[k] = v;")
			},
			Entry("an array", "items Wrapped[]",
				"auto [v, err] = item.to_proto();",
				"x::pb::from_proto_repeated<Pair>(cpp.items, pb.items())",
			),
			Entry("a map value", "items map<string, Wrapped>",
				"auto [pb_v, err] = v.to_proto();",
				"auto [cpp_v, err] = Pair::from_proto(v);",
			),
		)

		Context("nested array handling (array of arrays)", func() {
			DescribeTable(
				"Should read an optional nested array through its value",
				func(field string, expected ...string) {
					resp := MustGenerate(`
					@cpp output "client/cpp/thing"
					@pb output "core/pkg/service/thing/pb"

					Pair struct {
						value uint32
					}

					Pairs = Pair[]
					Words = string[]

					Thing struct {
						`+field+`
					}
				`, "thing", loader, pbPlugin)
					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"if (this->items.has_value()) {",
							"for (const auto& item : *this->items) {",
							"if (!pb.items().empty()) {",
							"cpp.items.emplace();",
						).
						ToContain(expected...).
						ToNotContain(
							"for (const auto& item : this->items)",
							"cpp.items.push_back",
						)
				},
				Entry("of structs", "items Pairs[]?",
					"cpp.items->push_back(std::move(inner));"),
				Entry("of primitives", "items Words[]?",
					"cpp.items->push_back({wrapper.values().begin()"),
			)

			It(
				"Should use wrapper messages for nested arrays via alias",
				func() {
					// This tests the Strata pattern: Strata = Stratum[] where Stratum =
					// string[]
					source := `
					@cpp output "arc/cpp/ir"
					@pb output "arc/go/ir/pb"

					Stratum = string[]

					Strata Stratum[]

					Stage struct {
						key string
						strata Strata
					}
				`
					resp := MustGenerate(source, "ir", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Forward: should get a wrapper via add_strata(), then add
							// values
							"for (const auto& item : this->strata)",
							"auto* wrapper = pb.add_strata()",
							"for (const auto& v : item) wrapper->add_values(v)",
							// Backward: should iterate over wrappers and extract values
							"for (const auto& wrapper : pb.strata())",
							"cpp.strata.push_back({wrapper.values().begin(), wrapper.values().end()})",
						).
						ToNotContain(
							// Should NOT directly add items (wrong API for nested
							// arrays)
							"pb.add_strata(item)",
						)
				},
			)

			It(
				"Should handle nested arrays in direct array fields",
				func() {
					// Oracle doesn't support string[][] directly, so we use an alias
					source := `
					@cpp output "arc/cpp/ir"
					@pb output "arc/go/ir/pb"

					Row = string[]

					Matrix struct {
						rows Row[]
					}
				`
					resp := MustGenerate(source, "ir", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Forward: should use wrapper pattern
							"auto* wrapper = pb.add_rows()",
							"wrapper->add_values(v)",
							// Backward: should extract from wrapper
							"wrapper.values().begin()",
						)
				},
			)

			It(
				"Should handle nested arrays alongside other fields in a struct",
				func() {
					// This tests a more complex case similar to IR struct
					source := `
					@cpp output "arc/cpp/ir"
					@pb output "arc/go/ir/pb"

					Stratum = string[]
					Strata Stratum[]

					Node struct {
						key string
					}

					Nodes Node[]

					IR struct {
						nodes Nodes
						strata Strata
					}
				`
					resp := MustGenerate(source, "ir", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Regular struct array should use error-handling pattern
							"for (const auto& item : this->nodes)",
							"item.to_proto()",
							"*pb.add_nodes() = v",
							// Nested array should use wrapper pattern
							"for (const auto& item : this->strata)",
							"auto* wrapper = pb.add_strata()",
							"wrapper->add_values(v)",
						)
				},
			)

			It(
				"Should handle nested arrays through distinct type alias",
				func() {
					source := `
					@cpp output "arc/cpp/ir"
					@pb output "arc/go/ir/pb"

					Row string[]
					Grid Row[]

					Table struct {
						data Grid
					}
				`
					resp := MustGenerate(source, "ir", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Should detect nested array through alias chain
							"auto* wrapper = pb.add_data()",
							"wrapper->add_values(v)",
						)
				},
			)

			It(
				"Should delegate to to_proto/from_proto when inner element is a struct",
				func() {
					source := `
					@cpp output "arc/cpp/ir"
					@pb output "arc/go/ir/pb"

					Cell struct {
						key string
						value int32
					}

					Row = Cell[]
					Grid Row[]

					Matrix struct {
						cells Grid
					}
				`
					resp := MustGenerate(source, "ir", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Forward: delegate per-cell via to_proto with error
							// propagation
							"for (const auto& item : this->cells)",
							"auto* wrapper = pb.add_cells()",
							"auto [v_pb, err] = v.to_proto()",
							"if (err) return {{}, err}",
							"*wrapper->add_values() = v_pb",
							// Backward: delegate per-cell via from_proto_repeated
							"for (const auto& wrapper : pb.cells())",
							"std::vector<Cell> inner",
							"x::pb::from_proto_repeated<Cell>(inner, wrapper.values())",
							"cpp.cells.push_back(std::move(inner))",
						).
						ToNotContain(
							// Must not fall through to the primitive add_values(v) form
							"for (const auto& v : item) wrapper->add_values(v);",
						)
				},
			)
		})

		Describe("Array Wrapper Proto Generation", func() {
			// Proto uses repeated fields for arrays, not wrapper messages.
			// So array wrapper distinct types (like Params Param[]) cannot have
			// proto methods - there's no proto message to convert to/from.
			It(
				"Should not generate proto for array wrappers (proto uses repeated fields)",
				func() {
					source := `
					@cpp output "arc/cpp/types"
					@pb output "x/go/types/pb"

					Channels uint32[]
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					// No proto.gen.h should be generated for array-only schemas
					Expect(resp.Files).To(BeEmpty())
				},
			)

			It(
				"Should generate proto for structs but not array wrappers in same schema",
				func() {
					source := `
					@cpp output "arc/cpp/types"
					@pb output "x/go/types/pb"

					Param struct {
						name string
						dataType string
					}

					Params Param[]
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					// Should generate proto for Param struct only
					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"Param::to_proto() const {",
						).
						ToNotContain(
							// Params wrapper should NOT have proto methods
							"Params::to_proto()",
						)
				},
			)
		})

		Context("includes", func() {
			It("Should include x/cpp/pb/pb.h for helpers", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Item struct {
						name string
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").
					ToContain(
						`#include "x/cpp/pb/pb.h"`,
					)
			})

			It(
				"Should include unordered_map and string for string enums",
				func() {
					source := `
					@cpp output "client/cpp/status"
					@pb output "core/pkg/service/status/pb"

					Variant enum {
						success = "success"
						error = "error"
					}

					Status struct {
						variant Variant
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"#include <unordered_map>",
							"#include <string>",
						)
				},
			)

			It(
				"Should only include type_traits for generic types",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Item struct {
						name string
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToNotContain(
							"#include <type_traits>",
						)
				},
			)
		})

		Context("json field conversion", func() {
			It(
				"Should include json struct header for record fields",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Config struct {
						data record
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain("x::json")
				},
			)

			It(
				"Should handle optional record fields with has_value check",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Config struct {
						data record?
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain("has_value()")
				},
			)
		})

		Context("any field conversion", func() {
			It(
				"Should handle any fields with json value helpers",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Response struct {
						payload any
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain("x::json")
				},
			)
		})

		Context("bytes field conversion", func() {
			It("Should handle bytes fields with data/size", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Frame struct {
						payload bytes
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").
					ToContain("payload")
			})

			It("Should translate an optional bytes field only when it is set", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Frame struct {
						payload bytes?
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").
					ToContain(
						"if (this->payload.has_value()) "+
							"pb.set_payload(this->payload->data(), this->payload->size());",
						"if (pb.has_payload()) "+
							"cpp.payload.emplace(pb.payload().begin(), pb.payload().end());",
					).
					ToNotContain("this->payload.data()", "cpp.payload.assign(")
			})

			It(
				"Should translate each item of a bytes array with its data and size",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Batch struct {
						payloads bytes[]
						backups  bytes[]?
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain("pb.add_payloads(item.data(), item.size());").
						ToContain("cpp.payloads.emplace_back(item.begin(), item.end());").
						ToContain("wrapper->add_values(item.data(), item.size());").
						ToContain("cpp.backups->emplace_back(item.begin(), item.end());").
						ToNotContain("pb.add_payloads(item)")
				},
			)
		})

		Context("optional uuid field", func() {
			It(
				"Should generate has_value check for optional uuid",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Task struct {
						key uuid
						parent uuid?
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain("has_value()").
						ToContain("to_string()").
						ToContain("if (pb.has_parent()) {").
						ToNotContain("pb.parent().empty()")
				},
			)
		})

		Context("alias to struct type", func() {
			It(
				"Should generate to_proto/from_proto for alias that targets struct",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Base struct {
						name string
					}

					Custom = Base

					Wrapper struct {
						item Custom
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain("to_proto()").
						ToContain("from_proto")
				},
			)
		})

		Context("struct extends with fields", func() {
			It("Should include parent fields in translation", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Base struct {
						key uuid
						name string
					}

					Derived struct extends Base {
						extra int32
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").
					ToContain("Base::to_proto()").
					ToContain("Derived::to_proto()").
					ToContain("extra")
			})
		})

		Context("cross-namespace struct reference", func() {
			BeforeEach(func() {
				loader.Add("schemas/common", `
					@cpp output "client/cpp/common"
					@pb output "core/pkg/service/common/pb"

					Info struct {
						name string
						description string
					}

					Infos = Info[]
				`)
			})

			It("Should include cross-namespace headers", func() {
				source := `
					import "schemas/common"

					@cpp output "client/cpp/task"
					@pb output "core/pkg/service/task/pb"

					Task struct {
						key uuid
						info common.Info
					}
				`
				resp := MustGenerate(source, "task", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").
					ToContain("to_proto()").
					ToContain("from_proto")
			})

			It("Should include the proto header of a cross-namespace int enum", func() {
				loader.Add("schemas/control", `
					@cpp output "x/cpp/control"
					@pb output "x/go/control/pb"

					Concurrency enum {
						exclusive = 0
						shared = 1
					}
				`)
				source := `
					import "schemas/control"

					@cpp output "client/cpp/task"
					@pb output "core/pkg/service/task/pb"

					Task struct {
						concurrency control.Concurrency
					}
				`
				resp := MustGenerate(source, "task", loader, pbPlugin)
				ExpectContent(resp, "task/proto.gen.h").ToContain(
					`#include "x/cpp/control/proto.gen.h"`,
					"::x::control::concurrency_to_pb(this->concurrency)",
					"::x::control::concurrency_from_pb(pb.concurrency())",
				)
			})

			It(
				"Should include the base's proto header for cross-namespace extends",
				func() {
					source := `
					import "schemas/common"

					@cpp output "client/cpp/task"
					@pb output "core/pkg/service/task/pb"

					Task struct extends common.Info {
						key uuid
					}
				`
					resp := MustGenerate(source, "task", loader, pbPlugin)

					ExpectContent(resp, "task/proto.gen.h").
						ToContain(`#include "client/cpp/common/proto.gen.h"`)
				},
			)

			It(
				"Should convert alias fields targeting cross-namespace structs",
				func() {
					source := `
					import "schemas/common"

					@cpp output "client/cpp/task"
					@pb output "core/pkg/service/task/pb"

					InfoRef = common.Info

					Task struct {
						info InfoRef
					}
				`
					resp := MustGenerate(source, "task", loader, pbPlugin)

					ExpectContent(resp, "task/proto.gen.h").
						ToContain(
							`#include "client/cpp/common/proto.gen.h"`,
							`#include "client/cpp/common/json.gen.h"`,
							"this->info.to_proto()",
						)
				},
			)

			It(
				"Should convert optional alias fields targeting cross-namespace structs",
				func() {
					source := `
					import "schemas/common"

					@cpp output "client/cpp/task"
					@pb output "core/pkg/service/task/pb"

					InfoRef = common.Info

					Task struct {
						info InfoRef?
					}
				`
					resp := MustGenerate(source, "task", loader, pbPlugin)

					ExpectContent(resp, "task/proto.gen.h").
						ToContain(
							"if (this->info.has_value())",
							"this->info->to_proto()",
							"if (pb.has_info())",
						)
				},
			)

			It(
				"Should convert optional arrays of cross-namespace structs",
				func() {
					source := `
					import "schemas/common"

					@cpp output "client/cpp/task"
					@pb output "core/pkg/service/task/pb"

					Task struct {
						infos common.Info[]?
					}
				`
					resp := MustGenerate(source, "task", loader, pbPlugin)

					ExpectContent(resp, "task/proto.gen.h").
						ToContain(
							"if (this->infos.has_value())",
							"wrapper->add_values()",
							"cpp.infos.emplace();",
						)
				},
			)

			It(
				"Should convert arrays of cross-namespace structs",
				func() {
					source := `
					import "schemas/common"

					@cpp output "client/cpp/task"
					@pb output "core/pkg/service/task/pb"

					Task struct {
						infos common.Info[]
					}
				`
					resp := MustGenerate(source, "task", loader, pbPlugin)

					ExpectContent(resp, "task/proto.gen.h").
						ToContain(
							`#include "client/cpp/common/proto.gen.h"`,
							`#include "client/cpp/common/json.gen.h"`,
							"pb.add_infos()",
						)
				},
			)

			It(
				"Should convert maps with cross-namespace struct values",
				func() {
					source := `
					import "schemas/common"

					@cpp output "client/cpp/task"
					@pb output "core/pkg/service/task/pb"

					Task struct {
						infos map<string, common.Info>
					}
				`
					resp := MustGenerate(source, "task", loader, pbPlugin)

					ExpectContent(resp, "task/proto.gen.h").
						ToContain(
							`#include "client/cpp/common/proto.gen.h"`,
							`#include "client/cpp/common/json.gen.h"`,
							"mutable_infos()",
						)
				},
			)

			It(
				"Should convert nested arrays with cross-namespace struct elements",
				func() {
					source := `
					import "schemas/common"

					@cpp output "client/cpp/task"
					@pb output "core/pkg/service/task/pb"

					Task struct {
						groups common.Infos[]
					}
				`
					resp := MustGenerate(source, "task", loader, pbPlugin)

					ExpectContent(resp, "task/proto.gen.h").
						ToContain(
							`#include "client/cpp/common/proto.gen.h"`,
							`#include "client/cpp/common/json.gen.h"`,
							"wrapper->add_values()",
						)
				},
			)
		})

		Context("invalid output paths", func() {
			It("Should propagate json collection errors", func() {
				req := MustGenerateRequest(`
					@cpp output "../escape"

					Bad struct { name string }
				`, "types", loader)
				Expect(pbPlugin.Generate(req)).Error().
					To(MatchError(ContainSubstring("path traversal")))
			})
		})

		Context("packages without JSON content", func() {
			It(
				"Should include its own types.gen.h instead of json.gen.h",
				func() {
					source := `
					@cpp output "client/cpp/resource"
					@pb output "core/pkg/service/resource/pb"

					Type enum {
						channel = "channel"
						device = "device"
					}
				`
					resp := MustGenerate(source, "resource", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(`#include "client/cpp/resource/types.gen.h"`).
						ToNotContain(`#include "client/cpp/resource/json.gen.h"`)
				},
			)

			It(
				"Should include types.gen.h for references into packages with only hand-written structs",
				func() {
					loader.Add("schemas/telem", `
					@cpp output "x/cpp/telem"
					@pb output "x/go/telem/pb"

					TimeRange struct {
						start uint64
						end   uint64

						@cpp hand
					}
				`)

					source := `
					import "schemas/telem"

					@cpp output "client/cpp/ranger"
					@pb output "core/pkg/service/ranger/pb"

					Range struct {
						name       string
						time_range telem.TimeRange
					}
				`
					resp := MustGenerate(source, "ranger", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(`#include "x/cpp/telem/types.gen.h"`).
						ToNotContain(
							`#include "x/cpp/telem/json.gen.h"`,
							// The target emits no proto.gen.h either: its conversions
							// are hand-written next to the type.
							`#include "x/cpp/telem/proto.gen.h"`,
						)
				},
			)

			It(
				"Should include the declared header of a hand-written struct in a package with no JSON content",
				func() {
					loader.Add("schemas/telem", `
					@cpp output "x/cpp/telem"
					@pb output "x/go/telem/pb"

					TimeRange struct {
						start uint64
						end   uint64

						@cpp hand
						@cpp include "x/cpp/telem/telem.h"
					}
				`)

					source := `
					import "schemas/telem"

					@cpp output "client/cpp/ranger"
					@pb output "core/pkg/service/ranger/pb"

					Range struct {
						name       string
						time_range telem.TimeRange
					}
				`
					resp := MustGenerate(source, "ranger", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(`#include "x/cpp/telem/telem.h"`).
						ToNotContain(`#include "x/cpp/telem/types.gen.h"`)
				},
			)

			DescribeTable(
				"Should use a hand-written target's declared header in each conversion",
				func(schema, field string) {
					loader.Add("schemas/telem", `
					@cpp output "x/cpp/telem"
					@pb output "x/go/telem/pb"
					`+schema)
					source := `
					import "schemas/telem"

					@cpp output "client/cpp/ranger"
					@pb output "core/pkg/service/ranger/pb"

					Range struct {
						` + field + `
					}
				`
					resp := MustGenerate(source, "ranger", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(`#include "x/cpp/telem/telem.h"`).
						ToNotContain(`#include "x/cpp/telem/types.gen.h"`)
				},
				Entry("an array", handTimeRange, "ranges telem.TimeRange[]"),
				Entry(
					"a named array",
					handTimeRange+"\nTimeRanges = TimeRange[]",
					"ranges telem.TimeRanges",
				),
				Entry(
					"a map value",
					handTimeRange,
					"by_name map<string, telem.TimeRange>",
				),
				Entry(
					"a nested array",
					handTimeRange+"\nTimeRanges = TimeRange[]",
					"grid telem.TimeRanges[]",
				),
				Entry("an enum array", handCode, "codes telem.Code[]"),
				Entry("a union", handBound, "bound telem.Bound"),
			)

			It(
				"Should keep a JSON package's json.gen.h for a hand-written target",
				func() {
					loader.Add("schemas/telem", `
					@cpp output "x/cpp/telem"
					@pb output "x/go/telem/pb"
					`+handTimeRange+`
					Bounds struct {
						lo float64
						hi float64
					}
				`)
					source := `
					import "schemas/telem"

					@cpp output "client/cpp/ranger"
					@pb output "core/pkg/service/ranger/pb"

					Range struct {
						time_range telem.TimeRange
					}
				`
					resp := MustGenerate(source, "ranger", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(`#include "x/cpp/telem/json.gen.h"`)
				},
			)
		})

		Context("cross-namespace string enum reference", func() {
			BeforeEach(func() {
				loader.Add("schemas/geo", `
					@cpp output "x/cpp/geo"
					@pb output "x/go/geo/pb"

					Side enum {
						left = "left"
						right = "right"
					}
				`)
			})

			It(
				"Should qualify the enum translator with the owning namespace",
				func() {
					source := `
					import "schemas/geo"

					@cpp output "x/cpp/marker"
					@pb output "x/go/marker/pb"

					Marker struct {
						side geo.Side
					}
				`
					resp := MustGenerate(source, "marker", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"::x::geo::side_to_pb(this->side)",
							"::x::geo::side_from_pb(pb.side())",
						)
				},
			)
		})

		Context("schemas with the same filename", func() {
			It(
				"Should qualify translators from a schema with the same filename",
				func() {
					loader.Add("schemas/x/color", `
					@cpp output "x/cpp/color"
					@pb output "x/go/color/pb"

					Side enum {
						left  = "left"
						right = "right"
					}

					Stop struct {
						position float32
					}
				`)
					loader.Add("schemas/synnax/color", `
					import "schemas/x/color"

					@cpp output "client/cpp/color"
					@pb output "core/pkg/service/color/pb"

					Named struct {
						side color.Side
						stop color.Stop
					}
				`)
					resp := MustGenerateMulti(loader, pbPlugin)
					ExpectContent(resp, "client/cpp/color/proto.gen.h").
						ToContain(
							`#include "x/cpp/color/proto.gen.h"`,
							"::x::color::side_to_pb(this->side)",
							"::x::color::side_from_pb(pb.side())",
							"::x::color::Stop::from_proto(pb.stop())",
						)
				},
			)
		})

		Context("map field conversion", func() {
			It("Should handle map fields with mutable accessor", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Settings struct {
						values map<string, string>
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").
					ToContain("mutable_values()")
			})
		})

		Context("distinct type with primitive base", func() {
			It("Should cast through distinct type", func() {
				source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					NodeID = uint32

					Node struct {
						id NodeID
					}
				`
				resp := MustGenerate(source, "types", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").
					ToContain("id")
			})

			It(
				"Should convert a distinct primitive as its base",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Priority uint32

					Task struct {
						priority Priority
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"pb.set_priority(this->priority);",
							"cpp.priority = pb.priority();",
						)
				},
			)
		})

		Context("fixed-size uint8 array", func() {
			It(
				"Should use set_<field>(data(), size()) forward and std::copy backward",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Hash uint8[32]

					Digest struct {
						hash Hash
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"#include <algorithm>",
							"pb.set_hash(this->hash.data(), this->hash.size())",
							"std::copy(pb.hash().begin(), pb.hash().end(), cpp.hash.begin());",
						)
				},
			)

			It(
				"Should translate an optional fixed-size uint8 array only when it is set",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@pb output "core/pkg/service/types/pb"

					Hash uint8[32]

					Digest struct {
						hash Hash?
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"if (this->hash.has_value()) "+
								"pb.set_hash(this->hash->data(), this->hash->size());",
							"if (pb.has_hash()) std::copy(pb.hash().begin(), "+
								"pb.hash().end(), cpp.hash.emplace().begin());",
						).
						ToNotContain("this->hash.data()", "cpp.hash.begin()")
				},
			)
		})

		Context("C++ field name", func() {
			DescribeTable(
				"Should read the C++ member of a field that C++ renames",
				func(field string, expected ...string) {
					source := `
						@cpp output "client/cpp/types"
						@pb output "core/pkg/service/types/pb"

						Hash uint8[32]

						Thing struct {
							` + field + `
						}
					`
					resp := MustGenerate(source, "types", loader, pbPlugin)
					ExpectContent(resp, "proto.gen.h").ToContain(expected...)
				},
				Entry(
					"a map named with a keyword",
					"default map<string, string>",
					"for (const auto& [k, v] : this->default_) "+
						"(*pb.mutable_default_())[k] = v",
					"for (const auto& [k, v] : pb.default_()) cpp.default_[k] = v;",
				),
				Entry(
					"a map with a C++ name",
					`labels map<string, string> { @cpp name "tags" }`,
					"for (const auto& [k, v] : this->tags) "+
						"(*pb.mutable_labels())[k] = v",
					"for (const auto& [k, v] : pb.labels()) cpp.tags[k] = v;",
				),
				Entry(
					"a fixed-size byte array named with a keyword",
					"register Hash",
					"pb.set_register_(this->register_.data(), this->register_.size())",
					"std::copy(pb.register_().begin(), pb.register_().end(), "+
						"cpp.register_.begin());",
				),
			)
		})

		Context("proto include resolution", func() {
			It(
				"Should add the proto header from the @go output path (+ /pb + namespace.pb.h)",
				func() {
					source := `
					@cpp output "client/cpp/status"
					@go output "core/status"
					@pb

					Status struct {
						key string
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// deriveProtoInclude builds "<pbPath>/<namespace>.pb.h".
							`#include "core/status/pb/status.pb.h"`,
						)
				},
			)

			It("Should add the proto header to a file that holds only enums", func() {
				source := `
					@cpp output "client/cpp/status"
					@go output "core/status"
					@pb

					Variant enum {
						success = "success"
						error = "error"
					}
				`
				resp := MustGenerate(source, "status", loader, pbPlugin)

				ExpectContent(resp, "proto.gen.h").ToContain(
					`#include "core/status/pb/status.pb.h"`,
					"variant_to_pb",
				)
			})
		})

		Context("array wrapper with explicit @pb name", func() {
			It(
				"Should emit a proto-wrapped array translator for primitive elements",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@go output "core/types"
					@pb

					Channels uint32[] {
						@pb name "Channels"
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Primitive-element wrappers add each item directly to the
							// wrapper's "values" repeated field.
							"pb.add_values(item)",
							"cpp.push_back(item)",
						)
				},
			)

			It(
				"Should emit a proto-wrapped array translator for struct elements with error handling",
				func() {
					source := `
					@cpp output "client/cpp/types"
					@go output "core/types"
					@pb

					Item struct {
						key string
					}

					Items Item[] {
						@pb name "Items"
					}
				`
					resp := MustGenerate(source, "types", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Struct-element wrapper delegates to to_proto/from_proto
							// per-element, propagating errors out of the wrapper.
							"auto [v, err] = item.to_proto()",
							"x::pb::from_proto_repeated<Item>",
						)
				},
			)
		})

		Context("generic struct type parameter field", func() {
			It(
				"Should emit JSON-bridge conversion for unconstrained type-param field",
				func() {
					source := `
					@cpp output "x/cpp/status"
					@pb output "x/go/status/pb"

					Status struct<Details> {
						key     string
						details Details
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Forward, json branch: null leaves the field unset.
							"if (!this->details.is_null())",
							"auto [v, err] = x::json::to_any(this->details)",
							// Forward, other branch: a monostate emits nothing, and a
							// null to_json() leaves the field unset.
							"if constexpr (!std::is_same_v<Details, std::monostate>)",
							"if (const auto j = this->details.to_json(); !j.is_null())",
							"auto [v, err] = x::json::to_any(j)",
							"*pb.mutable_details() = v;",
							// Backward: x::json::from_any with Parser::parse fallback.
							"auto [v, err] = x::json::from_any(pb.details())",
							"cpp.details = v;",
							"Details::parse(x::json::Parser(v))",
						).
						ToNotContain(
							// A monostate never packs a null Value.
							"x::json::json(nullptr)",
							// The conversion error must never be dropped.
							"*pb.mutable_details() = x::json::to_any(this->details)",
						)
				},
			)

			It(
				"Should emit optional-guarded JSON-bridge conversion for optional type-param field",
				func() {
					source := `
					@cpp output "x/cpp/status"
					@pb output "x/go/status/pb"

					Status struct<Details> {
						key     string
						details Details?
					}
				`
					resp := MustGenerate(source, "status", loader, pbPlugin)

					ExpectContent(resp, "proto.gen.h").
						ToContain(
							// Forward, json branch: an absent or null value leaves the
							// field unset.
							"if (this->details.has_value() && !this->details->is_null())",
							"auto [v, err] = x::json::to_any(*this->details)",
							// Forward, other branch: same guards behind the constexpr.
							"if (this->details.has_value())",
							"if (const auto j = this->details->to_json(); !j.is_null())",
							"auto [v, err] = x::json::to_any(j)",
							"*pb.mutable_details() = v;",
							"if (pb.has_details())",
							"auto [v, err] = x::json::from_any(pb.details())",
						).
						ToNotContain(
							// The conversion error must never be dropped.
							"*pb.mutable_details() = x::json::to_any(*this->details)",
						)
				},
			)

			It(
				"Should declare each type parameter of a translator as a typename",
				func() {
					source := `
					@cpp output "x/cpp/pair"
					@pb output "x/go/pair/pb"

					Pair struct<A, B> {
						first  A
						second B
					}
				`
					resp := MustGenerate(source, "pair", loader, pbPlugin)
					ExpectContent(resp, "proto.gen.h").
						ToContain(
							"template <typename A, typename B>\n"+
								"inline std::pair<pb::Pair, x::errors::Error> "+
								"Pair<A, B>::to_proto() const {",
							"template <typename A, typename B>\n"+
								"inline std::pair<Pair<A, B>, x::errors::Error> "+
								"Pair<A, B>::from_proto(",
						).
						ToNotContain("template <typename A, B>")
				},
			)
		})

		Context("generic struct instance field", func() {
			It("Should convert the parent fields of a generic struct", func() {
				resp := MustGenerate(`
					@cpp output "x/cpp/status"
					@pb output "x/go/status/pb"

					Base struct {
						name string
					}

					Gen struct<T> extends Base {
						item T
					}
				`, "status", loader, pbPlugin)
				ExpectContent(resp, "proto.gen.h").ToContain(
					"pb::Gen pb;\n    pb.set_name(this->name);",
					"Gen<T> cpp;\n    cpp.name = pb.name();",
				)
			})
			DescribeTable(
				"Should convert a use through its own message unless an Any holds it",
				func(arg, expected string) {
					resp := MustGenerate(`
					@cpp output "x/cpp/status"
					@pb output "x/go/status/pb"

					Valve struct {
						open bool
					}

					Box struct<T> {
						item T
					}

					Panel struct {
						box Box<`+arg+`>
					}
				`, "status", loader, pbPlugin)
					ExpectContent(resp, "proto.gen.h").ToContain(
						"auto [v, err] = " + expected + "(pb.box());",
					)
				},
				Entry("a primitive", "string", "string_box_from_proto"),
				Entry("a map", "map<string, Valve>", "string_valve_map_box_from_proto"),
				Entry("a struct", "Valve", "Box<Valve>::from_proto"),
			)
		})
	})
})

var _ = Describe("C++ PB Plugin unions", func() {
	var (
		loader   *MockFileLoader
		pbPlugin *pb.Plugin
	)
	const source = `
	@cpp output "arc/cpp/ir"
	@go output "arc/go/ir"
	@pb

	Target union on type {
		exit {}
		step { key string }
		scope { key string }
	}

	Transition struct {
		name string
		target Target
	}
	`

	BeforeEach(func() {
		loader = NewMockFileLoader()
		pbPlugin = pb.New(pb.DefaultOptions())
	})

	It(
		"Should convert a union field through the union's free functions",
		func() {
			resp := MustGenerate(source, "ir", loader, pbPlugin)
			ExpectContent(resp, "proto.gen.h").
				ToContain(
					"auto [v, err] = ::arc::ir::to_proto(this->target);",
					"*pb.mutable_target() = v;",
					"auto [v, err] = ::arc::ir::target_from_proto(pb.target());",
					"cpp.target = v;",
				)
		},
	)

	It(
		"Should translate each variant against its payload message",
		func() {
			resp := MustGenerate(source, "ir", loader, pbPlugin)
			ExpectContent(resp, "proto.gen.h").
				ToContain(
					"ExitTarget::to_proto() const {",
					"::arc::ir::pb::TargetExitPayload pb;",
					"StepTarget::from_proto(",
					"const ::arc::ir::pb::TargetStepPayload& pb",
					"cpp.key = pb.key();",
				).
				ToNotContain(
					// The discriminator lives in the oneof case, not the payload.
					"pb.set_type(",
				)
		},
	)

	It(
		"Should dispatch between the std::variant and the oneof",
		func() {
			resp := MustGenerate(source, "ir", loader, pbPlugin)
			ExpectContent(resp, "proto.gen.h").
				ToContain(
					"inline std::pair<::arc::ir::pb::Target, x::errors::Error> "+
						"to_proto(const Target& value) {",
					"if constexpr (std::is_same_v<V, ExitTarget>) *pb.mutable_exit() = inner;",
					"inline std::pair<Target, x::errors::Error> "+
						"target_from_proto(const ::arc::ir::pb::Target& pb) {",
					"switch (pb.variant_case()) {",
					"case ::arc::ir::pb::Target::kScope: {",
					"auto [v, err] = ScopeTarget::from_proto(pb.scope());",
					`x::errors::Error(x::errors::DECODE, "Target: no variant set")`,
				)
		},
	)

	It(
		"Should convert the union's bases on the wrapper and union array elements",
		func() {
			source := `
			@cpp output "arc/cpp/ir"
			@go output "arc/go/ir"
			@pb

			Base struct { id string }

			Field union on type extends Base {
				fixed { value string }
			}

			Holder struct {
				fields Field[]
				spare Field?
			}
			`
			resp := MustGenerate(source, "ir", loader, pbPlugin)
			ExpectContent(resp, "proto.gen.h").
				ToContain(
					"auto [base, base_err] = static_cast<const Base&>(v).to_proto();",
					"*pb.mutable_base() = base;",
					"auto [base, base_err] = Base::from_proto(pb.base());",
					"static_cast<Base&>(v) = base;",
					"for (const auto& item : this->fields) {",
					"auto [v, err] = ::arc::ir::to_proto(item);",
					"*pb.add_fields() = v;",
					"for (const auto& item : pb.fields()) {",
					"auto [v, err] = ::arc::ir::field_from_proto(item);",
					"cpp.fields.push_back(v);",
					"if (this->spare.has_value()) {",
					"if (pb.has_spare()) {",
				)
		},
	)

	It(
		"Should translate a variant against its payload's own proto package",
		func() {
			loader.Add("schemas/hw", `
			@cpp output "client/cpp/hw"
			@go output "core/pkg/service/hw"
			@pb

			Valve struct { open bool }
			`)
			source := `
			import "schemas/hw"

			@cpp output "arc/cpp/ir"
			@go output "arc/go/ir"
			@pb

			Node union on variant {
				valve hw.Valve
			}
			`
			resp := MustGenerate(source, "ir", loader, pbPlugin)
			ExpectContent(resp, "ir/proto.gen.h").ToContain(
				"inline std::pair<::service::hw::pb::Valve, x::errors::Error> "+
					"ValveNode::to_proto() const {",
				"::service::hw::pb::Valve pb;",
				`#include "core/pkg/service/hw/pb/hw.pb.h"`,
			)
		},
	)
})

var _ = ShouldNotLeakGoroutinesPerSpec()

// handTimeRange is a hand-written struct that declares its header.
const handTimeRange = `
TimeRange struct {
	start uint64
	end   uint64

	@cpp hand
	@cpp include "x/cpp/telem/telem.h"
}
`

// handCode is an int enum that declares its header.
const handCode = `
Code enum {
	unknown = 0
	one = 1

	@cpp include "x/cpp/telem/telem.h"
}
`

// handBound is a hand-written union that declares its header.
const handBound = `
Bound union on kind {
	open {}
	closed { at uint64 }

	@cpp hand
	@cpp include "x/cpp/telem/telem.h"
}
`
