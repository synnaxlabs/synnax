// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package actions_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/cpp/actions"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestCppActions(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin C++ Actions Suite", SuiteConfig())
}

var _ = Describe("C++ Actions Plugin", func() {
	var (
		loader *MockFileLoader
		p      *actions.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = actions.New(actions.DefaultOptions())
	})

	DescribePlugin(
		actions.New(actions.DefaultOptions()),
		"cpp/actions",
		[]string{"cpp"},
		[]string{"cpp/json"},
	)

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, p)
	}, GoldenCases("testdata"))

	Describe("Generate", func() {
		DescribeTable("Should not emit an actions.gen.h file",
			func(source string) {
				resp := MustGenerate(source, "counter", loader, p)
				Expect(resp.Files).To(BeEmpty())
			},
			Entry("for a struct without actions", `
				@cpp output "client/cpp/counter"

				Counter struct {
					key uuid
				}
			`),
			Entry("for a hand-written struct", `
				@cpp output "client/cpp/counter"

				Counter struct {
					key uuid

					action Reset {}

					@cpp hand
				}
			`),
			Entry("for a struct that C++ omits", `
				@cpp output "client/cpp/counter"
				@go output "core/pkg/service/counter"

				Tally struct {
					count int32
				}

				Counter struct {
					key uuid

					action Reset {}

					@cpp omit
				}
			`),
			Entry("for a struct with no C++ output", `
				@go output "core/pkg/service/counter"

				Counter struct {
					key uuid

					action Reset {}
				}
			`),
		)

		Context("two types with actions in one output", func() {
			It("Should return an error", func() {
				source := `
					@cpp output "client/cpp/counter"

					Counter struct {
						key uuid

						action Reset {}
					}

					Gauge struct {
						key uuid

						action Clear {}
					}
				`
				req := MustGenerateRequest(source, "counter", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"client/cpp/counter: only one type with actions is allowed per " +
						"output, found counter.Counter and counter.Gauge",
				)))
			})
		})

		It("Should flatten fields from an extended struct into the payload", func() {
			loader.Add("schemas/patch", `
				@cpp output "x/cpp/patch"

				Guard struct {
					value string
				}

				Set struct {
					path   string[]
					value  any
					guards Guard[] = []
				}
			`)
			resp := MustGenerate(`
				import "schemas/patch"

				@cpp output "client/cpp/counter"

				Counter struct {
					key uuid

					action Set extends patch.Set {}
				}
			`, "counter", loader, p)
			ExpectContent(resp, "actions.gen.h").ToContain(
				`#include "x/cpp/patch/json.gen.h"`,
				"std::vector<std::string> path;",
				"x::json::json value;",
				"std::vector<::x::patch::Guard> guards = {};",
				`j["guards"] = x::json::to_array(this->guards);`,
				"inline Action set(SetPayload payload) {",
			)
		})

		It("Should alias the struct of an action alias", func() {
			loader.Add("schemas/patch", `
				@cpp output "x/cpp/patch"

				Set struct {
					path string[]

					@doc value "replaces the value at a path."
				}
			`)
			resp := MustGenerate(`
				import "schemas/patch"

				@cpp output "client/cpp/counter"

				Counter struct {
					key uuid

					action Set = patch.Set
				}
			`, "counter", loader, p)
			ExpectContent(resp, "actions.gen.h").ToNotContain(
				"struct SetPayload",
				"SetPayload::parse(x::json::Parser parser) {",
			).ToContain(
				`#include "x/cpp/patch/json.gen.h"`,
				"/// @brief SetPayload replaces the value at a path.\n"+
					"using SetPayload = ::x::patch::Set;",
				"using Action = std::variant<SetPayload>;",
				`if (type == "set") return SetPayload::parse(parser.child("set"));`,
				`if constexpr (std::is_same_v<Payload, SetPayload>) type = "set";`,
				"inline Action set(SetPayload payload) {",
			)
		})

		It("Should write the own doc of an action alias", func() {
			loader.Add("schemas/patch", `
				@cpp output "x/cpp/patch"

				Set struct {
					path string[]

					@doc value "replaces the value at a path."
				}
			`)
			resp := MustGenerate(`
				import "schemas/patch"

				@cpp output "client/cpp/counter"

				Counter struct {
					key uuid

					action Set = patch.Set {
						@doc value "replaces the value at a path in the counter."
					}
				}
			`, "counter", loader, p)
			ExpectContent(resp, "actions.gen.h").ToContain(
				"/// @brief SetPayload replaces the value at a path in the counter.\n" +
					"using SetPayload = ::x::patch::Set;",
			).ToNotContain("/// @brief SetPayload replaces the value at a path.\n")
		})
	})
})

var _ = ShouldNotLeakGoroutinesPerSpec()
