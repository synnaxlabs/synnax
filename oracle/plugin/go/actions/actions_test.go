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
	"github.com/synnaxlabs/oracle/plugin/go/actions"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestGoActions(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin Go Actions Suite", SuiteConfig())
}

var _ = Describe("Go Actions Plugin", func() {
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
		"go/actions",
		[]string{"go"},
		[]string{"go/types"},
	)

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, p)
	}, GoldenCases("testdata"))

	Describe("Generate", func() {
		Context("structs without actions", func() {
			It("Should emit no files", func() {
				source := `
					@go output "core/pkg/service/user"

					User struct {
						key  uuid
						name string
					}
				`
				resp := MustGenerate(source, "user", loader, p)
				Expect(resp.Files).To(BeEmpty())
			})
		})

		Context("types that Go omits", func() {
			It("Should emit no actions for the omitted type", func() {
				source := `
					@go output "core/pkg/service/counter"

					Counter struct {
						key uuid

						action Reset {}

						@go omit
					}

					Gauge struct {
						key uuid
					}
				`
				resp := MustGenerate(source, "counter", loader, p)
				Expect(resp.Files).To(BeEmpty())
			})
		})

		Context("two types with actions in one output", func() {
			It("Should return an error", func() {
				source := `
					@go output "core/pkg/service/counter"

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
					"core/pkg/service/counter: only one type with actions is allowed per " +
						"output, found counter.Counter and counter.Gauge",
				)))
			})
		})

		Context("structs with actions", func() {
			It(
				"Should declare the payload of an action alias over its struct",
				func() {
					loader.Add("schemas/patch", `
						@go output "x/go/patch"

						Set struct {
							path string[]

							@doc value "replaces the value at a path."
						}
					`)
					source := `
					import "schemas/patch"

					@go output "core/pkg/service/counter"

					Counter struct {
						key uuid

						action Set = patch.Set

						action Reset {
							@doc value "resets the counter."
						}
					}
				`
					resp := MustGenerate(source, "counter", loader, p)
					ExpectContent(resp, "actions.gen.go").
						ToContain(
							"// SetPayload replaces the value at a path.\n"+
								"type SetPayload patch.Set\n",
							"// ResetPayload resets the counter.\n"+
								"type ResetPayload struct {\n",
							"Set *SetPayload",
							"state, err = a.Set.Handle(state)",
							"func NewSetAction(p SetPayload) Action {",
						).
						ToNotContain("type SetPayload struct")
				},
			)

			It(
				"Should write the own doc of an action alias",
				func() {
					loader.Add("schemas/patch", `
						@go output "x/go/patch"

						Set struct {
							path string[]

							@doc value "replaces the value at a path."
						}
					`)
					source := `
					import "schemas/patch"

					@go output "core/pkg/service/counter"

					Counter struct {
						key uuid

						action Set = patch.Set {
							@doc value "replaces a value in the counter."
						}
					}
				`
					resp := MustGenerate(source, "counter", loader, p)
					ExpectContent(resp, "actions.gen.go").
						ToContain(
							"// SetPayload replaces a value in the counter.\n" +
								"type SetPayload patch.Set\n",
						).
						ToNotContain("// SetPayload replaces the value at a path.\n")
				},
			)
		})
	})
})

var _ = ShouldNotLeakGoroutinesPerSpec()
