// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package formatter_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/formatter"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Format", func() {
	format := func(source string) string {
		GinkgoHelper()
		return MustSucceed(formatter.Format(source))
	}

	Describe("Empty and Minimal Schemas", func() {
		It("should format an empty schema to empty string", func() {
			Expect(format("")).To(Equal(""))
		})

		It("should return source unchanged on syntax error", func() {
			source := "this is not valid {{{ oracle"
			Expect(format(source)).To(Equal(source))
		})

		It("should return source unchanged when it nests past the parse limit", func() {
			source := "Rows  const Row = " + strings.Repeat("[", 101) +
				strings.Repeat("]", 101)
			Expect(format(source)).To(Equal(source))
		})
	})

	Describe("Imports", func() {
		It("should format a single import", func() {
			Expect(
				format("import \"common.oracle\"\n"),
			).To(Equal("import \"common.oracle\"\n"))
		})

		It("should format multiple imports", func() {
			result := format("import \"a.oracle\"\nimport \"b.oracle\"\n")
			Expect(result).To(ContainSubstring("import \"a.oracle\""))
			Expect(result).To(ContainSubstring("import \"b.oracle\""))
		})

		It("should sort imports alphabetically", func() {
			result := format(
				"import \"c.oracle\"\nimport \"a.oracle\"\nimport \"b.oracle\"\n",
			)
			Expect(result).To(Equal(
				"import \"a.oracle\"\nimport \"b.oracle\"\nimport \"c.oracle\"\n",
			))
		})
	})

	Describe("Struct Definitions", func() {
		It("should format an empty struct", func() {
			Expect(format("User struct {}\n")).To(Equal("User struct {}\n"))
		})

		It("should format a struct with fields", func() {
			result := format("User struct {\n  name string\n  age int32\n}\n")
			Expect(result).To(ContainSubstring("name"))
			Expect(result).To(ContainSubstring("string"))
			Expect(result).To(ContainSubstring("age"))
			Expect(result).To(ContainSubstring("int32"))
		})

		It("should format a struct with extends", func() {
			result := format("Child struct extends Parent {\n  name string\n}\n")
			Expect(result).To(ContainSubstring("extends Parent"))
		})

		It("should align field names and types", func() {
			result := format("User struct {\n  x int32\n  longName string\n}\n")
			Expect(result).To(ContainSubstring("x        int32"))
			Expect(result).To(ContainSubstring("longName string"))
		})

		It("should format a struct with multiple inheritance", func() {
			source := "A struct {\n  a string\n}\n\nB struct {\n  b string\n}\n\nC struct extends A, B {\n  c string\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("extends A, B"))
		})
	})

	Describe("Field Omissions", func() {
		It("should format field omissions in struct aliases", func() {
			source := "Parent struct {\n  name string\n  age int32\n}\n\nChild struct extends Parent {\n  -age\n  email string\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("-age"))
			Expect(result).To(ContainSubstring("email string"))
		})
	})

	Describe("Actions", func() {
		It("should format an action with payload fields", func() {
			source := "Node struct {\n  action SetName {\n    name string\n  }\n}\n"
			Expect(format(source)).To(Equal(
				"Node struct {\n    action SetName {\n        name string\n    }\n}\n",
			))
		})

		It("should format an action with an empty body", func() {
			source := "Node struct {\n  action Delete {}\n}\n"
			Expect(format(source)).To(Equal("Node struct {\n    action Delete {}\n}\n"))
		})

		It("should separate fields and actions with a blank line", func() {
			source := "Node struct {\n  key string\n  action Rename {\n    name string\n  }\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("key string\n\n    action Rename {"))
		})

		It("should separate multiple actions with a blank line", func() {
			source := "Node struct {\n  action A {\n    x int32\n  }\n  action B {\n    y int32\n  }\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("    }\n\n    action B {"))
		})

		It("should format an action-level domain", func() {
			source := "Node struct {\n  action WithDoc {\n    name string\n    @doc value \"hi\"\n  }\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("action WithDoc {"))
			Expect(result).To(ContainSubstring("name string"))
			Expect(result).To(ContainSubstring("@doc value \"hi\""))
		})

		It("should keep a struct with actions idempotent", func() {
			source := "Node struct {\n  key string\n  action A {\n    x int32\n  }\n  action B {}\n}\n"
			once := format(source)
			Expect(format(once)).To(Equal(once))
		})

		It("should format an action that aliases a struct", func() {
			source := "Node struct {\n  action Set  =  patch.Set\n  action B {}\n}\n"
			Expect(format(source)).To(Equal(
				"Node struct {\n    action Set = patch.Set\n\n    action B {}\n}\n",
			))
		})

		It("should format the doc body of an action alias", func() {
			source := "Node struct {\n  action Set = patch.Set {\n" +
				"  @doc value \"sets a cell.\"\n  }\n  action B {}\n}\n"
			Expect(format(source)).To(Equal(
				"Node struct {\n    action Set = patch.Set {\n" +
					"        @doc value \"sets a cell.\"\n    }\n\n" +
					"    action B {}\n}\n",
			))
		})

		It("should preserve a single extends clause on an action", func() {
			source := "Node struct {\n  name string\n\n  action Rename extends Named {\n    key string\n  }\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("action Rename extends Named {"))
		})

		It("should preserve multiple extends targets on an action", func() {
			source := "Node struct {\n  action Update extends Named, Positioned {\n    key string\n  }\n}\n"
			result := format(source)
			Expect(
				result,
			).To(ContainSubstring("action Update extends Named, Positioned {"))
		})

		It("should preserve an extends clause on an action with an empty body", func() {
			source := "Node struct {\n  action Rename extends Named {}\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("action Rename extends Named {}"))
		})

		It("should keep an action extends clause idempotent", func() {
			source := "Node struct {\n  action Rename extends Named {\n    key string\n  }\n}\n"
			once := format(source)
			Expect(format(once)).To(Equal(once))
		})
	})

	Describe("Partial Field Overrides", func() {
		It(
			"should preserve a standalone optionality marker on a typeless override",
			func() {
				result := format("Child struct extends Parent {\n  key?\n  note?\n}\n")
				Expect(result).To(ContainSubstring("key?"))
				Expect(result).To(ContainSubstring("note?"))
				Expect(result).NotTo(ContainSubstring("key ?"))
			},
		)

		It("should preserve a typeless override that changes only the default", func() {
			result := format("Child struct extends Parent {\n  count = 10\n}\n")
			Expect(result).To(ContainSubstring("count = 10"))
		})

		It("should preserve a typeless override that adds a domain", func() {
			result := format(
				"Child struct extends Parent {\n  name @validate required\n}\n",
			)
			Expect(result).To(ContainSubstring("name @validate required"))
		})

		It("should preserve a domain removal inline and in a body", func() {
			result := format(
				"Child struct extends Parent {\n  name -@validate\n  key? {\n    -@doc\n  }\n}\n",
			)
			Expect(result).To(ContainSubstring("name -@validate"))
			Expect(result).To(ContainSubstring("-@doc"))
		})

		It("should keep a typeless override with a brace body idempotent", func() {
			source := "Child struct extends Parent {\n" +
				"  key? {\n    @doc value \"an optional key\"\n  }\n" +
				"  query {\n    @doc value \"inherits its type\"\n  }\n" +
				"  snapshot?\n" +
				"  expression? = \"\"\n" +
				"}\n"
			once := format(source)
			twice := format(once)
			Expect(twice).To(Equal(once))
			Expect(once).To(ContainSubstring("key?"))
			Expect(once).To(MatchRegexp(`query\s+\{`))
			Expect(once).To(ContainSubstring("snapshot?\n"))
			Expect(once).To(ContainSubstring("expression? = \"\""))
		})
	})

	Describe("Enum Definitions", func() {
		It("should format an empty enum", func() {
			Expect(format("Status enum {}\n")).To(Equal("Status enum {}\n"))
		})

		It("should format an enum with string values", func() {
			result := format(
				"Status enum {\n  ACTIVE = \"active\"\n  INACTIVE = \"inactive\"\n}\n",
			)
			Expect(result).To(ContainSubstring("ACTIVE"))
			Expect(result).To(ContainSubstring("\"active\""))
		})

		It("should align enum values", func() {
			result := format("Status enum {\n  A = 1\n  LONG_NAME = 2\n}\n")
			Expect(result).To(ContainSubstring("A         = 1"))
			Expect(result).To(ContainSubstring("LONG_NAME = 2"))
		})

		It("should format a member that has a keyword as its name", func() {
			Expect(format("Kind enum {\n  chan = 1\n  struct = 2\n}\n")).
				To(Equal("Kind enum {\n    chan   = 1\n    struct = 2\n}\n"))
		})

		It("should format an enum that extends others", func() {
			result := format("AxisKey enum extends XAxisKey, YAxisKey {}\n")
			Expect(
				result,
			).To(ContainSubstring("AxisKey enum extends XAxisKey, YAxisKey {}"))
		})

		It("should format an enum that narrows another", func() {
			Expect(format("Kept enum of telem.DataType   omit {\n  json\n}\n")).
				To(Equal("Kept enum of telem.DataType omit {\n    json\n}\n"))
			Expect(format(
				"DataType enum of telem.DataType {\n  int16\n" +
					"  float64 { @doc value \"is a float.\" }\n}\n",
			)).To(Equal(
				"DataType enum of telem.DataType {\n    int16\n    float64 {\n" +
					"        @doc value \"is a float.\"\n    }\n}\n",
			))
		})

		It("should format an enum with domains", func() {
			source := "Status enum {\n  ACTIVE = 1\n  INACTIVE = 2\n\n  @go output \"core/pkg/status\"\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("ACTIVE"))
			Expect(result).To(ContainSubstring("@go output"))
		})
	})

	Describe("Domains", func() {
		It("should format file-level domains", func() {
			result := format("@go output \"core/pkg/user\"\n\nUser struct {}\n")
			Expect(result).To(ContainSubstring("@go output \"core/pkg/user\""))
		})

		It("should format multiple file-level domains with alignment", func() {
			source := "@ts output \"client/ts/src/range\"\n@go output \"core/pkg/service/range\"\n\nRange struct {}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("@ts output"))
			Expect(result).To(ContainSubstring("@go output"))
		})

		It("should format struct-level domains", func() {
			result := format(
				"User struct {\n  name string\n\n  @go output \"core/pkg/user\"\n}\n",
			)
			Expect(result).To(ContainSubstring("@go output"))
		})

		It("should format inline field domains", func() {
			result := format("User struct {\n  name string @validate required\n}\n")
			Expect(result).To(ContainSubstring("@validate required"))
		})

		It(
			"should format struct-level domain blocks with multiple expressions",
			func() {
				source := "User struct {\n  name string\n\n  @validate {\n    required\n    max_length 255\n  }\n}\n"
				result := format(source)
				Expect(result).To(ContainSubstring("required"))
				Expect(result).To(ContainSubstring("max_length 255"))
			},
		)

		It("should format field body with brace-form domains", func() {
			source := "User struct {\n  name string {\n    @validate required\n    @doc description \"The name\"\n  }\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("@validate"))
			Expect(result).To(ContainSubstring("@doc"))
		})

		It("should keep the expressions of an inline domain block", func() {
			source := "User struct {\n    name string @validate {\n        required\n        max_length 255\n    }\n}\n"
			Expect(format(source)).To(Equal(
				"User struct {\n    name string {\n        @validate {\n            required\n            max_length 255\n        }\n    }\n}\n",
			))
		})

		It("should inline an inline domain block with one expression", func() {
			source := "User struct {\n    name string @validate {\n        required\n    }\n}\n"
			Expect(format(source)).To(Equal(
				"User struct {\n    name string @validate required\n}\n",
			))
		})

		It("should format domain without content", func() {
			source := "User struct {\n  name string @validate\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("@validate"))
		})
	})

	Describe("Domain Sorting", func() {
		It("should sort file-level domains by domain name", func() {
			source := "@ts output \"client/ts\"\n@go output \"core/pkg\"\n@py output \"client/py\"\n\nUser struct {}\n"
			Expect(format(source)).To(Equal(
				"@go output \"core/pkg\"\n@py output \"client/py\"\n@ts output \"client/ts\"\n\nUser struct {}\n",
			))
		})

		It("should sort struct-level domains by name then command", func() {
			source := "User struct {\n    name string\n\n    @go migrate\n    @go marshal\n    @doc value \"is a user.\"\n}\n"
			Expect(format(source)).To(Equal(
				"User struct {\n    name string\n\n    @doc value  \"is a user.\"\n    @go marshal\n    @go migrate\n}\n",
			))
		})

		It("should sort field body domains", func() {
			source := "User struct {\n    key string {\n        @key\n        @doc value \"is the key.\"\n    }\n}\n"
			Expect(format(source)).To(Equal(
				"User struct {\n    key string {\n        @doc value \"is the key.\"\n        @key\n    }\n}\n",
			))
		})

		It("should sort inline field domains", func() {
			source := "User struct {\n    name string @validate required @index\n}\n"
			Expect(format(source)).To(Equal(
				"User struct {\n    name string @index @validate required\n}\n",
			))
		})

		It("should sort inline and body domains as one group", func() {
			source := "User struct {\n    key string @key {\n        @doc value \"is the key.\"\n    }\n}\n"
			first := format(source)
			Expect(first).To(Equal(
				"User struct {\n    key string {\n        @doc value \"is the key.\"\n        @key\n    }\n}\n",
			))
			Expect(format(first)).To(Equal(first))
		})

		It("should keep source order when a comment is attached", func() {
			source := "User struct {\n    name string\n\n    /* migrate first */ @go migrate\n    @go marshal\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("/* migrate first */"))
			migrateIdx := strings.Index(result, "@go migrate")
			marshalIdx := strings.Index(result, "@go marshal")
			Expect(migrateIdx).To(BeNumerically("<", marshalIdx))
		})

		It("should keep the value that the later of two lines sets", func() {
			source := "A struct {\n    key uuid @key\n\n    @go output \"a\"\n" +
				"    @go {\n        name \"B\"\n        output \"b\"\n    }\n}\n"
			output := func(source string) string {
				GinkgoHelper()
				loader := testutil.NewMockFileLoader().Add("t", source)
				table, diag := analyzer.Analyze([]string{"t"}, loader, nil)
				Expect(diag).To(HaveNoDiagnostics())
				expr := MustBeOK(
					table.MustGet("t.A").Domains["go"].Expressions.Find("output"),
				)
				return expr.Values[0].StringValue
			}
			Expect(output(source)).To(Equal("b"))
			Expect(output(format(source))).To(Equal("b"))
		})

		It("should keep both values of two enum member lines of one domain", func() {
			source := "A enum {\n    x = 1 {\n        @go output \"a\"\n" +
				"        @go {\n            name \"B\"\n        }\n    }\n}\n"
			values := func(source string) []string {
				GinkgoHelper()
				loader := testutil.NewMockFileLoader().Add("t", source)
				table, diag := analyzer.Analyze([]string{"t"}, loader, nil)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("t.A").Form.(resolution.EnumForm)
				Expect(ok).To(BeTrue())
				dom := form.Values[0].Domains["go"]
				names := []string{"output", "name"}
				out := make([]string, 0, len(names))
				for _, name := range names {
					expr := MustBeOK(dom.Expressions.Find(name))
					out = append(out, expr.Values[0].StringValue)
				}
				return out
			}
			Expect(values(source)).To(Equal([]string{"a", "B"}))
			Expect(values(format(source))).To(Equal([]string{"a", "B"}))
		})

		DescribeTable("should keep source order when two lines set one expression",
			func(source string) {
				Expect(format(source)).To(Equal(source))
			},
			Entry(
				"of a struct",
				"A struct {\n    @go output \"a\"\n    @go {\n        name \"B\"\n"+
					"        output \"b\"\n    }\n}\n",
			),
			Entry(
				"of a field",
				"A struct {\n    x int32 {\n        @doc value \"a\"\n        @doc {\n"+
					"            name \"B\"\n            value \"b\"\n        }\n    }\n}\n",
			),
		)
	})

	Describe("Type Definitions", func() {
		It("should format a simple typedef", func() {
			Expect(format("UserID uuid\n")).To(Equal("UserID uuid\n"))
		})

		It("should format a typedef with domains", func() {
			source := "ChannelKey uint32 {\n  @go output \"core/pkg/channel\"\n  @ts output \"client/ts/src/channel\"\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("ChannelKey uint32"))
			Expect(result).To(ContainSubstring("@go output"))
			Expect(result).To(ContainSubstring("@ts output"))
		})
	})

	Describe("Struct Aliases", func() {
		It("should format a struct alias", func() {
			result := format("UserAlias = User\n")
			Expect(result).To(ContainSubstring("UserAlias = User"))
		})

		It("should format a struct alias with domains", func() {
			source := "MyStatus = Status {\n  @go output \"core/pkg/status\"\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("MyStatus = Status"))
			Expect(result).To(ContainSubstring("@go output"))
		})
	})

	Describe("Comments", func() {
		It("should preserve line comments", func() {
			result := format("// This is a comment\nUser struct {}\n")
			Expect(result).To(ContainSubstring("// This is a comment"))
		})

		It("should preserve leading comments before definitions", func() {
			source := "// Copyright header\n\nUser struct {}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("// Copyright header"))
			Expect(result).To(ContainSubstring("User struct {}"))
		})

		It("should preserve leading file comments followed by imports", func() {
			source := "// Copyright 2026\n\nimport \"common.oracle\"\n"
			result := format(source)
			Expect(result).To(ContainSubstring("// Copyright 2026"))
			Expect(result).To(ContainSubstring("import \"common.oracle\""))
		})

		It("should keep a blank line splitting the leading comments", func() {
			source := "// Copyright 2026\n// Licensed.\n\n// Tombstone: removed.\n"
			result := format(source)
			Expect(result).To(Equal(source))
			Expect(format(result)).To(Equal(result))
		})

		It("should collapse repeated blank lines between leading comments", func() {
			result := format("// Copyright 2026\n\n\n\n// Tombstone: removed.\n")
			Expect(result).To(Equal("// Copyright 2026\n\n// Tombstone: removed.\n"))
		})

		It("should preserve a comment on its own line before a field", func() {
			source := "User struct {\n    // is the name.\n    name string\n}\n"
			Expect(format(source)).To(Equal(source))
		})

		It("should preserve a comment on its own line before a definition", func() {
			source := "A struct {}\n\n// B is a struct.\nB struct {}\n"
			Expect(format(source)).To(Equal(source))
		})

		It("should preserve the comment of a field that follows an omission", func() {
			source := "U struct extends P {\n    /* n */ name string\n    -key\n}\n"
			Expect(format(source)).To(ContainSubstring("/* n */"))
		})

		It("should preserve the comment of a domain that precedes a field", func() {
			source := "V struct {\n    /* g */ @go output \"x\"\n    name string\n}\n"
			Expect(format(source)).To(ContainSubstring("/* g */"))
		})

		DescribeTable(
			"should keep a comment at the end of a line",
			func(source string) {
				Expect(format(source)).To(Equal(source))
			},
			Entry(
				"field",
				"User struct {\n    name string // the name\n    age  int32\n}\n",
			),
			Entry("definition", "A struct {} // deprecated\n\nB struct {}\n"),
			Entry("import", "import \"a\" // a\nimport \"b\"\n"),
			Entry("file domain", "@go output \"x\" // c\n"),
			Entry("opening brace", "A struct { // c\n    x int32\n}\n"),
			Entry("closing brace", "A struct {\n    x int32\n} // c\n"),
			Entry("field omission", "A struct extends B {\n    -x // c\n}\n"),
			Entry("field domain", "A struct {\n    x int32 @go omit // c\n}\n"),
			Entry(
				"field body domain",
				"A struct {\n    x int32 {\n        @doc value \"x\" // c\n    }\n}\n",
			),
			Entry("struct domain", "A struct {\n    @go omit // c\n}\n"),
			Entry(
				"domain block expression",
				"A struct {\n    @go {\n        output \"x\" // c\n        omit\n    }\n}\n",
			),
			Entry("enum value", "E enum {\n    a = 1 // c\n    b = 2\n}\n"),
			Entry("named variant", "U union on type {\n    a A // c\n    b B\n}\n"),
			Entry("variant omission", "U union on type extends V {\n    -a // c\n}\n"),
			Entry("type definition", "Key uint32 // c\n"),
			Entry("alias", "A = B // c\n"),
			Entry("action", "A struct {\n    action Run = B // c\n}\n"),
			Entry(
				"type parameter",
				"A struct<\n    K, // k\n    V\n> {}\n",
			),
			Entry(
				"struct extends",
				"A struct extends B, // b\n    C { // c\n    x int32\n}\n",
			),
			Entry(
				"array default element",
				"A struct {\n    x int32[] = [\n        1, // one\n        2\n    ]\n}\n",
			),
			Entry(
				"struct default field",
				"A struct {\n    p P = {\n        x = 1, // x\n        y = 2\n    }\n}\n",
			),
		)

		DescribeTable(
			"should keep a comment after an opening bracket",
			func(source string) {
				Expect(format(source)).To(Equal(source))
			},
			Entry(
				"array default",
				"A struct {\n    x int32[] = [ // c\n        1,\n        2\n    ]\n}\n",
			),
			Entry(
				"struct default",
				"A struct {\n    p P = { // c\n        x = 1,\n        y = 2\n    }\n}\n",
			),
			Entry("type parameters", "A struct< // c\n    K,\n    V\n> {}\n"),
			Entry(
				"domain block",
				"A struct {\n    @go { // c\n        output \"x\"\n        omit\n    }\n}\n",
			),
			Entry(
				"field body",
				"A struct {\n    x int32 { // c\n        @doc value \"x\"\n    }\n}\n",
			),
			Entry(
				"enum value",
				"A enum {\n    a = 1 { // c\n        @go name \"x\"\n    }\n}\n",
			),
			Entry("enum", "A enum { // c\n    a = 1\n}\n"),
			Entry(
				"named variant",
				"A union on type {\n    b B { // c\n        @go omit\n    }\n}\n",
			),
			Entry("alias", "A = B { // c\n    @go omit\n}\n"),
			Entry("type definition", "A int32 { // c\n    @go omit\n}\n"),
			Entry(
				"action",
				"A struct {\n    action Run { // c\n        x int32\n    }\n}\n",
			),
			Entry("union", "A union on type { // c\n    b B\n}\n"),
			Entry("filter", "A filter B { // c\n    x int32\n}\n"),
			Entry(
				"inline variant",
				"A union on type {\n    b { // c\n        x int32\n    }\n}\n",
			),
		)

		It("should move a comment inside a line to the end of the line", func() {
			Expect(format("A struct {\n    x /* c */ int32\n}\n")).
				To(Equal("A struct {\n    x int32 /* c */\n}\n"))
		})

		It("should keep the comment of an import with that import", func() {
			source := "import \"a\"\nimport \"c\"\n// about b\nimport \"b\"\n"
			Expect(format(source)).To(Equal(
				"import \"a\"\n// about b\nimport \"b\"\nimport \"c\"\n",
			))
		})

		DescribeTable("should keep a comment inside a list",
			func(source string) {
				Expect(format(source)).To(Equal(source))
			},
			Entry("type parameters", "A struct<\n    // k\n    K,\n    V\n> {}\n"),
			Entry(
				"type parameters before the closing bracket",
				"A struct<\n    K,\n    V\n    // v\n> {}\n",
			),
			Entry("struct extends", "A struct extends B,\n    // c\n    C {}\n"),
			Entry("enum extends", "A enum extends B,\n    // c\n    C {}\n"),
			Entry(
				"union extends",
				"A union on type extends B,\n    // c\n    C {\n    b B\n}\n",
			),
			Entry(
				"action extends",
				"A struct {\n    action Run extends B,\n        // c\n        C {}\n}\n",
			),
			Entry(
				"inline variant extends",
				"A union on type {\n    b extends B,\n        // c\n        C {}\n}\n",
			),
			Entry(
				"array default",
				"A struct {\n    x int32[] = [\n        1,\n        // two\n        2\n    ]\n}\n",
			),
			Entry(
				"array default before the closing bracket",
				"A struct {\n    x int32[] = [\n        1\n        // end\n    ]\n}\n",
			),
			Entry(
				"struct default",
				"A struct {\n    p P = {\n        // x\n        x = 1,\n        y = 2\n    }\n}\n",
			),
			Entry(
				"struct default before the closing brace",
				"A struct {\n    p P = {\n        x = 1\n        // end\n    }\n}\n",
			),
			Entry(
				"nested default",
				"A struct {\n    p P[] = [\n        {\n            // x\n            x = 1\n"+
					"        }\n    ]\n}\n",
			),
		)

		DescribeTable("should keep a comment before a closing brace",
			func(source string) {
				Expect(format(source)).To(Equal(source))
			},
			Entry("struct", "A struct {\n    x int32\n    // c\n}\n"),
			Entry("empty struct", "A struct {\n    // c\n}\n"),
			Entry("enum", "A enum {\n    a = 1\n    // c\n}\n"),
			Entry("empty enum", "A enum {\n    // c\n}\n"),
			Entry(
				"enum value",
				"A enum {\n    a = 1 {\n        @go name \"x\"\n        // c\n    }\n}\n",
			),
			Entry(
				"field body",
				"A struct {\n    x int32 {\n        @doc value \"x\"\n        // c\n    }\n}\n",
			),
			Entry(
				"action",
				"A struct {\n    action Run {\n        x int32\n        // c\n    }\n}\n",
			),
			Entry("alias", "A = B {\n    @go omit\n    // c\n}\n"),
			Entry("type definition", "A int32 {\n    @go omit\n    // c\n}\n"),
			Entry("union", "A union on type {\n    b B\n    // c\n}\n"),
			Entry(
				"named variant",
				"A union on type {\n    b B {\n        @go omit\n        // c\n    }\n}\n",
			),
			Entry(
				"inline variant",
				"A union on type {\n    b {\n        x int32\n        // c\n    }\n}\n",
			),
			Entry("filter", "A filter B {\n    x int32\n    // c\n}\n"),
			Entry(
				"empty action",
				"A struct {\n    action Run {\n        // c\n    }\n}\n",
			),
			Entry("empty alias", "A = B {\n    // c\n}\n"),
			Entry("empty type definition", "A int32 {\n    // c\n}\n"),
			Entry("empty union", "A union on type {\n    // c\n}\n"),
			Entry(
				"empty named variant",
				"A union on type {\n    b B {\n        // c\n    }\n}\n",
			),
			Entry(
				"empty inline variant",
				"A union on type {\n    b {\n        // c\n    }\n}\n",
			),
			Entry("empty filter", "A filter B {\n    // c\n}\n"),
		)

		DescribeTable(
			"should keep a comment inside a domain block",
			func(source string) {
				Expect(format(source)).To(Equal(source))
			},
			Entry(
				"before an expression",
				"A struct {\n    @go {\n        output \"x\"\n        // c\n"+
					"        omit\n    }\n}\n",
			),
			Entry(
				"before the closing brace",
				"A struct {\n    @go {\n        output \"x\"\n        omit\n"+
					"        // c\n    }\n}\n",
			),
			Entry(
				"of one expression",
				"A struct {\n    @go {\n        // c\n        output \"x\"\n    }\n}\n",
			),
			Entry(
				"with no expressions",
				"A struct {\n    @go {\n        // c\n    }\n}\n",
			),
			Entry("of a file domain", "@go {\n    // c\n    output \"x\"\n}\n"),
			Entry(
				"of an inline field domain",
				"A struct {\n    x int32 {\n        @validate {\n            // c\n"+
					"            required\n        }\n    }\n}\n",
			),
		)

		It("should keep a comment in an inline field domain block", func() {
			Expect(format(
				"A struct {\n    x int32 @validate {\n        // c\n" +
					"        required\n    }\n}\n",
			)).To(Equal(
				"A struct {\n    x int32 {\n        @validate {\n            // c\n" +
					"            required\n        }\n    }\n}\n",
			))
		})

		It("should keep a comment at the end of the file", func() {
			source := "A struct {}\n\n// c\n"
			Expect(format(source)).To(Equal(source))
			Expect(format("A struct {}\n// c\n")).To(Equal(source))
		})

		It("should leave glued leading comments glued", func() {
			source := "// Copyright 2026\n// Tombstone: removed.\n"
			Expect(format(source)).To(Equal(source))
		})
	})

	Describe("Blank Lines", func() {
		It("should insert blank line between imports and definitions", func() {
			result := format("import \"common.oracle\"\nUser struct {}\n")
			Expect(
				result,
			).To(ContainSubstring("import \"common.oracle\"\n\nUser struct {}"))
		})

		It("should insert blank line between definitions", func() {
			result := format("User struct {}\nStatus enum {}\n")
			Expect(result).To(ContainSubstring("User struct {}\n\nStatus enum {}"))
		})

		It("should insert blank line between file domains and definitions", func() {
			result := format("@go output \"core/pkg/user\"\nUser struct {}\n")
			Expect(
				result,
			).To(ContainSubstring("@go output \"core/pkg/user\"\n\nUser struct {}"))
		})

		It("should insert blank line between imports and file domains", func() {
			result := format(
				"import \"common.oracle\"\n@go output \"core/pkg/user\"\n\nUser struct {}\n",
			)
			Expect(
				result,
			).To(ContainSubstring("import \"common.oracle\"\n\n@go output"))
		})
	})

	Describe("Trailing Newline", func() {
		It("should ensure trailing newline", func() {
			Expect(format("User struct {}")).To(HaveSuffix("\n"))
		})
	})

	Describe("Type Parameters", func() {
		It("should format struct with type parameters", func() {
			result := format("Response<T> struct {\n  data T\n}\n")
			Expect(result).To(ContainSubstring("Response<T>"))
		})

		It("should format type params with extends constraint", func() {
			result := format("Status<D extends record> struct {\n  data D\n}\n")
			Expect(result).To(ContainSubstring("<D extends record>"))
		})

		It("should format type params with default value", func() {
			result := format("Config<T = string> struct {\n  value T\n}\n")
			Expect(result).To(ContainSubstring("<T = string>"))
		})

		It("should format type params with extends and default", func() {
			result := format(
				"Task<C extends record = record> struct {\n  config C\n}\n",
			)
			Expect(result).To(ContainSubstring("extends record"))
			Expect(result).To(ContainSubstring("= record"))
		})

		It("should format struct alias with type parameters", func() {
			result := format("MyResponse<T> = Response<T>\n")
			Expect(result).To(ContainSubstring("MyResponse<T>"))
			Expect(result).To(ContainSubstring("Response<T>"))
		})

		It("should format typedef with type parameters", func() {
			result := format("List<T> T[]\n")
			Expect(result).To(ContainSubstring("List<T>"))
		})

		It("should format optional type parameter", func() {
			result := format("Wrapper<T?> struct {\n  value T\n}\n")
			Expect(result).To(ContainSubstring("<T?>"))
		})
	})

	Describe("Complex Types", func() {
		It("should format map types", func() {
			result := format("Config struct {\n  metadata map<string, record>\n}\n")
			Expect(result).To(ContainSubstring("map<string, record>"))
		})

		It("should format optional types", func() {
			result := format("User struct {\n  nickname string?\n}\n")
			Expect(result).To(ContainSubstring("string?"))
		})

		It("should format array types", func() {
			result := format("User struct {\n  tags string[]\n}\n")
			Expect(result).To(ContainSubstring("string[]"))
		})

		It("should format fixed-size array types", func() {
			result := format("Data struct {\n  values float64[10]\n}\n")
			Expect(result).To(ContainSubstring("float64[10]"))
		})

		It("should format optional map types", func() {
			result := format("Config struct {\n  metadata map<string, record>?\n}\n")
			Expect(result).To(ContainSubstring("map<string, record>?"))
		})

		It("should format type args on references", func() {
			result := format(
				"Response struct extends Base<string> {\n  data string\n}\n",
			)
			Expect(result).To(ContainSubstring("Base<string>"))
		})

		It("should format qualified type references", func() {
			result := format("User struct {\n  role access.Role\n}\n")
			Expect(result).To(ContainSubstring("access.Role"))
		})
	})

	Describe("Expression Values", func() {
		It("should format integer expression values", func() {
			result := format(
				"User struct {\n  name string @validate max_length 255\n}\n",
			)
			Expect(result).To(ContainSubstring("max_length 255"))
		})

		It("should format string expression values", func() {
			result := format("@go output \"core/pkg/user\"\n\nUser struct {}\n")
			Expect(result).To(ContainSubstring("\"core/pkg/user\""))
		})

		It("should format boolean expression values", func() {
			result := format("User struct {\n  active bool = true\n}\n")
			Expect(result).To(ContainSubstring("= true"))
		})

		It("should format a field default before a brace body", func() {
			result := format(
				"Item struct {\n  count int32 = 7 {\n    @doc value \"is a counter.\"\n  }\n}\n",
			)
			Expect(result).To(ContainSubstring("count int32 = 7 {"))
		})

		It("should keep the spelling of a duration default", func() {
			result := format("Item struct {\n  t telem.TimeSpan = 1m30s\n}\n")
			Expect(result).To(ContainSubstring("t telem.TimeSpan = 1m30s"))
		})

		It("should keep the spelling of a duration rule value", func() {
			result := format(
				"Item struct {\n  t telem.TimeSpan { @validate multiple_of 1m30s }\n}\n",
			)
			Expect(result).To(ContainSubstring("@validate multiple_of 1m30s"))
		})

		It("should keep the spelling of a rate default", func() {
			result := format("Item struct {\n  r telem.Rate = 1.5kHz\n}\n")
			Expect(result).To(ContainSubstring("r telem.Rate = 1.5kHz"))
		})

		It("should keep the spelling of a rate rule value", func() {
			result := format(
				"Item struct {\n  r telem.Rate { @validate max 1MHz }\n}\n",
			)
			Expect(result).To(ContainSubstring("@validate max 1MHz"))
		})

		It("should format an empty array default", func() {
			result := format("Item struct {\n  vals float64[] = []\n}\n")
			Expect(result).To(ContainSubstring("vals float64[] = []"))
		})

		It("should format a populated array default", func() {
			result := format("Item struct {\n  vals float64[] = [1.5, 2.5]\n}\n")
			Expect(result).To(ContainSubstring("vals float64[] = [1.5, 2.5]"))
		})

		It("should format an empty struct default", func() {
			result := format(
				"Point struct {\n  x int32\n}\nItem struct {\n  p Point = {}\n}\n",
			)
			Expect(result).To(ContainSubstring("p Point = {}"))
		})

		It("should format a populated struct default", func() {
			result := format(
				"Point struct {\n  x int32\n  y int32\n}\nItem struct {\n  p Point = { x = 1, y = 2 }\n}\n",
			)
			Expect(result).To(ContainSubstring("p Point = { x = 1, y = 2 }"))
		})

		It("should format a nested struct default", func() {
			result := format(
				"Inner struct {\n  tags string[]\n}\nMid struct {\n  inner Inner\n}\nItem struct {\n  m Mid = { inner = { tags = [\"a\"] } }\n}\n",
			)
			Expect(
				result,
			).To(ContainSubstring("m Mid = { inner = { tags = [\"a\"] } }"))
		})

		It(
			"should break a struct default across lines when it overflows the line",
			func() {
				src := "Inner struct {\n  one int32\n  two int32\n  three int32\n}\n" +
					"Outer struct {\n  a Inner\n  b Inner\n  c Inner\n}\n" +
					"Item struct {\n  o Outer = { a = { one = 1, two = 2, three = 3 }, b = { one = 1, two = 2, three = 3 }, c = { one = 1, two = 2, three = 3 } }\n}\n"
				result := format(src)
				Expect(result).To(ContainSubstring("o Outer = {\n"))
				Expect(
					result,
				).To(ContainSubstring("        a = { one = 1, two = 2, three = 3 },\n"))
				Expect(
					result,
				).To(ContainSubstring("        c = { one = 1, two = 2, three = 3 }\n"))
				Expect(result).To(ContainSubstring("    }\n"))
				Expect(result).ToNot(ContainSubstring("three = 3 },\n    }"))
				Expect(format(result)).To(Equal(result))
			},
		)

		It("should format qualified ident expression values", func() {
			result := format(
				"User struct {\n  role string @relation target access.Role\n}\n",
			)
			Expect(result).To(ContainSubstring("target access.Role"))
		})
	})

	Describe("Doc Strings", func() {
		It("should keep a single-quoted doc that fits its line", func() {
			source := "Color struct {\n" +
				"    b uint8 {\n" +
				"        @doc value \"is the blue component (0-255).\"\n" +
				"    }\n" +
				"}\n"
			Expect(format(source)).To(Equal(source))
		})

		It("should convert an over-long single-quoted doc to wrapped triple form",
			func() {
				doc := "is the blue component of the color measured on the usual " +
					"eight bit integer scale running from zero up to two hundred " +
					"fifty five inclusive."
				source := "Color struct {\n" +
					"    b uint8 {\n" +
					"        @doc value \"" + doc + "\"\n" +
					"    }\n" +
					"}\n"
				result := format(source)
				Expect(result).To(Equal("Color struct {\n" +
					"    b uint8 {\n" +
					"        @doc value \"\"\"\n" +
					"            is the blue component of the color measured on the " +
					"usual eight bit integer\n" +
					"            scale running from zero up to two hundred fifty " +
					"five inclusive.\n" +
					"        \"\"\"\n" +
					"    }\n" +
					"}\n"))
				Expect(format(result)).To(Equal(result))
			})

		It("should not convert an over-long string outside the doc domain", func() {
			path := "core/pkg/service/some/very/deeply/nested/output/path/that/" +
				"keeps/going/well/past/the/line/limit"
			source := "@go output \"" + path + "\"\n\nUser struct {}\n"
			Expect(format(source)).To(ContainSubstring("output \"" + path + "\""))
		})

		It("should move triple-quoted content off the quote lines and indent it",
			func() {
				source := "Level enum {\n" +
					"    h1 = \"h1\"\n" +
					"\n" +
					"    @doc value \"\"\"is a typography level.\n" +
					"Order is descending.\"\"\"\n" +
					"}\n"
				result := format(source)
				Expect(result).To(ContainSubstring(
					"    @doc value \"\"\"\n" +
						"        is a typography level. Order is descending.\n" +
						"    \"\"\"\n",
				))
				Expect(format(result)).To(Equal(result))
			})

		It("should keep relative indentation when re-indenting content", func() {
			source := "Thing struct {\n" +
				"    @doc value \"\"\"is an example:\n" +
				"\n" +
				"id := ID{\n" +
				"    Key: \"a\",\n" +
				"}\"\"\"\n" +
				"}\n"
			result := format(source)
			Expect(result).To(ContainSubstring(
				"    @doc value \"\"\"\n" +
					"        is an example:\n" +
					"\n" +
					"        id := ID{\n" +
					"            Key: \"a\",\n" +
					"        }\n" +
					"    \"\"\"\n",
			))
			Expect(format(result)).To(Equal(result))
		})

		It("should format a triple-quoted doc with blank lines in CRLF source", func() {
			source := "Thing struct {\r\n" +
				"    @doc value \"\"\"\r\n" +
				"        is an example:\r\n" +
				"\r\n" +
				"        more text.\r\n" +
				"    \"\"\"\r\n" +
				"}\r\n"
			lf := strings.ReplaceAll(source, "\r\n", "\n")
			Expect(format(source)).To(Equal(format(lf)))
		})

		It("should re-fill short prose lines to the line limit", func() {
			source := "Symbol struct {\n" +
				"    key string {\n" +
				"        @doc value \"\"\"\n" +
				"            is the handle identifier used when\n" +
				"            linking symbols.\n" +
				"        \"\"\"\n" +
				"    }\n" +
				"}\n"
			result := format(source)
			Expect(result).To(ContainSubstring(
				"        @doc value \"\"\"\n" +
					"            is the handle identifier used when linking symbols.\n" +
					"        \"\"\"\n",
			))
			Expect(format(result)).To(Equal(result))
		})

		It("should break an inline triple-quoted doc into brace form", func() {
			source := "Thing struct {\n" +
				"    key string @doc value \"\"\"is short.\"\"\"\n" +
				"}\n"
			result := format(source)
			Expect(result).To(ContainSubstring(
				"    key string {\n" +
					"        @doc value \"\"\"\n" +
					"            is short.\n" +
					"        \"\"\"\n" +
					"    }\n",
			))
			Expect(format(result)).To(Equal(result))
		})
	})

	Describe("Filter Definitions", func() {
		It("should format an empty filter", func() {
			Expect(
				format("Where filter Range {}\n"),
			).To(Equal("Where filter Range {}\n"))
		})

		It("should align bare and typed lines", func() {
			source := "Where   filter   Range {\n  key\n  name\n" +
				"  overlaps telem.TimeRange\n  labels label.Key[]\n}\n"
			Expect(format(source)).To(Equal("Where filter Range {\n" +
				"    key\n" +
				"    name\n" +
				"    overlaps telem.TimeRange\n" +
				"    labels   label.Key[]\n" +
				"}\n"))
		})

		It("should format line and filter domains", func() {
			source := "Where filter Range {\n  overlaps telem.TimeRange {\n" +
				"    @doc value \"matches overlaps.\"\n  }\n" +
				"  @response type APIRange\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring(
				"    overlaps telem.TimeRange {\n" +
					"        @doc value \"matches overlaps.\"\n    }\n",
			))
			Expect(result).To(ContainSubstring("\n\n    @response type APIRange\n}"))
		})

		It("should be idempotent", func() {
			source := "Where filter Range {\n  key\n  labels label.Key[] {\n" +
				"    @doc value \"matches labels.\"\n  }\n}\n"
			once := format(source)
			Expect(format(once)).To(Equal(once))
		})
	})

	Describe("Constant Definitions", func() {
		It("should format an empty list", func() {
			Expect(format("Units   const   Unit[]  = [ ]\n")).
				To(Equal("Units const Unit[] = []\n"))
		})

		It("should keep a short list on one line", func() {
			Expect(format("Names const string[]=[\"a\",\"b\"]\n")).
				To(Equal("Names const string[] = [\"a\", \"b\"]\n"))
		})

		It("should put each value of a long list on its own line", func() {
			source := "Units const Unit[] = [{ symbol = \"psi\", " +
				"factor = 6894.757293168362 }, { symbol = \"bar\", " +
				"factor = 100000.0 }]\n"
			formatted := "Units const Unit[] = [\n" +
				"    { symbol = \"psi\", factor = 6894.757293168362 },\n" +
				"    { symbol = \"bar\", factor = 100000.0 }\n" +
				"]\n"
			Expect(format(source)).To(Equal(formatted))
			Expect(format(formatted)).To(Equal(formatted))
		})

		It("should keep comments and domains", func() {
			source := "Key uint8\n\n// Pressures\nUnits const Unit[] = [\n  // gauge\n" +
				"  { symbol = \"psig\" } // US\n] {\n" +
				"  @doc value \"holds each unit.\"\n}\n"
			formatted := "Key uint8\n\n// Pressures\nUnits const Unit[] = [\n    // gauge\n" +
				"    { symbol = \"psig\" } // US\n] {\n" +
				"    @doc value \"holds each unit.\"\n}\n"
			Expect(format(source)).To(Equal(formatted))
			Expect(format(formatted)).To(Equal(formatted))
		})
	})

	Describe("Union Definitions", func() {
		It("should format an empty union", func() {
			Expect(
				format("Empty union on type {}\n"),
			).To(Equal("Empty union on type {}\n"))
		})

		It("should keep the enum a union borrows as its discriminator", func() {
			source := "Kind enum {\n  a = \"a\"\n}\nA struct {}\nFoo union on kind Kind {\n  a A\n}\n"
			Expect(format(source)).To(ContainSubstring("Foo union on kind Kind {"))
		})

		It("should format a simple union with variants", func() {
			source := "A struct {}\nB struct {}\nFoo union on type {\n  a A\n  b B\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("Foo union on type {"))
			Expect(result).To(ContainSubstring("a A"))
			Expect(result).To(ContainSubstring("b B"))
		})

		It("should align variant names", func() {
			source := "A struct {}\nLongName struct {}\nFoo union on type {\n  x A\n  veryLongVariant LongName\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("x               A"))
			Expect(result).To(ContainSubstring("veryLongVariant LongName"))
		})

		It("should format a union with extends", func() {
			source := "Base struct {\n  k string\n}\nA struct {}\nB struct {}\nFoo union on type extends Base {\n  a A\n  b B\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("Foo union on type extends Base {"))
		})

		It("should format actions after the variants of a union", func() {
			source := "A struct {}\nFoo union on type {\n  action Rename {\n    name string\n  }\n  a A\n  action Reset {}\n  @doc value \"is a foo.\"\n}\n"
			Expect(format(source)).To(Equal(
				"A struct {}\n\nFoo union on type {\n    a A\n\n" +
					"    action Rename {\n        name string\n    }\n\n" +
					"    action Reset {}\n\n" +
					"    @doc value \"is a foo.\"\n}\n",
			))
		})

		It("should format variant omits before the variants of a union", func() {
			source := "A struct {}\nFoo union on type extends v0.Foo {\n" +
				"  a A\n  -b\n  -c\n}\n"
			Expect(format(source)).To(Equal(
				"A struct {}\n\nFoo union on type extends v0.Foo {\n" +
					"    -b\n    -c\n    a A\n}\n",
			))
		})

		It("should format a union that holds only variant omits", func() {
			source := "Foo union on type extends v0.Foo {\n  -b\n}\n"
			Expect(format(source)).To(Equal(
				"Foo union on type extends v0.Foo {\n    -b\n}\n",
			))
		})

		It("should keep a comment above a variant omit", func() {
			source := "Foo union on type extends v0.Foo {\n  // b is gone.\n  -b\n}\n"
			Expect(format(source)).To(Equal(
				"Foo union on type extends v0.Foo {\n    // b is gone.\n    -b\n}\n",
			))
		})

		It("should format a union that holds only actions", func() {
			source := "Foo union on type {\n  action Reset {}\n}\n"
			Expect(format(source)).To(Equal(
				"Foo union on type {\n    action Reset {}\n}\n",
			))
		})

		It("should format a union with multiple bases", func() {
			source := "X struct {\n  x string\n}\nY struct {\n  y string\n}\nA struct {}\nB struct {}\nFoo union on kind extends X, Y {\n  a A\n  b B\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("union on kind extends X, Y {"))
		})

		It("should format inline variant bodies with struct-body formatting", func() {
			source := "Base struct {\n  k string\n}\nFoo union on type extends Base {\n  a {\n    width float64\n  }\n  b extends Base {\n    height float64\n  }\n  c {}\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("a {"))
			Expect(result).To(ContainSubstring("width float64"))
			Expect(result).To(ContainSubstring("b extends Base {"))
			Expect(result).To(ContainSubstring("c {}"))
		})

		It("should be idempotent on inline variant bodies", func() {
			source := "Foo union on type {\n  a {\n    width float64\n  }\n  b {}\n}\n"
			once := format(source)
			Expect(format(once)).To(Equal(once))
		})

		It("should format a union with per-variant domains", func() {
			source := "A struct {}\nB struct {}\nFoo union on type {\n  a A {\n    @doc value \"variant a\"\n  }\n  b B\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("a A {"))
			Expect(result).To(ContainSubstring("@doc value \"variant a\""))
		})

		It("should format a union with union-level domains", func() {
			source := "A struct {}\nB struct {}\nFoo union on type {\n  a A\n  b B\n  @doc value \"the foo union\"\n}\n"
			result := format(source)
			Expect(result).To(ContainSubstring("@doc value \"the foo union\""))
		})

		It("should be idempotent for unions and produce the canonical layout", func() {
			source := "A struct {\n    x int32\n}\n\nB struct {\n    y string\n}\n\nBase struct {\n    k string\n}\n\nFoo union on type extends Base {\n    a A\n    b B\n}\n"
			first := format(source)
			Expect(first).To(Equal(source))
			Expect(format(first)).To(Equal(first))
		})
	})

	Describe("Idempotency", func() {
		It("should produce the same output when formatted twice", func() {
			source := "import \"common.oracle\"\n\n@go output \"core/pkg/user\"\n\nUser struct {\n  name string @validate required\n  age  int32\n}\n"
			first := format(source)
			second := format(first)
			Expect(second).To(Equal(first))
		})

		It("should be idempotent for complex schemas", func() {
			source := "import \"label.oracle\"\n\n@ts output \"client/ts\"\n@go output \"core/pkg\"\n\nStatus enum {\n  ACTIVE = 1\n  INACTIVE = 2\n}\n\nUser struct {\n  name string\n  age int32\n}\n"
			first := format(source)
			second := format(first)
			Expect(second).To(Equal(first))
		})
	})
})
