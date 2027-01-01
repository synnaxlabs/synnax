// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package patch_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/go/patch"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	"github.com/synnaxlabs/oracle/versions"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

const patchSchema = `
@go output "x/go/patch"

Set struct {
	path string[]
}
`

var _ = Describe("Go Patch Plugin", func() {
	var (
		loader *MockFileLoader
		p      *patch.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		loader.Add("schemas/x/patch", patchSchema)
		loader.Add("schemas/shade", `
			@go output "x/go/shade"

			Shade struct {
				r      uint8
				a      float64
				secret string {
					@go wire omit
				}
			}
		`)
		p = patch.New(patch.DefaultOptions())
	})

	DescribePlugin(
		patch.New(patch.DefaultOptions()),
		"go/patch",
		[]string{"go"},
		[]string{"go/types"},
	)

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, p)
	}, GoldenCases("testdata"))

	Describe("Generate", func() {
		const document = `
			import "schemas/x/patch"
			import "schemas/shade"

			@go output "core/pkg/service/doc"

			Key = uuid

			Window struct {
				start int64
				end   int64
			}

			Doc struct {
				key    Key {
					@key
				}
				name   string {
					@patch
				}
				window Window {
					@patch
				}
				shade  shade.Shade? {
					@patch
				}
				parent Key? {
					@patch
				}
				labels string[]

				action Set extends patch.Set {}
			}
		`

		It(
			"Should not generate for a struct without path actions",
			func() {
				resp := MustGenerate(`
				@go output "core/pkg/service/doc"

				New struct {
					name string {
						@patch
					}
				}
			`, "doc", loader, p)
				Expect(resp.Files).To(BeEmpty())
			},
		)

		It(
			"Should delete the patch file of a package with no Patch methods",
			func() {
				resp := MustGenerate(`
				@go output "core/pkg/service/doc"

				Doc struct {
					name string
				}
			`, "doc", loader, p)
				Expect(resp.Files).To(BeEmpty())
				Expect(
					resp.Deletions,
				).To(ContainElement("core/pkg/service/doc/patch.gen.go"))
			},
		)

		DescribeTable("Should reject a field that path actions cannot edit",
			func(field, msg string) {
				req := MustGenerateRequest(`
					import "schemas/x/patch"

					@go output "core/pkg/service/doc"

					Doc struct {
						`+field+`

						action Set extends patch.Set {}
					}
				`, "doc", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(msg)))
			},
			Entry(
				"an optional list",
				"tags string[]? {\n@patch\n}",
				"doc.Doc.tags: path actions do not support an optional list or map",
			),
			Entry(
				"a field without a JSON form",
				"secret string {\n@patch\n@go wire omit\n}",
				"doc.Doc.secret: a field without a JSON form cannot be @patch",
			),
		)

		It(
			"Should reject a struct with @patch fields outside a list",
			func() {
				req := MustGenerateRequest(`
				import "schemas/x/patch"

				@go output "core/pkg/service/doc"

				Item struct {
					name string {
						@patch
					}
				}

				Doc struct {
					item Item {
						@patch
					}

					action Set extends patch.Set {}
				}
			`, "doc", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"doc.Doc.item: a struct with @patch fields must be a list entry",
				)))
			},
		)

		It(
			"Should reject a document that another document reaches",
			func() {
				req := MustGenerateRequest(`
				import "schemas/x/patch"

				@go output "core/pkg/service/doc"

				Inner struct {
					name string {
						@patch
					}

					action Set extends patch.Set {}
				}

				Outer struct {
					inner Inner {
						@patch
					}

					action Set extends patch.Set {}
				}
			`, "doc", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"doc.Inner is a document, so no other document can hold it",
				)))
			},
		)
	})

	Describe("Store documents", func() {
		const store = `
			@go output "core/pkg/service/cfg"

			Mode enum {
				fast = "fast"
				slow = "slow"
			}

			Rate float64

			Range struct {
				min float64
				max float64
			}

			Scale struct {
				scale float64
			}

			Base struct {
				key  string
				port string
			}

			Channel union on type extends Base {
				analog extends Range, Scale {
					port string = "AIN0"
					gain float64
				}
				digital {
					line int32
				}
			}

			Entry struct {
				key   string
				name  string
				modes Mode[]
			}

			Point struct {
				x float64
			}

			Config struct {
				key      uuid
				rate     Rate
				mode     Mode
				label    string?
				channels Channel[]
				entries  Entry[]
				points   Point[]
				payload  any
				fill     any?
				id       uuid
				tags     string[]
				ids      uuid[]
				modes    Mode[]
				counts   int32[]

				@patch
			}
		`

		DescribeTable("Should reject a struct with a type parameter without a default",
			func(typ string) {
				req := MustGenerateRequest(`
					import "schemas/x/patch"

					@go output "core/pkg/service/doc"

					Pair struct<T> {
						key   string
						value T
					}

					Doc struct {
						pair `+typ+` {
							@patch
						}

						action Set extends patch.Set {}
					}
				`, "doc", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"doc.Doc.pair: path actions do not support a generic struct",
				)))
			},
			Entry("as a field", "Pair<float64>"),
			Entry("as a list entry", "Pair<float64>[]"),
		)

		DescribeTable("Should reject a value that the hash cannot write",
			func(field, msg string) {
				req := MustGenerateRequest(`
					@go output "core/pkg/service/cfg"

					Config struct {
						`+field+`

						@patch
					}
				`, "cfg", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(msg)))
			},
			Entry(
				"a map",
				"tags map<string, string>",
				"content hashing does not support a map",
			),
		)
	})

	Describe("Version chains", func() {
		It(
			"Should generate each method in the version that declares its struct",
			func() {
				root := GinkgoT().TempDir()
				write := func(rel, content string) {
					GinkgoHelper()
					full := filepath.Join(root, rel)
					Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
					Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
				}
				write("schemas/x/patch.oracle", patchSchema)
				write("schemas/synnax/versions/doc/v0.oracle", `
Shade struct {
	r uint8
}

Doc struct {
	name string
	shade Shade
}
`)
				write("schemas/synnax/versions/doc/v1.oracle", `
Shade = v0.Shade

Doc struct {
	name string
	shade Shade
	note string
}
`)
				write("core/pkg/service/doc/versions/v0/patch.gen.go", "package v0\n")
				chains := MustSucceed(versions.Discover(root))
				resolver := versions.NewResolver(
					chains,
					analyzer.NewStandardFileLoader(root),
				)
				table := resolution.NewTable()
				diag := analyzer.AnalyzeSeeded(
					`
import "schemas/x/patch"

@go output "core/pkg/service/doc"

Shade struct {
	r uint8
}

Doc struct {
	name string {
		@patch
	}
	shade Shade {
		@patch
	}
	note string

	action Set extends patch.Set {}
}
`,
					"schemas/synnax/doc.oracle", "doc",
					analyzer.NewStandardFileLoader(root), table,
				)
				Expect(diag).To(HaveNoDiagnostics())
				resp := MustSucceed(p.Generate(&plugin.Request{
					Resolutions: table, RepoRoot: root, Versions: resolver,
				}))
				ExpectContent(resp, "core/pkg/service/doc/versions/v1/patch.gen.go").
					ToContain(
						"package v1",
						"func (d *Doc) Patch(c patch.Cursor) error {",
					).
					ToNotContain("Shade) Patch")
				ExpectContent(resp, "core/pkg/service/doc/versions/v0/patch.gen.go").
					ToContain(
						"package v0",
						"func (s *Shade) Patch(c patch.Cursor) error {",
					).
					ToNotContain("Doc) Patch")
				Expect(
					resp.Deletions,
				).To(ContainElement("core/pkg/service/doc/patch.gen.go"))
				Expect(resp.Deletions).ToNot(ContainElement(
					"core/pkg/service/doc/versions/v0/patch.gen.go",
				))
			},
		)

		It(
			"Should generate the methods of a struct that no version declares in the "+
				"package root",
			func() {
				root := GinkgoT().TempDir()
				write := func(rel, content string) {
					GinkgoHelper()
					full := filepath.Join(root, rel)
					Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
					Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
				}
				write("schemas/x/patch.oracle", patchSchema)
				write("schemas/synnax/versions/doc/v0.oracle", `
Doc struct {
	name string
}
`)
				chains := MustSucceed(versions.Discover(root))
				resolver := versions.NewResolver(
					chains,
					analyzer.NewStandardFileLoader(root),
				)
				table := resolution.NewTable()
				diag := analyzer.AnalyzeSeeded(
					`
import "schemas/x/patch"

@go output "core/pkg/service/doc"

Doc struct {
	name string {
		@patch
	}

	action Set extends patch.Set {}
}

Draft struct {
	title string {
		@patch
	}

	action Set extends patch.Set {}
}
`,
					"schemas/synnax/doc.oracle", "doc",
					analyzer.NewStandardFileLoader(root), table,
				)
				Expect(diag).To(HaveNoDiagnostics())
				resp := MustSucceed(p.Generate(&plugin.Request{
					Resolutions: table, RepoRoot: root, Versions: resolver,
				}))
				ExpectContent(resp, "core/pkg/service/doc/patch.gen.go").
					ToContain(
						"package doc",
						"func (d *Draft) Patch(c patch.Cursor) error {",
					).
					ToNotContain("Doc) Patch")
				ExpectContent(resp, "core/pkg/service/doc/versions/v0/patch.gen.go").
					ToContain("func (d *Doc) Patch(c patch.Cursor) error {").
					ToNotContain("Draft) Patch")
			},
		)

		It(
			"Should generate the methods of an ended chain's structs in the package root",
			func() {
				root := GinkgoT().TempDir()
				write := func(rel, content string) {
					GinkgoHelper()
					full := filepath.Join(root, rel)
					Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
					Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
				}
				write("schemas/x/patch.oracle", patchSchema)
				write("schemas/synnax/versions/doc/v0.oracle", `
Doc struct {
	name string
}
`)
				write("schemas/synnax/versions/doc/v1.oracle", "// gone\n")
				chains := MustSucceed(versions.Discover(root))
				resolver := versions.NewResolver(
					chains,
					analyzer.NewStandardFileLoader(root),
				)
				table := resolution.NewTable()
				diag := analyzer.AnalyzeSeeded(
					`
import "schemas/x/patch"

@go output "core/pkg/service/doc"

Doc struct {
	name string {
		@patch
	}

	action Set extends patch.Set {}
}
`,
					"schemas/synnax/doc.oracle", "doc",
					analyzer.NewStandardFileLoader(root), table,
				)
				Expect(diag).To(HaveNoDiagnostics())
				resp := MustSucceed(p.Generate(&plugin.Request{
					Resolutions: table, RepoRoot: root, Versions: resolver,
				}))
				ExpectContent(resp, "core/pkg/service/doc/patch.gen.go").ToContain(
					"package doc",
					"func (d *Doc) Patch(c patch.Cursor) error {",
				)
				for _, f := range resp.Files {
					Expect(
						f.Path,
					).ToNot(HavePrefix("core/pkg/service/doc/versions/v1/"))
				}
			},
		)
	})
})
