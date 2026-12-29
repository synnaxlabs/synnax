// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package filter_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/filter"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("Go Filter Plugin", func() {
	var (
		loader *MockFileLoader
		p      *filter.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		loader.Add("schemas/x/filter", "@go output \"x/go/filter\"\n"+FilterSchema)
		p = filter.New(filter.DefaultOptions())
	})

	Describe("Plugin Interface", func() {
		It("Should have correct name", func() {
			Expect(p.Name()).To(Equal("go/filter"))
		})

		It("Should filter on go domain", func() {
			Expect(p.Domains()).To(Equal([]string{"go"}))
		})

		It("Should require go/types and go/query", func() {
			Expect(p.Requires()).To(Equal([]string{"go/types", "go/query"}))
		})
	})

	Describe("Generate", func() {
		const thing = `
			import "schemas/x/filter"

			@go output "core/pkg/service/thing"

			Kind enum {
				a = "a"
			}
			Span struct {
				start int64
			}
			Thing struct {
				key    uuid     { @key }
				name   string
				active bool
				count  int32
				kind   Kind
				tags   string[]
				owner  uuid     { @filter scalar }
				alias  string   { @filter scalar }
				@retrieve
			}
		`

		It("Should match each bare line through its matcher", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
					name
					active
					kind
					owner
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					"func MatchWhere(w Where) (Filter, error) {",
					"fs = append(fs, MatchKeys(*l.Eq))",
					"fs = append(fs, MatchKeys(l.In...))",
					"fs = append(fs, MatchNames(l.In...))",
					"fs = append(fs, MatchActive(*l.Eq))",
					"fs = append(fs, MatchKinds(l.In...))",
					"fs = append(fs, MatchOwner(*l.Eq))",
					"return And(fs...), nil",
				).
				ToPreserveOrder(
					"if l := w.Key; l != nil {",
					"if l := w.Name; l != nil {",
					"if l := w.Active; l != nil {",
					"if l := w.Kind; l != nil {",
					"if l := w.Owner; l != nil {",
				)
		})

		It("Should read a union's shared fields and tag through its methods", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/view"

				Type enum {
					first = "first"
				}
				Base struct {
					key  uuid   { @key }
					name string
				}
				View union on type Type extends Base {
					first { size int32 }
					@retrieve
				}

				Where filter View {
					name
					type
				}
			`, "view", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					"return match(e.Base().Name), nil",
					"fs = append(fs, MatchTypes(l.In...))",
				)
		})

		It("Should OR one call per value for a one-value matcher", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					owner
					tags
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					"in[i] = MatchOwner(v)",
					"fs = append(fs, Or(in...))",
					"anyOf[i] = MatchTag(v)",
					"fs = append(fs, Or(anyOf...))",
				).
				ToNotContain("MatchOwner(l.In...)")
		})

		It("Should walk the tree and prefix child errors with their path", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToContain(
					`and, err := matchWheres(w.And, "and")`,
					"fs = append(fs, And(and...))",
					`or, err := matchWheres(w.Or, "or")`,
					"fs = append(fs, Or(or...))",
					"not, err := MatchWhere(*w.Not)",
					`return nil, validate.PathedError(err, "not")`,
					"fs = append(fs, Not(not))",
					"return nil, validate.PathedError(err, path, strconv.Itoa(i))",
				)
		})

		It("Should match text operators through x/filter", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					name
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					`/x/go/filter"`,
					"text := *l",
					"if !l.CaseInsensitive {",
					"fs = append(fs, MatchNames(*l.Eq))",
					"fs = append(fs, MatchNames(l.In...))",
					"text.In = nil",
					"text.Eq = nil",
					"match, err := filter.CompileString(text)",
					`return nil, validate.PathedError(err, "name")`,
					"e *Thing,",
					"return match(e.Name), nil",
				).
				ToNotContain(`"regexp"`, `/x/go/errors"`)
		})

		It("Should match only the entries that hold an optional field", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/device"

				Device struct {
					key    uuid    { @key }
					serial string?
					count  int32?
					@retrieve
				}
				Where filter Device {
					serial
					count
					serial_set bool {
						@go match MatchHasSerial
					}
				}
			`, "device", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					"fs = append(fs, MatchSerials(*l.Eq))",
					"return e.Serial != nil && match(*e.Serial), nil",
					"return e.Count != nil && *e.Count > v, nil",
					"fs = append(fs, MatchHasSerial(*l))",
				)
		})

		It("Should refuse a typed line that calls the presence matcher", func() {
			req := MustGenerateRequest(`
				import "schemas/x/filter"

				@go output "core/pkg/service/device"

				Device struct {
					key    uuid    { @key }
					serial string?
					@retrieve
				}
				Where filter Device {
					serial
					has_serial bool
				}
			`, "device", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"typed line has_serial calls MatchHasSerial",
			)))
		})

		It("Should match an in on a scalar text line through x/filter", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					alias
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					"fs = append(fs, MatchAlias(*l.Eq))",
					"match, err := filter.CompileString(text)",
				).
				ToNotContain("MatchAlias(l.In...)", "text.In = nil")
		})

		It("Should reject an invalid enum value at its path", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					kind
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					"if !l.Eq.IsValid() {",
					`errors.Wrapf(validate.ErrValidation, "invalid kind %q", *l.Eq)`,
					`"eq",`,
					"if !v.IsValid() {",
					`errors.Wrapf(validate.ErrValidation, "invalid kind %q", v)`,
					`"in",`,
				)
		})

		It("Should match an enum list through any with no enum check", func() {
			resp := MustGenerate(strings.Replace(thing, "tags   string[]",
				"tags   Kind[]", 1)+`
				Where filter Thing {
					tags
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain("anyOf[i] = MatchTag(v)").
				ToNotContain("IsValid", `"github.com/synnaxlabs/x/errors"`)
		})

		It("Should compare ordered members in closures", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					count
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					"fs = append(fs, MatchCounts(*l.Eq))",
					"v := *l.Gt",
					"return e.Count > v, nil",
					"return e.Count >= v, nil",
					"return e.Count < v, nil",
					"return e.Count <= v, nil",
				).
				ToNotContain(`"regexp"`)
		})

		It("Should pass a typed line's value to its hand-written function", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					overlaps Span
					labels   uuid[]
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					"fs = append(fs, MatchOverlaps(*l))",
					"fs = append(fs, MatchLabels(l...))",
				).
				ToNotContain(`"regexp"`, `/gorp"`, "ErrNoOperator")
		})

		It("Should validate the enum values of a typed line", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					kinds Kind[]
					first Kind
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					"for i, v := range l {",
					`errors.Wrapf(validate.ErrValidation, "invalid kinds %q", v),`,
					"if !l.IsValid() {",
					`errors.Wrapf(validate.ErrValidation, "invalid first %q", *l),`,
					"fs = append(fs, MatchKinds(l...))",
					"fs = append(fs, MatchFirst(*l))",
				)
		})

		It("Should validate the enum values of a typed line of a list alias", func() {
			resp := MustGenerate(thing+`
				Kinds = Kind[]
				Where filter Thing {
					kinds Kinds
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					"for i, v := range l {",
					`errors.Wrapf(validate.ErrValidation, "invalid kinds %q", v),`,
					"fs = append(fs, MatchKinds(l...))",
				)
		})

		It(
			"Should validate the enum values of a typed line of a generic list alias",
			func() {
				resp := MustGenerate(thing+`
				List<T> = T[]
				Where filter Thing {
					kinds List<Kind>
				}
			`, "thing", loader, p)
				ExpectContent(resp, "where.gen.go").
					ToBeValidGoSource().
					ToContain(
						"for i, v := range l {",
						`errors.Wrapf(validate.ErrValidation, "invalid kinds %q", v),`,
						"fs = append(fs, MatchKinds(l...))",
					)
			},
		)

		It(
			"Should pass every value of an in to one call of a typed operator line",
			func() {
				resp := MustGenerate(thing+`
				Where filter Thing {
					builtIn filter.Bool
					owners  filter.Set<uuid> { @go match MatchHolders }
				}
			`, "thing", loader, p)
				ExpectContent(resp, "where.gen.go").
					ToBeValidGoSource().
					ToContain(
						`return nil, validate.PathedError(filter.ErrNoOperator, "builtIn")`,
						"fs = append(fs, MatchBuiltIn(*l.Eq))",
						"fs = append(fs, MatchHolders(*l.Eq))",
						"fs = append(fs, MatchHolders(l.In...))",
					).
					ToNotContain("MatchBuiltIn(*l)", "in[i] = MatchHolders(v)", "Or(in...)")
			},
		)

		DescribeTable(
			"Should reject a typed line of an operator a hand matcher cannot read",
			func(line, op string) {
				req := MustGenerateRequest(thing+`
				Where filter Thing {
					label `+line+`
				}
			`, "thing", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"filter thing.Where: line label: a hand-written matcher cannot " +
						"interpret the operator " + op,
				)))
			},
			Entry("text", "filter.String", "filter.String"),
			Entry("ordered values", "filter.Ordered<int32>", "filter.Ordered"),
		)

		It("Should call the matcher that a typed line names", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					live bool { @go match MatchActive }
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain("fs = append(fs, MatchActive(*l))").
				ToNotContain("MatchLive")
		})

		It("Should reject a bare line that sets no operator", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
					name
					count
					tags
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.go").
				ToBeValidGoSource().
				ToContain(
					"if l.Eq == nil && l.In == nil {",
					"if l.Eq == nil && l.In == nil && l.Contains == nil && "+
						"l.StartsWith == nil &&\n\t\t\tl.Regex == nil {",
					"if l.Eq == nil && l.In == nil && l.Gt == nil && l.Gte == nil && "+
						"l.Lt == nil &&\n\t\t\tl.Lte == nil {",
					"if l.Any == nil {",
					`return nil, validate.PathedError(filter.ErrNoOperator, "name")`,
					`return nil, validate.PathedError(filter.ErrNoOperator, "tags")`,
				).
				ToNotContain("l.CaseInsensitive == nil")
		})

		It("Should decode the retrieve request strictly", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			ExpectContent(resp, "request.gen.go").
				ToContain(
					"func (r *RetrieveRequest) UnmarshalJSONFrom(dec *jsontext.Decoder) error {",
					"type plain RetrieveRequest",
					"json.UnmarshalDecode(dec, (*plain)(r), json.RejectUnknownMembers(true))",
					`"github.com/vmihailenco/msgpack/v5"`,
					"func (r *RetrieveRequest) DecodeMsgpack(dec *msgpack.Decoder) error {",
					"dec.DisallowUnknownFields(true)",
					"defer dec.DisallowUnknownFields(false)",
					"return dec.Decode((*plain)(r))",
				)
		})

		It(
			"Should make the interpreter generic over the target's type parameters",
			func() {
				resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/status"

				Variant enum {
					info = "info"
				}
				Status struct<Details?, V extends Variant = Variant> {
					key     string { @key }
					name    string
					variant V
					details Details
					@retrieve indexes
				}
				Where filter Status {
					key
					name
					variant
				}
			`, "status", loader, p)
				ExpectContent(resp, "where.gen.go").
					ToBeValidGoSource().
					ToContain(
						"func MatchWhere[Details any](w Where) (Filter[Details], error) {",
						"var fs []Filter[Details]",
						"fs = append(fs, MatchKeys[Details](l.In...))",
						"fs = append(fs, MatchVariants[Details](l.In...))",
						"fs = append(fs, Match[Details](func(",
						"_ Retrieve[Details],",
						"e *Status[Details],",
						"func matchWheres[Details any](ws []Where, path string) "+
							"([]Filter[Details], error) {",
						"return And[Details](fs...), nil",
					)
			},
		)

		It("Should apply each member of the request to the Retrieve", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Thing struct {
					key  uuid   { @key }
					name string { @search }
					@retrieve
				}
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			ExpectContent(resp, "request.gen.go").
				ToBeValidGoSource().
				ToContain(
					"func ApplyRetrieve(r RetrieveRequest, q Retrieve) (Retrieve, error) {",
					"q = q.SkipMissingKeys()",
					"f, err := MatchWhere(*r.Where)",
					`return Retrieve{}, validate.PathedError(err, "where")`,
					`if r.SearchTerm != "" {`,
					"q = q.Where(MatchSearch(r.SearchTerm))",
					"if *r.Limit == 0 {",
					"return q.Where(MatchKeys()), nil",
					"q = q.Limit(int(*r.Limit))",
					"return q, nil",
					`"a search cannot resume after a position",`,
					"q = q.After(r.After.Key)",
				).
				ToNotContain("r.Order", "retrieveOrder(", "errors.New(").
				ToPreserveOrder("r.Where", "r.SearchTerm", "r.After", "r.Limit")
		})

		It(
			"Should apply an order and its cursor to the Retrieve",
			func() {
				resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Span struct {
					start int64
				}
				Thing struct {
					key  uuid   {
						@key
					}
					name string {
						@index sorted
						@search
					}
					span Span   { @index sorted start }
					@retrieve
				}
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
				ExpectContent(resp, "request.gen.go").
					ToBeValidGoSource().
					ToContain(
						`errors.Wrap(validate.ErrValidation, "a search sorts by relevance")`,
						"o, err := retrieveOrder(r)",
						"q = q.OrderBy(o)",
						"} else if r.After != nil {",
						"func retrieveOrder(r RetrieveRequest) (Order, error) {",
						"case OrderFieldName:",
						"return OrderByName(dir), nil",
						"if r.After.Name == nil {",
						"return OrderByNameAfter(\n\t\t\tdir,\n\t\t\t*r.After.Name,\n\t\t\t"+
							"r.After.Key,\n\t\t), nil",
						"case OrderFieldSpanStart:",
						`"is required to resume an order by span_start",`,
						"return OrderBySpanStartAfter(",
						`"%q is not a field to sort by",`,
					).
					ToNotContain("errors.New(", ") order(")
			},
		)

		It("Should resume an order of an enum from its member and text", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Level enum {
					low  = "low"
					high = "high"
				}
				Thing struct {
					key   uuid   { @key }
					level Level  {
						@index {
							sorted high low
							then name
						}
					}
					name  string { @index sorted }
					@retrieve
				}
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			ExpectContent(resp, "request.gen.go").
				ToBeValidGoSource().
				ToContain(
					"case OrderFieldLevel:",
					"if r.After.Level == nil {",
					"if err := r.After.Validate(); err != nil {",
					`"is required to resume an order by level",`,
					"return OrderByLevelAfter(\n\t\t\tdir,\n\t\t\t*r.After.Level,\n"+
						"\t\t\t*r.After.Name,\n\t\t\tr.After.Key,\n\t\t), nil",
				)
		})

		It("Should keep the decode doc for a request with no orders", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			ExpectContent(resp, "request.gen.go").
				ToBeValidGoSource().
				ToContain(
					"\treturn q, nil\n}\n\n// UnmarshalJSONFrom decodes the request",
				).
				ToNotContain("func retrieveOrder(")
		})

		It("Should take no cursor for a target with no key", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Thing struct {
					name string
					@retrieve
				}
				Where filter Thing {
					name
				}
			`, "thing", loader, p)
			ExpectContent(resp, "request.gen.go").
				ToBeValidGoSource().
				ToNotContain("r.After", "r.Order")
		})

		It("Should generate the request functions at the request output", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Thing struct {
					key  uuid   { @key }
					name string { @search }
					@retrieve
				}
				Where filter Thing {
					key

					@go request_output "core/pkg/api/thing"
				}
			`, "thing", loader, p)
			Expect(resp.Files).To(HaveLen(2))
			Expect(resp.Files[1].Path).To(Equal("core/pkg/api/thing/request.gen.go"))
			ExpectContent(resp, "request.gen.go").
				ToBeValidGoSource().
				ToContain(
					"package thing",
					`servicething "github.com/synnaxlabs/synnax/core/pkg/service/thing"`,
					"func ApplyRetrieve(r RetrieveRequest, q servicething.Retrieve) "+
						"(servicething.Retrieve, error) {",
					"f, err := servicething.MatchWhere(*r.Where)",
					"return servicething.Retrieve{}, validate.PathedError(err, \"where\")",
					"return q.Where(servicething.MatchKeys()), nil",
				)
		})

		It(
			"Should apply a request over a generic target to every type argument",
			func() {
				resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/status"

				Status struct<Details?> {
					key     string { @key }
					name    string { @search }
					details Details
					@retrieve indexes
				}
				Where filter Status {
					key
				}
			`, "status", loader, p)
				ExpectContent(resp, "request.gen.go").
					ToBeValidGoSource().
					ToContain(
						"func ApplyRetrieve(r RetrieveRequest, q Retrieve[any]) "+
							"(Retrieve[any], error) {",
						"f, err := MatchWhere[any](*r.Where)",
						"q = q.Where(MatchSearch(r.SearchTerm))",
						"return q.Where(MatchKeys[any]()), nil",
					)
			},
		)

		It("Should reject a target with no @retrieve", func() {
			req := MustGenerateRequest(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(
				"filter thing.Where: the target thing.Thing has no @retrieve, so it has " +
					"no Retrieve or Filter to build on",
			))
		})

		DescribeTable("Should reject an operator member it cannot interpret", func(
			from, to, line, message string,
		) {
			loader.Add(
				"schemas/x/filter",
				`@go output "x/go/filter"`+strings.Replace(FilterSchema, from, to, 1),
			)
			req := MustGenerateRequest(thing+`
				Where filter Thing {
					`+line+`
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(
				"filter thing.Where: line " + line + ": go/filter cannot interpret " +
					message,
			))
		},
			Entry(
				"a member no operator has",
				"regex            string?",
				"ends_with        string?",
				"name",
				"the member ends_with of String",
			),
			Entry(
				"a member of another operator",
				"in T[]?\n\t@pb omit\n}\nOrdered",
				"in T[]?\n\tgt T?\n\t@pb omit\n}\nOrdered",
				"key",
				"the member gt of Set",
			),
		)

		It("Should skip a filter with no Go output", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			Expect(resp.Files).To(BeEmpty())
		})

		DescribeTable("Should reject a typed line that calls a generated matcher", func(
			line, function string,
		) {
			req := MustGenerateRequest(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Thing struct {
					key    uuid   { @key }
					name   string { @search }
					active bool   { @filter }
					@retrieve
				}
				Where filter Thing {
					`+line+` bool
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"filter thing.Where: typed line " + line + " calls " + function +
					", which the generated code already declares; rename the line",
			)))
		},
			Entry("for a field matcher", "active", "MatchActive"),
			Entry("for the search filter", "search", "MatchSearch"),
		)

		It("Should reject a constrained type parameter", func() {
			req := MustGenerateRequest(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Thing struct<T extends string> {
					key   uuid { @key }
					value T
					@retrieve
				}
				Where filter Thing {
					key
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"filter thing.Where: the type parameter T of Thing has a constraint",
			)))
		})
	})
})
