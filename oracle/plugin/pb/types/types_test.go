// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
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

	Describe("Check", func() {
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

		It("Should emit a message for each generic use over a plain value", func() {
			AddFilterSchema(loader)
			resp := MustGenerate(ThingFilter, "thing", loader, p)
			ExpectContent(resp, "thing/pb/thing.proto").
				ToContain(
					"message UuidList {\n  repeated string values = 1;\n}",
					"message UuidSet {\n  optional string eq = 1;\n  UuidList in = 2;\n}",
					"optional UuidSet key = 4;",
				).
				ToNotContain(".x.filter.pb.Set")
		})

		It("Should name the list message of each generic use", func() {
			AddFilterSchema(loader)
			resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"
				@pb

				Thing struct {
					key   uuid
					ids   filter.Set<uuid>[]?
					names filter.Set<string>[]?
				}
			`, "thing", loader, p)
			ExpectContent(resp, "thing.proto").
				ToContain(
					"message UuidSetList {\n  repeated UuidSet values = 1;\n}",
					"message StringSetList {\n  repeated StringSet values = 1;\n}",
				).
				ToNotContain("FilterSetList")
		})

		It("Should emit no shared message for a generic struct omitted in pb", func() {
			resp := MustGenerate(
				"@go output \"x/go/filter\"\n@pb\n"+FilterSchema,
				"filter",
				loader,
				p,
			)
			ExpectContent(resp, "x/go/filter/pb/filter.proto").
				ToContain("message String {", "message Bool {").
				ToNotContain(
					"message Set {",
					"message Ordered {",
					"message Contains {",
					"message ListWrapper {",
					"google/protobuf/any.proto",
				)
		})

		It("Should name the list of a key from another namespace for it", func() {
			AddFilterSchema(loader)
			loader.Add("schemas/rk", `
				@go output "core/pkg/service/rk"
				@pb

				Key uint32
			`)
			source := `
				import "schemas/rk"
				import "schemas/x/filter"

				@go output "core/pkg/service/dev"
				@pb

				Key uint64

				Device struct {
					key Key    { @key }
					rk  rk.Key
				}

				Where filter Device {
					key
					rk
				}
			`
			resp := MustGenerate(source, "dev", loader, p)
			ExpectContent(resp, "dev/pb/dev.proto").ToContain(
				"message KeyList {\n  repeated uint64 values = 1;\n}",
				"message RkKeyList {\n  repeated uint32 values = 1;\n}",
				"RkKeyList in = 2;",
			)
		})

		It(
			"Should give a type-parameter field the array shape of its default",
			func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Box struct<T = uint8[]> {
						value T
					}

					Pair struct<T = uint8[2]> {
						value T
					}
				`, "thing", loader, p)
				ExpectContent(resp, "thing/pb/thing.proto").ToContain(
					"message Box {\n  repeated uint32 value = 1;\n}",
					"message Pair {\n  bytes value = 1;\n}",
				)
			},
		)

		It("Should refer to an enum of its schema that has another output", func() {
			resp := MustGenerate(`
				@go output "core/pkg/service/thing"
				@pb

				Level enum {
					low  = "low"
					high = "high"
				}
				Request struct {
					level Level?

					@go output "core/pkg/api/thing"
				}
				Thing struct {
					level Level
				}
			`, "thing", loader, p)
			ExpectContent(resp, "core/pkg/api/thing/pb/thing.proto").
				ToContain("optional .service.thing.pb.Level level = 1;").
				ToNotContain("enum Level {")
			ExpectContent(resp, "core/pkg/service/thing/pb/thing.proto").
				ToContain("enum Level {", "Level level = 1;")
		})

		It("Should hold an enum that drops unknown values as strings", func() {
			resp := MustGenerate(`
				@go output "core/pkg/service/thing"
				@pb

				Port enum {
					dio0 = "DIO0"

					@unknown drop
				}

				Thing struct {
					ports Port[]
				}
			`, "thing", loader, p)
			ExpectContent(resp, "thing/pb/thing.proto").
				ToContain("repeated string ports = 1;").
				ToNotContain("enum Port")
		})

		It("Should key a map by a string for a string enum key", func() {
			resp := MustGenerate(`
				@go output "core/pkg/service/thing"
				@pb

				Port enum {
					dio0 = "DIO0"
					dio1 = "DIO1"
				}

				Alias = Port

				Thing struct {
					ports   map<Port, uint32>
					aliased map<Alias, uint32>
				}
			`, "thing", loader, p)
			ExpectContent(resp, "thing/pb/thing.proto").ToContain(
				"map<string, uint32> ports = 1;",
				"map<string, uint32> aliased = 2;",
			)
		})

		It(
			"Should judge a type-parameter map value by its default",
			func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/thing"
					@pb

					Box struct<T extends uint8[]> {
						m map<string, T>
					}
				`, "thing", loader, p)
				ExpectContent(resp, "thing/pb/thing.proto").ToContain(
					"map<string, google.protobuf.Any> m = 1;",
				)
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
			},
		)

		It("Should not mark an optional map field optional", func() {
			resp := MustGenerate(`
				@go output "core/pkg/service/thing"
				@pb

				Ports = map<string, uint32>

				Thing struct {
					ports   map<string, uint32>?
					aliased Ports?
				}
			`, "thing", loader, p)
			ExpectContent(resp, "thing/pb/thing.proto").ToContain(
				"\n  map<string, uint32> ports = 1;",
				"\n  map<string, uint32> aliased = 2;",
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

		Context("field-level omit", func() {
			It("Should reserve the number of a field omitted in pb", func() {
				source := `
					@go output "core/pkg/service/auth"
					@pb

					Session struct {
						key     string
						hash    bytes { @pb omit }
						subject string
					}
				`
				resp := MustGenerate(source, "test", loader, p)
				ExpectContent(resp, "test.proto").
					ToContain(
						"string key = 1;",
						"reserved 2;",
						"string subject = 3;",
					).
					ToNotContain("hash")
			})
		})

		Context("pinned numbers", func() {
			It("Should give a field its @pb number", func() {
				source := `
					@go output "core/pkg/service/auth"
					@pb

					Session struct {
						key     string
						subject string { @pb number 3 }
						@pb reserved 2
					}
				`
				resp := MustGenerate(source, "test", loader, p)
				ExpectContent(resp, "test.proto").ToContain(
					"reserved 2;",
					"string key = 1;",
					"string subject = 3;",
				)
			})

			It("Should sort reserved numbers with those of omitted fields", func() {
				source := `
					@go output "core/pkg/service/auth"
					@pb

					Session struct {
						key     string
						hash    bytes  { @pb omit }
						subject string { @pb number 5 }
						@pb reserved 4 3
					}
				`
				resp := MustGenerate(source, "test", loader, p)
				ExpectContent(resp, "test.proto").ToContain(
					"reserved 2, 3, 4;",
					"string subject = 5;",
				)
			})

			It("Should pin a number in an inline union variant", func() {
				source := `
					@go output "core/pkg/service/arc"
					@pb

					Change struct { path string }

					Arc union on type {
						automation {
							program string?
							changes Change[] { @pb number 3 }
							@pb reserved 2
						}
					}
				`
				resp := MustGenerate(source, "arc", loader, p)
				ExpectContent(resp, "arc.proto").ToContain(
					"message ArcAutomationPayload {",
					"reserved 2;",
					"optional string program = 1;",
					"repeated Change changes = 3;",
				)
			})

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

			It("Should number an integer enum by position after a zero", func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/serial"
					@pb

					Rate enum {
						none = 0
						baud_230400 = 230400
						huge = 2147483648
					}

					Port struct {
						rate Rate
					}
				`, "test", loader, p)
				ExpectContent(resp, ".proto").ToContain(
					"RATE_UNSPECIFIED = 0;",
					"RATE_NONE = 1;",
					"RATE_BAUD_230400 = 2;",
					"RATE_HUGE = 3;",
				)
			})

			It("Should escape an enum value that a platform macro names", func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/serial"
					@pb

					Parity enum {
						none = "none"
						even = "even"
					}

					Port struct {
						parity Parity
					}
				`, "test", loader, p)
				ExpectContent(resp, ".proto").ToContain(
					"PARITY_UNSPECIFIED = 0;",
					"PARITY_NONE_VALUE = 1;",
					"PARITY_EVEN_VALUE = 2;",
				)
			})

			DescribeTable("Should keep shipped numbers for @pb legacy_numbers",
				func(enum string, expected ...string) {
					resp := MustGenerate(`
					@go output "core/pkg/service/status"
					@pb

					`+enum+`

					Status struct {
						variant Variant
					}
				`, "test", loader, p)
					ExpectContent(resp, ".proto").
						ToContain(expected...).
						ToNotContain("VARIANT_UNSPECIFIED")
				},
				Entry("a string enum by position", `Variant enum {
						success = "success"
						error = "error"
						@pb legacy_numbers
					}`, "VARIANT_SUCCESS = 0;", "VARIANT_ERROR = 1;"),
				Entry("an int enum by value", `Variant enum {
						success = 0
						error = 3
						@pb legacy_numbers
					}`, "VARIANT_SUCCESS = 0;", "VARIANT_ERROR = 3;"),
				Entry("a string enum that skips its reserved numbers", `Variant enum {
						success = "success"
						error = "error"
						@pb legacy_numbers
						@pb reserved 1
						@removed pending "v1_drop_pending_statuses"
					}`, "reserved 1;", "VARIANT_SUCCESS = 0;", "VARIANT_ERROR = 2;"),
			)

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

			It("Should keep an enum's own unspecified first member at zero", func() {
				resp := MustGenerate(`
					@go output "core/pkg/service/arc"
					@pb

					EdgeKind enum {
						unspecified = 0
						continuous = 1
					}

					Edge struct {
						kind EdgeKind
					}
				`, "test", loader, p)
				ExpectContent(resp, ".proto").
					ToContain(
						"EDGE_KIND_UNSPECIFIED = 0;",
						"EDGE_KIND_CONTINUOUS = 1;",
					).
					ToNotContain("EDGE_KIND_CONTINUOUS = 2;")
			})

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

		Context("primitive type mappings", func() {
			DescribeTable("should generate correct proto type",
				func(oracleType, expectedProtoType string) {
					source := `
						@go output "core/pkg/api/grpc/v1"
						@pb

						Test struct {
							field ` + oracleType + `
						}
					`
					resp := MustGenerate(source, "test", loader, p)
					ExpectContent(
						resp,
						"test.proto",
					).ToContain(expectedProtoType + " field = 1;")
				},
				Entry("string", "string", "string"),
				Entry("bool", "bool", "bool"),
				Entry("int32", "int32", "int32"),
				Entry("int64", "int64", "int64"),
				Entry("uint32", "uint32", "uint32"),
				Entry("uint64", "uint64", "uint64"),
				Entry("float32", "float32", "float"),
				Entry("float64", "float64", "double"),
				Entry("bytes", "bytes", "bytes"),
			)

			It("Should map uuid to string", func() {
				source := `
					@go output "core/pkg/api/grpc/v1"
					@pb

					Test struct {
						key uuid
					}
				`
				resp := MustGenerate(source, "test", loader, p)
				ExpectContent(resp, "test.proto").ToContain("string key = 1;")
			})

			It(
				"Should emit an extending enum as a standalone, proto3-valid enum",
				func() {
					source := `
					@go output "core/pkg/api/grpc/v1"
					@pb

					XAxisKey enum {
						x1 = "x1"
						x2 = "x2"
					}

					YAxisKey enum {
						y1 = "y1"
						y2 = "y2"
					}

					AxisKey enum extends XAxisKey, YAxisKey {}

					Test struct {
						axis_key AxisKey
					}
				`
					resp := MustGenerate(source, "test", loader, p)
					content := ExpectContent(resp, "test.proto")
					content.ToContain("enum AxisKey")
					content.ToContain(
						"AXIS_KEY_UNSPECIFIED = 0;",
						"AXIS_KEY_X_1 = 1;",
						"AXIS_KEY_Y_2 = 4;",
					)
				},
			)

			It("Should map record to google.protobuf.Struct", func() {
				source := `
					@go output "core/pkg/api/grpc/v1"
					@pb

					Test struct {
						data record
					}
				`
				resp := MustGenerate(source, "test", loader, p)
				ExpectContent(resp, "test.proto").
					ToContain(
						`import "google/protobuf/struct.proto";`,
						`google.protobuf.Struct data = 1;`,
					)
			})
		})

		It("Should name an enum-only package after its namespace", func() {
			table := resolution.NewTable()
			Expect(table.Add(resolution.Type{
				Name:          "Variant",
				Namespace:     "status",
				QualifiedName: "status.Variant",
				Form: resolution.EnumForm{
					Values: []resolution.EnumValue{{Name: "info"}, {Name: "error"}},
				},
				Domains: pbDomains("core/pkg/service/legacy"),
			})).To(Succeed())
			resp := MustSucceed(p.Generate(&plugin.Request{
				Resolutions: table,
				RepoRoot:    "/tmp/test",
			}))
			Expect(resp.Files).To(HaveLen(1))
			Expect(string(resp.Files[0].Content)).
				To(ContainSubstring("package service.status.pb;"))
		})

		It("Should generate proto file for simple struct", func() {
			table := resolution.NewTable()
			Expect(table.Add(resolution.Type{
				Name:          "User",
				Namespace:     "user",
				QualifiedName: "user.User",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "key", Type: resolution.TypeRef{Name: "uuid"}},
						{Name: "username", Type: resolution.TypeRef{Name: "string"}},
						{
							Name:     "email",
							Type:     resolution.TypeRef{Name: "string"},
							Optional: true,
						},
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
			Expect(content).To(ContainSubstring("syntax = \"proto3\";"))
			Expect(content).To(ContainSubstring("package api.user.pb;"))
			Expect(content).To(ContainSubstring("message User"))
			Expect(content).To(ContainSubstring("string key = 1;"))
			Expect(content).To(ContainSubstring("string username = 2;"))
			// Optional (?) is a regular field in proto
			Expect(content).To(ContainSubstring("string email = 3;"))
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

		It("Should handle array fields as repeated", func() {
			table := resolution.NewTable()
			Expect(table.Add(resolution.Type{
				Name:          "User",
				Namespace:     "user",
				QualifiedName: "user.User",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{
							Name: "tags",
							Type: resolution.TypeRef{
								Name:     "Array",
								TypeArgs: []resolution.TypeRef{{Name: "string"}},
							},
						},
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
			Expect(content).To(ContainSubstring("repeated string tags = 1;"))
		})

		It("Should handle map fields", func() {
			table := resolution.NewTable()
			Expect(table.Add(resolution.Type{
				Name:          "Config",
				Namespace:     "config",
				QualifiedName: "config.Config",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{
							Name: "settings",
							Type: resolution.TypeRef{
								Name: "Map",
								TypeArgs: []resolution.TypeRef{
									{Name: "string"},
									{Name: "string"},
								},
							},
						},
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
			Expect(content).To(ContainSubstring("map<string, string> settings = 1;"))
		})

		It("Should import google.protobuf.Struct for record type", func() {
			table := resolution.NewTable()
			Expect(table.Add(resolution.Type{
				Name:          "Config",
				Namespace:     "config",
				QualifiedName: "config.Config",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "data", Type: resolution.TypeRef{Name: "record"}},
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
			Expect(
				content,
			).To(ContainSubstring("import \"google/protobuf/struct.proto\";"))
			Expect(content).To(ContainSubstring("google.protobuf.Struct data = 1;"))
		})

		It("Should skip type aliases", func() {
			table := resolution.NewTable()
			Expect(table.Add(resolution.Type{
				Name:          "Parent",
				Namespace:     "user",
				QualifiedName: "user.Parent",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "id", Type: resolution.TypeRef{Name: "uuid"}},
					},
				},
				Domains: pbDomains("core/pkg/api/grpc/v1"),
			})).To(Succeed())
			Expect(table.Add(resolution.Type{
				Name:          "Alias",
				Namespace:     "user",
				QualifiedName: "user.Alias",
				Form: resolution.AliasForm{
					Target: resolution.TypeRef{Name: "user.Parent"},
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
			Expect(content).To(ContainSubstring("message Parent"))
			Expect(
				strings.Count(content, "message"),
			).To(Equal(1))
			// Only Parent, not Alias
		})

		It("Should preserve struct declaration order", func() {
			table := resolution.NewTable()
			domains := pbDomains("core/pkg/api/grpc/v1")
			Expect(table.Add(resolution.Type{
				Name:          "Zebra",
				Namespace:     "animals",
				QualifiedName: "animals.Zebra",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "name", Type: resolution.TypeRef{Name: "string"}},
					},
				},
				Domains: domains,
			})).To(Succeed())
			Expect(table.Add(resolution.Type{
				Name:          "Apple",
				Namespace:     "animals",
				QualifiedName: "animals.Apple",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "color", Type: resolution.TypeRef{Name: "string"}},
					},
				},
				Domains: domains,
			})).To(Succeed())
			Expect(table.Add(resolution.Type{
				Name:          "Mango",
				Namespace:     "animals",
				QualifiedName: "animals.Mango",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "ripe", Type: resolution.TypeRef{Name: "bool"}},
					},
				},
				Domains: domains,
			})).To(Succeed())

			req := &plugin.Request{
				Resolutions: table,
				RepoRoot:    "/tmp/test",
			}

			resp := MustSucceed(p.Generate(req))
			Expect(resp.Files).To(HaveLen(1))

			content := string(resp.Files[0].Content)
			zebraIdx := strings.Index(content, "message Zebra")
			appleIdx := strings.Index(content, "message Apple")
			mangoIdx := strings.Index(content, "message Mango")
			Expect(zebraIdx).To(BeNumerically("<", appleIdx))
			Expect(appleIdx).To(BeNumerically("<", mangoIdx))
		})

		It("Should preserve field declaration order", func() {
			table := resolution.NewTable()
			Expect(table.Add(resolution.Type{
				Name:          "Record",
				Namespace:     "order",
				QualifiedName: "order.Record",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "zebra", Type: resolution.TypeRef{Name: "string"}},
						{Name: "apple", Type: resolution.TypeRef{Name: "int32"}},
						{Name: "mango", Type: resolution.TypeRef{Name: "bool"}},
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
			zebraIdx := strings.Index(content, "zebra = 1")
			appleIdx := strings.Index(content, "apple = 2")
			mangoIdx := strings.Index(content, "mango = 3")
			Expect(zebraIdx).To(BeNumerically("<", appleIdx))
			Expect(appleIdx).To(BeNumerically("<", mangoIdx))
		})

		Context("@omit directive", func() {
			It("Should skip types with @pb omit directive", func() {
				source := `
					@go output "core/pkg/api/grpc/v1"
					@pb

					User struct {
						key uuid
						name string
					}

					InternalState struct {
						cache record
						@pb omit
					}
				`
				resp := MustGenerate(source, "user", loader, p)
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(`message User`))
				Expect(content).NotTo(ContainSubstring(`InternalState`))
			})

			It("Should skip enums with @pb omit directive", func() {
				source := `
					@go output "core/pkg/api/grpc/v1"
					@pb

					Status enum {
						active = 0
						inactive = 1
					}

					DebugLevel enum {
						verbose = 0
						trace = 1
						@pb omit
					}

					Task struct {
						status Status
					}
				`
				resp := MustGenerate(source, "status", loader, p)
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(`enum Status`))
				Expect(content).NotTo(ContainSubstring(`DebugLevel`))
			})

			It("Should give an int enum that starts above 0 a zero member", func() {
				resp := MustGenerate(`
					@go output "core/pkg/api/grpc/v1"
					@pb

					Size enum {
						one = 1
						four = 4
					}

					Task struct {
						size Size
					}
				`, "size", loader, p)
				ExpectContent(resp, ".proto").ToContain(
					"SIZE_UNSPECIFIED = 0;",
					"SIZE_ONE = 1;",
					"SIZE_FOUR = 2;",
				)
			})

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
			It("Should resolve type param defaults to concrete types", func() {
				table := resolution.NewTable()
				Expect(table.Add(resolution.Type{
					Name:          "Generic",
					Namespace:     "test",
					QualifiedName: "test.Generic",
					Form: resolution.StructForm{
						TypeParams: []resolution.TypeParam{
							{Name: "T", Default: &resolution.TypeRef{Name: "string"}},
						},
						Fields: []resolution.Field{
							{
								Name: "value",
								Type: resolution.TypeRef{
									TypeParam: &resolution.TypeParam{
										Name:    "T",
										Default: &resolution.TypeRef{Name: "string"},
									},
								},
							},
						},
					},
					Domains: pbDomains("core/pkg/api/grpc/v1"),
				})).To(Succeed())

				req := &plugin.Request{Resolutions: table, RepoRoot: "/tmp/test"}
				resp := MustSucceed(p.Generate(req))
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring("string value = 1;"))
			})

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
			It("Should generate wrapper messages for nested arrays", func() {
				table := resolution.NewTable()
				Expect(table.Add(resolution.Type{
					Name:          "Matrix",
					Namespace:     "math",
					QualifiedName: "math.Matrix",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{
								Name: "rows",
								Type: resolution.TypeRef{
									Name: "Array",
									TypeArgs: []resolution.TypeRef{
										{
											Name: "Array",
											TypeArgs: []resolution.TypeRef{
												{Name: "float64"},
											},
										},
									},
								},
							},
						},
					},
					Domains: pbDomains("core/pkg/api/grpc/v1"),
				})).To(Succeed())

				req := &plugin.Request{Resolutions: table, RepoRoot: "/tmp/test"}
				resp := MustSucceed(p.Generate(req))
				content := string(resp.Files[0].Content)
				// Should have wrapper message and use it
				Expect(content).To(ContainSubstring("message Float64ArrayWrapper"))
				Expect(content).To(ContainSubstring("repeated double values = 1;"))
				Expect(
					content,
				).To(ContainSubstring("repeated Float64ArrayWrapper rows = 1;"))
			})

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

		Context("optional fields", func() {
			It("Should mark optional fields with optional keyword", func() {
				table := resolution.NewTable()
				Expect(table.Add(resolution.Type{
					Name:          "User",
					Namespace:     "user",
					QualifiedName: "user.User",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{Name: "name", Type: resolution.TypeRef{Name: "string"}},
							{
								Name:     "nickname",
								Type:     resolution.TypeRef{Name: "string"},
								Optional: true,
							},
						},
					},
					Domains: pbDomains("core/pkg/api/grpc/v1"),
				})).To(Succeed())

				req := &plugin.Request{Resolutions: table, RepoRoot: "/tmp/test"}
				resp := MustSucceed(p.Generate(req))
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring("string name = 1;"))
				Expect(content).To(ContainSubstring("optional string nickname = 2;"))
			})
		})

		Context("distinct types", func() {
			It("Should resolve distinct types to their underlying type", func() {
				table := resolution.NewTable()
				Expect(table.Add(resolution.Type{
					Name:          "UserID",
					Namespace:     "user",
					QualifiedName: "user.UserID",
					Form: resolution.DistinctForm{
						Base: resolution.TypeRef{Name: "uuid"},
					},
					Domains: pbDomains("core/pkg/api/grpc/v1"),
				})).To(Succeed())
				Expect(table.Add(resolution.Type{
					Name:          "User",
					Namespace:     "user",
					QualifiedName: "user.User",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{Name: "id", Type: resolution.TypeRef{Name: "user.UserID"}},
						},
					},
					Domains: pbDomains("core/pkg/api/grpc/v1"),
				})).To(Succeed())

				req := &plugin.Request{Resolutions: table, RepoRoot: "/tmp/test"}
				resp := MustSucceed(p.Generate(req))
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring("string id = 1;"))
			})
		})

		Context("@pb name override", func() {
			It("Should use @pb name for struct if specified", func() {
				source := `
					@go output "core/pkg/api/grpc/v1"
					@pb name "MyProtoMessage"
					@pb

					OriginalName struct {
						value string
					}
				`
				resp := MustGenerate(source, "test", loader, p)
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring("message MyProtoMessage"))
				Expect(content).NotTo(ContainSubstring("OriginalName"))
			})
		})

		Context("cross-namespace struct references", func() {
			It("Should import and qualify cross-namespace struct", func() {
				table := resolution.NewTable()
				Expect(table.Add(resolution.Type{
					Name:          "Address",
					Namespace:     "shared",
					QualifiedName: "shared.Address",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{Name: "city", Type: resolution.TypeRef{Name: "string"}},
						},
					},
					Domains: pbDomains("core/pkg/shared"),
				})).To(Succeed())
				Expect(table.Add(resolution.Type{
					Name:          "User",
					Namespace:     "user",
					QualifiedName: "user.User",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{
								Name: "address",
								Type: resolution.TypeRef{Name: "shared.Address"},
							},
						},
					},
					Domains: pbDomains("core/pkg/user"),
				})).To(Succeed())

				req := &plugin.Request{Resolutions: table, RepoRoot: "/tmp/test"}
				resp := MustSucceed(p.Generate(req))
				Expect(resp.Files).To(HaveLen(2))

				// Find the user file
				var userContent string
				for _, f := range resp.Files {
					if strings.Contains(f.Path, "user.proto") {
						userContent = string(f.Content)
						break
					}
				}
				Expect(
					userContent,
				).To(ContainSubstring(`import "core/pkg/shared/pb/shared.proto";`))
				Expect(
					userContent,
				).To(ContainSubstring(".shared.shared.pb.Address address = 1;"))
			})
		})

		Context("cross-namespace enum references", func() {
			It("Should import and qualify cross-namespace enum", func() {
				table := resolution.NewTable()
				// Enum in shared namespace with struct for output path lookup
				Expect(table.Add(resolution.Type{
					Name:          "Helper",
					Namespace:     "shared",
					QualifiedName: "shared.Helper",
					FilePath:      "shared.oracle",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{Name: "dummy", Type: resolution.TypeRef{Name: "string"}},
						},
					},
					Domains: pbDomains("core/pkg/shared"),
				})).To(Succeed())
				Expect(table.Add(resolution.Type{
					Name:          "Priority",
					Namespace:     "shared",
					QualifiedName: "shared.Priority",
					FilePath:      "shared.oracle",
					Form: resolution.EnumForm{
						Values: []resolution.EnumValue{{Name: "low"}, {Name: "high"}},
					},
					// Enums opt into pb output via their own @pb (typically
					// file-level, propagated to every type in the schema).
					Domains: pbDomains("core/pkg/shared"),
				})).To(Succeed())
				Expect(table.Add(resolution.Type{
					Name:          "Task",
					Namespace:     "task",
					QualifiedName: "task.Task",
					FilePath:      "task.oracle",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{
								Name: "priority",
								Type: resolution.TypeRef{Name: "shared.Priority"},
							},
						},
					},
					Domains: pbDomains("core/pkg/task"),
				})).To(Succeed())

				req := &plugin.Request{Resolutions: table, RepoRoot: "/tmp/test"}
				resp := MustSucceed(p.Generate(req))

				// Find the task file
				var taskContent string
				for _, f := range resp.Files {
					if strings.Contains(f.Path, "task.proto") {
						taskContent = string(f.Content)
						break
					}
				}
				Expect(
					taskContent,
				).To(ContainSubstring(`import "core/pkg/shared/pb/shared.proto";`))
				Expect(
					taskContent,
				).To(ContainSubstring(".shared.shared.pb.Priority priority = 1;"))
			})
		})

		Context("map with struct values", func() {
			It("Should handle maps with struct value types", func() {
				table := resolution.NewTable()
				Expect(table.Add(resolution.Type{
					Name:          "Info",
					Namespace:     "config",
					QualifiedName: "config.Info",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{Name: "value", Type: resolution.TypeRef{Name: "string"}},
						},
					},
					Domains: pbDomains("core/pkg/api/grpc/v1"),
				})).To(Succeed())
				Expect(table.Add(resolution.Type{
					Name:          "Config",
					Namespace:     "config",
					QualifiedName: "config.Config",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{
								Name: "items",
								Type: resolution.TypeRef{
									Name: "Map",
									TypeArgs: []resolution.TypeRef{
										{Name: "string"},
										{Name: "config.Info"},
									},
								},
							},
						},
					},
					Domains: pbDomains("core/pkg/api/grpc/v1"),
				})).To(Succeed())

				req := &plugin.Request{Resolutions: table, RepoRoot: "/tmp/test"}
				resp := MustSucceed(p.Generate(req))
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring("map<string, Info> items = 1;"))
			})
		})

		Context("array of structs", func() {
			It("Should handle arrays of struct types", func() {
				table := resolution.NewTable()
				Expect(table.Add(resolution.Type{
					Name:          "Item",
					Namespace:     "list",
					QualifiedName: "list.Item",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{Name: "name", Type: resolution.TypeRef{Name: "string"}},
						},
					},
					Domains: pbDomains("core/pkg/api/grpc/v1"),
				})).To(Succeed())
				Expect(table.Add(resolution.Type{
					Name:          "Container",
					Namespace:     "list",
					QualifiedName: "list.Container",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{
								Name: "items",
								Type: resolution.TypeRef{
									Name:     "Array",
									TypeArgs: []resolution.TypeRef{{Name: "list.Item"}},
								},
							},
						},
					},
					Domains: pbDomains("core/pkg/api/grpc/v1"),
				})).To(Succeed())

				req := &plugin.Request{Resolutions: table, RepoRoot: "/tmp/test"}
				resp := MustSucceed(p.Generate(req))
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring("repeated Item items = 1;"))
			})
		})

		Context("documentation", func() {
			It("Should generate proto comments from doc domain", func() {
				source := `
					@go output "core/pkg/api/grpc/v1"
					@pb

					User struct {
						@doc value "is a representation of a user in the system."

						key uint32 {
							@doc value "is the unique identifier for the user."
						}

						name string {
							@doc value "is the user's display name."
						}

						age int32
					}
				`
				resp := MustGenerate(source, "user", loader, p)
				content := string(resp.Files[0].Content)
				Expect(
					content,
				).To(ContainSubstring("// User is a representation of a user in the system."))
				Expect(
					content,
				).To(ContainSubstring("// key is the unique identifier for the user."))
				Expect(
					content,
				).To(ContainSubstring("// name is the user's display name."))
			})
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
		"Should generate a wrapper message with a oneof of variant messages",
		func() {
			source := `
			@go output "core/pkg/hw/ni"
			@pb

			LinearParams struct { slope float64 }
			NoneParams struct {}

			Scale union on type {
				linear LinearParams
				none NoneParams
			}
		`
			resp := MustGenerate(source, "ni", loader, p)
			ExpectContent(resp, "ni.proto").
				ToContain(
					"message Scale {",
					"oneof variant {",
					"LinearParams linear = 1;",
					"NoneParams none = 2;",
				)
		},
	)

	It(
		"Should nest shared bases as message fields outside the oneof",
		func() {
			source := `
			@go output "core/pkg/hw/ni"
			@pb

			BaseAIChan struct { port int32 }
			VoltageFields struct { minVal float64 }

			AIChannel union on type extends BaseAIChan {
				ai_voltage VoltageFields
			}
		`
			resp := MustGenerate(source, "ni", loader, p)
			ExpectContent(resp, "ni.proto").
				ToContain(
					"message AIChannel {",
					"BaseAIChan base_ai_chan = 1;",
					"oneof variant {",
					"VoltageFields ai_voltage = 2;",
				)
		},
	)

	It(
		"Should nest an aliased shared base as a message field",
		func() {
			loader.Add("schemas/hw", `
			@go output "core/pkg/hw"
			@pb

			BaseAIChan struct { port int32 }
			`)
			source := `
			import "schemas/hw"

			@go output "core/pkg/hw/ni"
			@pb

			BaseAIChan = hw.BaseAIChan
			VoltageFields struct { minVal float64 }

			AIChannel union on type extends BaseAIChan {
				ai_voltage VoltageFields
			}
		`
			resp := MustGenerate(source, "ni", loader, p)
			ExpectContent(resp, "ni.proto").
				ToContain(
					".hw.pb.BaseAIChan base_ai_chan = 1;",
					"VoltageFields ai_voltage = 2;",
				)
		},
	)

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

	It("Should generate one file for a schema of enums and unions", func() {
		loader.Add("schemas/scale", `
			@pb
			@go output "core/pkg/service/scale"

			LinearParams struct { slope float64 }
			NoneParams struct {}
		`)
		source := `
			import "schemas/scale"

			@pb
			@go output "core/pkg/service/ni"

			Kind enum {
				linear = "linear"
				none   = "none"
			}

			Scale union on type {
				linear scale.LinearParams
				none   scale.NoneParams
			}
		`
		resp := MustGenerate(source, "ni", loader, p)
		paths := lo.Map(resp.Files, func(f plugin.File, _ int) string {
			return f.Path
		})
		Expect(paths).To(ConsistOf(
			"core/pkg/service/scale/pb/scale.proto",
			"core/pkg/service/ni/pb/ni.proto",
		))
		ExpectContent(resp, "ni/pb/ni.proto").ToContain(
			"enum Kind {",
			"message Scale {",
		)
	})

	It("Should generate messages for inline variant payloads", func() {
		source := `
			@go output "core/pkg/hw/panel"
			@pb

			TabBase struct { key string }

			Tab union on variant extends TabBase {
				view {
					type string
				}
				empty {}
			}
		`
		resp := MustGenerate(source, "panel", loader, p)
		ExpectContent(resp, "panel.proto").
			ToContain(
				"message TabViewPayload {",
				"message TabEmptyPayload {",
				"message Tab {",
				"TabBase tab_base = 1;",
				"oneof variant {",
				"TabViewPayload view = 2;",
				"TabEmptyPayload empty = 3;",
			)
	})

	It(
		"Should reference a union message from a union-typed field",
		func() {
			source := `
			@go output "core/pkg/hw/ni"
			@pb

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
			resp := MustGenerate(source, "ni", loader, p)
			ExpectContent(resp, "ni.proto").
				ToContain("Scale custom_scale = 1;")
		},
	)
	It("Should import a union field from another proto package", func() {
		loader.Add("schemas/scale", `
			@pb
			@go output "core/pkg/service/scale"

			LinearParams struct { slope float64 }
			NoneParams struct {}

			Scale union on type {
				linear LinearParams
				none   NoneParams
			}
		`)
		source := `
			import "schemas/scale"

			@pb
			@go output "core/pkg/service/ni"

			Channel struct {
				custom_scale scale.Scale
			}
		`
		resp := MustGenerate(source, "ni", loader, p)
		ExpectContent(resp, "ni.proto").
			ToContain(
				`import "core/pkg/service/scale/pb/scale.proto";`,
				"custom_scale = 1;",
			)
	})
})

var _ = ShouldNotLeakGoroutinesPerSpec()
