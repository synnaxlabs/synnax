// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/pb/types"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestPBTypes(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin PB Types Suite", SuiteConfig())
}

// pbDomains creates domains that enable pb generation with the given go output path.
// The pb plugin derives its output from @go output + "/pb".
func pbDomains(goOutputPath string) map[string]resolution.Domain {
	return map[string]resolution.Domain{
		"pb": {Name: "pb"}, // Just having @pb is enough to enable
		"go": {
			Name: "go",
			Expressions: []resolution.Expression{
				{
					Name:   "output",
					Values: []resolution.ExpressionValue{{StringValue: goOutputPath}},
				},
			},
		},
	}
}

var _ = Describe("Plugin", func() {
	var (
		loader *MockFileLoader
		p      *types.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = types.New(types.DefaultOptions())
	})

	Describe("Name", func() {
		It("Should return pb/types", func() {
			Expect(p.Name()).To(Equal("pb/types"))
		})
	})

	Describe("Domains", func() {
		It("Should return pb domain", func() {
			Expect(p.Domains()).To(Equal([]string{"pb"}))
		})
	})

	Describe("Requires", func() {
		It("Should return nil", func() {
			Expect(p.Requires()).To(BeNil())
		})
	})

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, p)
	}, GoldenCases("testdata"))

	Describe("Generate", func() {
		It("Should generate the recursive Where of a filter", func() {
			AddFilterSchema(loader)
			resp := MustGenerate(ThingFilter, "thing", loader, p)
			ExpectContent(resp, "thing/pb/thing.proto").ToContain(
				"message WhereList {\n  repeated Where values = 1;",
				"WhereList and = 1;",
				"WhereList or = 2;",
				"optional Where not = 3;",
			)
		})

		It("Should fail on a list map value", func() {
			req := MustGenerateRequest(`
				@go output "core/pkg/service/thing"
				@pb

				Thing struct {
					lines map<string, uint8[]>
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"protobuf map keys and values cannot be lists",
			)))
		})

		It("Should fail on a type-parameter map value whose default is a list", func() {
			req := MustGenerateRequest(`
				@go output "core/pkg/service/thing"
				@pb

				Lines struct {
					a string
				}

				Box struct<T extends Lines = uint8[]> {
					m map<string, T>
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"protobuf map keys and values cannot be lists",
			)))
		})

		It("Should fail when two generic uses share a message name", func() {
			for _, ns := range []string{"first", "second"} {
				loader.Add("schemas/"+ns, `
					@go output "core/pkg/service/`+ns+`"
					@pb

					Box struct<T> {
						value T
					}
				`)
			}
			req := MustGenerateRequest(`
				import "schemas/first"
				import "schemas/second"

				@go output "core/pkg/service/thing"
				@pb

				Thing struct {
					a first.Box<string>
					b second.Box<string>
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"generic uses first.Box<string> and second.Box<string> share the " +
					"protobuf message name StringBox",
			)))
		})

		Context("pinned numbers", func() {
			It("Should fail when a pinned number matches a counted one", func() {
				req := MustGenerateRequest(`
					@go output "core/pkg/service/auth"
					@pb

					Session struct {
						key     string
						subject string { @pb number 1 }
					}
				`, "test", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					`fields "key" and "subject" share protobuf number 1`,
				)))
			})

			DescribeTable("Should fail @pb reserved on an enum with its own numbers",
				func(enum string) {
					req := MustGenerateRequest(`
					@go output "core/pkg/service/status"
					@pb

					`+enum+`

					Status struct {
						variant Variant
					}
				`, "test", loader)
					Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
						"@pb reserved on an enum needs @pb legacy_numbers and string " +
							"members",
					)))
				},
				Entry("an enum with no legacy numbers", `Variant enum {
						success = "success"
						@pb reserved 2
					}`),
				Entry("an int enum", `Variant enum {
						success = 0
						@pb legacy_numbers
						@pb reserved 2
					}`),
			)

			It("Should fail a legacy string enum that removes an unreserved member",
				func() {
					req := MustGenerateRequest(`
					@go output "core/pkg/service/status"
					@pb

					Variant enum {
						success = "success"
						@pb legacy_numbers
						@removed error "v1_drop_error_statuses"
					}

					Status struct {
						variant Variant
					}
				`, "test", loader)
					Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
						"removes 1 members but reserves 0 protobuf numbers",
					)))
				},
			)

			It("Should fail when a field takes a reserved number", func() {
				req := MustGenerateRequest(`
					@go output "core/pkg/service/auth"
					@pb

					Session struct {
						key     string
						subject string
						@pb reserved 2
					}
				`, "test", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					`field "subject": protobuf number 2 is reserved`,
				)))
			})

			DescribeTable("Should fail on a repeated @pb reserved",
				func(source string) {
					_, diag := Analyze(source, "test", loader)
					Expect(diag.String()).To(ContainSubstring(
						"repeated @pb reserved: list every number on one line",
					))
				},
				Entry("on a struct", `
					@go output "core/pkg/service/auth"
					@pb

					Session struct {
						key string
						@pb reserved 2
						@pb reserved 3
					}
				`),
				Entry("on an inline union variant", `
					@go output "core/pkg/service/arc"
					@pb

					Arc union on type {
						automation {
							program string
							@pb reserved 2
							@pb reserved 3
						}
					}
				`),
			)

			It("Should fail on a number that is not a positive integer", func() {
				req := MustGenerateRequest(`
					@go output "core/pkg/service/auth"
					@pb

					Session struct {
						key string { @pb number 0 }
					}
				`, "test", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"@pb number takes positive integers",
				)))
			})
		})

		It(
			"Should generate enum with prefixed values per protobuf style guide",
			func() {
				table := resolution.NewTable()
				Expect(table.Add(resolution.Type{
					Name:          "Role",
					Namespace:     "user",
					QualifiedName: "user.Role",
					Form: resolution.EnumForm{
						Values: []resolution.EnumValue{
							{Name: "admin"},
							{Name: "user"},
						},
					},
					Domains: map[string]resolution.Domain{},
				})).To(Succeed())
				Expect(table.Add(resolution.Type{
					Name:          "User",
					Namespace:     "user",
					QualifiedName: "user.User",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{Name: "role", Type: resolution.TypeRef{Name: "user.Role"}},
						},
					},
					Domains: pbDomains("core/pkg/api/grpc/v1"),
				})).To(Succeed())

				req := &plugin.Request{
					Resolutions: table,
					RepoRoot:    "/tmp/test",
				}

				resp := MustSucceed(p.Generate(req))
				Expect(resp.Files).To(HaveLen(1))

				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring("enum Role"))
				Expect(content).To(ContainSubstring("ROLE_UNSPECIFIED = 0;"))
				Expect(content).To(ContainSubstring("ROLE_ADMIN = 1;"))
				Expect(content).To(ContainSubstring("ROLE_USER = 2;"))
			},
		)

		Context("@omit directive", func() {
			It(
				"Should not emit a proto file for an output path whose types are all omitted",
				func() {
					source := `
					@go output "core/pkg/service/task"
					@pb

					Command struct {
						key string
					}

					BaseConfig struct {
						auto_start bool
						@go output "core/pkg/service/task/common"
						@pb omit
					}
				`
					resp := MustGenerate(source, "task", loader, p)
					Expect(resp.Files).To(HaveLen(1))
					Expect(
						resp.Files[0].Path,
					).To(ContainSubstring("core/pkg/service/task/pb"))
				},
			)
		})

		Context("type parameters", func() {
			It(
				"Should resolve type params without default to google.protobuf.Any",
				func() {
					table := resolution.NewTable()
					Expect(table.Add(resolution.Type{
						Name:          "Container",
						Namespace:     "test",
						QualifiedName: "test.Container",
						Form: resolution.StructForm{
							TypeParams: []resolution.TypeParam{{Name: "T"}},
							Fields: []resolution.Field{
								{
									Name: "value",
									Type: resolution.TypeRef{
										TypeParam: &resolution.TypeParam{Name: "T"},
									},
								},
							},
						},
						Domains: pbDomains("core/pkg/api/grpc/v1"),
					})).To(Succeed())

					req := &plugin.Request{Resolutions: table, RepoRoot: "/tmp/test"}
					resp := MustSucceed(p.Generate(req))
					content := string(resp.Files[0].Content)
					Expect(
						content,
					).To(ContainSubstring(`import "google/protobuf/any.proto";`))
					Expect(
						content,
					).To(ContainSubstring("google.protobuf.Any value = 1;"))
				},
			)
		})

		Context("nested arrays", func() {
			It(
				"Should give nested arrays of different elements their own wrappers",
				func() {
					nested := func(elem string) resolution.TypeRef {
						return resolution.TypeRef{
							Name: "Array",
							TypeArgs: []resolution.TypeRef{{
								Name:     "Array",
								TypeArgs: []resolution.TypeRef{{Name: elem}},
							}},
						}
					}
					table := resolution.NewTable()
					Expect(table.Add(resolution.Type{
						Name:          "Grid",
						Namespace:     "math",
						QualifiedName: "math.Grid",
						Form: resolution.StructForm{
							Fields: []resolution.Field{
								{Name: "values", Type: nested("float64")},
								{Name: "labels", Type: nested("string")},
							},
						},
						Domains: pbDomains("core/pkg/api/grpc/v1"),
					})).To(Succeed())
					req := &plugin.Request{Resolutions: table, RepoRoot: "/tmp/test"}
					resp := MustSucceed(p.Generate(req))
					content := string(resp.Files[0].Content)
					Expect(content).To(ContainSubstring(
						"message Float64ArrayWrapper {\n  repeated double values = 1;\n}",
					))
					Expect(content).To(ContainSubstring(
						"message StringArrayWrapper {\n  repeated string values = 1;\n}",
					))
					Expect(content).To(ContainSubstring(
						"repeated Float64ArrayWrapper values = 1;",
					))
					Expect(content).To(ContainSubstring(
						"repeated StringArrayWrapper labels = 2;",
					))
				},
			)
		})

		Context("enum-only @pb schema", func() {
			It(
				"Should emit a proto file with the enum and no messages",
				func() {
					loader.Add("schemas/text", `
					@go output "x/go/text"
					@pb

					Level enum {
						h1    = "h1"
						h2    = "h2"
						small = "small"
					}
				`)
					resp := MustGenerateMulti(loader, p)
					Expect(resp.Files).To(HaveLen(1))
					Expect(resp.Files[0].Path).To(Equal("x/go/text/pb/text.proto"))
					content := string(resp.Files[0].Content)
					Expect(content).To(ContainSubstring("enum Level"))
					Expect(content).To(ContainSubstring("LEVEL_H_1"))
					Expect(content).To(ContainSubstring("LEVEL_SMALL"))
					Expect(content).ToNot(ContainSubstring("message "))
				},
			)
		})

		Context("schemas with the same filename", func() {
			It("Should import the enum of a schema with the same filename", func() {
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
				resp := MustGenerateMulti(loader, p)
				ExpectContent(resp, "core/pkg/service/color/pb/color.proto").
					ToContain(
						`import "x/go/color/pb/color.proto";`,
						".x.color.pb.Kind kind = 1;",
					).
					ToNotContain("enum Kind")
			})
		})
	})
})

var _ = Describe("Protobuf Union Generation", func() {
	var (
		loader *MockFileLoader
		p      *types.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = types.New(types.DefaultOptions())
	})

	It(
		"Should error when a variant omits a field from a shared base",
		func() {
			source := `
			@go output "core/pkg/hw/ni"
			@pb

			BaseAIChan struct { port int32 }

			AIChannel union on type extends BaseAIChan {
				ai_temp_builtin {
					-port
				}
			}
		`
			req := MustGenerateRequest(source, "ni", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				`union "AIChannel" variant "ai_temp_builtin" omits inherited field(s) [port], which protobuf cannot express`,
			)))
		},
	)

	It(
		"Should error when a variant names an alias of a struct that omits a field",
		func() {
			source := `
			@go output "core/pkg/hw/ni"
			@pb

			BaseAIChan struct { port int32 }
			Temp struct extends BaseAIChan {
				-port
			}
			Builtin = Temp

			AIChannel union on type {
				temp Builtin
			}
		`
			req := MustGenerateRequest(source, "ni", loader)
			Expect(p.Generate(req)).Error().To(MatchError(
				`failed to generate core/pkg/hw/ni/pb: union "AIChannel" ` +
					`variant "temp" omits inherited field(s) [port], which ` +
					`protobuf cannot express; drop @pb or the omission`,
			))
		},
	)
})

var _ = ShouldNotLeakGoroutinesPerSpec()
