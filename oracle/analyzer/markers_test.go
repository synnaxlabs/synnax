// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Create and Output markers", func() {
	var loader *MockFileLoader
	BeforeEach(func() { loader = NewMockFileLoader() })

	DescribeTable("Should reject a misplaced or malformed @sensitive",
		func(source, message string) {
			_, diag := Analyze(source, "x", loader)
			Expect(diag.String()).To(ContainSubstring(message))
		},
		Entry("on a struct",
			"Login struct {\n code string\n @sensitive\n}",
			"x.Login has @sensitive, which goes on the fields that hold a secret",
		),
		Entry("on a distinct type",
			"Password string {\n @sensitive\n}",
			"x.Password has @sensitive, which goes on the fields that hold a secret",
		),
		Entry("on a union variant",
			"Auth union on method {\n token {\n code string\n @sensitive\n }\n}",
			"x.Auth.token has @sensitive, which goes on the fields that hold a secret",
		),
		Entry("on an action",
			"Login struct {\n key uuid\n action Set {\n v string\n @sensitive\n }\n}",
			"x.Login.Set has @sensitive, which goes on the fields that hold a secret",
		),
		Entry("with an argument on a field",
			"Login struct {\n code string { @sensitive always }\n}",
			"x.Login.code has @sensitive, which takes no argument",
		),
		Entry("with an argument on a field of an action",
			"Login struct {\n key uuid\n"+
				" action Set {\n v string { @sensitive always }\n }\n}",
			"x.Login.Set.v has @sensitive, which takes no argument",
		),
		Entry("on a file",
			"@sensitive\nLogin struct {\n code string\n}",
			"x.Login has @sensitive, which goes on the fields that hold a secret",
		),
		Entry("on an enum",
			"Mode enum {\n a = \"a\"\n @sensitive\n}",
			"x.Mode has @sensitive, which goes on the fields that hold a secret",
		),
		Entry("on an enum member",
			"Mode enum {\n a = \"a\" {\n @sensitive\n }\n}",
			"x.Mode.a has @sensitive, which goes on the fields that hold a secret",
		),
		Entry("on a member that an extending enum declares",
			"Base enum {\n a = \"a\"\n}\n"+
				"Mode enum extends Base {\n b = \"b\" {\n @sensitive\n }\n}",
			"x.Mode.b has @sensitive, which goes on the fields that hold a secret",
		),
	)

	DescribeTable("Should reject the retired @ts spelling of @sensitive",
		func(source, message string) {
			_, diag := Analyze(source, "x", loader)
			Expect(diag.String()).To(ContainSubstring(message))
		},
		Entry("@ts sensitive on a field",
			"Login struct {\n code string { @ts sensitive }\n}",
			"x.Login.code has the retired @ts sensitive; write @sensitive on the field",
		),
		Entry("@ts no_sensitive on a field",
			"Login struct {\n code string { @ts no_sensitive }\n}",
			"x.Login.code has the retired @ts no_sensitive; "+
				"write -@sensitive on the field",
		),
		Entry("on a field of an inline variant",
			"Auth union on method {\n token {\n"+
				" code string { @ts sensitive }\n }\n}",
			"code has the retired @ts sensitive; write @sensitive on the field",
		),
		Entry(
			"on a field of an action",
			"Login struct {\n key uuid\n"+
				" action Set {\n v string { @ts sensitive }\n }\n}",
			"x.Login.Set.v has the retired @ts sensitive; write @sensitive on the field",
		),
		Entry("on a struct",
			"Login struct {\n code string\n @ts sensitive\n}",
			"x.Login has the retired @ts sensitive; write @sensitive on the field",
		),
	)

	It("Should accept @create on a type and @output on a field", func() {
		source := `
			Thing struct {
				key    uuid @key
				name   string
				author uuid @output
				@create
			}
		`
		table, diag := Analyze(source, "x", loader)
		Expect(diag).To(HaveNoDiagnostics())

		typ := table.MustGet("x.Thing")
		Expect(typ.Domains).To(HaveKey("create"))

		form, ok := typ.Form.(resolution.StructForm)
		Expect(ok).To(BeTrue())
		author := MustBeOK(form.Field("author"))
		Expect(author.Domains).To(HaveKey("output"))

		name := MustBeOK(form.Field("name"))
		Expect(name.Domains).NotTo(HaveKey("output"))
	})

	It(
		"Should synthesize a derived New type for @create, omitting @output fields",
		func() {
			source := `
			Thing struct {
				key    uuid @key
				name   string
				author uuid @output
				@create
			}
		`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())

			newType := MustBeOK(table.Get("x.New"))

			form, ok := newType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.Extends).To(HaveLen(1))
			Expect(form.Extends[0].Name).To(Equal("x.Thing"))
			resolved := MustBeOK(form.Extends[0].Resolve(table))
			Expect(resolved.Name).To(Equal("Thing"))
			Expect(form.OmittedFields).To(ContainElement("author"))
			Expect(newType.Domains).To(HaveKey("ts"))
			Expect(newType.Domains).To(HaveKey("go"))
			py, ok := newType.Domains["py"]
			Expect(ok).To(BeTrue())
			Expect(py.Expressions).To(HaveLen(1))
			Expect(py.Expressions[0].Name).To(Equal("omit"))
		},
	)

	It("Should omit the @output fields that a @create struct inherits", func() {
		source := `
			Base struct {
				key    uuid @key
				author uuid @output
			}
			Thing struct extends Base {
				name string
				@create
			}
		`
		table, diag := Analyze(source, "x", loader)
		Expect(diag).To(HaveNoDiagnostics())
		form := resolution.MustForm[resolution.StructForm](
			MustBeOK(table.Get("x.New")),
		)
		Expect(form.OmittedFields).To(ConsistOf("author"))
	})

	It("Should omit the @output fields that the base of a @create union inherits",
		func() {
			source := `
			Root struct {
				author uuid @output
			}
			TabBase struct extends Root {
				key uuid = create { @key }
			}
			Tab union on variant extends TabBase {
				resource {
					resource string
				}
				@create
			}
		`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form := resolution.MustForm[resolution.StructForm](
				MustBeOK(table.Get("x.NewTab")),
			)
			Expect(form.OmittedFields).To(ConsistOf("author"))
		},
	)

	It("Should not synthesize a New when one is hand-written", func() {
		source := `
			Thing struct {
				key  uuid @key
				name string
				@create
			}
			New struct extends Thing {
				key?
				@ts use_input
			}
		`
		// A duplicate synthesized New would add a diagnostic, so a clean analysis
		// proves the hand-written New was respected.
		table, diag := Analyze(source, "x", loader)
		Expect(diag).To(HaveNoDiagnostics())
		MustBeOK(table.Get("x.New"))
	})

	It(
		"Should synthesize a New<Name> projection for a @create union",
		func() {
			source := `
			TabBase struct {
				key uuid = create { @key }
			}
			Tab union on variant extends TabBase {
				resource {
					resource string
				}
				view {
					type string
				}
				@create
			}
		`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())

			newTab := MustBeOK(table.Get("x.NewTab"))
			form, ok := newTab.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.Extends).To(HaveLen(1))
			Expect(form.Extends[0].Name).To(Equal("x.Tab"))
			Expect(newTab.Domains).To(HaveKey("ts"))
			py, ok := newTab.Domains["py"]
			Expect(ok).To(BeTrue())
			Expect(py.Expressions).To(HaveLen(1))
			Expect(py.Expressions[0].Name).To(Equal("omit"))
		},
	)

	It(
		"Should synthesize New for a @create union named after its namespace",
		func() {
			source := `
			Base struct {
				key uuid = create { @key }
			}
			X union on type extends Base {
				first {
					name string
				}
				second {
					size int32
				}
				@create
			}
		`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := MustBeOK(table.Get("x.New")).Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.Extends).To(HaveLen(1))
			Expect(form.Extends[0].Name).To(Equal("x.X"))
			_, ok = table.Get("x.NewX")
			Expect(ok).To(BeFalse())
		},
	)

	DescribeTable(
		"Should give New to whichever of a struct and a namespace union comes first",
		func(source, newBase, unionNew string) {
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := MustBeOK(table.Get("x.New")).Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.Extends[0].Name).To(Equal(newBase))
			MustBeOK(table.Get(unionNew))
		},
		Entry("struct first", `
			Thing struct {
				key uuid @key
				@create
			}
			Base struct {
				key uuid = create { @key }
			}
			X union on type extends Base {
				first {
					name string
				}
				@create
			}
		`, "x.Thing", "x.NewX"),
		Entry("union first", `
			Base struct {
				key uuid = create { @key }
			}
			X union on type extends Base {
				first {
					name string
				}
				@create
			}
			Thing struct {
				key uuid @key
				@create
			}
		`, "x.X", "x.New"),
	)

	It(
		"Should synthesize both a struct New and a union New<Name> in one namespace",
		func() {
			source := `
			Panel struct {
				key uuid @key
				name string
				@create
			}
			TabBase struct {
				key uuid = create { @key }
			}
			Tab union on variant extends TabBase {
				resource {
					resource string
				}
				view {
					type string
				}
				@create
			}
		`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			MustBeOK(table.Get("x.New"))
			MustBeOK(table.Get("x.NewTab"))
		},
	)

	It(
		"Should synthesize a single New when a namespace has two @create structs",
		func() {
			source := `
			First struct {
				key  uuid @key
				name string
				@create
			}
			Second struct {
				key  uuid @key
				size int32
				@create
			}
		`
			// Both structs would target x.New; only one may be synthesized, otherwise
			// the second table.Add collides and fails analysis.
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			newType := MustBeOK(table.Get("x.New"))
			form, ok := newType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.Extends).To(HaveLen(1))
			Expect(form.Extends[0].Name).To(BeElementOf("x.First", "x.Second"))
		},
	)
})
