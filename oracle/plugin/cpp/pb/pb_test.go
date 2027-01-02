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

	DescribePlugin(
		pb.New(pb.DefaultOptions()),
		"cpp/pb",
		[]string{"cpp", "pb"},
		[]string{"cpp/types", "pb/types"},
	)

	Describe("DefaultOptions", func() {
		It("Should return options with default file pattern", func() {
			opts := pb.DefaultOptions()
			Expect(opts.FilenamePattern).To(Equal("proto.gen.h"))
		})
	})

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, pbPlugin)
	}, GoldenCases("testdata"))

	Describe("Generate", func() {
		It("Should generate no file for a schema of only array wrappers", func() {
			resp := MustGenerate(`
				@cpp output "arc/cpp/types"
				@pb output "x/go/types/pb"

				Channels uint32[]
			`, "types", loader, pbPlugin)
			Expect(resp.Files).To(BeEmpty())
		})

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

		Context("proto include resolution", func() {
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
							`#include "core/types/pb/types.pb.h"`,
							// Primitive-element wrappers add each item directly to the
							// wrapper's "values" repeated field.
							"pb.add_values(item)",
							"cpp.push_back(item)",
						)
				},
			)
		})

		Context("generic struct type parameter field", func() {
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
	})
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
