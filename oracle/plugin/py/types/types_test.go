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
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/py/types"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestTypes(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin Py Types Suite", SuiteConfig())
}

var _ = Describe("Python Types Plugin", func() {
	var (
		loader      *MockFileLoader
		typesPlugin *types.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		typesPlugin = types.New(types.DefaultOptions())
	})

	Describe("Plugin Interface", func() {
		It("Should have correct name", func() {
			Expect(typesPlugin.Name()).To(Equal("py/types"))
		})

		It("Should have no domain filter", func() {
			Expect(typesPlugin.Domains()).To(BeEmpty())
		})

		It("Should have no dependencies", func() {
			Expect(typesPlugin.Requires()).To(BeNil())
		})
	})

	Describe("Generate", func() {
		It("Should generate the recursive Where of a filter", func() {
			AddFilterSchema(loader)
			resp := MustGenerate(ThingFilter, "thing", loader, typesPlugin)
			ExpectContent(resp, "thing/types_gen.py").ToContain(
				`and_: list[Where] | None = Field(default=None, alias="and")`,
				`or_: list[Where] | None = Field(default=None, alias="or")`,
				`not_: Where | None = Field(default=None, alias="not")`,
				"Where.model_rebuild()",
			)
		})

		It("Should forbid unknown keys only in a filter request", func() {
			AddFilterSchema(loader)
			resp := MustGenerate(ThingFilter, "thing", loader, typesPlugin)
			strict := `model_config = ConfigDict(populate_by_name=True, extra="forbid")`
			ExpectContent(resp, "thing/types_gen.py").
				ToContain(
					"class Where(BaseModel):",
					strict,
					"class RetrieveRequest(BaseModel):",
					`model_config = ConfigDict(extra="forbid")`,
					"class Thing(BaseModel):\n    key: ",
				).
				ToPreserveOrder("class Where(BaseModel):", strict)
			ExpectContent(resp, "filter/types_gen.py").ToContain(strict)
		})

		It("Should keep the defaults of a filter request", func() {
			AddFilterSchema(loader)
			source := strings.Replace(
				ThingFilter,
				"name string",
				"name string { @search }",
				1,
			)
			resp := MustGenerate(source, "thing", loader, typesPlugin)
			ExpectContent(resp, "thing/types_gen.py").ToContain(
				`search_term: str = ""`,
				"limit: int | None = Field(default=None, ge=0, le=4294967295)",
			)
		})

		Context("filter input", func() {
			const thing = `
				import "schemas/x/filter"

				@py output "client/py/synnax/thing"

				Span struct {
					start int64
				}
				Thing struct {
					key        uuid     { @key }
					name       string
					created_at int64
					tags       string[]
					active     bool
				}
			`

			BeforeEach(func() { AddFilterSchema(loader) })

			It("Should read each operator from a plain value or a list", func() {
				resp := MustGenerate(ThingFilter, "thing", loader, typesPlugin)
				ExpectContent(resp, "filter/types_gen.py").ToContain(
					"from x.filter import shorthand",
					"    @model_validator(mode=\"before\")\n"+
						"    @classmethod\n"+
						"    def _read_shorthand(cls, value: Any) -> Any:\n"+
						"        return shorthand.read_set(value, cls)",
					"return shorthand.read_bool(value, cls)",
					"return shorthand.read_contains(value, cls)",
				)
			})

			It("Should declare the dict form and the input of each operator", func() {
				resp := MustGenerate(ThingFilter, "thing", loader, typesPlugin)
				ExpectContent(resp, "filter/types_gen.py").ToContain(
					"StringDict = TypedDict(\n"+
						"    \"StringDict\",\n"+
						"    {\"eq\": str, \"in\": list[str], \"contains\": str, "+
						"\"starts_with\": str, \"regex\": str, "+
						"\"case_insensitive\": bool},\n"+
						"    total=False,\n)",
					"type StringInput = str | list[str] | StringDict | String",
					"class BoolDict(TypedDict, total=False):\n    eq: bool",
					"type BoolInput = bool | BoolDict | Bool",
					`T = TypeVar("T")`,
					"{\"eq\": \"T\", \"in\": \"list[T]\"},\n    total=False,",
					"type SetInput[T] = T | list[T] | SetDict[T] | Set[T]",
					"class ContainsDict[T](TypedDict, total=False):\n"+
						"    any: list[T]",
					"type ContainsInput[T] = T | list[T] | ContainsDict[T] | "+
						"Contains[T]",
				)
			})

			It("Should reject call-syntax dicts whose same-named type params differ",
				func() {
					loader.Add("schemas/x/filter", `
						@go output "x/go/filter"
						@py output "x/py/x/filter"
						@ts output "x/ts/src/filter"
						@cpp output "x/cpp/filter"
						@pb
					`+strings.Replace(FilterSchema, "Ordered struct<T>", "Ordered struct<T?>", 1))
					req := MustGenerateRequest(ThingFilter, "thing", loader)
					Expect(typesPlugin.Generate(req)).Error().To(MatchError(
						ContainSubstring("type parameter T of OrderedDict conflicts"),
					))
				},
			)

			It("Should declare the partial record of a filter", func() {
				resp := MustGenerate(thing+`
					Where filter Thing {
						key
						name
						created_at
						tags
						active
					}
				`, "thing", loader, typesPlugin)
				ExpectContent(resp, "thing/types_gen.py").
					ToContain(
						"WhereInput = TypedDict(\n    \"WhereInput\",\n    {" +
							"\"and\": list[\"WhereInput\"], " +
							"\"or\": list[\"WhereInput\"], " +
							"\"not\": \"WhereInput\", " +
							"\"key\": filter.SetInput[UUID], " +
							"\"name\": filter.StringInput, " +
							"\"created_at\": filter.OrderedInput[int], " +
							"\"tags\": filter.ContainsInput[str], " +
							"\"active\": filter.BoolInput},",
					).
					ToNotContain("field_validator")
			})

			It("Should take the operator input on a typed line of an operator", func() {
				resp := MustGenerate(thing+`
					Where filter Thing {
						key
						built_in filter.Bool
					}
				`, "thing", loader, typesPlugin)
				ExpectContent(resp, "thing/types_gen.py").
					ToContain("\"built_in\": filter.BoolInput},").
					ToNotContain("field_validator")
			})

			It("Should pass the type argument of a typed operator line", func() {
				resp := MustGenerate(thing+`
					Where filter Thing {
						key
						owners filter.Set<uuid>
					}
				`, "thing", loader, typesPlugin)
				ExpectContent(resp, "thing/types_gen.py").
					ToContain("\"owners\": filter.SetInput[UUID]},")
			})

			It("Should read a typed list line from one value", func() {
				resp := MustGenerate(thing+`
					Where filter Thing {
						key
						overlaps Span
						spans    Span[]
					}
				`, "thing", loader, typesPlugin)
				ExpectContent(resp, "thing/types_gen.py").ToContain(
					"from x.filter import shorthand",
					"    @field_validator(\"spans\", mode=\"before\")\n"+
						"    @classmethod\n"+
						"    def _read_lists(cls, value: Any) -> Any:\n"+
						"        return shorthand.read_list(value)",
					"\"overlaps\": Span, \"spans\": Span | list[Span]},",
				)
			})
		})

		Context("field-level omit", func() {
			It("Should leave out a field omitted in py", func() {
				source := `
					@go output "core/pkg/service/auth"
					@py output "out"

					Session struct {
						key     uuid
						hash    bytes { @py omit }
						subject string
					}
				`
				resp := MustGenerate(source, "auth", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(`key: UUID`, `subject: str`).
					ToNotContain("hash")
			})
		})

		Context("basic struct generation", func() {
			It(
				"Should generate Pydantic model for simple struct",
				func() {
					source := `
					@py output "out"

					User struct {
						key uuid
						name string
						age int32
						active bool
					}
				`
					resp := MustGenerate(source, "user", loader, typesPlugin)
					Expect(resp.Files).To(HaveLen(1))

					ExpectContent(resp, "types_gen.py").
						ToContain(
							`from __future__ import annotations`,
							`from uuid import UUID`,
							`from pydantic import BaseModel`,
							`class User(BaseModel):`,
							`key: UUID`,
							`name: str`,
							`age: int = Field(ge=-2147483648, le=2147483647)`,
							`active: bool`,
						)
				},
			)
		})

		It(
			"Should generate a typeless override identically to a full restatement",
			func() {
				gen := func(childBody string) string {
					source := `
					@py output "out"

					Parent struct {
						name  string
						count int32 = 5
						tag   string
					}

					Child struct extends Parent {
						` + childBody + `
					}
				`
					resp := MustGenerate(source, "user", loader, typesPlugin)
					return string(resp.Files[0].Content)
				}
				// A typeless override desugars to the equivalent full restatement, so
				// the generated model is byte-identical.
				Expect(gen("count = 10")).To(Equal(gen("count int32 = 10")))
				Expect(gen("tag?")).To(Equal(gen("tag string?")))
			},
		)

		It(
			"Should flatten a model that removes an inherited domain",
			func() {
				source := `
				@py output "out"

				Parent struct {
					name string @validate { min_length 1 }
				}

				Child struct extends Parent {
					name -@validate
				}
			`
				resp := MustGenerate(source, "user", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(`class Child(BaseModel):`, `name: str`)
			},
		)

		Context("parent omitted in Python", func() {
			schema := func(parentDomain, childBody string) string {
				return `
				@go output "core/user"
				@py output "out"

				Record struct {
					key    uint32
					name   string
					secret string
					` + parentDomain + `
				}

				Shape struct extends Record {
					` + childBody + `
				}
			`
			}

			It(
				"Should declare an inline variant's inherited fields",
				func() {
					source := `
					@go output "core/pkg/service/auth"
					@py output "out"

					Record struct {
						key  uint32
						name string
						@py omit
					}

					Chan union on type {
						ai extends Record {
							rate float64
						}
					}
				`
					resp := MustGenerate(source, "auth", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain("key: int", "name: str", "rate: float").
						ToNotContain("Record")
				},
			)

			It("Should declare the inherited fields", func() {
				resp := MustGenerate(
					schema("@py omit", "rate float64"),
					"user",
					loader,
					typesPlugin,
				)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						`class Shape(BaseModel):`,
						`key: int`,
						`name: str`,
						`secret: str`,
						`rate: float`,
					).
					ToNotContain(`class Record`)
			})

			It("Should leave out a removed field", func() {
				resp := MustGenerate(
					schema("@py omit", "-secret"), "user", loader, typesPlugin,
				)
				ExpectContent(resp, "types_gen.py").
					ToContain(`class Shape(BaseModel):`, `name: str`).
					ToNotContain(`secret`, `class Record`)
			})

			It("Should inherit from a parent that generates", func() {
				resp := MustGenerate(
					schema("", "rate float64"), "user", loader, typesPlugin,
				)
				ExpectContent(resp, "types_gen.py").ToContain(`class Shape(Record):`)
			})
		})

		It("Should handle optional and array types", func() {
			source := `
				@py output "out"

				Range struct {
					key uuid
					labels uuid[]
					parent uuid?
					tags string[]?
				}
			`
			table, diag := Analyze(source, "ranger", loader)
			Expect(diag.Ok()).To(BeTrue())

			req := &plugin.Request{
				Resolutions: table,
			}

			resp := MustSucceed(typesPlugin.Generate(req))

			content := string(resp.Files[0].Content)
			Expect(
				content,
			).To(ContainSubstring(`labels: list[UUID] = Field(default_factory=list)`))
			Expect(content).To(ContainSubstring(`parent: UUID | None = None`))
			Expect(content).To(ContainSubstring(`tags: list[str] | None = None`))
		})

		It("Should require a required list to hold an element", func() {
			source := `
				@py output "out"

				Cluster struct {
					brokers string[] @validate required
					tags    string[]? @validate required
				}
			`
			resp := MustGenerate(source, "cluster", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				`brokers: list[str] = Field(min_length=1)`,
				`tags: list[str] | None = None`,
			)
		})

		It(
			"Should refuse the zero value of a required string or unsigned field",
			func() {
				source := `
				@py output "out"

				Serial = uint32
				Make = string
				Name = string {
					@validate required
				}

				Device struct {
					key    uint32 {
						@key
						@validate required
					}
					name   string @validate required
					make   Make @validate required
					owner  uuid @validate required
					serial Serial @validate required
					count  uint16 @validate required
					alias  Name?
					label  string @validate {
						required
						min_length 3
					}
				}
			`
				resp := MustGenerate(source, "device", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").ToContain(
					`key: int = Field(ge=0, le=4294967295)`,
					`name: str = Field(min_length=1)`,
					`make: Make = Field(min_length=1)`,
					"owner: Annotated[UUID, AfterValidator(validate.non_nil_uuid)]\n",
					`serial: Serial = Field(gt=0, le=4294967295)`,
					`count: int = Field(gt=0, le=65535)`,
					"alias: Name | None = None\n",
					`label: str = Field(min_length=3)`,
				)
			},
		)

		It("Should drop unknown values of an enum list", func() {
			resp := MustGenerate(`
				@py output "out"

				Tag enum {
					a = "a"

					@unknown drop
				}

				Doc struct {
					tags Tag[] = []
				}
			`, "doc", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				"tags: Annotated[list[Tag], BeforeValidator(validate.drop_unknown(Tag))]",
				"BeforeValidator",
			)
		})

		It("Should check a pattern with a Field constraint", func() {
			source := `
				@py output "out"

				Device struct {
					name string {
						@validate pattern "^[a-z]+[.]d$"
					}
					tag string? {
						@validate pattern "^t"
					}
				}
			`
			table, diag := Analyze(source, "device", loader)
			Expect(diag.Ok()).To(BeTrue())
			resp := MustSucceed(
				typesPlugin.Generate(&plugin.Request{Resolutions: table}),
			)
			content := string(resp.Files[0].Content)
			Expect(content).To(ContainSubstring(
				`name: str = Field(pattern="^[a-z]+[.]d$")`,
			))
			Expect(content).To(ContainSubstring(`pattern="^t"`))
		})

		It("Should check a Python pattern in place of the portable one", func() {
			source := `
				@py output "out"

				Name = string { @py validate pattern "^\\p{L}+$" }

				Device struct {
					name string {
						@py validate pattern "^[^\\p{Z}\u200C]+$"
						@ts validate pattern "^ts$"
					}
					label Name
					labels Name[]
					tag string { @ts validate pattern "^ts$" }
				}
			`
			table, diag := Analyze(source, "device", loader)
			Expect(diag.Ok()).To(BeTrue(), diag.String())
			resp := MustSucceed(
				typesPlugin.Generate(&plugin.Request{Resolutions: table}),
			)
			content := string(resp.Files[0].Content)
			Expect(content).To(ContainSubstring(
				`name: str = Field(pattern="^[^\\p{Z}\u200c]+$")`,
			))
			Expect(content).To(ContainSubstring(`pattern="^\\p{L}+$"`))
			Expect(content).To(ContainSubstring(
				`list[Annotated[Name, Field(pattern="^\\p{L}+$")]]`,
			))
			Expect(content).ToNot(ContainSubstring("^ts$"))
		})

		It("Should check the pattern of a field's type", func() {
			source := `
				@py output "out"

				Host = string { @validate pattern "^[a-z]+$" }

				Device struct {
					host Host
				}
			`
			table, diag := Analyze(source, "device", loader)
			Expect(diag.Ok()).To(BeTrue())
			resp := MustSucceed(
				typesPlugin.Generate(&plugin.Request{Resolutions: table}),
			)
			Expect(string(resp.Files[0].Content)).To(ContainSubstring(
				`pattern="^[a-z]+$"`,
			))
		})

		It(
			"Should apply validation rules with Field constraints",
			func() {
				source := `
				@py output "out"

				User struct {
					name string @validate {
						min_length 1
						max_length 255
					}
					age int32 @validate {
						min 0
						max 150
					}
				}
			`
				table, diag := Analyze(source, "user", loader)
				Expect(diag.Ok()).To(BeTrue())

				req := &plugin.Request{
					Resolutions: table,
				}

				resp := MustSucceed(typesPlugin.Generate(req))

				content := string(resp.Files[0].Content)
				Expect(
					content,
				).To(ContainSubstring(`from pydantic import BaseModel, Field`))
				Expect(
					content,
				).To(ContainSubstring(`name: str = Field(min_length=1, max_length=255)`))
				Expect(content).To(ContainSubstring(`age: int = Field(ge=0, le=150)`))
			},
		)

		It(
			"Should bound a bytes field by its byte count",
			func() {
				source := `
				@py output "out"

				Frame struct {
					data bytes @validate {
						min_length 1
						max_length 64
					}
				}
			`
				table, diag := Analyze(source, "frame", loader)
				Expect(diag.Ok()).To(BeTrue(), diag.String())
				resp := MustSucceed(
					typesPlugin.Generate(&plugin.Request{Resolutions: table}),
				)
				Expect(string(resp.Files[0].Content)).To(ContainSubstring(
					`data: Bytes = Field(min_length=1, max_length=64)`,
				))
			},
		)

		It(
			"Should refuse the nil UUID for a required UUID",
			func() {
				source := `
				@py output "out"

				Item struct {
					owner uuid @validate { required }
					parent uuid?
				}
			`
				table, diag := Analyze(source, "item", loader)
				Expect(diag.Ok()).To(BeTrue(), diag.String())
				resp := MustSucceed(
					typesPlugin.Generate(&plugin.Request{Resolutions: table}),
				)
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(
					`owner: Annotated[UUID, AfterValidator(validate.non_nil_uuid)]`,
				))
				Expect(content).To(ContainSubstring(`from x import validate`))
				Expect(content).To(ContainSubstring(`parent: UUID | None`))
			},
		)

		It(
			"Should refuse the nil UUID for a present optional UUID with non_nil",
			func() {
				source := `
				@py output "out"

				Item struct {
					parent uuid? @validate { non_nil }
				}
			`
				table, diag := Analyze(source, "item", loader)
				Expect(diag.Ok()).To(BeTrue(), diag.String())
				resp := MustSucceed(
					typesPlugin.Generate(&plugin.Request{Resolutions: table}),
				)
				Expect(string(resp.Files[0].Content)).To(ContainSubstring(
					`parent: Annotated[UUID, AfterValidator(validate.non_nil_uuid)] | None`,
				))
			},
		)

		It(
			"Should check a multiple_of step with the Field constraint",
			func() {
				source := `
				@py output "out"

				Item struct {
					count int32 @validate { multiple_of 4 }
				}
			`
				table, diag := Analyze(source, "item", loader)
				Expect(diag.Ok()).To(BeTrue(), diag.String())
				resp := MustSucceed(
					typesPlugin.Generate(&plugin.Request{Resolutions: table}),
				)
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(`multiple_of=4`))
			},
		)

		It(
			"Should check a byte bound and a unique key with AfterValidator",
			func() {
				source := `
				@py output "out"

				Read struct {
					node    string @validate { max_bytes 4096 }
					channel uint32
				}

				Server struct {
					reads Read[] @validate { unique channel }
				}
			`
				table, diag := Analyze(source, "server", loader)
				Expect(diag.Ok()).To(BeTrue(), diag.String())
				resp := MustSucceed(
					typesPlugin.Generate(&plugin.Request{Resolutions: table}),
				)
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(
					`node: Annotated[str, AfterValidator(validate.max_bytes(4096))]`,
				))
				Expect(content).To(ContainSubstring(
					`reads: Annotated[list[Read], AfterValidator(validate.unique("channel"))]`,
				))
				Expect(content).To(ContainSubstring(`from x import validate`))
				Expect(content).To(ContainSubstring(`AfterValidator`))
				Expect(content).To(ContainSubstring(`Annotated`))
			},
		)

		It("Should check a list length and increasing items", func() {
			source := `
				@py output "out"

				Point struct {
					x float64
				}

				Server struct {
					points Point[] {
						@validate min_length 2
						@validate increasing x
					}
					coeffs float64[] {
						@validate increasing
					}
				}
			`
			table, diag := Analyze(source, "server", loader)
			Expect(diag.Ok()).To(BeTrue(), diag.String())
			resp := MustSucceed(
				typesPlugin.Generate(&plugin.Request{Resolutions: table}),
			)
			content := string(resp.Files[0].Content)
			Expect(content).To(ContainSubstring(
				`points: Annotated[list[Point], ` +
					`AfterValidator(validate.increasing("x"))] = Field(min_length=2)`,
			))
			Expect(content).To(ContainSubstring(
				`coeffs: Annotated[list[float], AfterValidator(validate.increasing())]`,
			))
		})

		It("Should check each unique rule of a list", func() {
			source := `
				@py output "out"

				Read struct {
					key     string
					channel uint32
				}

				Server struct {
					reads Read[] {
						@validate unique channel
						@validate unique key
					}
				}
			`
			table, diag := Analyze(source, "server", loader)
			Expect(diag.Ok()).To(BeTrue(), diag.String())
			resp := MustSucceed(
				typesPlugin.Generate(&plugin.Request{Resolutions: table}),
			)
			Expect(string(resp.Files[0].Content)).To(ContainSubstring(
				`reads: Annotated[list[Read], AfterValidator(validate.unique("channel")), ` +
					`AfterValidator(validate.unique("key"))]`,
			))
		})

		It(
			"Should apply an exclusive lower bound in place of the implied one",
			func() {
				source := `
				@py output "out"

				Wave struct {
					cycles    int32 @validate gt 0
					frequency float64 @validate gt 0.5
				}
			`
				table, diag := Analyze(source, "wave", loader)
				Expect(diag.Ok()).To(BeTrue())
				resp := MustSucceed(typesPlugin.Generate(
					&plugin.Request{Resolutions: table},
				))
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(
					`cycles: int = Field(gt=0, le=2147483647)`,
				))
				Expect(content).To(ContainSubstring(
					`frequency: float = Field(gt=0.500000, allow_inf_nan=False)`,
				))
			},
		)

		It(
			"Should reject infinity and NaN on a float or distinct float with a numeric rule",
			func() {
				source := `
				@py output "out"

				Rate float64

				Range struct {
					lower     float32 @validate min 0
					upper     float64 @validate max 10
					rate      Rate @validate gt 0
					unchecked float64
					count     int32 @validate min 0
				}
			`
				table, diag := Analyze(source, "range", loader)
				Expect(diag.Ok()).To(BeTrue())
				resp := MustSucceed(typesPlugin.Generate(
					&plugin.Request{Resolutions: table},
				))
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(
					`lower: float = Field(ge=0, allow_inf_nan=False)`,
				))
				Expect(content).To(ContainSubstring(
					`upper: float = Field(le=10, allow_inf_nan=False)`,
				))
				Expect(content).To(ContainSubstring(
					`rate: Rate = Field(gt=0, allow_inf_nan=False)`,
				))
				Expect(content).To(ContainSubstring("unchecked: float\n"))
				Expect(content).To(ContainSubstring(
					`count: int = Field(ge=0, le=2147483647)`,
				))
			},
		)

		It("Should keep precision of small float bounds", func() {
			source := `
				@py output "out"

				Entry struct {
					low  float64 @validate min 0.0000001
					high float64 @validate max 0.0000001
				}
			`
			table, diag := Analyze(source, "entry", loader)
			Expect(diag.Ok()).To(BeTrue())
			resp := MustSucceed(typesPlugin.Generate(
				&plugin.Request{Resolutions: table},
			))
			content := string(resp.Files[0].Content)
			Expect(content).To(ContainSubstring("ge=1e-07"))
			Expect(content).To(ContainSubstring("le=1e-07"))
		})

		It("Should reject infinity and NaN on a float with a finite rule", func() {
			source := `
				@py output "out"

				Entry struct {
					value float64 @validate finite
				}
			`
			table, diag := Analyze(source, "entry", loader)
			Expect(diag.Ok()).To(BeTrue())
			resp := MustSucceed(typesPlugin.Generate(
				&plugin.Request{Resolutions: table},
			))
			Expect(string(resp.Files[0].Content)).To(ContainSubstring(
				`value: float = Field(allow_inf_nan=False)`,
			))
		})

		It("Should bound a field typed by a defaulted type parameter", func() {
			source := `
				@py output "out"

				Range struct<T extends numeric = float64> {
					lower T {
						@validate min 0
					}
				}
			`
			table, diag := Analyze(source, "range", loader)
			Expect(diag.Ok()).To(BeTrue())
			resp := MustSucceed(typesPlugin.Generate(
				&plugin.Request{Resolutions: table},
			))
			Expect(string(resp.Files[0].Content)).To(ContainSubstring(
				`lower: float = Field(ge=0, allow_inf_nan=False)`,
			))
		})

		It(
			"Should merge a field's rules with the rules of its type chain",
			func() {
				source := `
				@py output "out"

				Rate float64 {
					@validate min 0
				}

				Decimal = float64 {
					@validate min 0
					@validate max 1
				}

				Name = string {
					@validate max_length 10
				}

				Range struct {
					rate  Rate
					fast  Rate @validate gt 5
					size  Decimal
					half  Decimal @validate max 0.5
					label Name @validate min_length 2
				}
			`
				table, diag := Analyze(source, "range", loader)
				Expect(diag.Ok()).To(BeTrue())
				resp := MustSucceed(typesPlugin.Generate(
					&plugin.Request{Resolutions: table},
				))
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(
					`rate: Rate = Field(ge=0, allow_inf_nan=False)`,
				))
				Expect(content).To(ContainSubstring(
					`fast: Rate = Field(gt=5, allow_inf_nan=False)`,
				))
				Expect(content).To(ContainSubstring(
					`size: Decimal = Field(ge=0, le=1, allow_inf_nan=False)`,
				))
				Expect(content).To(ContainSubstring(
					`half: Decimal = Field(ge=0, le=0.500000, allow_inf_nan=False)`,
				))
				Expect(content).To(ContainSubstring(
					`label: Name = Field(min_length=2, max_length=10)`,
				))
			},
		)

		It(
			"Should emit native Field length constraints, which count code points",
			func() {
				source := `
				@py output "out"

				User struct {
					name string @validate {
						min_length 2
						max_length 64
					}
					alias string? @validate max_length 64
				}
			`
				table, diag := Analyze(source, "user", loader)
				Expect(diag.Ok()).To(BeTrue())
				resp := MustSucceed(typesPlugin.Generate(&plugin.Request{
					Resolutions: table,
				}))
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(
					`name: str = Field(min_length=2, max_length=64)`,
				))
				Expect(content).To(ContainSubstring(
					`alias: str | None = Field(default=None, max_length=64)`,
				))
			},
		)

		It("Should keep wide integer enum values and a non-first default", func() {
			source := `
				@py output "out"

				BaudRate enum {
					baud_1200 = 1200
					baud_19200 = 19200
					baud_230400 = 230400
				}

				Connection struct {
					baud_rate BaudRate = baud_19200
				}
			`
			resp := MustGenerate(source, "serial", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").
				ToContain("class BaudRate(IntEnum):").
				ToContain("baud_230400 = 230400").
				ToContain("baud_rate: BaudRate = BaudRate.baud_19200")
		})

		It("Should generate IntEnum for integer enums", func() {
			source := `
				@py output "out"

				TaskState enum {
					pending = 0
					running = 1
					completed = 2
				}

				Task struct {
					state TaskState
				}
			`
			table, diag := Analyze(source, "task", loader)
			Expect(diag.Ok()).To(BeTrue())

			req := &plugin.Request{
				Resolutions: table,
			}

			resp := MustSucceed(typesPlugin.Generate(req))

			content := string(resp.Files[0].Content)
			Expect(content).To(ContainSubstring(`from enum import IntEnum`))
			Expect(content).To(ContainSubstring(`class TaskState(IntEnum):`))
			Expect(content).To(ContainSubstring(`pending = 0`))
			Expect(content).To(ContainSubstring(`running = 1`))
			Expect(content).To(ContainSubstring(`completed = 2`))
			Expect(content).To(ContainSubstring(`state: TaskState`))
		})

		It("Should generate Literal type for string enums", func() {
			source := `
				@py output "out"

				DataType enum {
					float32 = "float32"
					float64 = "float64"
					int32 = "int32"
				}

				Telem struct {
					data_type DataType
				}
			`
			table, diag := Analyze(source, "telem", loader)
			Expect(diag.Ok()).To(BeTrue())

			req := &plugin.Request{
				Resolutions: table,
			}

			resp := MustSucceed(typesPlugin.Generate(req))

			content := string(resp.Files[0].Content)
			Expect(content).To(ContainSubstring(`from typing import Literal`))
			Expect(
				content,
			).To(ContainSubstring(`DATA_TYPE_FLOAT32: Literal["float32"] = "float32"`))
			Expect(
				content,
			).To(ContainSubstring(`DATA_TYPE_FLOAT64: Literal["float64"] = "float64"`))
			Expect(
				content,
			).To(ContainSubstring(`DATA_TYPE_INT32: Literal["int32"] = "int32"`))
			Expect(
				content,
			).To(ContainSubstring(`DataType = Literal["float32", "float64", "int32"]`))
		})

		It(
			"Should emit a string-enum field default as the literal value, not member access",
			func() {
				source := `
				@py output "out"

				Units enum {
					volts = "Volts"
					amps  = "Amps"
				}

				Channel struct {
					units Units = UnitsVolts
				}
			`
				resp := MustGenerate(source, "channel", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(content).To(ContainSubstring(`units: Units = "Volts"`))
				Expect(content).ToNot(ContainSubstring(`default=Units.volts`))
			},
		)

		It(
			"Should emit an int-enum field default as Enum member access",
			func() {
				source := `
				@py output "out"

				Mode enum {
					on   = 0
					off  = 1
				}

				Channel struct {
					mode Mode = ModeOn
				}
			`
				resp := MustGenerate(source, "channel", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(content).To(ContainSubstring(`mode: Mode = Mode.on`))
			},
		)

		It(
			"Should generate an extending enum as the union of its parents",
			func() {
				source := `
				@py output "out"

				XAxisKey enum {
					x1 = "x1"
					x2 = "x2"
				}

				YAxisKey enum {
					y1 = "y1"
					y2 = "y2"
				}

				AxisKey enum extends XAxisKey, YAxisKey {}
			`
				table, diag := Analyze(source, "lineplot", loader)
				Expect(diag.Ok()).To(BeTrue())

				resp := MustSucceed(
					typesPlugin.Generate(&plugin.Request{Resolutions: table}),
				)
				content := string(resp.Files[0].Content)
				Expect(
					content,
				).To(ContainSubstring(`AxisKey = Literal["x1", "x2", "y1", "y2"]`))
			},
		)

		It("Should generate a narrowing enum as a Literal of the kept members", func() {
			source := `
				@py output "out"

				DataType enum {
					float64 = "float64"
					int16   = "int16"
					json    = "json"
				}

				RegisterType enum of DataType {
					int16
					float64
				}
			`
			table, diag := Analyze(source, "modbus", loader)
			Expect(diag.Ok()).To(BeTrue(), diag.String())

			resp := MustSucceed(
				typesPlugin.Generate(&plugin.Request{Resolutions: table}),
			)
			content := string(resp.Files[0].Content)
			Expect(content).To(ContainSubstring(
				`RegisterType = Literal["int16", "float64"]`,
			))
		})

		It(
			"Should generate screaming snake case for multi-word enum names",
			func() {
				source := `
				@py output "out"

				OperationType enum {
					min  = "min"
					max  = "max"
					none = "none"
				}

				Config struct {
					op OperationType
				}
			`
				table, diag := Analyze(source, "config", loader)
				Expect(diag.Ok()).To(BeTrue())

				req := &plugin.Request{
					Resolutions: table,
				}

				resp := MustSucceed(typesPlugin.Generate(req))

				content := string(resp.Files[0].Content)
				Expect(
					content,
				).To(ContainSubstring(`OPERATION_TYPE_MIN: Literal["min"] = "min"`))
				Expect(
					content,
				).To(ContainSubstring(`OPERATION_TYPE_MAX: Literal["max"] = "max"`))
				Expect(
					content,
				).To(ContainSubstring(`OPERATION_TYPE_NONE: Literal["none"] = "none"`))
			},
		)

		Context("primitive type mappings", func() {
			DescribeTable(
				"should generate correct Python type",
				func(oracleType, expectedPyType string) {
					source := `
						@py output "out"

						Test struct {
							field ` + oracleType + `
						}
					`
					resp := MustGenerate(source, "test", loader, typesPlugin)
					ExpectContent(
						resp,
						"types_gen.py",
					).ToContain("field: " + expectedPyType)
				},
				Entry("uuid", "uuid", "UUID"),
				Entry("string", "string", "str"),
				Entry("bool", "bool", "bool"),
				Entry("int8", "int8", "int = Field(ge=-128, le=127)"),
				Entry("int16", "int16", "int = Field(ge=-32768, le=32767)"),
				Entry("int32", "int32", "int = Field(ge=-2147483648, le=2147483647)"),
				Entry(
					"int64",
					"int64",
					"int = Field(ge=-9223372036854775808, le=9223372036854775807)",
				),
				Entry("uint8", "uint8", "int = Field(ge=0, le=255)"),
				Entry("uint16", "uint16", "int = Field(ge=0, le=65535)"),
				Entry("uint32", "uint32", "int = Field(ge=0, le=4294967295)"),
				Entry("uint64", "uint64", "int = Field(ge=0, le=18446744073709551615)"),
				Entry("float32", "float32", "float"),
				Entry("float64", "float64", "float"),
				Entry(
					"record",
					"record",
					"dict[str, JsonValue] = Field(default_factory=dict)",
				),
				Entry("bytes", "bytes", "Bytes"),
				Entry("any", "any", "JsonValue"),
			)

			It(
				"Should write the default before bounds in every field",
				func() {
					source := `
					@py output "out"

					Test struct {
						stated int32 = 1 {
							@validate min 0
							@validate max 3
						}
						implied_min uint8 = 2 {
							@validate max 3
						}
						implied_max int32 = 3 {
							@validate min 1
						}
					}
				`
					resp := MustGenerate(source, "test", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").ToContain(
						`stated: int = Field(default=1, ge=0, le=3)`,
						`implied_min: int = Field(default=2, ge=0, le=3)`,
						`implied_max: int = Field(default=3, ge=1, le=2147483647)`,
					)
				},
			)

			It("Should import Bytes from x.codec", func() {
				source := `
					@py output "out"

					Test struct {
						data bytes
					}
				`
				resp := MustGenerate(source, "test", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(`from x.codec import Bytes`, `data: Bytes`)
			})

			It(
				"Should import JsonValue from pydantic instead of Any",
				func() {
					source := `
					@py output "out"

					Test struct {
						props record
						value any
					}
				`
					resp := MustGenerate(source, "test", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`from pydantic import BaseModel, JsonValue`,
							`props: dict[str, JsonValue]`,
							`value: JsonValue`,
						).
						ToNotContain(`Any`)
				},
			)

			It("Should require a bare any field", func() {
				source := `
					@py output "out"

					Test struct {
						value any
					}
				`
				resp := MustGenerate(source, "test", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").ToContain("    value: JsonValue\n")
			})

			It("Should make an @py optional field optional", func() {
				source := `
					@py output "out"

					Test struct {
						value    any    @py optional
						required any
					}
				`
				resp := MustGenerate(source, "test", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").ToContain(
					"    value: JsonValue | None = None\n",
					"    required: JsonValue\n",
				)
			})
		})

		It("Should handle optional key and password fields", func() {
			source := `
				@py output "out"

				New struct {
					key uuid?
					username string
					password string @validate min_length 1
					first_name string?
					last_name string?
				}
			`
			table, diag := Analyze(source, "user", loader)
			Expect(diag.Ok()).To(BeTrue())

			req := &plugin.Request{
				Resolutions: table,
			}

			resp := MustSucceed(typesPlugin.Generate(req))

			content := string(resp.Files[0].Content)
			Expect(content).To(ContainSubstring(`class New(BaseModel):`))
			Expect(content).To(ContainSubstring(`key: UUID | None = None`))
			Expect(content).To(ContainSubstring(`username: str`))
			Expect(content).To(ContainSubstring(`password: str = Field(min_length=1)`))
			Expect(content).To(ContainSubstring(`first_name: str | None = None`))
			Expect(content).To(ContainSubstring(`last_name: str | None = None`))
		})

		It("Should handle optional types (?)", func() {
			source := `
				@py output "out"

				Device struct {
					key uuid
					name string
					status string?
				}
			`
			table, diag := Analyze(source, "device", loader)
			Expect(diag.Ok()).To(BeTrue())

			req := &plugin.Request{
				Resolutions: table,
			}

			resp := MustSucceed(typesPlugin.Generate(req))

			content := string(resp.Files[0].Content)
			// An optional (?) field becomes T | None = None in Python
			Expect(content).To(ContainSubstring(`status: str | None = None`))
		})

		It("Should handle optional arrays", func() {
			source := `
				@py output "out"

				Policy struct {
					key uuid
					objects uuid[]?
					actions string[]?
				}
			`
			table, diag := Analyze(source, "policy", loader)
			Expect(diag.Ok()).To(BeTrue())

			req := &plugin.Request{
				Resolutions: table,
			}

			resp := MustSucceed(typesPlugin.Generate(req))

			content := string(resp.Files[0].Content)
			// Optional arrays in Python use None default (not default_factory)
			// to distinguish "not provided" from "empty list"
			Expect(content).To(ContainSubstring(`objects: list[UUID] | None = None`))
			Expect(content).To(ContainSubstring(`actions: list[str] | None = None`))
		})

		It("Should handle default values", func() {
			source := `
				@py output "out"

				Config struct {
					enabled bool = false
					retries int32 = 3
				}
			`
			table, diag := Analyze(source, "config", loader)
			Expect(diag.Ok()).To(BeTrue())

			req := &plugin.Request{
				Resolutions: table,
			}

			resp := MustSucceed(typesPlugin.Generate(req))

			content := string(resp.Files[0].Content)
			Expect(content).To(ContainSubstring(`enabled: bool = False`))
			Expect(
				content,
			).To(ContainSubstring(`retries: int = Field(default=3, ge=-2147483648, le=2147483647)`))
		})

		It("Should emit array defaults via default_factory", func() {
			source := `
				@py output "out"

				Config struct {
					empty float64[] = []
					vals  float64[] = [1.5, 2.5]
				}
			`
			resp := MustGenerate(source, "config", loader, typesPlugin)
			content := string(resp.Files[0].Content)
			Expect(
				content,
			).To(ContainSubstring(`empty: list[float] = Field(default_factory=list)`))
			Expect(
				content,
			).To(ContainSubstring(`vals: list[float] = Field(default_factory=lambda: [1.500000, 2.500000])`))
		})

		It("Should emit an array default through an alias", func() {
			source := `
				@py output "out"

				Level enum {
					low  = "low"
					high = "high"
				}

				Levels = Level[]

				Config struct {
					levels Levels = [high]
				}
			`
			resp := MustGenerate(source, "config", loader, typesPlugin)
			content := string(resp.Files[0].Content)
			Expect(
				content,
			).To(ContainSubstring(`levels: Levels = Field(default_factory=lambda: ["high"])`))
		})

		It(
			"Should emit create defaults for string and uuid keys",
			func() {
				source := `
				@py output "out"

				Config struct {
					str_key  string = create
					uuid_key uuid   = create
				}
			`
				resp := MustGenerate(source, "config", loader, typesPlugin)
				content := string(resp.Files[0].Content)
				Expect(
					content,
				).To(ContainSubstring(`str_key: str = Field(default_factory=lambda: str(uuid4()))`))
				Expect(
					content,
				).To(ContainSubstring(`uuid_key: UUID = Field(default_factory=uuid4)`))
			},
		)

		It("Should emit struct defaults via default_factory", func() {
			source := `
				@py output "out"

				Point struct {
					x int32
					y int32
				}

				Config struct {
					p Point = { x = 1, y = 2 }
				}
			`
			resp := MustGenerate(source, "config", loader, typesPlugin)
			content := string(resp.Files[0].Content)
			Expect(
				content,
			).To(ContainSubstring(`default_factory=lambda: Point(x=1, y=2)`))
		})

		It("Should bind a generic struct's type arguments in a struct default", func() {
			source := `
				@py output "out"

				Point struct {
					x int32
				}

				Box struct<T> {
					value T
				}

				Config struct {
					box Box<Point> = { value = { x = 1 } }
				}
			`
			resp := MustGenerate(source, "config", loader, typesPlugin)
			Expect(string(resp.Files[0].Content)).To(ContainSubstring(
				`default_factory=lambda: Box(value=Point(x=1))`,
			))
		})

		It(
			"Should emit an empty record default as default_factory=dict",
			func() {
				source := `
				@py output "out"

				Config struct {
					args record = {}
				}
			`
				resp := MustGenerate(source, "config", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(
					content,
				).To(ContainSubstring(`args: dict[str, JsonValue] = Field(default_factory=dict)`))
			},
		)

		It(
			"Should emit a populated record default as a dict literal",
			func() {
				source := `
				@py output "out"

				Config struct {
					args record = { mode = "fast", retries = 3 }
				}
			`
				resp := MustGenerate(source, "config", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(
					content,
				).To(ContainSubstring(`default_factory=lambda: {"mode": "fast", "retries": 3}`))
			},
		)

		It("Should render each value of a map default against the map value type",
			func() {
				source := `
				@py output "out"

				Mode enum {
					a = 0
					b = 1
				}

				Inner struct {
					x int32
				}

				Duration int64

				Config struct {
					modes  map<string, Mode> = { first = b }
					inners map<string, Inner> = { first = { x = 2 } }
					spans  map<string, Duration> = { first = 5 }
				}
			`
				resp := MustGenerate(source, "config", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").ToContain(
					`default_factory=lambda: {"first": Mode.b}`,
					`default_factory=lambda: {"first": Inner(x=2)}`,
					`default_factory=lambda: {"first": Duration(5)}`,
				)
			},
		)

		It("Should render a nested record default as a dict literal", func() {
			source := `
				@py output "out"

				Config struct {
					args record = { nested = { a = 1, items = [{ b = "c" }] } }
				}
			`
			resp := MustGenerate(source, "config", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				`default_factory=lambda: {"nested": {"a": 1, "items": [{"b": "c"}]}}`,
			)
		})

		It(
			"Should wrap int defaults in distinct type constructor",
			func() {
				source := `
				@py output "out"

				Duration int64

				Config struct {
					timeout Duration = 0
				}
			`
				resp := MustGenerate(source, "config", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(
					content,
				).To(ContainSubstring(`timeout: Duration = Field(default=Duration(0), ge=-9223372036854775808, le=9223372036854775807)`))
			},
		)

		It(
			"Should wrap float defaults in distinct type constructor",
			func() {
				source := `
				@py output "out"

				Rate float64

				Config struct {
					rate Rate = 0.2
				}
			`
				resp := MustGenerate(source, "config", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(content).To(ContainSubstring(`rate: Rate = Rate(0.200000)`))
			},
		)

		It(
			"Should wrap string defaults in distinct type constructor",
			func() {
				source := `
				@py output "out"

				DataType string

				Config struct {
					data_type DataType = "float32"
				}
			`
				resp := MustGenerate(source, "config", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(content).To(ContainSubstring(
					`data_type: DataType = DataType("float32")`,
				))
			},
		)

		It(
			"Should wrap int defaults in cross-namespace distinct type constructor",
			func() {
				loader.Add("schemas/telem", `
				@py output "client/py/synnax/telem"

				TimeSpan int64 {
					@py hand
				}
			`)
				source := `
				import "schemas/telem"

				@py output "client/py/synnax/channel"

				Operation struct {
					duration telem.TimeSpan = 0
				}
			`
				resp := MustGenerate(source, "channel", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(
					content,
				).To(ContainSubstring(`duration: telem.TimeSpan = Field(default=telem.TimeSpan(0), ge=-9223372036854775808, le=9223372036854775807)`))
			},
		)

		It(
			"Should wrap the elements of an array default in the distinct type constructor",
			func() {
				loader.Add("schemas/telem", `
				@py output "client/py/synnax/telem"

				TimeSpan int64 {
					@py hand
				}

				Rate float64 {
					@py hand
				}
			`)
				source := `
				import "schemas/telem"

				@py output "client/py/synnax/channel"

				Operation struct {
					windows telem.TimeSpan[] = [100, 0]
					rates   telem.Rate[] = [2.5]
				}
			`
				resp := MustGenerate(source, "channel", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(content).To(ContainSubstring(
					`default_factory=lambda: [telem.TimeSpan(100), telem.TimeSpan(0)]`,
				))
				Expect(content).To(ContainSubstring(
					`default_factory=lambda: [telem.Rate(2.500000)]`,
				))
			},
		)

		It(
			"Should generate class inheritance for basic struct extension",
			func() {
				source := `
				@py output "out"

				Parent struct {
					name string
					age int32
				}

				Child struct extends Parent {
					email string
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeTrue())

				req := &plugin.Request{
					Resolutions: table,
				}

				resp := MustSucceed(typesPlugin.Generate(req))

				content := string(resp.Files[0].Content)
				// Parent should be a regular class
				Expect(content).To(ContainSubstring(`class Parent(BaseModel):`))
				Expect(content).To(ContainSubstring(`name: str`))
				Expect(
					content,
				).To(ContainSubstring(`age: int = Field(ge=-2147483648, le=2147483647)`))

				// Child should inherit from Parent
				Expect(content).To(ContainSubstring(`class Child(Parent):`))
				Expect(content).To(ContainSubstring(`email: str`))
			},
		)

		It(
			"Should import and qualify a base class defined in another schema module",
			func() {
				loader.Add("schemas/common", `
				@py output "client/py/synnax/common"

				BaseConfig struct {
					enabled bool = false
				}
			`)
				source := `
				import "schemas/common"

				@py output "client/py/synnax/ni"

				ReadConfig struct extends common.BaseConfig {
					rate int32 = 10
				}
			`
				resp := MustGenerate(source, "ni", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(content).To(ContainSubstring(`from synnax import common`))
				Expect(
					content,
				).To(ContainSubstring(`class ReadConfig(common.BaseConfig):`))
			},
		)

		It("Should keep a small float default exact", func() {
			source := `
				@py output "client/py/synnax/wave"

				Wave struct {
					tolerance float64 = 0.0000001
				}
			`
			resp := MustGenerate(source, "wave", loader, typesPlugin)
			content := MustContentOf(resp, "types_gen.py")
			Expect(content).To(ContainSubstring(`tolerance: float = 1e-07`))
		})

		It(
			"Should qualify a union default whose union lives in another module",
			func() {
				loader.Add("schemas/common", `
				@py output "client/py/synnax/common"

				Scale union on type {
					none {}
					linear {
						slope float64 = 1
					}
				}
			`)
				source := `
				import "schemas/common"

				@py output "client/py/synnax/ni"

				Channel struct {
					scale common.Scale = none
				}
			`
				resp := MustGenerate(source, "ni", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(content).To(ContainSubstring(`from synnax import common`))
				Expect(content).To(ContainSubstring(
					`default_factory=lambda: common.NoneScale(type="none")`,
				))
			},
		)

		It(
			"Should inline parent fields when child makes required fields optional",
			func() {
				source := `
				@py output "out"

				Parent struct {
					name string
					age int32
				}

				Child struct extends Parent {
					name string?
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeTrue())

				req := &plugin.Request{
					Resolutions: table,
				}

				resp := MustSucceed(typesPlugin.Generate(req))

				content := string(resp.Files[0].Content)
				// Child should be standalone (no inheritance) since it overrides
				// a required parent field as optional
				Expect(content).To(ContainSubstring(`class Child(BaseModel):`))
				Expect(content).To(ContainSubstring(`name: str | None = None`))
				Expect(
					content,
				).To(ContainSubstring(`age: int = Field(ge=-2147483648, le=2147483647)`))
				Expect(content).NotTo(ContainSubstring(`type: ignore`))
			},
		)
		It(
			"Should inline all parent fields when multiple fields are overridden as optional",
			func() {
				source := `
				@py output "out"

				Parent struct {
					key uuid
					name string
					leaseholder uint12
					is_index bool
				}

				Child struct extends Parent {
					key uuid?
					leaseholder uint12?
					is_index bool?
					extra string
				}
			`
				resp := MustGenerate(source, "test", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				// Child should be standalone with all fields inlined
				Expect(content).To(ContainSubstring(`class Child(BaseModel):`))
				Expect(content).To(ContainSubstring(`key: UUID | None = None`))
				Expect(content).To(ContainSubstring(`name: str`))
				Expect(
					content,
				).To(ContainSubstring(`leaseholder: int | None = Field(default=None, ge=0, le=4095)`))
				Expect(content).To(ContainSubstring(`is_index: bool | None = None`))
				Expect(content).To(ContainSubstring(`extra: str`))
				Expect(content).NotTo(ContainSubstring(`type: ignore`))
			},
		)
		It(
			"Should substitute a generic parent's type arguments into inlined fields",
			func() {
				source := `
				@py output "out"

				Box struct<T> {
					item   T
					hidden bool
				}

				Child struct extends Box<string> {
					hidden bool?
				}
			`
				resp := MustGenerate(source, "test", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").ToContain(
					"class Child(BaseModel):\n    item: str\n",
				)
			},
		)
		It(
			"Should still inherit when child only adds fields without overriding",
			func() {
				source := `
				@py output "out"

				Parent struct {
					name string
					age int32
				}

				Child struct extends Parent {
					email string
					active bool
				}
			`
				resp := MustGenerate(source, "test", loader, typesPlugin)
				content := MustContentOf(resp, "types_gen.py")
				Expect(content).To(ContainSubstring(`class Child(Parent):`))
				Expect(content).To(ContainSubstring(`email: str`))
				Expect(content).To(ContainSubstring(`active: bool`))
				Expect(content).NotTo(ContainSubstring(`type: ignore`))
			},
		)
		It(
			"Should generate multiple inheritance for multiple extends",
			func() {
				source := `
				@py output "out"

				A struct {
					a string
				}

				B struct {
					b int32
				}

				C struct extends A, B {
					c bool
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeTrue())

				req := &plugin.Request{
					Resolutions: table,
				}

				resp := MustSucceed(typesPlugin.Generate(req))

				content := string(resp.Files[0].Content)
				// C should inherit from both A and B using Python multiple inheritance
				Expect(content).To(ContainSubstring(`class C(A, B):`))
				Expect(content).To(ContainSubstring(`c: bool`))
			},
		)

		It("Should handle field omission with multiple extends", func() {
			source := `
				@py output "out"

				A struct {
					a string
					shared string
				}

				B struct {
					b int32
				}

				C struct extends A, B {
					-shared
					c bool
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeTrue())

			req := &plugin.Request{
				Resolutions: table,
			}

			resp := MustSucceed(typesPlugin.Generate(req))

			ExpectContent(resp, "types_gen.py").ToContain(
				`class C(BaseModel):`,
				`a: str`,
				`shared: str | None = Field(default=None, exclude=True)`,
				`b: int = Field(ge=-2147483648, le=2147483647)`,
				`c: bool`,
			)
		})

		It(
			"Should handle three extends with multiple inheritance",
			func() {
				source := `
				@py output "out"

				A struct {
					a string
				}

				B struct {
					b int32
				}

				D struct {
					d bool
				}

				C struct extends A, B, D {
					c float32
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeTrue())

				req := &plugin.Request{
					Resolutions: table,
				}

				resp := MustSucceed(typesPlugin.Generate(req))

				content := string(resp.Files[0].Content)
				// C should inherit from all three parents
				Expect(content).To(ContainSubstring(`class C(A, B, D):`))
				Expect(content).To(ContainSubstring(`c: float`))
			},
		)

		It("Should preserve struct declaration order", func() {
			source := `
				@py output "out"

				Zebra struct {
					name string
				}

				Apple struct {
					color string
				}

				Mango struct {
					ripe bool
				}
			`
			table, diag := Analyze(source, "animals", loader)
			Expect(diag.Ok()).To(BeTrue())

			req := &plugin.Request{
				Resolutions: table,
			}

			resp := MustSucceed(typesPlugin.Generate(req))

			content := string(resp.Files[0].Content)
			zebraIdx := strings.Index(content, "class Zebra")
			appleIdx := strings.Index(content, "class Apple")
			mangoIdx := strings.Index(content, "class Mango")
			Expect(zebraIdx).To(BeNumerically("<", appleIdx))
			Expect(appleIdx).To(BeNumerically("<", mangoIdx))
		})

		It("Should preserve field declaration order", func() {
			source := `
				@py output "out"

				Record struct {
					zebra string
					apple int32
					mango bool
				}
			`
			table, diag := Analyze(source, "order", loader)
			Expect(diag.Ok()).To(BeTrue())

			req := &plugin.Request{
				Resolutions: table,
			}

			resp := MustSucceed(typesPlugin.Generate(req))

			content := string(resp.Files[0].Content)
			zebraIdx := strings.Index(content, "zebra:")
			appleIdx := strings.Index(content, "apple:")
			mangoIdx := strings.Index(content, "mango:")
			Expect(zebraIdx).To(BeNumerically("<", appleIdx))
			Expect(appleIdx).To(BeNumerically("<", mangoIdx))
		})

		Context("@omit directive", func() {
			It("Should skip types with @py hand directive", func() {
				source := `
					@py output "out"

					User struct {
						key uuid
						name string
					}

					InternalState struct {
						cache record
						@py hand
					}
				`
				resp := MustGenerate(source, "user", loader, typesPlugin)
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(`class User(BaseModel):`))
				Expect(content).NotTo(ContainSubstring(`InternalState`))
			})

			It("Should skip enums with @py hand directive", func() {
				source := `
					@py output "out"

					Status enum {
						active = 1
						inactive = 2
					}

					DebugLevel enum {
						verbose = 0
						trace = 1
						@py hand
					}
				`
				resp := MustGenerate(source, "status", loader, typesPlugin)
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(`class Status(IntEnum):`))
				Expect(content).NotTo(ContainSubstring(`DebugLevel`))
			})
		})

		Context("resource with @py hand", func() {
			It(
				"Should generate resource_id even when the struct is omitted",
				func() {
					source := `
					@py output "out"

					Key uuid

					Policy struct {
						key Key @key
						name string
						@py hand
						@resource type "policy"
					}
				`
					resp := MustGenerate(source, "policy", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`from synnax.resource import ID`,
							`TYPE_RESOURCE_ID = ID(type="policy")`,
							`def resource_id(key: Key) -> ID:`,
						).
						ToNotContain(`class Policy`)
				},
			)
		})

		Context("resource on a union", func() {
			It("Should generate resource_id for a union", func() {
				source := `
					@py output "out"

					Key uuid

					Base struct {
						key Key @key
					}

					View union on type extends Base {
						first {
							name string
						}
						second {
							size int32
						}
						@resource type "view"
					}
				`
				resp := MustGenerate(source, "view", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						`TYPE_RESOURCE_ID = ID(type="view")`,
						`def resource_id(key: Key) -> ID:`,
					)
			})
		})

		Context("resource on a union with a split base", func() {
			It(
				"Should generate resource_id when the base has another output",
				func() {
					source := `
					@py output "out"

					Key uuid

					Base struct {
						key Key @key
						@py output "out/base"
					}

					View union on type extends Base {
						first {
							name string
						}
						@resource type "view"
					}
				`
					resp := MustGenerate(source, "view", loader, typesPlugin)
					ExpectContent(resp, "out/types_gen.py").
						ToContain(`TYPE_RESOURCE_ID = ID(type="view")`)
				},
			)
		})

		Context("type aliases", func() {
			It(
				"Should generate TypeAlias for simple type alias",
				func() {
					source := `
					@py output "out"

					UserID = uuid
				`
					resp := MustGenerate(source, "user", loader, typesPlugin)
					content := string(resp.Files[0].Content)
					Expect(content).To(ContainSubstring(`from typing import TypeAlias`))
					Expect(content).To(ContainSubstring(`UserID: TypeAlias = UUID`))
				},
			)

			It("Should generate TypeAlias for distinct type", func() {
				source := `
					@py output "out"

					UserKey uuid
				`
				resp := MustGenerate(source, "user", loader, typesPlugin)
				content := string(resp.Files[0].Content)
				Expect(content).To(ContainSubstring(`from typing import TypeAlias`))
				Expect(content).To(ContainSubstring(`UserKey: TypeAlias = UUID`))
			})
		})

		Context("field omission in extensions", func() {
			It("Should handle field omission with minus prefix", func() {
				source := `
					@py output "out"

					Parent struct {
						name string
						age int32
						status string
					}

					Child struct extends Parent {
						-age
						email string
					}
				`
				resp := MustGenerate(source, "test", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						`class Child(BaseModel):`,
						`age: int | None = Field(default=None, ge=-2147483648, le=2147483647, exclude=True)`,
						`email: str`,
					).
					ToNotContain(`class Child(Parent):`)
			})

			It(
				"Should keep inheritance when every omitted field has a default",
				func() {
					source := `
					@py output "out"

					Parent struct {
						name string
						embedded bool = false
						tags string[]
					}

					Child struct extends Parent {
						-embedded
						-tags
					}
				`
					resp := MustGenerate(source, "test", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").ToContain(
						`class Child(Parent):`,
						`embedded: bool = Field(default=False, exclude=True)`,
						`tags: list[str] = Field(exclude=True, default_factory=list)`,
					)
				},
			)

			It("Should handle multiple field omissions", func() {
				source := `
					@py output "out"

					Parent struct {
						a string
						b string
						c string
						d string
					}

					Child struct extends Parent {
						-a
						-c
						e string
					}
				`
				resp := MustGenerate(source, "test", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").ToContain(
					`class Child(BaseModel):`,
					`a: str | None = Field(default=None, exclude=True)`,
					`b: str`,
					`c: str | None = Field(default=None, exclude=True)`,
					`d: str`,
					`e: str`,
				)
			})
		})

		Context("key hashing", func() {
			It(
				"Should generate __hash__ for a required @key field",
				func() {
					source := `
					@py output "out"

					Key uint32

					Channel struct {
						key Key @key {
							@doc value "is the unique identifier for the channel."
						}
						name string
					}
				`
					resp := MustGenerate(source, "channel", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`from typing import TypeAlias, override as _override`,
							`class Channel(BaseModel):`,
							"@_override\n    def __hash__(self) -> int:",
							`return hash(self.key)`,
						)
				},
			)

			DescribeTable(
				"Should hash by the snake_case name of a mixed-case @key field",
				func(decl string) {
					source := `
					@py output "out"

					` + decl
					resp := MustGenerate(source, "node", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(`node_key: str`, `return hash(self.node_key)`).
						ToNotContain(`self.nodeKey`)
				},
				Entry("standalone struct", `
					Node struct {
						nodeKey string @key
					}
				`),
				Entry("generic struct", `
					Node struct<T> {
						nodeKey string @key
						value T
					}
				`),
				Entry("extending struct", `
					Base struct {
						name string
					}

					Node struct extends Base {
						nodeKey string @key
					}
				`),
			)

			It(
				"Should not generate __hash__ when an override makes the key optional",
				func() {
					source := `
					@py output "out"

					Key uint32

					Channel struct {
						key Key @key {
							@doc value "is the unique identifier for the channel."
						}
						name string
					}

					New struct extends Channel {
						key?
					}
				`
					resp := MustGenerate(source, "channel", loader, typesPlugin)
					content := string(resp.Files[0].Content)
					start := strings.Index(content, "class New")
					Expect(start).To(BeNumerically(">=", 0))
					newClass := content[start:]
					Expect(newClass).To(ContainSubstring(`key: Key | None`))
					Expect(
						newClass,
					).To(ContainSubstring(`key: Is the unique identifier for the channel.`))
					Expect(newClass).NotTo(ContainSubstring(`def __hash__`))
				},
			)
		})

		Context("documentation", func() {
			It(
				"Should generate docstrings and comments from doc domain",
				func() {
					source := `
					@py output "out"

					User struct {
						@doc value "is a representation of a user in the system."

						key uuid @key {
							@doc value "is the unique identifier for the user."
						}

						name string {
							@doc value "is the user's display name."
						}

						age int32
					}
				`
					resp := MustGenerate(source, "user", loader, typesPlugin)
					content := string(resp.Files[0].Content)
					Expect(
						content,
					).To(ContainSubstring(`"""Is a representation of a user in the system.`))
					Expect(content).To(ContainSubstring(`Attributes:`))
					Expect(
						content,
					).To(ContainSubstring(`key: Is the unique identifier for the user.`))
					Expect(
						content,
					).To(ContainSubstring(`name: Is the user's display name.`))
				},
			)
		})

		Context("generic structs", func() {
			It(
				"Should scope a struct's type parameter to its class",
				func() {
					source := `
					@py output "out"

					Response struct<T> {
						data T
						status int32
					}
				`
					resp := MustGenerate(source, "api", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`class Response[T](BaseModel):`,
							`data: T`,
							`status: int = Field(ge=-2147483648, le=2147483647)`,
						).
						ToNotContain(`Generic`, `TypeVar`)
				},
			)

			It(
				"Should bound a bounded type param",
				func() {
					source := `
					@py output "out"

					Container struct<V extends record> {
						value V
					}
				`
					resp := MustGenerate(source, "api", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`class Container[V: dict[str, JsonValue]](BaseModel):`,
							`value: V`,
						)
				},
			)

			It(
				"Should make a field typed as an optional type param optional",
				func() {
					source := `
					@py output "out"

					Status struct<Details?> {
						message string
						details Details
					}
				`
					resp := MustGenerate(source, "api", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`from pydantic import BaseModel, JsonValue`,
							`class Status[Details = JsonValue](BaseModel):`,
							`details: Details | None = None`,
						).
						ToNotContain(`typing_extensions`, `TypeVar`)
				},
			)

			It(
				"Should default an optional bounded type param to its bound",
				func() {
					source := `
					@py output "out"

					Box struct<T? extends string> {
						value T
					}
				`
					resp := MustGenerate(source, "api", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`class Box[T: str = str](BaseModel):`,
						).
						ToNotContain(`JsonValue`)
				},
			)

			It(
				"Should skip type params with defaults in the type parameter list",
				func() {
					source := `
					@py output "out"

					Task struct<C extends record = record> {
						config C
					}
				`
					resp := MustGenerate(source, "api", loader, typesPlugin)
					content := MustContentOf(resp, "types_gen.py")
					Expect(content).To(ContainSubstring(`class Task(BaseModel):`))
					Expect(content).To(ContainSubstring(`config: dict[str, JsonValue]`))
				},
			)

			It(
				"Should generate extends with generic parent and type args",
				func() {
					source := `
					@py output "out"

					Status struct<D> {
						data D
						variant string
					}

					TaskStatus struct extends Status<record> {
						task_key uuid
					}
				`
					resp := MustGenerate(source, "api", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`class Status[D](BaseModel):`,
							`class TaskStatus(Status[dict[str, JsonValue]]):`,
							`task_key: UUID`,
						)
				},
			)
			It(
				"Should propagate type args to fields referencing generic structs",
				func() {
					source := `
					@py output "out"

					State struct<R> {
						resource R
					}

					Transfer struct<R> {
						from_ State<R>?
						to   State<R>?
					}

					Update struct<R> {
						transfers Transfer<R>[]
					}
				`
					resp := MustGenerate(source, "api", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`from_: State[R] | None`,
							`to: State[R] | None`,
							`transfers: list[Transfer[R]] = Field(default_factory=list)`,
						)
				},
			)

			It(
				"Should skip defaulted type args for non-generic structs",
				func() {
					source := `
					@py output "out"

					Details struct<D? = record> {
						data D
					}

					Task struct {
						details Details
					}
				`
					resp := MustGenerate(source, "api", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(`details: Details`).
						ToNotContain(`Details[`)
				},
			)
		})

		Context("same-namespace hand-written reference", func() {
			It("Should import a referenced hand-written struct from its module",
				func() {
					source := `
						@py output "x/py/x/color"

						Color struct {
							r uint8
							@py hand
							@py include "x/py/x/color/color"
						}

						Band struct {
							threshold float64
							color Color
						}
					`
					resp := MustGenerate(source, "color", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(`from x.color.color import Color`, `color: Color`).
						ToNotContain("class Color(")
				})

			It("Should reference a hand-written struct by its import alias",
				func() {
					source := `
						@py output "x/py/x/color"

						Color struct {
							r uint8
							@py hand
							@py include "x/py/x/color/color"
							@py name "rgba"
						}

						Band struct {
							rgba Color
						}
					`
					resp := MustGenerate(source, "color", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`from x.color.color import rgba as rgba_`,
							`rgba: rgba_`,
						)
				})

			It("Should bind a hand-written type and a module of the same name apart",
				func() {
					loader.Add("schemas/status", `
						@py output "client/py/synnax/status"

						Info struct {
							key uuid
						}
					`)
					source := `
						import "schemas/status"

						@py output "client/py/synnax/task"

						Label struct {
							key uuid
							@py hand
							@py include "client/py/synnax/task/label"
							@py name "status"
						}

						Config struct {
							info  status.Info
							label Label
						}
					`
					resp := MustGenerate(source, "task", loader, typesPlugin)
					ExpectContent(resp, "task/types_gen.py").ToContain(
						`from synnax import status`,
						`from synnax.task.label import status as status_`,
						`info: status.Info`,
						`label: status_`,
					)
				})

			It("Should read an ancestor package through its generated module",
				func() {
					loader.Add("schemas/arc", `
						@py output "client/py/synnax/arc"

						Key = uuid
					`)
					source := `
						import "schemas/arc"

						@py output "client/py/synnax/arc/task"

						Config struct {
							arc_key arc.Key
						}
					`
					resp := MustGenerate(source, "arc_task", loader, typesPlugin)
					ExpectContent(resp, "arc/task/types_gen.py").ToContain(
						`from synnax.arc import types_gen`,
						`arc_key: types_gen.Key`,
					)
				})

			It("Should alias a hand-written ancestor type that a declaration shadows",
				func() {
					loader.Add("schemas/arc", `
						@py output "client/py/synnax/arc"

						Key struct {
							value uuid
							@py hand
							@py include "client/py/synnax/arc/key"
						}
					`)
					source := `
						import "schemas/arc"

						@py output "client/py/synnax/arc/task"

						Key = string

						Config struct {
							arc_key arc.Key
						}
					`
					resp := MustGenerate(source, "arc_task", loader, typesPlugin)
					ExpectContent(resp, "arc/task/types_gen.py").ToContain(
						`from synnax.arc.key import Key as Key_`,
						`arc_key: Key_`,
					)
				})

			It("Should read an ancestor package through the configured module name",
				func() {
					loader.Add("schemas/arc", `
						@py output "client/py/synnax/arc"

						Key = uuid
					`)
					source := `
						import "schemas/arc"

						@py output "client/py/synnax/arc/task"

						Config struct {
							arc_key arc.Key
						}
					`
					custom := types.New(types.Options{FilenamePattern: "models.py"})
					resp := MustGenerate(source, "arc_task", loader, custom)
					ExpectContent(resp, "arc/task/models.py").ToContain(
						`from synnax.arc import models`,
						`arc_key: models.Key`,
					)
				})

			It("Should read a hand-written ancestor type from its include module",
				func() {
					loader.Add("schemas/arc", `
						@py output "client/py/synnax/arc"

						Key struct {
							value uuid
							@py hand
							@py include "client/py/synnax/arc/key"
						}
					`)
					source := `
						import "schemas/arc"

						@py output "client/py/synnax/arc/task"

						Config struct {
							arc_key arc.Key
						}
					`
					resp := MustGenerate(source, "arc_task", loader, typesPlugin)
					ExpectContent(resp, "arc/task/types_gen.py").
						ToContain(`from synnax.arc.key import Key`, `arc_key: Key`).
						ToNotContain("from synnax import arc\n")
				})

			DescribeTable(
				"Should bind a hand-written type apart from a generated import",
				func(name, imported, field string) {
					source := `
						@py output "x/py/x/color"

						Color struct {
							r uint8
							@py hand
							@py include "x/py/x/color/color"
							@py name "` + name + `"
						}

						Band struct {
							key   uuid
							color Color
						}
					`
					resp := MustGenerate(source, "color", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").ToContain(
						imported,
						`from x.color.color import `+name+` as `+name+`_`,
						field,
						`color: `+name+`_`,
					)
				},
				Entry("named like the uuid import", "UUID",
					`from uuid import UUID`, `key: UUID`),
				Entry("named like the pydantic base class", "BaseModel",
					`from pydantic import BaseModel`, `class Band(BaseModel):`),
			)

			It("Should bind a hand-written type apart from a TypeVar of the same name",
				func() {
					source := `
						@py output "x/py/x/color"

						Color struct {
							r uint8
							@py hand
							@py include "x/py/x/color/color"
						}

						Box struct<Color> {
							value Color
						}

						Band struct {
							color Color
						}
					`
					resp := MustGenerate(source, "color", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").ToContain(
						`from x.color.color import Color as Color_`,
						`class Box[Color](BaseModel):`,
						`value: Color`,
						`color: Color_`,
					)
				},
			)

			It("Should import the variant a hand-written union default names",
				func() {
					source := `
						@py output "x/py/x/color"

						Scale union on type {
							none {}
							linear {
								slope float64
							}
							@py hand
							@py include "x/py/x/color/scale"
						}

						Band struct {
							scale  Scale = none
							linear Scale = { type = "linear", slope = 2 }
						}
					`
					resp := MustGenerate(source, "color", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`from x.color.scale import Scale`,
							`from x.color.scale import NoneScale`,
							`from x.color.scale import LinearScale`,
							`default_factory=lambda: NoneScale(type="none")`,
							`default_factory=lambda: LinearScale(type="linear", slope=2)`,
						)
				})

			It("Should import a hand-written struct that an alias names",
				func() {
					source := `
						@py output "x/py/x/color"

						Color struct {
							r uint8
							@py hand
							@py include "x/py/x/color/color"
						}

						Shade = Color
					`
					resp := MustGenerate(source, "color", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(`from x.color.color import Color`, `Shade`)
				})

			It("Should fail when a referenced hand-written struct declares no module",
				func() {
					source := `
						@py output "x/py/x/color"

						Color struct {
							r uint8
							@py hand
						}

						Band struct {
							color Color
						}
					`
					req := MustGenerateRequest(source, "color", loader)
					Expect(typesPlugin.Generate(req)).Error().To(MatchError(
						ContainSubstring(
							"types with no generated Python declaration need a " +
								"@py include module: color.Color",
						),
					))
				})
		})

		Context("schemas that share an output", func() {
			It("Should declare the enums of each schema that no field names", func() {
				loader.Add("schemas/synnax/thing", `
					Shade enum {
						light = "light"
					}

					Plan struct {
						key string

						@py output "client/py/synnax/thing"
					}
				`)
				loader.Add("schemas/synnax/thing_api", `
					Mode enum {
						fast = "fast"
					}

					Request struct {
						name string

						@py output "client/py/synnax/thing"
					}
				`)
				resp := MustGenerateMulti(loader, typesPlugin)
				ExpectContent(resp, "client/py/synnax/thing/types_gen.py").ToContain(
					`Shade = Literal["light"]`,
					`Mode = Literal["fast"]`,
				)
			})

			It("Should reference each type of the output with no import", func() {
				loader.Add("schemas/synnax/thing", `
					@py output "client/py/synnax/thing"

					Kind enum {
						solid = "solid"
						empty = "empty"
					}

					Plan struct {
						kind Kind
					}
				`)
				loader.Add("schemas/synnax/thing_api", `
					import "schemas/synnax/thing"

					@py output "client/py/synnax/thing"

					Change struct {
						name string
					}

					Request struct {
						change Change
						plan   thing.Plan
						kind   thing.Kind
					}
				`)
				resp := MustGenerateMulti(loader, typesPlugin)
				ExpectContent(resp, "client/py/synnax/thing/types_gen.py").
					ToContain("change: Change", "plan: Plan", "kind: Kind").
					ToNotContain("from synnax.thing import", "types_gen.")
			})
		})

		Context("schemas with the same filename", func() {
			It("Should import types from a schema with the same filename", func() {
				loader.Add("schemas/x/color", `
					@py output "x/py/x/color"

					Color struct {
						r uint8

						@py hand
						@py include "x/py/x/color/color"
					}

					Stop struct {
						position float32
					}
				`)
				loader.Add("schemas/synnax/color", `
					import "schemas/x/color"

					@py output "client/py/synnax/color"

					Named struct {
						light color.Color
						stop  color.Stop
					}
				`)
				resp := MustGenerateMulti(loader, typesPlugin)
				ExpectContent(resp, "client/py/synnax/color/types_gen.py").
					ToContain(
						"from x import color",
						"light: color.Color",
						"stop: color.Stop",
					)
			})
		})

		Context("cross-namespace references", func() {
			BeforeEach(func() {
				loader.Add("schemas/status", `
					@py output "client/py/synnax/status"

					StatusCode enum {
						ok = 0
						error = 1
					}

					StatusInfo struct {
						code StatusCode
						message string
					}

					Details struct {
						running bool = false
					}
				`)
			})

			It("Should import cross-namespace struct reference", func() {
				source := `
					import "schemas/status"

					@py output "client/py/synnax/task"

					Task struct {
						key uuid
						info status.StatusInfo
					}
				`
				resp := MustGenerate(source, "task", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						`from synnax import status`,
						`info: status.StatusInfo`,
					)
			})

			It("Should import cross-namespace enum reference", func() {
				source := `
					import "schemas/status"

					@py output "client/py/synnax/task"

					Task struct {
						key uuid
						code status.StatusCode
					}
				`
				resp := MustGenerate(source, "task", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						`from synnax import status`,
						`code: status.StatusCode`,
					)
			})

			It(
				"Should qualify cross-namespace struct default with its module alias",
				func() {
					source := `
					import "schemas/status"

					@py output "client/py/synnax/task"

					Task struct {
						key uuid
						details status.Details = {}
					}
				`
					resp := MustGenerate(source, "task", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`from synnax import status`,
							`details: status.Details = Field(default_factory=lambda: status.Details())`,
						)
				},
			)

			It(
				"Should alias module import when it conflicts with a field name",
				func() {
					source := `
					import "schemas/status"

					@py output "client/py/synnax/task"

					Task struct {
						key uuid
						status status.StatusInfo
					}
				`
					resp := MustGenerate(source, "task", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`from synnax import status as status_`,
							`status: status_.StatusInfo`,
						)
				},
			)
		})

		Context("reserved keywords", func() {
			It(
				"Should escape Python reserved keyword field names with alias",
				func() {
					source := `
					@py output "out"

					Transfer struct {
						from string?
						to string?
					}
				`
					resp := MustGenerate(source, "control", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`from pydantic import BaseModel, Field, ConfigDict`,
							`model_config = ConfigDict(populate_by_name=True)`,
							`from_: str | None = Field(default=None, alias="from")`,
							`to: str | None = None`,
						)
				},
			)

			It("Should escape required keyword field", func() {
				source := `
					@py output "out"

					Example struct {
						from string
						name string
					}
				`
				resp := MustGenerate(source, "example", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						`from_: str = Field(alias="from")`,
						`name: str`,
						`model_config = ConfigDict(populate_by_name=True)`,
					)
			})

			DescribeTable("Should escape a field that shadows a BaseModel attribute",
				func(field string) {
					source := `
					@py output "out"

					Example struct {
						` + field + ` string
						name string
					}
				`
					resp := MustGenerate(source, "example", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							field+`_: str = Field(alias="`+field+`")`,
							`name: str`,
							`model_config = ConfigDict(populate_by_name=True)`,
						)
				},
				Entry("an ABCMeta method", "register"),
				Entry("a deprecated v1 method", "validate"),
				Entry("a model attribute", "model_config"),
			)

			It("Should clear the protected namespaces of a model_dump field", func() {
				source := `
					@py output "out"

					Example struct {
						model_dump string
					}
				`
				resp := MustGenerate(source, "example", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						`model_dump_: str = Field(alias="model_dump")`,
						`model_config = ConfigDict(populate_by_name=True, protected_namespaces=())`,
					)
			})
		})

		Context("field name casing", func() {
			It(
				"Should snake_case PascalCase, acronym, and camelCase field names",
				func() {
					source := `
					@py output "out"

					Output struct {
						WASM bytes
						OutputMemoryBases map<string, uint32>
						nodeKey string
					}
				`
					resp := MustGenerate(source, "compiler", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`wasm: Bytes`,
							`output_memory_bases: dict[str, `+
								`Annotated[int, Field(ge=0, le=4294967295)]]`,
							`node_key: str`,
						).
						ToNotContain("WASM:", "OutputMemoryBases:", "nodeKey:")
				},
			)

			It("Should escape a snake_cased keyword field", func() {
				source := `
					@py output "out"

					Example struct {
						From string
					}
				`
				resp := MustGenerate(source, "example", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(`from_: str = Field(alias="from")`)
			})
		})

		Context("typedef with non-primitive base", func() {
			It(
				"Should generate TypeAlias for distinct typedef referencing another typedef",
				func() {
					source := `
					@py output "out"

					BaseID uuid

					UserID = BaseID
				`
					resp := MustGenerate(source, "user", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`BaseID: TypeAlias = UUID`,
							`UserID: TypeAlias = BaseID`,
						)
				},
			)

			It(
				"Should generate TypeAlias referencing another distinct type in same namespace",
				func() {
					source := `
					@py output "out"

					Key uuid

					UserKey = Key
				`
					resp := MustGenerate(source, "user", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`Key: TypeAlias = UUID`,
							`UserKey: TypeAlias = Key`,
						)
				},
			)

			It(
				"Should import a distinct base declared in another schema by its module",
				func() {
					loader.Add("schemas/channel", `
@py output "client/py/synnax/channel"

Key uint32
`)
					source := `
import "schemas/channel"

@py output "client/py/synnax/rack"

ChannelKey channel.Key
`
					resp := MustGenerate(source, "rack", loader, typesPlugin)
					ExpectContent(resp, "rack/types_gen.py").
						ToContain(
							"from synnax import channel\n",
							"ChannelKey: TypeAlias = channel.Key\n",
						).
						ToNotContain("from synnax.channel import channel")
				},
			)
			It("Should name the enum or struct that a distinct type is over", func() {
				source := `
				@py output "out"

				Kind enum {
					a = "a"
					b = "b"
				}

				Point struct {
					x float64
				}

				Mode Kind

				Position Point
			`
				resp := MustGenerate(source, "pos", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						"Mode: TypeAlias = Kind\n",
						"Position: TypeAlias = Point\n",
					).
					ToNotContain("TypeAlias = Any")
			})
			It(
				"Should emit a distinct type after a same-file type argument of its base",
				func() {
					loader.Add("schemas/other", `
@py output "client/py/synnax/other"

Point struct<T> {
    x T
}
`)
					source := `
import "schemas/other"

@py output "client/py/synnax/pos"

Position other.Point<Kind>

Kind enum {
    a = "a"
    b = "b"
}
`
					resp := MustGenerate(source, "pos", loader, typesPlugin)
					ExpectContent(resp, "pos/types_gen.py").
						ToContain("Position: TypeAlias = other.Point[Kind]\n").
						ToPreserveOrder("Kind = ", "Position: TypeAlias")
				},
			)
			It(
				"Should emit model_rebuild() for a struct that names itself only through a type argument",
				func() {
					loader.Add("schemas/other", `
@py output "client/py/synnax/other"

Box struct<T> {
    value T
}
`)
					source := `
import "schemas/other"

@py output "client/py/synnax/tree"

Tree struct {
    box other.Box<Tree>?
}
`
					resp := MustGenerate(source, "tree", loader, typesPlugin)
					ExpectContent(resp, "tree/types_gen.py").
						ToContain("Tree.model_rebuild()").
						ToPreserveOrder("class Tree(BaseModel):", "Tree.model_rebuild()")
				},
			)
		})

		Context("generic alias with nil type argument", func() {
			It(
				"Should drop a nil type arg so the generic uses its default",
				func() {
					loader.Add("schemas/status", `
@py output "client/py/synnax/status"

Status struct<Details?> {
    variant string
    message string
    details Details?
}
`)

					source := `
import "schemas/status"

@py output "client/py/synnax/channel"

ChannelStatus = status.Status<nil>
`
					resp := MustGenerate(source, "channel", loader, typesPlugin)
					ExpectContent(resp, "channel/types_gen.py").
						ToContain(
							"ChannelStatus: TypeAlias = status.Status\n",
						).
						ToNotContain(`status.Status[None]`)
				},
			)
		})

		Context("fixed-size arrays", func() {
			It(
				"Should generate Tuple type for fixed-size arrays",
				func() {
					source := `
					@py output "out"

					Point struct {
						coords float64[3]
					}
				`
					resp := MustGenerate(source, "geo", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(`Tuple[float, float, float]`)
				},
			)

			It(
				"Should require a fixed-size array field with no default",
				func() {
					source := `
					@py output "out"

					Pair = uint8[2]

					Point struct {
						coords float64[3]
						pair   Pair
					}
				`
					resp := MustGenerate(source, "geo", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							"coords: Tuple[float, float, float]\n",
							"pair: Pair\n",
						).
						ToNotContain("default_factory=list")
				},
			)

			It(
				"Should require a field typed by a fixed-size array type parameter",
				func() {
					source := `
					@py output "out"

					Bounded struct<T extends uint8[2]> {
						pair T
					}

					Defaulted struct<T = uint8[2]> {
						pair T
					}
				`
					resp := MustGenerate(source, "geo", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain("pair: T\n").
						ToNotContain("default_factory=list")
				},
			)

			It(
				"Should default a fixed-size array field to a tuple",
				func() {
					source := `
					@py output "out"

					Point struct {
						coords float64[3] = [1.5, 2.5, 3.5]
						one    int32[1] = [7]
					}
				`
					resp := MustGenerate(source, "geo", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							"coords: Tuple[float, float, float] = "+
								"(1.500000, 2.500000, 3.500000)\n",
							"le=2147483647)]] = (7,)\n",
						)
				},
			)
		})

		Context("@py name directive", func() {
			It("Should override struct name in Python output", func() {
				source := `
					@py output "out"

					GoTask struct {
						key uuid
						name string
						@py name "Task"
					}
				`
				resp := MustGenerate(source, "task", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(`class Task(BaseModel):`).
					ToNotContain(`class GoTask`)
			})

			It(
				"Should apply name override to self-referential fields",
				func() {
					source := `
					@py output "out"

					Base struct {
						key uuid
						name string
					}

					APIRange struct extends Base {
						parent APIRange?
						@py name "Payload"
					}
				`
					resp := MustGenerate(source, "ranger", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(`class Payload(Base):`).
						ToContain(`parent: Payload | None`).
						ToNotContain(`APIRange`)
				},
			)

			It("Should declare an enum under its Python name", func() {
				source := `
					@py output "out"

					Mode enum {
						on = 1
						off = 2
						@py name "PyMode"
					}

					Kind enum {
						a = "a"
						@py name "PyKind"
					}

					Thing struct {
						mode Mode
						kind Kind
					}
				`
				resp := MustGenerate(source, "thing", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						`class PyMode(IntEnum):`,
						`PY_KIND_A: Literal["a"] = "a"`,
						`PyKind = Literal["a"]`,
						`mode: PyMode`,
						`kind: PyKind`,
					).
					ToNotContain("class Mode(", "\nKind = Literal")
			})

			It("Should declare a type definition under its Python name", func() {
				source := `
					@py output "out"

					Key uint32 {
						@py name "PyKey"
					}

					Keys = Key[] {
						@py name "PyKeys"
					}

					Wrapped Key {
						@py name "PyWrapped"
					}

					Thing struct {
						key Key
						keys Keys
						wrapped Wrapped
					}
				`
				resp := MustGenerate(source, "thing", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						`PyKey: TypeAlias = int`,
						`PyKeys: TypeAlias = list[`,
						`PyWrapped: TypeAlias = PyKey`,
						`key: PyKey`,
						`keys: PyKeys`,
						`wrapped: PyWrapped`,
					).
					ToNotContain("\nKey: TypeAlias", "\nKeys: TypeAlias")
			})

			It("Should bind a type parameter to the Python name of its bound", func() {
				source := `
					@py output "out"

					Mode enum {
						on = 1
						@py name "PyMode"
					}

					Holder struct<M extends Mode> {
						mode M
					}
				`
				resp := MustGenerate(source, "thing", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(`class Holder[M: PyMode](BaseModel):`)
			})
		})

		Context("string default values", func() {
			It("Should generate Field with string default", func() {
				source := `
					@py output "out"

					Config struct {
						mode string = "normal"
					}
				`
				resp := MustGenerate(source, "config", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(`mode: str = "normal"`)
			})
		})

		Context("bytes default values", func() {
			It("Should generate the empty bytes literal", func() {
				source := `
					@py output "out"

					Config struct {
						data bytes = ""
					}
				`
				resp := MustGenerate(source, "config", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(`data: Bytes = b""`)
			})
		})

		Context("constrained type param with enum", func() {
			It("Should use enum name as TypeVar bound", func() {
				source := `
					@py output "out"

					Priority enum {
						low = 0
						medium = 1
						high = 2
					}

					Ranked struct<P extends Priority> {
						priority P
						name string
					}
				`
				resp := MustGenerate(source, "api", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						`class Ranked[P: Priority](BaseModel):`,
					)
			})
		})

		Context("constrained type param with struct", func() {
			It("Should use struct name as the type param bound", func() {
				source := `
					@py output "out"

					Base struct {
						id uuid
					}

					Collection struct<T extends Base> {
						items T[]
					}
				`
				resp := MustGenerate(source, "api", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").
					ToContain(
						`class Collection[T: Base](BaseModel):`,
					)
			})
		})

		It(
			"Should scope same-named type params with different defaults to each class",
			func() {
				source := `
					@py output "out"

					Required struct<T> {
						value T
					}

					Optional struct<T?> {
						value T
					}
				`
				resp := MustGenerate(source, "api", loader, typesPlugin)
				ExpectContent(resp, "types_gen.py").ToContain(
					`class Required[T](BaseModel):`,
					`class Optional[T = JsonValue](BaseModel):`,
				)
			},
		)

		Context("constrained type param with comparable", func() {
			It(
				"Should not emit a bound and should not import Any",
				func() {
					source := `
					@py output "out"

					State struct<R extends comparable> {
						resource R
						name string
					}
				`
					resp := MustGenerate(source, "api", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(
							`class State[R](BaseModel):`,
						).
						ToNotContain(`Any`, `typing_extensions`, `TypeVar`)
				},
			)
		})

		Context("enum variant defaults", func() {
			It(
				"Should generate default for same-namespace enum variant",
				func() {
					source := `
					@py output "out"

					Mode enum {
						automatic = 0
						manual    = 1
					}

					Config struct {
						mode Mode = ModeAutomatic
					}
				`
					resp := MustGenerate(source, "config", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(`mode: Mode = Mode.automatic`)
				},
			)

			It(
				"Should generate default for cross-namespace enum variant",
				func() {
					loader.Add("schemas/control", `
					@py output "client/py/synnax/x/control"

					Concurrency enum {
						exclusive = 0
						shared    = 1
					}
				`)
					source := `
					import "schemas/control"

					@py output "client/py/synnax/channel"

					Channel struct {
						concurrency control.Concurrency = control.ConcurrencyExclusive
					}
				`
					resp := MustGenerate(source, "channel", loader, typesPlugin)
					ExpectContent(resp, "types_gen.py").
						ToContain(`concurrency: control.Concurrency = control.Concurrency.exclusive`)
				},
			)
		})
	})
})

var _ = Describe("Python Union Generation", func() {
	var (
		loader      *MockFileLoader
		typesPlugin *types.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		typesPlugin = types.New(types.DefaultOptions())
	})

	It("Should generate a Pydantic discriminated union", func() {
		source := `
			@py output "out"

			LinearParams struct { slope float64 }
			NoneParams struct {}

			Scale union on type {
				linear LinearParams
				none NoneParams
			}
		`
		resp := MustGenerate(source, "ni", loader, typesPlugin)
		ExpectContent(resp, "types_gen.py").
			ToContain(
				`from typing import Annotated, Literal`,
				`from pydantic import BaseModel, Field`,
				`class LinearScale(LinearParams):`,
				`type: Literal["linear"]`,
				`class NoneScale(NoneParams):`,
				`type: Literal["none"]`,
				`Scale = Annotated[`,
				`LinearScale | NoneScale,`,
				`Field(discriminator="type"),`,
			)
	})

	It("Should keep literal discriminators for a borrowed enum", func() {
		source := `
			@py output "out"

			Method enum {
				password = "password"
			}
			Credentials struct { username string }

			Proof union on method Method {
				password Credentials
			}
		`
		resp := MustGenerate(source, "auth", loader, typesPlugin)
		ExpectContent(resp, "types_gen.py").
			ToContain(
				`Method = Literal["password"]`,
				`method: Literal["password"] = "password"`,
				`Field(discriminator="method"),`,
			)
	})

	It(
		"Should alias pydantic's Field when a union is named Field",
		func() {
			source := `
			@py output "out"

			Binary struct { start int32 = 0 }
			Tagged struct { tag string }

			Field union on encoding {
				binary Binary
				tagged Tagged
			}

			Message struct { fields Field[] }
		`
			resp := MustGenerate(source, "library", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").
				ToContain(
					`from pydantic import BaseModel, Field as PydanticField`,
					`PydanticField(discriminator="encoding"),`,
					`fields: list[Field] = PydanticField(default_factory=list)`,
				)
		},
	)

	It(
		"Should use the alias of pydantic's Field in a bounded list element",
		func() {
			source := `
			@py output "out"

			Binary struct { start int32 = 0 }
			Tagged struct { tag string }

			Field union on encoding {
				binary Binary
				tagged Tagged
			}

			Message struct { counts uint8[] }
		`
			resp := MustGenerate(source, "library", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").
				ToContain(
					`from pydantic import BaseModel, Field as PydanticField`,
					`counts: list[Annotated[int, PydanticField(ge=0, le=255)]]`,
				).
				ToNotContain(`Annotated[int, Field(`)
		},
	)

	It(
		"Should declare inline variant fields directly on the variant model",
		func() {
			source := `
			@py output "out"

			TabBase struct { key string }
			Labeled struct { label string }

			Tab union on variant extends TabBase {
				view extends Labeled {
					type string
				}
				empty {}
			}
		`
			resp := MustGenerate(source, "panel", loader, typesPlugin)
			content := ExpectContent(resp, "types_gen.py")
			content.ToContain(
				`class ViewTab(TabBase, Labeled):`,
				`variant: Literal["view"]`,
				`type: str`,
				`class EmptyTab(TabBase):`,
				`variant: Literal["empty"]`,
			)
			content.ToNotContain("TabViewPayload")
		},
	)

	It(
		"Should let an inline variant field with a keyword alias be set by name",
		func() {
			source := `
			@py output "out"

			XY struct {
				x float64
				y float64
			}

			Motion union on type {
				move {
					from XY
					to   XY
				}
			}
		`
			resp := MustGenerate(source, "symbol", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").
				ToContain(
					"class MoveMotion(BaseModel):\n"+
						"    model_config = ConfigDict(populate_by_name=True)\n\n"+
						`    type: Literal["move"] = "move"`,
					`from_: XY = Field(alias="from")`,
					"from pydantic import ",
					"ConfigDict",
				)
		},
	)

	It(
		"Should keep the wire name of a discriminator that a keyword escapes",
		func() {
			source := `
			@py output "out"

			Scale union on from {
				linear { slope float64 }
			}
		`
			resp := MustGenerate(source, "scale", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").
				ToContain(
					"    model_config = ConfigDict(populate_by_name=True)\n\n"+
						`    from_: Literal["linear"] = Field(default="linear", alias="from")`,
					`Field(discriminator="from_")`,
				)
		},
	)

	It(
		"Should unprotect Pydantic namespaces on an inline variant field",
		func() {
			source := `
			@py output "out"

			Export union on type {
				file {
					model_dump_mode string
				}
			}
		`
			resp := MustGenerate(source, "symbol", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").
				ToContain(
					"class FileExport(BaseModel):\n"+
						"    model_config = ConfigDict(protected_namespaces=())\n\n"+
						`    type: Literal["file"] = "file"`,
					"model_dump_mode: str",
					"ConfigDict",
				)
		},
	)

	It(
		"Should flatten a base a variant omits a field from",
		func() {
			source := `
			@py output "out"

			BaseAIChan struct {
				port int32
				enabled bool
			}

			AIChannel union on type extends BaseAIChan {
				ai_voltage { minVal float64 }
				ai_temp_builtin {
					-port
					units string
				}
			}
		`
			resp := MustGenerate(source, "ni", loader, typesPlugin)
			content := MustContentOf(resp, "types_gen.py")
			Expect(content).
				To(ContainSubstring("class AITempBuiltinChannel(BaseModel):"))
			Expect(content).To(ContainSubstring("class AIVoltageChannel(BaseAIChan):"))
		},
	)

	It(
		"Should inherit the union base and the payload in every variant, not flatten",
		func() {
			source := `
			@py output "out"

			BaseAIChan struct {
				port int32
				enabled bool
			}
			VoltageFields struct { minVal float64 }

			AIChannel union on type extends BaseAIChan {
				ai_voltage VoltageFields
			}
		`
			resp := MustGenerate(source, "ni", loader, typesPlugin)
			content := MustContentOf(resp, "types_gen.py")
			// The variant inherits BaseAIChan + VoltageFields and declares only the
			// discriminator, so the shared fields are not duplicated into it.
			Expect(
				content,
			).To(ContainSubstring("class AIVoltageChannel(BaseAIChan, VoltageFields):\n    type: Literal[\"ai_voltage\"] = \"ai_voltage\"\n"))
			Expect(content).To(ContainSubstring(`enabled: bool`))
			Expect(content).To(ContainSubstring(`min_val: float`))
		},
	)

	It(
		"Should inherit a union base class imported from another module",
		func() {
			loader.Add("schemas/common", `
			@py output "client/py/synnax/common"

			BaseAIChan struct {
				port int32
				enabled bool
			}
		`)
			source := `
			import "schemas/common"

			@py output "client/py/synnax/ni"

			VoltageFields struct { minVal float64 }

			AIChannel union on type extends common.BaseAIChan {
				ai_voltage VoltageFields
			}
		`
			resp := MustGenerate(source, "ni", loader, typesPlugin)
			content := MustContentOf(resp, "ni/types_gen.py")
			Expect(content).To(ContainSubstring(`from synnax import common`))
			Expect(content).To(ContainSubstring(
				"class AIVoltageChannel(common.BaseAIChan, VoltageFields):" +
					"\n    type: Literal[\"ai_voltage\"] = \"ai_voltage\"\n",
			))
		},
	)

	It("Should resolve a union-typed field to the union alias", func() {
		source := `
			@py output "out"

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
		resp := MustGenerate(source, "ni", loader, typesPlugin)
		ExpectContent(resp, "types_gen.py").
			ToContain(`custom_scale: Scale`)
	})

	It("Should emit pass for an empty variant struct", func() {
		source := `
			@py output "out"

			NoneParams struct {}
			LinearParams struct { slope float64 }

			Scale union on type {
				none NoneParams
				linear LinearParams
			}
		`
		resp := MustGenerate(source, "ni", loader, typesPlugin)
		ExpectContent(resp, "types_gen.py").
			ToContain("class NoneParams(BaseModel):", "    pass")
	})
})

var _ = Describe("Python Union Field & Variant Coverage", func() {
	var (
		loader      *MockFileLoader
		typesPlugin *types.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		typesPlugin = types.New(types.DefaultOptions())
	})

	source := `
		@py output "out"

		LinearParams struct {
			slope float64 {
				@doc value "the slope multiplier."
			}
		}
		NoneParams struct {}

		Scale union on type {
			linear LinearParams {
				@doc value "a linear scale."
			}
			none NoneParams

			@doc value "determines how raw values are transformed."
		}

		Channel struct {
			scales Scale[]
		}
	`

	It(
		"Should render the union doc as a comment above the Annotated alias",
		func() {
			resp := MustGenerate(source, "ni", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				"# Determines how raw values are transformed.\nScale = Annotated[",
			)
		},
	)

	It(
		"Should keep field docs on the payload class and only a summary on the variant",
		func() {
			resp := MustGenerate(source, "ni", loader, typesPlugin)
			content := MustContentOf(resp, "types_gen.py")
			// Field docs live on the payload class (its Attributes), documented once.
			Expect(content).To(ContainSubstring("class LinearParams(BaseModel):"))
			Expect(content).To(ContainSubstring("slope: The slope multiplier."))
			// The variant inherits the payload and carries only its own summary,
			// so the field docs are not duplicated onto it.
			Expect(
				content,
			).To(ContainSubstring("class LinearScale(LinearParams):\n    \"\"\"A linear scale.\n    \"\"\"\n    type: Literal[\"linear\"] = \"linear\"\n"))
		},
	)

	It(
		"Should resolve an array-of-union field to a list of the alias",
		func() {
			resp := MustGenerate(source, "ni", loader, typesPlugin)
			ExpectContent(
				resp,
				"types_gen.py",
			).ToContain("scales: list[Scale] = Field(default_factory=list)")
		},
	)

	It(
		"Should default a union-typed field to a factory constructing the variant",
		func() {
			withDefault := source + `
			Item struct { scale Scale = none }
		`
			resp := MustGenerate(withDefault, "ni", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				`default_factory=lambda: NoneScale(type="none")`,
			)
		},
	)

	It(
		"Should default a union-typed field from a struct literal to its variant",
		func() {
			withDefault := source + `
			Item struct { scale Scale = { type = "linear", slope = 2 } }
		`
			resp := MustGenerate(withDefault, "ni", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				`default_factory=lambda: LinearScale(type="linear", slope=2)`,
			)
		},
	)

	DescribeTable(
		"Should panic on an invalid union default",
		func(literal, message string) {
			withDefault := source + "\nItem struct { scale Scale = " + literal + " }\n"
			Expect(func() {
				MustGenerate(withDefault, "ni", loader, typesPlugin)
			}).To(PanicWith(ContainSubstring(message)))
		},
		Entry(
			"without its discriminator",
			"{ slope = 2 }",
			"does not set its discriminator type",
		),
		Entry(
			"with an unknown variant",
			`{ type = "cubic" }`,
			`names unknown variant "cubic"`,
		),
	)

	It(
		"Should alias a module import that an inline variant field shadows",
		func() {
			loader.Add("schemas/status", `
				@py output "client/py/synnax/status"

				Info struct {
					key uuid
				}
			`)
			source := `
				import "schemas/status"

				@py output "client/py/synnax/task"

				Config union on variant {
					tracked {
						status status.Info
					}
				}
			`
			resp := MustGenerate(source, "task", loader, typesPlugin)
			ExpectContent(resp, "task/types_gen.py").ToContain(
				`from synnax import status as status_`,
				`status: status_.Info`,
			)
		},
	)

	It(
		"Should alias a module import that a flattened base field shadows",
		func() {
			loader.Add("schemas/status", `
				@py output "client/py/synnax/status"

				Info struct {
					key uuid
				}
			`)
			loader.Add("schemas/common", `
				import "schemas/status"

				@py output "client/py/synnax/common"

				Base struct {
					status status.Info
					name   string
				}
			`)
			source := `
				import "schemas/common"

				@py output "client/py/synnax/task"

				Config union on variant extends common.Base {
					tracked {
						-name
					}
				}
			`
			resp := MustGenerate(source, "task", loader, typesPlugin)
			ExpectContent(resp, "task/types_gen.py").ToContain(
				`from synnax import status as status_`,
				`status: status_.Info`,
			)
		},
	)
})

var _ = Describe("Collection type aliases and maps", func() {
	It("Should render a top-level array alias as list[Elem]", func() {
		loader := NewMockFileLoader()
		typesPlugin := types.New(types.DefaultOptions())
		source := `
			@py output "out"

			Node struct {
				key string
			}

			Nodes Node[]
		`
		resp := MustGenerate(source, "graph", loader, typesPlugin)
		ExpectContent(resp, "types_gen.py").ToContain("Nodes: TypeAlias = list[Node]")
	})

	It(
		"Should render a required map field as a dict with a default",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Authorities struct {
				channels map<uint32, uint8>
			}
		`
			resp := MustGenerate(source, "ir", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				"channels: dict[Annotated[int, Field(ge=0, le=4294967295)], " +
					"Annotated[int, Field(ge=0, le=255)]] = " +
					"Field(default_factory=dict)",
			)
		},
	)

	It(
		"Should bound sized integer map keys to the range of their type",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Lines struct {
				small  map<uint8, string>
				port   map<uint16, string>
				signed map<int8, string>
				wide   map<int64, string>
				name   map<string, uint8>
			}
		`
			resp := MustGenerate(source, "lines", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				"small: dict[Annotated[int, Field(ge=0, le=255)], str]",
				"port: dict[Annotated[int, Field(ge=0, le=65535)], str]",
				"signed: dict[Annotated[int, Field(ge=-128, le=127)], str]",
				"wide: dict[Annotated[int, Field(ge=-9223372036854775808, "+
					"le=9223372036854775807)], str]",
				"name: dict[str, Annotated[int, Field(ge=0, le=255)]]",
			)
		},
	)

	It(
		"Should bound sized integer list elements to the range of their type",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Key uint32

			Keys Key[]

			KeyList = Key[]

			Quad uint8[4]

			Elements struct {
				small  uint8[]
				port   uint16[]
				wide   int64[]
				keys   Key[]
				opt    uint16[]?
				names  string[]
				pair   uint8[2]
			}
		`
			resp := MustGenerate(source, "elements", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				"Keys: TypeAlias = list[Annotated[Key, Field(ge=0, le=4294967295)]]",
				"KeyList: TypeAlias = list[Annotated[Key, Field(ge=0, le=4294967295)]]",
				"Quad: TypeAlias = Tuple[Annotated[int, Field(ge=0, le=255)], "+
					"Annotated[int, Field(ge=0, le=255)], "+
					"Annotated[int, Field(ge=0, le=255)], "+
					"Annotated[int, Field(ge=0, le=255)]]",
				"pair: Tuple[Annotated[int, Field(ge=0, le=255)], "+
					"Annotated[int, Field(ge=0, le=255)]]\n",
				"small: list[Annotated[int, Field(ge=0, le=255)]]",
				"port: list[Annotated[int, Field(ge=0, le=65535)]]",
				"wide: list[Annotated[int, Field(ge=-9223372036854775808, "+
					"le=9223372036854775807)]]",
				"keys: list[Annotated[Key, Field(ge=0, le=4294967295)]]",
				"opt: list[Annotated[int, Field(ge=0, le=65535)]] | None = None",
				"names: list[str]",
			)
		},
	)

	It(
		"Should bound sized integer map values to the range of their type",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Key uint32

			Values struct {
				small  map<string, uint8>
				port   map<string, uint16>
				wide   map<string, int64>
				keys   map<string, Key>
				nested map<string, map<uint8, uint16>>
				name   map<string, string>
			}
		`
			resp := MustGenerate(source, "values", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				"small: dict[str, Annotated[int, Field(ge=0, le=255)]]",
				"port: dict[str, Annotated[int, Field(ge=0, le=65535)]]",
				"wide: dict[str, Annotated[int, Field(ge=-9223372036854775808, "+
					"le=9223372036854775807)]]",
				"keys: dict[str, Annotated[Key, Field(ge=0, le=4294967295)]]",
				"nested: dict[str, dict[Annotated[int, Field(ge=0, le=255)], "+
					"Annotated[int, Field(ge=0, le=65535)]]]",
				"name: dict[str, str]",
			)
		},
	)

	It(
		"Should keep lists inside map values, list elements, and type arguments",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Key uint32

			KeysByPort map<uint16, Key[]>

			Row<T> = T[]

			Box struct<T> {
				value T
			}

			Lists struct {
				bytes   map<string, uint8[]>
				keys    map<uint16, Key[]>
				names   map<string, string[]>
				opt     map<string, uint8[]>?
				rows    Row<uint16>[]
				rowMap  map<string, Row<Key>[]>
				pairs   map<string, uint8[2]>
				boxed   Box<uint8[]>
			}
		`
			resp := MustGenerate(source, "lists", loader, typesPlugin)
			u8 := "Annotated[int, Field(ge=0, le=255)]"
			u16 := "Annotated[int, Field(ge=0, le=65535)]"
			key := "Annotated[Key, Field(ge=0, le=4294967295)]"
			ExpectContent(resp, "types_gen.py").ToContain(
				"KeysByPort: TypeAlias = dict["+u16+", list["+key+"]]",
				"bytes: dict[str, list["+u8+"]] = Field(default_factory=dict)",
				"keys: dict["+u16+", list["+key+"]] = Field(default_factory=dict)",
				"names: dict[str, list[str]] = Field(default_factory=dict)",
				"opt: dict[str, list["+u8+"]] | None = None",
				"rows: list[list["+u16+"]] = Field(default_factory=list)",
				"row_map: dict[str, list[list["+key+"]]] = Field(default_factory=dict)",
				"pairs: dict[str, Tuple["+u8+", "+u8+"]] = Field(default_factory=dict)",
				"boxed: Box[list["+u8+"]]",
			)
		},
	)

	It(
		"Should render a map<string, record> field as a dict[str, dict[str, JsonValue]]",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Graph struct {
				configs map<string, record>
			}
		`
			resp := MustGenerate(source, "graph", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				"configs: dict[str, dict[str, JsonValue]] = Field(default_factory=dict)",
			)
		},
	)

	It(
		"Should render an explicitly empty map default as default_factory=dict",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Graph struct {
				configs map<string, record> = {}
			}
		`
			resp := MustGenerate(source, "graph", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				"configs: dict[str, dict[str, JsonValue]] = Field(default_factory=dict)",
			)
		},
	)

	It(
		"Should render a struct-valued map field as a dict[str, Struct]",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Node struct {
				key string
			}

			Graph struct {
				nodes map<string, Node>
			}
		`
			resp := MustGenerate(source, "graph", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToContain(
				"nodes: dict[str, Node] = Field(default_factory=dict)",
			)
		},
	)

	It(
		"Should make an optional map field nullable with a None default",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Authorities struct {
				channels map<uint32, uint8>?
			}
		`
			resp := MustGenerate(source, "ir", loader, typesPlugin)
			ExpectContent(
				resp,
				"types_gen.py",
			).ToContain(
				"channels: dict[Annotated[int, Field(ge=0, le=4294967295)], " +
					"Annotated[int, Field(ge=0, le=255)]] | None = None",
			)
		},
	)

	It(
		"Should render an explicit array alias (= Elem[]) as list[Elem]",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Node struct {
				key string
			}

			Nodes = Node[]
		`
			resp := MustGenerate(source, "graph", loader, typesPlugin)
			content := MustContentOf(resp, "types_gen.py")
			Expect(content).To(ContainSubstring("Nodes: TypeAlias = list[Node]"))
			Expect(content).NotTo(ContainSubstring("Nodes: TypeAlias = Any"))
		},
	)

	It(
		"Should render an explicit map alias (= map<K,V>) as dict[K, V]",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Authorities = map<uint32, uint8>
		`
			resp := MustGenerate(source, "ir", loader, typesPlugin)
			ExpectContent(
				resp,
				"types_gen.py",
			).ToContain(
				"Authorities: TypeAlias = dict[" +
					"Annotated[int, Field(ge=0, le=4294967295)], " +
					"Annotated[int, Field(ge=0, le=255)]]",
			)
		},
	)

	It(
		"Should emit a struct before an array alias that references it",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Nodes Node[]

			Node struct {
				key string
			}
		`
			resp := MustGenerate(source, "graph", loader, typesPlugin)
			content := MustContentOf(resp, "types_gen.py")
			classIdx := strings.Index(content, "class Node(BaseModel):")
			aliasIdx := strings.Index(content, "Nodes: TypeAlias = list[Node]")
			Expect(classIdx).To(BeNumerically(">", 0))
			Expect(aliasIdx).To(BeNumerically(">", 0))
			Expect(classIdx).To(
				BeNumerically("<", aliasIdx),
				"class Node must be emitted before the Nodes alias to avoid a NameError",
			)
		},
	)

	It(
		"Should emit model_rebuild() for a self-recursive struct",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Tree struct {
				key      string
				children Tree[]
			}
		`
			resp := MustGenerate(source, "tree", loader, typesPlugin)
			content := MustContentOf(resp, "types_gen.py")
			Expect(content).To(ContainSubstring("class Tree(BaseModel):"))
			Expect(content).To(ContainSubstring("Tree.model_rebuild()"))
			// the rebuild call must come after the class definition
			Expect(strings.Index(content, "class Tree(BaseModel):")).To(
				BeNumerically("<", strings.Index(content, "Tree.model_rebuild()")),
			)
		},
	)

	It("Should emit a model validator for an lt rule", func() {
		loader := NewMockFileLoader()
		typesPlugin := types.New(types.DefaultOptions())
		source := `
			@py output "out"

			Range struct {
				lower float64 { @py validate lt upper }
				upper float64
			}
		`
		resp := MustGenerate(source, "range", loader, typesPlugin)
		ExpectContent(resp, "types_gen.py").ToContain(
			"from typing import Self",
			"from pydantic import BaseModel, model_validator",
			`    @model_validator(mode="after")
    def _check_lower_lt(self) -> Self:
        if not self.lower < self.upper:
            raise ValueError("lower: must be less than upper")
        return self`,
		)
	})

	It("Should fit absent defaults to an lte rule and check it on a save", func() {
		loader := NewMockFileLoader()
		typesPlugin := types.New(types.DefaultOptions())
		source := `
			@py output "out"

			Base struct {
				sample_rate float64 = 10
				stream_rate float64 = 5 { @validate lte sample_rate }
			}

			Child struct extends Base {
				sample_rate float64 = 50
				stream_rate float64 = 25
			}
		`
		resp := MustGenerate(source, "cfg", loader, typesPlugin)
		const methods = `    @model_validator(mode="after")
    def _fit_stream_rate(self) -> Self:
        if self.stream_rate > self.sample_rate:
            if "stream_rate" not in self.model_fields_set:
                self.stream_rate = self.sample_rate
            elif "sample_rate" not in self.model_fields_set:
                self.sample_rate = self.stream_rate
        return self

    def validate_save(self) -> None:
        """Checks the rules that a stored value can break.

        :raises ValidationError: If a field is above the field that bounds it.
        """
        if self.stream_rate > self.sample_rate:
            raise ValidationError("stream_rate: must be less than or equal to the sample rate")`
		ExpectContent(resp, "types_gen.py").ToContain(
			"from typing import Self",
			"from synnax.exceptions import ValidationError",
			`    stream_rate: float = 5
`,
			methods,
			"class Child(Base):",
		)
		Expect(strings.Count(
			string(resp.Files[0].Content), "def validate_save",
		)).To(Equal(1))
	})

	It("Should validate a struct with a max_samples_per_read rule", func() {
		loader := NewMockFileLoader()
		typesPlugin := types.New(types.DefaultOptions())
		source := `
			@py output "out"

			Chan struct {
				disabled bool = false
				enabled  bool = false
			}

			Cfg struct {
				sample_rate float64
				stream_rate float64
				channels    Chan[]

				@validate max_samples_per_read 100 sample_rate stream_rate channels unless disabled
			}

			On struct {
				sample_rate float64
				stream_rate float64
				channels    Chan[]

				@validate max_samples_per_read 100 sample_rate stream_rate channels if enabled
			}

			All struct {
				sample_rate float64
				stream_rate float64
				channels    Chan[]

				@validate max_samples_per_read 100 sample_rate stream_rate channels
			}
		`
		resp := MustGenerate(source, "cfg", loader, typesPlugin)
		ExpectContent(resp, "types_gen.py").ToContain(
			"from typing import Self",
			`    @model_validator(mode="after")
    def _check_max_samples_per_read(self) -> Self:
        if self.stream_rate <= 0:
            return self
        counted = sum(1 for c in self.channels if not c.disabled)
        samples = (self.sample_rate / self.stream_rate) // 1 * max(counted, 1)
        if not samples <= 100:
            raise ValueError(
                "sample_rate: must be at most 100 times the stream rate, divided by "
                "the number of channels that are not disabled, or by 1 when there are "
                "none"
            )
        return self`,
			`counted = sum(1 for c in self.channels if c.enabled)`,
			`counted = len(self.channels)`,
		)
	})

	It("Should keep the validator of an extending struct with no own fields", func() {
		loader := NewMockFileLoader()
		typesPlugin := types.New(types.DefaultOptions())
		source := `
			@py output "out"

			Base struct {
				sample_rate float64
				stream_rate float64
				channels    float64[]
			}

			Cfg struct extends Base {
				@validate max_samples_per_read 100 sample_rate stream_rate channels
			}

			Doc struct extends Base {
				@doc value "is a config."
				@validate max_samples_per_read 100 sample_rate stream_rate channels
			}
		`
		resp := MustGenerate(source, "cfg", loader, typesPlugin)
		ExpectContent(resp, "types_gen.py").
			ToContain(
				"class Cfg(Base):\n"+
					`    @model_validator(mode="after")`+"\n"+
					"    def _check_max_samples_per_read(self) -> Self:",
				"class Doc(Base):\n"+
					`    """Is a config.`+"\n"+
					`    """`+"\n\n"+
					`    @model_validator(mode="after")`,
			).
			ToNotContain("    pass")
	})

	It(
		"Should not emit model_rebuild() for a struct with no forward reference",
		func() {
			loader := NewMockFileLoader()
			typesPlugin := types.New(types.DefaultOptions())
			source := `
			@py output "out"

			Leaf struct {
				key string
			}
		`
			resp := MustGenerate(source, "leaf", loader, typesPlugin)
			ExpectContent(resp, "types_gen.py").ToNotContain("model_rebuild()")
		},
	)
})

var _ = Describe("Python rule parity", func() {
	var (
		loader *MockFileLoader
		p      *types.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = types.New(types.DefaultOptions())
	})

	Describe("Restated fields", func() {
		const base = `
			@py output "out"

			Base struct {
				rate float64 = 10 { @validate gt 0 }
			}
		`

		It("Should keep the parent rules when a subclass changes the default", func() {
			resp := MustGenerate(base+`
				Child struct extends Base {
					rate float64 = 50 { @validate max 100 }
				}
			`, "item", loader, p)
			ExpectContent(resp, "types_gen.py").ToContain(
				`rate: float = Field(default=50, gt=0, le=100, allow_inf_nan=False)`,
			)
		})

		It("Should keep the parent rules when an inlined parent is restated", func() {
			resp := MustGenerate(base+`
				Child struct extends Base {
					rate float64?
				}
			`, "item", loader, p)
			ExpectContent(resp, "types_gen.py").ToContain(
				`rate: float | None = Field(default=None, gt=0, allow_inf_nan=False)`,
			)
		})

		It(
			"Should keep the base rules when a union variant changes the default",
			func() {
				resp := MustGenerate(base+`
				Choice union on type extends Base {
					first {
						rate float64 = 7
					}
				}
			`, "item", loader, p)
				ExpectContent(resp, "types_gen.py").ToContain(
					`rate: float = Field(default=7, gt=0, allow_inf_nan=False)`,
				)
			},
		)
	})

	It("Should check the rules of an aliased item type", func() {
		resp := MustGenerate(`
			@py output "out"

			Pos = int32 { @validate min 1 }
			Slug = string { @validate max_length 4 }
			Ref = uuid { @validate required }

			Item struct {
				positions Pos[]
				slugs     map<string, Slug>
				refs      Ref[]
			}
		`, "item", loader, p)
		ExpectContent(resp, "types_gen.py").ToContain(
			`positions: list[Annotated[Pos, Field(ge=1, le=2147483647)]]`,
			`slugs: dict[str, Annotated[Slug, Field(max_length=4)]]`,
			`refs: list[Annotated[Ref, AfterValidator(validate.non_nil_uuid)]]`,
		)
	})
})

var _ = Describe("Sensitive Fields", func() {
	var (
		loader *MockFileLoader
		p      *types.Plugin
	)
	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = types.New(types.DefaultOptions())
	})

	DescribeTable("Should hide the secret of",
		func(ctx SpecContext, source string, want ...string) {
			resp := MustGenerate(`
				@py output "out"
			`+source, "login", loader, p)
			ExpectContent(resp, "types_gen.py").ToContain(append(
				want, "from x.sensitive import SensitiveModel",
			)...)
		},
		Entry("a struct with a marked field", `
			Login struct {
				username string
				password string  { @sensitive }
				code     string? { @sensitive }
				pin      string = "" { @sensitive }
				token    string  {
					@sensitive
					@validate required
				}
			}
			Plain struct { name string }
		`,
			"class Login(SensitiveModel):\n    username: str\n",
			"password: str = Field(repr=False)",
			"code: str | None = Field(default=None, repr=False)",
			`pin: str = Field(default="", repr=False)`,
			"token: str = Field(min_length=1, repr=False)",
			"class Plain(BaseModel):",
		),
		Entry("a struct that contains another one at any depth", `
			Login struct { password string { @sensitive } }
			Direct struct { login Login }
			Listed struct { logins Login[] }
			Mapped struct { logins map<string, Login> }
			Alias = Login
			Aliased struct { login Alias }
			Deep struct { direct Direct? }
		`,
			"class Direct(SensitiveModel):",
			"class Listed(SensitiveModel):",
			"class Mapped(SensitiveModel):",
			"class Aliased(SensitiveModel):",
			"class Deep(SensitiveModel):",
		),
		Entry("a struct whose parent holds none", `
			Base struct { name string }
			Login struct extends Base { password string { @sensitive } }
		`,
			"class Base(BaseModel):",
			"class Login(SensitiveModel, Base):",
		),
		Entry("a struct whose parent already hides it", `
			Login struct { password string { @sensitive } }
			Named struct extends Login {
				name string
				code string { @sensitive }
			}
		`,
			"class Named(Login):",
			"code: str = Field(repr=False)",
		),
		Entry("a union and the struct that contains it", `
			Login struct { password string { @sensitive } }
			Named struct { name string }
			Auth union on method extends Named {
				none {}
				login Login
				token { token string { @sensitive } }
			}
			Holder struct { auth Auth }
		`,
			"class NoneAuth(Named):",
			"class LoginAuth(Named, Login):",
			"class TokenAuth(SensitiveModel, Named):",
			"token: str = Field(repr=False)",
			"class Holder(SensitiveModel):",
		),
		Entry("a struct that contains itself", `
			Tree struct {
				children Tree[]
				password string { @sensitive }
			}
		`, "class Tree(SensitiveModel):"),
	)

	It("Should not hide a secret that Python omits", func() {
		resp := MustGenerate(`
			@go output "core"
			@py output "out"

			Login struct {
				username string
				password string {
					@py omit
					@sensitive
				}
			}
		`, "login", loader, p)
		ExpectContent(resp, "types_gen.py").
			ToContain("class Login(BaseModel):").
			ToNotContain("SensitiveModel")
	})

	It("Should show a field when a child struct removes its mark", func() {
		resp := MustGenerate(`
			@py output "out"

			Login struct { code string { @sensitive } }
			Shown struct extends Login { code -@sensitive }
		`, "login", loader, p)
		ExpectContent(resp, "types_gen.py").
			ToContain("class Shown(SensitiveModel):\n    code: str\n")
	})
})

var _ = ShouldNotLeakGoroutinesPerSpec()
