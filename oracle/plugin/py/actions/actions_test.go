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
	"github.com/synnaxlabs/oracle/plugin/py/actions"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func TestPyActions(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin Python Actions Suite", SuiteConfig())
}

var _ = Describe("Python Actions Plugin", func() {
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
		"py/actions",
		[]string{"py"},
		[]string{"py/types"},
	)

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, p)
	}, GoldenCases("testdata"))

	Describe("Generate", func() {
		DescribeTable("Should not emit an actions_gen.py file",
			func(source string) {
				resp := MustGenerate(source, "counter", loader, p)
				Expect(resp.Files).To(BeEmpty())
			},
			Entry("for a struct without actions", `
				@py output "client/py/synnax/counter"

				Counter struct {
					key uuid
				}
			`),
			Entry("for a hand-written struct", `
				@py output "client/py/synnax/counter"

				Counter struct {
					key uuid

					action Reset {}

					@py hand
				}
			`),
			Entry("for a struct with no Python output", `
				@go output "core/pkg/service/counter"

				Counter struct {
					key uuid

					action Reset {}
				}
			`),
		)

		It("Should reject two types with actions in one output", func() {
			source := `
				@py output "client/py/synnax/counter"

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
				"client/py/synnax/counter: only one type with actions is allowed " +
					"per output, found counter.Counter and counter.Gauge",
			)))
		})

		It("Should import a type of another namespace through its module", func() {
			loader.Add("schemas/patch", `
				@py output "x/py/x/patch"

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

				@py output "client/py/synnax/counter"

				Counter struct {
					key uuid

					action Set extends patch.Set {}
				}
			`, "counter", loader, p)
			ExpectContent(resp, "actions_gen.py").ToContain(
				"from x import patch",
				"path: list[str] = Field(default_factory=list)",
				"value: JsonValue\n",
				"guards: list[patch.Guard] = Field(default_factory=list)",
				"def set(payload: SetPayload) -> SetAction:",
			)
		})

		It("Should alias the model of an action alias", func() {
			loader.Add("schemas/patch", `
				@py output "x/py/x/patch"

				Set struct {
					path string[]

					@doc value "replaces the value at a path."
				}
			`)
			resp := MustGenerate(`
				import "schemas/patch"

				@py output "client/py/synnax/counter"

				Counter struct {
					key uuid

					action Set = patch.Set
				}
			`, "counter", loader, p)
			ExpectContent(resp, "actions_gen.py").ToContain(
				"from x import patch",
				"\n# Replaces the value at a path.\nSetPayload = patch.Set\n",
				"set: SetPayload",
				"def set(payload: SetPayload) -> SetAction:",
			).ToNotContain("class SetPayload")
		})

		It("Should write the own doc of an action alias", func() {
			loader.Add("schemas/patch", `
				@py output "x/py/x/patch"

				Set struct {
					path string[]

					@doc value "replaces the value at a path."
				}
			`)
			resp := MustGenerate(`
				import "schemas/patch"

				@py output "client/py/synnax/counter"

				Counter struct {
					key uuid

					action Set = patch.Set {
						@doc value "replaces the value at a path in the counter."
					}
				}
			`, "counter", loader, p)
			ExpectContent(resp, "actions_gen.py").ToContain(
				"\n# Replaces the value at a path in the counter.\n" +
					"SetPayload = patch.Set\n",
			).ToNotContain("# Replaces the value at a path.\n")
		})

		It("Should alias a module import that a payload field shadows", func() {
			loader.Add("schemas/color", `
				@py output "x/py/x/color"

				Color struct {
					hex string
				}
			`)
			resp := MustGenerate(`
				import "schemas/color"

				@py output "client/py/synnax/counter"

				Counter struct {
					key uuid

					action SetColor {
						color color.Color
					}
				}
			`, "counter", loader, p)
			ExpectContent(resp, "actions_gen.py").ToContain(
				"from x import color as color_",
				"color: color_.Color",
			)
		})

		It("Should fail when a generated name hides a type of the namespace", func() {
			req := MustGenerateRequest(`
				@py output "client/py/synnax/counter"

				SetPayload struct {
					value int32
				}

				Counter struct {
					key uuid

					action Create {
						payload SetPayload
					}

					action Set {}
				}
			`, "counter", loader)
			Expect(p.Generate(req)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("counter.SetPayload")),
			))
		})
	})
})

var _ = ShouldNotLeakGoroutinesPerSpec()
