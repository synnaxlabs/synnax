// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package migrate_test

import (
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/go/migrate"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/oracle/versions"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// generateChain builds a two-version chain for resource in a temp repo, analyzes the
// live schema at the standard output path, and returns Generate's files by path.
func generateChain(resource, v0, v1, live string) map[string]string {
	GinkgoHelper()
	root := GinkgoT().TempDir()
	write := func(rel, content string) {
		GinkgoHelper()
		full := filepath.Join(root, rel)
		Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
		Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
	}
	write("schemas/synnax/versions/"+resource+"/v0.oracle", v0)
	write("schemas/synnax/versions/"+resource+"/v1.oracle", v1)
	chains := MustSucceed(versions.Discover(root))
	resolver := versions.NewResolver(chains, analyzer.NewStandardFileLoader(root))
	table := resolution.NewTable()
	diag := analyzer.AnalyzeSeeded(
		"@go output \"core/pkg/service/"+resource+"\"\n\n"+live,
		"schemas/synnax/"+resource+".oracle", resource,
		analyzer.NewStandardFileLoader(root), table,
	)
	Expect(diag).To(HaveNoDiagnostics())
	resp := MustSucceed(migrate.New().Generate(&plugin.Request{
		Resolutions: table, RepoRoot: root, Versions: resolver,
	}))
	out := make(map[string]string, len(resp.Files))
	for _, f := range resp.Files {
		out[f.Path] = string(f.Content)
	}
	return out
}

var _ = Describe("Chain migrate.gen.go", func() {
	It("Should emit auto-copies as a pure function of adjacent files", func() {
		root := GinkgoT().TempDir()
		write := func(rel, content string) {
			GinkgoHelper()
			full := filepath.Join(root, rel)
			Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
			Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
		}
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
	key uuid @key
	name string

	@go marshal
	@go migrate
}
`)
		write("schemas/synnax/versions/channel/v1.oracle", `
Channel struct {
	key uuid @key
	name string
	virtual bool

	@go marshal
	@go migrate
}
`)
		chains := MustSucceed(versions.Discover(root))
		resolver := versions.NewResolver(
			chains, analyzer.NewStandardFileLoader(root),
		)
		table := resolution.NewTable()
		diag := analyzer.AnalyzeSeeded(
			`
@go output "core/pkg/service/channel"

Channel struct {
	key uuid @key
	name string
	virtual bool

}
`,
			"schemas/synnax/channel.oracle", "channel",
			analyzer.NewStandardFileLoader(root), table,
		)
		Expect(diag).To(HaveNoDiagnostics())
		resp := MustSucceed(migrate.New().Generate(&plugin.Request{
			Resolutions: table, RepoRoot: root, Versions: resolver,
		}))
		var content string
		for _, f := range resp.Files {
			if f.Path == "core/pkg/service/channel/versions/v1/migrate.gen.go" {
				content = string(f.Content)
			}
		}
		Expect(content).ToNot(BeEmpty())
		Expect(content).To(ContainSubstring("package v1"))
		Expect(content).To(ContainSubstring("igrateChannel"))
		Expect(content).To(ContainSubstring("Key: old.Key"))
		Expect(content).To(ContainSubstring("Name: old.Name"))
	})

	DescribeTable(
		"Should copy a string that gains or loses a type name when Go takes it",
		func(declaration, old, next string, matcher types.GomegaMatcher) {
			schema := func(typ string) string {
				return declaration + `
Rack struct {
	key  uint32 @key
	name ` + typ + `

	@go marshal
	@go migrate
}
`
			}
			files := generateChain("rack", schema(old), schema(next), schema(next))
			Expect(files["core/pkg/service/rack/versions/v1/migrate.gen.go"]).
				To(SatisfyAll(ContainSubstring("old.Key"), matcher))
		},
		Entry("an alias", "Name = string\n", "string", "Name",
			ContainSubstring("old.Name")),
		Entry(
			"an alias of an alias",
			"Text = string\n\nName = Text\n",
			"string",
			"Name",
			ContainSubstring("old.Name"),
		),
		Entry("an optional alias", "Name = string\n", "string?", "Name?",
			ContainSubstring("old.Name")),
		Entry("an alias that becomes a string", "Name = string\n", "Name", "string",
			ContainSubstring("old.Name")),
		Entry("an alias of a number", "Name = uint32\n", "string", "Name",
			Not(ContainSubstring("old.Name"))),
		Entry("a distinct type", "Name string\n", "string", "Name",
			Not(ContainSubstring("old.Name"))),
	)

	It("Should drop unknown values of a string list typed as an enum", func() {
		files := generateChain("rack", `
Rack struct {
	key  uint32 @key
	tags string[]

	@go marshal
	@go migrate
}
`, `
Tag enum {
	a = "a"

	@unknown drop
}

Rack struct {
	key  uint32 @key
	tags Tag[]

	@go marshal
	@go migrate
}
`, `
Tag enum {
	a = "a"

	@unknown drop
}

Rack struct {
	key  uint32 @key
	tags Tag[]
}
`)
		Expect(files["core/pkg/service/rack/versions/v1/migrate.gen.go"]).To(
			ContainSubstring(
				"lo.FilterMap(old.Tags, func(v string, _ int) (Tag, bool) {",
			),
		)
	})

	It("Should leave a field re-keyed across primitive kinds to the hand migration",
		func() {
			root := GinkgoT().TempDir()
			write := func(rel, content string) {
				GinkgoHelper()
				full := filepath.Join(root, rel)
				Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
				Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
			}
			write("schemas/synnax/versions/task/v0.oracle", `
Key uint64 {
	@go marshal flex
}

Task struct {
	key Key @key
	name string

	@go marshal
	@go migrate
}
`)
			write("schemas/synnax/versions/task/v1.oracle", `
Key = uuid

Task struct {
	key Key @key
	name string

	@go marshal
	@go migrate
}
`)
			chains := MustSucceed(versions.Discover(root))
			resolver := versions.NewResolver(
				chains, analyzer.NewStandardFileLoader(root),
			)
			table := resolution.NewTable()
			diag := analyzer.AnalyzeSeeded(
				`
@go output "core/pkg/service/task"

Key = uuid

Task struct {
	key Key @key
	name string

}
`,
				"schemas/synnax/task.oracle", "task",
				analyzer.NewStandardFileLoader(root), table,
			)
			Expect(diag).To(HaveNoDiagnostics())
			resp := MustSucceed(migrate.New().Generate(&plugin.Request{
				Resolutions: table, RepoRoot: root, Versions: resolver,
			}))
			var content string
			for _, f := range resp.Files {
				if f.Path == "core/pkg/service/task/versions/v1/migrate.gen.go" {
					content = string(f.Content)
				}
			}
			Expect(content).ToNot(BeEmpty())
			Expect(content).To(ContainSubstring("Name: old.Name"))
			Expect(content).ToNot(ContainSubstring("Key: "))
			Expect(content).ToNot(ContainSubstring("autoMigrateKey"))
		})

	It("Should copy an extends parent pinned to one dependency version", func() {
		root := GinkgoT().TempDir()
		write := func(rel, content string) {
			GinkgoHelper()
			full := filepath.Join(root, rel)
			Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
			Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
		}
		write("schemas/synnax/versions/base/v0.oracle", `
Base struct {
	name string

	@go marshal
}
`)
		write("schemas/synnax/base.oracle", `
@go output "core/pkg/service/base"

Base struct {
	name string
}
`)
		write("schemas/synnax/versions/node/v0.oracle", `
import "schemas/synnax/versions/base/v0"

Node struct extends base.Base {
	key uuid @key

	@go marshal
	@go migrate
}
`)
		write("schemas/synnax/versions/node/v1.oracle", `
import "schemas/synnax/versions/base/v0"

Node struct extends base.Base {
	key uuid @key
	virtual bool

	@go marshal
	@go migrate
}
`)
		chains := MustSucceed(versions.Discover(root))
		resolver := versions.NewResolver(
			chains, analyzer.NewStandardFileLoader(root),
		)
		table := resolution.NewTable()
		diag := analyzer.AnalyzeSeeded(
			`
import "schemas/synnax/base"

@go output "core/pkg/service/node"

Node struct extends base.Base {
	key uuid @key
	virtual bool
}
`,
			"schemas/synnax/node.oracle", "node",
			analyzer.NewStandardFileLoader(root), table,
		)
		Expect(diag).To(HaveNoDiagnostics())
		resp := MustSucceed(migrate.New().Generate(&plugin.Request{
			Resolutions: table, RepoRoot: root, Versions: resolver,
		}))
		var content string
		for _, f := range resp.Files {
			if f.Path == "core/pkg/service/node/versions/v1/migrate.gen.go" {
				content = string(f.Content)
			}
		}
		Expect(content).ToNot(BeEmpty())
		Expect(content).To(ContainSubstring("Base: old.Base"))
		Expect(content).To(ContainSubstring("Key: old.Key"))
	})

	It("Should leave a nested list of a shared generic of a changed type to the "+
		"hand migration", func() {
		root := GinkgoT().TempDir()
		write := func(rel, content string) {
			GinkgoHelper()
			full := filepath.Join(root, rel)
			Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
			Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
		}
		write("schemas/synnax/versions/base/v0.oracle", `
Wrap struct<T extends record> {
	value T

	@go marshal
}
`)
		write("schemas/synnax/base.oracle", `
@go output "core/pkg/service/base"

Wrap struct<T extends record> {
	value T
}
`)
		write("schemas/synnax/versions/node/v0.oracle", `
import "schemas/synnax/versions/base/v0"

Item struct {
	name string

	@go marshal
}

Node struct {
	key uuid @key
	groups map<string, base.Wrap<Item>[]>

	@go marshal
	@go migrate
}
`)
		write("schemas/synnax/versions/node/v1.oracle", `
import "schemas/synnax/versions/base/v0"

Item struct {
	name string
	color string

	@go marshal
}

Node struct {
	key uuid @key
	groups map<string, base.Wrap<Item>[]>

	@go marshal
	@go migrate
}
`)
		chains := MustSucceed(versions.Discover(root))
		resolver := versions.NewResolver(
			chains, analyzer.NewStandardFileLoader(root),
		)
		table := resolution.NewTable()
		diag := analyzer.AnalyzeSeeded(
			`
import "schemas/synnax/base"

@go output "core/pkg/service/node"

Item struct {
	name string
	color string
}

Node struct {
	key uuid @key
	groups map<string, base.Wrap<Item>[]>
}
`,
			"schemas/synnax/node.oracle", "node",
			analyzer.NewStandardFileLoader(root), table,
		)
		Expect(diag).To(HaveNoDiagnostics())
		resp := MustSucceed(migrate.New().Generate(&plugin.Request{
			Resolutions: table, RepoRoot: root, Versions: resolver,
		}))
		var content string
		for _, f := range resp.Files {
			if f.Path == "core/pkg/service/node/versions/v1/migrate.gen.go" {
				content = string(f.Content)
			}
		}
		Expect(content).ToNot(BeEmpty())
		Expect(content).To(ContainSubstring("Key: old.Key"))
		Expect(content).ToNot(ContainSubstring("Groups: old.Groups"))
	})

	It("Should route a bumped dependency pin through its exported wrapper", func() {
		root := GinkgoT().TempDir()
		write := func(rel, content string) {
			GinkgoHelper()
			full := filepath.Join(root, rel)
			Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
			Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
		}
		write("schemas/synnax/versions/base/v0.oracle", `
Base struct {
	name string

	@go marshal
}
`)
		write("schemas/synnax/versions/base/v1.oracle", `
Base struct {
	name string
	extra string

	@go marshal
}
`)
		write("schemas/synnax/base.oracle", `
@go output "core/pkg/service/base"

Base struct {
	name string
	extra string
}
`)
		write("schemas/synnax/versions/node/v0.oracle", `
import "schemas/synnax/versions/base/v0"

Node struct {
	key uuid @key
	base base.Base

	@go marshal
	@go migrate
}
`)
		write("schemas/synnax/versions/node/v1.oracle", `
import "schemas/synnax/versions/base/v1"

Node struct {
	key uuid @key
	base base.Base

	@go marshal
	@go migrate
}
`)
		chains := MustSucceed(versions.Discover(root))
		resolver := versions.NewResolver(
			chains, analyzer.NewStandardFileLoader(root),
		)
		table := resolution.NewTable()
		diag := analyzer.AnalyzeSeeded(
			`
import "schemas/synnax/base"

@go output "core/pkg/service/node"

Node struct {
	key uuid @key
	base base.Base
}
`,
			"schemas/synnax/node.oracle", "node",
			analyzer.NewStandardFileLoader(root), table,
		)
		Expect(diag).To(HaveNoDiagnostics())
		resp := MustSucceed(migrate.New().Generate(&plugin.Request{
			Resolutions: table, RepoRoot: root, Versions: resolver,
		}))
		var content string
		for _, f := range resp.Files {
			if f.Path == "core/pkg/service/node/versions/v1/migrate.gen.go" {
				content = string(f.Content)
			}
		}
		Expect(content).ToNot(BeEmpty())
		Expect(content).To(ContainSubstring(
			"baseVal, err := base.MigrateBase(ctx, old.Base)",
		))
		Expect(content).To(ContainSubstring("Base: baseVal"))
		Expect(content).To(ContainSubstring("core/pkg/service/base/versions/v1"))
	})

	It("Should name a renamed variable apart from the other variables", func() {
		root := GinkgoT().TempDir()
		write := func(rel, content string) {
			GinkgoHelper()
			full := filepath.Join(root, rel)
			Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
			Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
		}
		write("schemas/synnax/versions/base/v0.oracle", `
Base struct {
	name string

	@go marshal
}
`)
		write("schemas/synnax/versions/base/v1.oracle", `
Base struct {
	name string
	extra string

	@go marshal
}
`)
		write("schemas/synnax/base.oracle", `
@go output "core/pkg/service/base"

Base struct {
	name string
	extra string
}
`)
		write("schemas/synnax/versions/node/v0.oracle", `
import "schemas/synnax/versions/base/v0"

Node struct {
	key uuid @key
	base base.Base
	base_val base.Base

	@go marshal
	@go migrate
}
`)
		write("schemas/synnax/versions/node/v1.oracle", `
import "schemas/synnax/versions/base/v1"

Node struct {
	key uuid @key
	base base.Base
	base_val base.Base

	@go marshal
	@go migrate
}
`)
		chains := MustSucceed(versions.Discover(root))
		resolver := versions.NewResolver(
			chains, analyzer.NewStandardFileLoader(root),
		)
		table := resolution.NewTable()
		diag := analyzer.AnalyzeSeeded(
			`
import "schemas/synnax/base"

@go output "core/pkg/service/node"

Node struct {
	key uuid @key
	base base.Base
	base_val base.Base
}
`,
			"schemas/synnax/node.oracle", "node",
			analyzer.NewStandardFileLoader(root), table,
		)
		Expect(diag).To(HaveNoDiagnostics())
		resp := MustSucceed(migrate.New().Generate(&plugin.Request{
			Resolutions: table, RepoRoot: root, Versions: resolver,
		}))
		var content string
		for _, f := range resp.Files {
			if f.Path == "core/pkg/service/node/versions/v1/migrate.gen.go" {
				content = string(f.Content)
			}
		}
		Expect(content).ToNot(BeEmpty())
		Expect(content).To(ContainSubstring(
			"baseValVal, err := base.MigrateBase(ctx, old.Base)",
		))
		Expect(content).To(ContainSubstring(
			"baseVal, err := base.MigrateBase(ctx, old.BaseVal)",
		))
		Expect(content).To(MatchRegexp(`Base:\s+baseValVal,`))
	})

	It("Should rename migration variables that take a name the body declares", func() {
		inner := func(fields string) string {
			return "Inner struct {\n" + fields + "\n}\n"
		}
		probe := `
Probe struct {
	key uint32 @key
	ctx Inner
	err Inner
	v Inner?
	k map<string, Inner>
	i Inner[4]
	nv map<string, Inner>
`
		entry := probe + "\n\t@go marshal\n\t@go migrate\n}\n"
		next := inner("\ta int32\n\tb int32")
		files := generateChain(
			"probe", inner("\ta int32")+entry, next+entry, next+probe+"}\n",
		)
		content := files["core/pkg/service/probe/versions/v1/migrate.gen.go"]
		Expect(content).ToNot(BeEmpty())
		for _, want := range []string{
			"ctxVal, err := MigrateInner(ctx, old.Ctx)",
			"errVal, err := MigrateInner(ctx, old.Err)",
			"var vVal *Inner",
			"vVal = &v",
			"kVal := make(map[string]Inner, len(old.K))",
			"kVal[k] = nv",
			"var iVal [4]Inner",
			"iVal[i] = nv",
			"nvVal[k] = nv",
		} {
			Expect(content).To(ContainSubstring(want))
		}
		for _, want := range []string{"Ctx", "Err", "V", "K", "I", "Nv"} {
			Expect(content).To(MatchRegexp(
				`%s:\s+%sVal,`, want, strings.ToLower(want[:1])+want[1:],
			))
		}
	})

	DescribeTable(
		"auto-copy scenarios",
		func(
			resource, v0, v1, live string,
			wantFile bool,
			contains, excludes []string,
		) {
			files := generateChain(resource, v0, v1, live)
			path := "core/pkg/service/" + resource + "/versions/v1/migrate.gen.go"
			content, ok := files[path]
			Expect(ok).To(Equal(wantFile), content)
			for _, s := range contains {
				Expect(content).To(ContainSubstring(s))
			}
			for _, s := range excludes {
				Expect(content).ToNot(ContainSubstring(s))
			}
		},
		Entry("converts map values through the element migration",
			"board",
			`Item struct {
	name string

	@go marshal
}

Board struct {
	key uuid @key
	entries map<string, Item>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Board struct {
	key uuid @key
	entries map<string, Item>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Board struct {
	key uuid @key
	entries map<string, Item>
}
`,
			true,
			[]string{
				"entries := make(map[string]Item, len(old.Entries))",
				"MigrateItem(ctx, v)",
				"Entries: entries",
			},
			[]string{"Entries: old.Entries"},
		),
		Entry("converts the values of an alias or distinct map element-wise",
			"board",
			`Item struct {
	name string

	@go marshal
}

Code string {}

Entries = map<string, Item>
Named map<uint32, Item> {}
Coded = map<Code, Item>

Board struct {
	key uuid @key
	entries Entries
	named Named
	coded Coded

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Code string {}

Entries = map<string, Item>
Named map<uint32, Item> {}
Coded = map<Code, Item>

Board struct {
	key uuid @key
	entries Entries
	named Named
	coded Coded

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Code string {}

Entries = map<string, Item>
Named map<uint32, Item> {}
Coded = map<Code, Item>

Board struct {
	key uuid @key
	entries Entries
	named Named
	coded Coded
}
`,
			true,
			[]string{
				"func autoMigrateEntries(ctx context.Context, old v0.Entries) " +
					"(Entries, error) {\n" +
					"\tif old == nil {\n\t\treturn nil, nil\n\t}\n" +
					"\tmigrated := make(map[string]Item, len(old))",
				"func autoMigrateNamed(ctx context.Context, old v0.Named) " +
					"(Named, error) {\n" +
					"\tif old == nil {\n\t\treturn nil, nil\n\t}\n" +
					"\tmigrated := make(map[uint32]Item, len(old))",
				"nv, err := MigrateItem(ctx, v)",
				"\t\t\treturn nil, err",
				"\treturn migrated, nil",
				"return migrateCoded(ctx, old)",
			},
			[]string{"Entries(old)", "Named(old)", "Coded(old)"},
		),
		Entry("converts a distinct struct field by field and a distinct union "+
			"variant by variant",
			"board",
			`Item struct {
	name string

	@go marshal
}

Wrapped Item {}

Tab union on kind {
	item Item
	link {
		name string
	}

	@go marshal
}

Pane Tab {}

Board struct {
	key uuid @key
	wrapped Wrapped
	pane Pane

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Wrapped Item {}

Tab union on kind {
	item Item
	link {
		name string
	}

	@go marshal
}

Pane Tab {}

Board struct {
	key uuid @key
	wrapped Wrapped
	pane Pane

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Wrapped Item {}

Tab union on kind {
	item Item
	link {
		name string
	}
}

Pane Tab {}

Board struct {
	key uuid @key
	wrapped Wrapped
	pane Pane
}
`,
			true,
			[]string{
				"\treturn Wrapped{\n\t\tName: old.Name,\n\t}, nil",
				"return Pane{}, err",
				"\t\treturn Pane{Variant: LinkTab{",
			},
			[]string{"Wrapped(old)", "Pane(old)", "return Tab{}"},
		),
		Entry("routes a map whose key or kind changes to a hand-written step",
			"board",
			`Item struct {
	name string

	@go marshal
}

Entries = map<string, Item>
Named map<string, Item> {}
Flat = map<string, Item>

Board struct {
	key uuid @key
	entries Entries
	named Named
	flat Flat

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Entries = map<uint32, Item>
Named map<uint32, Item> {}
Flat = Item[]

Board struct {
	key uuid @key
	entries Entries
	named Named
	flat Flat

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Entries = map<uint32, Item>
Named map<uint32, Item> {}
Flat = Item[]

Board struct {
	key uuid @key
	entries Entries
	named Named
	flat Flat
}
`,
			true,
			[]string{
				"return migrateEntries(ctx, old)",
				"return migrateNamed(ctx, old)",
				"return migrateFlat(ctx, old)",
			},
			[]string{"make(map[string]Item", "Entries(old)", "Named(old)", "Flat(old)"},
		),
		Entry("routes an array that becomes a map to a hand-written step",
			"board",
			`Item struct {
	name string

	@go marshal
}

List = Item[]
Names = string[]

Board struct {
	key uuid @key
	list List
	names Names
	lists map<string, List>
	named map<string, Names>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

List = map<string, Item>
Names = map<string, string>

Board struct {
	key uuid @key
	list List
	names Names
	lists map<string, List>
	named map<string, Names>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

List = map<string, Item>
Names = map<string, string>

Board struct {
	key uuid @key
	list List
	names Names
	lists map<string, List>
	named map<string, Names>
}
`,
			true,
			[]string{
				"return migrateList(ctx, old)",
				"return migrateNames(ctx, old)",
			},
			[]string{"lo.Map", "List(old)", "Names(old)"},
		),
		Entry("routes a map or list whose held type changes to a hand-written step",
			"board",
			`Item struct {
	name string

	@go marshal
}

Thing struct {
	name string

	@go marshal
}

Entries = map<string, Item>
Counts map<string, int32> {}
Nested = map<string, Item>
List = Item[]

Board struct {
	key uuid @key
	entries Entries
	counts Counts
	nested Nested
	list List

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Thing struct {
	name string

	@go marshal
}

Entries = map<string, Thing>
Counts map<string, int64> {}
Nested = map<string, Item[]>
List = Thing[]

Board struct {
	key uuid @key
	entries Entries
	counts Counts
	nested Nested
	list List

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Thing struct {
	name string
}

Entries = map<string, Thing>
Counts map<string, int64> {}
Nested = map<string, Item[]>
List = Thing[]

Board struct {
	key uuid @key
	entries Entries
	counts Counts
	nested Nested
	list List
}
`,
			true,
			[]string{
				"return migrateEntries(ctx, old)",
				"return migrateCounts(ctx, old)",
				"return migrateNested(ctx, old)",
				"return migrateList(ctx, old)",
			},
			[]string{
				"make(map[string]Item", "make(map[string]Thing", "Entries(old)",
				"Counts(old)", "Nested(old)", "lo.Map",
			},
		),
		Entry("passes an optional list or map alias to its step without a dereference",
			"board",
			`Item struct {
	name string

	@go marshal
}

Thing struct {
	name string

	@go marshal
}

Entries = map<string, Item>
Changed = map<string, Item>
List = Item[]

Board struct {
	key uuid @key
	entries Entries?
	changed Changed?
	list List?

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Thing struct {
	name string

	@go marshal
}

Entries = map<string, Item>
Changed = map<string, Thing>
List = Thing[]

Board struct {
	key uuid @key
	entries Entries?
	changed Changed?
	list List?

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Thing struct {
	name string
}

Entries = map<string, Item>
Changed = map<string, Thing>
List = Thing[]

Board struct {
	key uuid @key
	entries Entries?
	changed Changed?
	list List?
}
`,
			true,
			[]string{
				"entries, err := autoMigrateEntries(ctx, old.Entries)",
				"changed, err := autoMigrateChanged(ctx, old.Changed)",
				"list, err := autoMigrateList(ctx, old.List)",
				"(Entries, error) {\n\tif old == nil {\n\t\treturn nil, nil\n\t}",
			},
			[]string{"*old.Entries", "*old.Changed", "*old.List", "*Entries", "*List"},
		),
		Entry("casts a map only when its named key keeps its Go type",
			"board",
			`Kept string {}

Code string {}

ByKept = map<Kept, string>
ByCode = map<Code, string>

Board struct {
	key uuid @key
	by_kept ByKept
	by_code ByCode

	@go marshal
	@go migrate
}
`,
			`Kept = v0.Kept

Code string {}

ByKept = map<Kept, string>
ByCode = map<Code, string>

Board struct {
	key uuid @key
	by_kept ByKept
	by_code ByCode
	name string

	@go marshal
	@go migrate
}
`,
			`Kept string {}

Code string {}

ByKept = map<Kept, string>
ByCode = map<Code, string>

Board struct {
	key uuid @key
	by_kept ByKept
	by_code ByCode
	name string
}
`,
			true,
			[]string{
				"return ByKept(old), nil",
				"return migrateByCode(ctx, old)",
			},
			[]string{
				"migrateByKept(ctx",
				"ByCode(old)",
			},
		),
		Entry(
			"routes a map or list whose type parameter default changes to a hand-written step",
			"board",
			`Values<T = int32> = map<string, T>
Items<T = int32> = T[]

Board struct {
	key uuid @key
	values Values
	items Items

	@go marshal
	@go migrate
}
`,
			`Values<T = float64> = map<string, T>
Items<T = float64> = T[]

Board struct {
	key uuid @key
	values Values
	items Items

	@go marshal
	@go migrate
}
`,
			`Values<T = float64> = map<string, T>
Items<T = float64> = T[]

Board struct {
	key uuid @key
	values Values
	items Items
}
`,
			true,
			[]string{
				"return migrateValues(ctx, old)",
				"return migrateItems(ctx, old)",
			},
			[]string{
				"Values(old)",
				"Items(old)",
			},
		),
		Entry("routes a map of lists whose element type changes to a hand-written step",
			"board",
			`Series = map<string, int32[]>

Board struct {
	key uuid @key
	series Series

	@go marshal
	@go migrate
}
`,
			`Series = map<string, int64[]>

Board struct {
	key uuid @key
	series Series

	@go marshal
	@go migrate
}
`,
			`Series = map<string, int64[]>

Board struct {
	key uuid @key
	series Series
}
`,
			true,
			[]string{
				"return migrateSeries(ctx, old)",
			},
			[]string{
				"Series(old)",
			},
		),
		Entry("routes a list of uint12 that becomes uint16 to a hand-written step",
			"board",
			`Levels = uint12[]

Board struct {
	key uuid @key
	levels Levels

	@go marshal
	@go migrate
}
`,
			`Levels = uint16[]

Board struct {
	key uuid @key
	levels Levels

	@go marshal
	@go migrate
}
`,
			`Levels = uint16[]

Board struct {
	key uuid @key
	levels Levels
}
`,
			true,
			[]string{"return migrateLevels(ctx, old)"},
			[]string{"Levels(old)"},
		),
		Entry("keys the converted map of a uint12-keyed map by types.Uint12",
			"board",
			`Item struct {
	name string

	@go marshal
}

Board struct {
	key uuid @key
	entries map<uint12, Item>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Board struct {
	key uuid @key
	entries map<uint12, Item>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Board struct {
	key uuid @key
	entries map<uint12, Item>
}
`,
			true,
			[]string{
				"entries := make(map[types.Uint12]Item, len(old.Entries))",
				`"github.com/synnaxlabs/x/types"`,
			},
			[]string{"map[uint16]"},
		),
		Entry("imports uuid for the converted map of a uuid-keyed map",
			"board",
			`Item struct {
	name string

	@go marshal
}

Board struct {
	key int32 @key
	entries map<uuid, Item>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Board struct {
	key int32 @key
	entries map<uuid, Item>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Board struct {
	key int32 @key
	entries map<uuid, Item>
}
`,
			true,
			[]string{
				"entries := make(map[uuid.UUID]Item, len(old.Entries))",
				`"uuid"`,
			},
			nil,
		),
		Entry("casts each distinct primitive that a map holds",
			"board",
			`Code string {}

Board struct {
	key uuid @key
	codes map<string, Code>

	@go marshal
	@go migrate
}
`,
			`Code string {}

Board struct {
	key uuid @key
	codes map<string, Code>
	name string

	@go marshal
	@go migrate
}
`,
			`Code string {}

Board struct {
	key uuid @key
	codes map<string, Code>
	name string
}
`,
			true,
			[]string{
				"nv, err := autoMigrateCode(ctx, v)",
				"return Code(old), nil",
			},
			[]string{
				"Codes: old.Codes",
			},
		),
		Entry(
			"routes a struct or union wrapper that changes target to a hand-written step",
			"board",
			`Item struct {
	name string

	@go marshal
}

Thing struct {
	name string

	@go marshal
}

Tab union on kind {
	item Item
	link {
		name string
	}

	@go marshal
}

Wrapped Item {}
Entry = Item
Flat = Item
Own Item {}
Pane Tab {}

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry
	flat Flat
	own Own
	pane Pane

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Thing struct {
	name string

	@go marshal
}

Tab union on kind {
	item Item
	link {
		name string
	}

	@go marshal
}

Wrapped Thing {}
Entry = Thing
Flat = map<string, Item>
Pane Item {}

Own struct {
	name string

	@go marshal
}

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry
	flat Flat
	own Own
	pane Pane

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Thing struct {
	name string
}

Tab union on kind {
	item Item
	link {
		name string
	}
}

Wrapped Thing {}
Entry = Thing
Flat = map<string, Item>
Pane Item {}

Own struct {
	name string
}

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry
	flat Flat
	own Own
	pane Pane
}
`,
			true,
			[]string{
				"return migrateWrapped(ctx, old)",
				"return migrateEntry(ctx, old)",
				"return migrateFlat(ctx, old)",
				"return migrateOwn(ctx, old)",
				"return migratePane(ctx, old)",
			},
			[]string{
				"Wrapped{",
				"Entry{",
				"Flat{",
				"Own{",
				"Pane{",
			},
		),
		Entry("routes a wrapper whose old target is removed to a hand-written step",
			"board",
			`Item struct {
	name string

	@go marshal
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry

	@go marshal
	@go migrate
}
`,
			`Thing struct {
	title string

	@go marshal
}

Wrapped Thing {}
Entry = Thing

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry

	@go marshal
	@go migrate
}
`,
			`Thing struct {
	title string
}

Wrapped Thing {}
Entry = Thing

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry
}
`,
			true,
			[]string{
				"return migrateWrapped(ctx, old)",
				"return migrateEntry(ctx, old)",
			},
			[]string{
				"Wrapped{",
				"Entry{",
			},
		),
		Entry("casts a held primitive or enum only when Go converts its value",
			"board",
			`Code int32 {}
Size int32 {}
Note string {}

Mode enum {
	on = "on"
	off = "off"
}

Board struct {
	key uuid @key
	codes map<string, Code>
	sizes map<string, Size>
	modes map<string, Mode>
	notes map<string, Note>

	@go marshal
	@go migrate
}
`,
			`Code string {}
Size int64 {}

Mode enum {
	on = 1
	off = 2
}

Note struct {
	text string

	@go marshal
}

Board struct {
	key uuid @key
	codes map<string, Code>
	sizes map<string, Size>
	modes map<string, Mode>
	notes map<string, Note>

	@go marshal
	@go migrate
}
`,
			`Code string {}
Size int64 {}

Mode enum {
	on = 1
	off = 2
}

Note struct {
	text string
}

Board struct {
	key uuid @key
	codes map<string, Code>
	sizes map<string, Size>
	modes map<string, Mode>
	notes map<string, Note>
}
`,
			true,
			[]string{
				"return migrateCode(ctx, old)",
				"return Size(old), nil",
				"return migrateMode(ctx, old)",
				"return migrateNote(ctx, old)",
			},
			[]string{
				"Code(old)",
				"Mode(old)",
				"Note(old)",
			},
		),
		Entry("converts each list element that wraps a changed union or map",
			"board",
			`Item struct {
	name string

	@go marshal
}

Tab union on kind {
	item Item
	link {
		name string
	}

	@go marshal
}

Pane Tab {}
Panes = Pane[]
Group map<string, Item> {}
Groups = Group[]

Board struct {
	key uuid @key
	panes Panes
	groups Groups

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Tab union on kind {
	item Item
	link {
		name string
	}

	@go marshal
}

Pane Tab {}
Panes = Pane[]
Group map<string, Item> {}
Groups = Group[]

Board struct {
	key uuid @key
	panes Panes
	groups Groups

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Tab union on kind {
	item Item
	link {
		name string
	}
}

Pane Tab {}
Panes = Pane[]
Group map<string, Item> {}
Groups = Group[]

Board struct {
	key uuid @key
	panes Panes
	groups Groups
}
`,
			true,
			[]string{
				"return autoMigratePane(ctx, v)",
				"return autoMigrateGroup(ctx, v)",
			},
			[]string{
				"Pane(v)",
				"Group(v)",
			},
		),
		Entry("copies the fields of a struct that becomes an alias of another struct",
			"board",
			`Item struct {
	name string

	@go marshal
}

Board struct {
	key uuid @key
	item Item

	@go marshal
	@go migrate
}
`,
			`Thing struct {
	name string
	color string

	@go marshal
}

Item = Thing

Board struct {
	key uuid @key
	item Item

	@go marshal
	@go migrate
}
`,
			`Thing struct {
	name string
	color string
}

Item = Thing

Board struct {
	key uuid @key
	item Item
}
`,
			true,
			[]string{
				"return Item{\n\t\tName: old.Name,\n\t}, nil",
			},
			[]string{
				"return Item{}, nil",
			},
		),
		Entry("routes a struct wrapper to a hand-written step when a field cannot copy",
			"board",
			`Item struct {
	name string
	size int32

	@go marshal
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	size string

	@go marshal
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	size string
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry
}
`,
			true,
			[]string{
				"return migrateWrapped(ctx, old)",
				"return migrateEntry(ctx, old)",
			},
			[]string{
				"Wrapped{",
				"Entry{",
			},
		),
		Entry(
			"routes a struct wrapper to a hand-written step when a field becomes optional",
			"board",
			`Item struct {
	name string
	size int32

	@go marshal
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	size int32?

	@go marshal
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	size int32?
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry
}
`,
			true,
			[]string{
				"return migrateWrapped(ctx, old)",
				"return migrateEntry(ctx, old)",
			},
			[]string{
				"Wrapped{",
				"Entry{",
			},
		),
		Entry(
			"routes a struct wrapper to a hand-written step when a parent field moves",
			"board",
			`Base struct {
	size int32

	@go marshal
}

Item struct extends Base {
	name string

	@go marshal
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	size int32

	@go marshal
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	size int32
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry
}
`,
			true,
			[]string{
				"return migrateWrapped(ctx, old)",
				"return migrateEntry(ctx, old)",
			},
			[]string{
				"Wrapped{",
				"Entry{",
			},
		),
		Entry("copies a struct wrapper whose target drops or adds a field",
			"board",
			`Item struct {
	name string
	size int32

	@go marshal
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Wrapped Item {}
Entry = Item

Board struct {
	key uuid @key
	wrapped Wrapped
	entry Entry
}
`,
			true,
			[]string{
				"return Wrapped{\n\t\tName: old.Name,\n\t}, nil",
				"return Entry{\n\t\tName: old.Name,\n\t}, nil",
			},
			[]string{
				"migrateWrapped(ctx, old)",
				"migrateEntry(ctx, old)",
			},
		),
		Entry(
			"routes a union wrapper to a hand-written step when a variant field cannot copy",
			"board",
			`Item struct {
	name string

	@go marshal
}

Tab union on kind {
	item Item
	link {
		size int32
	}

	@go marshal
}

Pane Tab {}
View = Tab

Board struct {
	key uuid @key
	pane Pane
	view View

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string

	@go marshal
}

Tab union on kind {
	item Item
	link {
		size string
	}

	@go marshal
}

Pane Tab {}
View = Tab

Board struct {
	key uuid @key
	pane Pane
	view View

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
}

Tab union on kind {
	item Item
	link {
		size string
	}
}

Pane Tab {}
View = Tab

Board struct {
	key uuid @key
	pane Pane
	view View
}
`,
			true,
			[]string{
				"return migratePane(ctx, old)",
				"return migrateView(ctx, old)",
			},
			[]string{
				"Pane{",
				"View{",
			},
		),
		Entry("routes a union wrapper to a hand-written step when a variant is removed",
			"board",
			`Item struct {
	name string

	@go marshal
}

Tab union on kind {
	item Item
	link {
		size int32
	}

	@go marshal
}

Pane Tab {}
View = Tab

Board struct {
	key uuid @key
	pane Pane
	view View

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string

	@go marshal
}

Tab union on kind {
	item Item

	@go marshal
}

Pane Tab {}
View = Tab

Board struct {
	key uuid @key
	pane Pane
	view View

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
}

Tab union on kind {
	item Item
}

Pane Tab {}
View = Tab

Board struct {
	key uuid @key
	pane Pane
	view View
}
`,
			true,
			[]string{
				"return migratePane(ctx, old)",
				"return migrateView(ctx, old)",
			},
			[]string{
				"Pane{",
				"View{",
			},
		),
		Entry(
			"routes a union wrapper to a hand-written step when a variant payload changes",
			"board",
			`Item struct {
	name string

	@go marshal
}

Tab union on kind {
	item Item
	link {
		size int32
	}

	@go marshal
}

Pane Tab {}
View = Tab

Board struct {
	key uuid @key
	pane Pane
	view View

	@go marshal
	@go migrate
}
`,
			`Thing struct {
	title string

	@go marshal
}

Tab union on kind {
	item Thing
	link {
		size int32
	}

	@go marshal
}

Pane Tab {}
View = Tab

Board struct {
	key uuid @key
	pane Pane
	view View

	@go marshal
	@go migrate
}
`,
			`Thing struct {
	title string
}

Tab union on kind {
	item Thing
	link {
		size int32
	}
}

Pane Tab {}
View = Tab

Board struct {
	key uuid @key
	pane Pane
	view View
}
`,
			true,
			[]string{
				"return migratePane(ctx, old)",
				"return migrateView(ctx, old)",
			},
			[]string{
				"Pane{",
				"View{",
			},
		),
		Entry(
			"routes a map to a hand-written step when no conversion reaches its values",
			"board",
			`Kept string {}

Item struct {
	name string

	@go marshal
}

Groups = map<string, Item[]>
ByKept = map<Kept, Item>

Board struct {
	key uuid @key
	groups Groups
	by_kept ByKept

	@go marshal
	@go migrate
}
`,
			`Kept = v0.Kept

Item struct {
	name string
	color string

	@go marshal
}

Groups = map<string, Item[]>
ByKept = map<Kept, Item>

Board struct {
	key uuid @key
	groups Groups
	by_kept ByKept

	@go marshal
	@go migrate
}
`,
			`Kept string {}

Item struct {
	name string
	color string
}

Groups = map<string, Item[]>
ByKept = map<Kept, Item>

Board struct {
	key uuid @key
	groups Groups
	by_kept ByKept
}
`,
			true,
			[]string{
				"return migrateGroups(ctx, old)",
				"return migrateByKept(ctx, old)",
			},
			[]string{
				"Groups(old)",
				"ByKept(old)",
			},
		),
		Entry("converts an alias or distinct of a distinct struct field by field",
			"board",
			`Item struct {
	name string

	@go marshal
}

Wrapped Item {}
Alias = Wrapped
Outer Wrapped {}

Board struct {
	key uuid @key
	alias Alias
	outer Outer

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Wrapped Item {}
Alias = Wrapped
Outer Wrapped {}

Board struct {
	key uuid @key
	alias Alias
	outer Outer

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Wrapped Item {}
Alias = Wrapped
Outer Wrapped {}

Board struct {
	key uuid @key
	alias Alias
	outer Outer
}
`,
			true,
			[]string{
				"\treturn Alias{\n\t\tName: old.Name,\n\t}, nil",
				"\treturn Outer{\n\t\tName: old.Name,\n\t}, nil",
			},
			[]string{"Alias(old)", "Outer(old)"},
		),
		Entry("leaves a map of lists of a changed type to the hand migration",
			"board",
			`Item struct {
	name string

	@go marshal
}

Board struct {
	key uuid @key
	tags map<string, string[]>
	groups map<string, Item[]>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Board struct {
	key uuid @key
	tags map<string, string[]>
	groups map<string, Item[]>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Board struct {
	key uuid @key
	tags map<string, string[]>
	groups map<string, Item[]>
}
`,
			true,
			[]string{"Tags: old.Tags"},
			[]string{"Groups: old.Groups"},
		),
		Entry("leaves a list of maps of a changed type to the hand migration",
			"board",
			`Item struct {
	name string

	@go marshal
}

Board struct {
	key uuid @key
	tags Array<map<string, string>>
	groups Array<map<string, Item>>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Board struct {
	key uuid @key
	tags Array<map<string, string>>
	groups Array<map<string, Item>>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Board struct {
	key uuid @key
	tags Array<map<string, string>>
	groups Array<map<string, Item>>
}
`,
			true,
			[]string{"Tags: old.Tags"},
			[]string{"Groups: old.Groups"},
		),
		Entry("requires a hand-written step for an alias of a nested list of a "+
			"changed type",
			"board",
			`Item struct {
	name string

	@go marshal
}

Grid = Array<Item[]>

Board struct {
	key uuid @key
	grids map<string, Grid>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Grid = Array<Item[]>

Board struct {
	key uuid @key
	grids map<string, Grid>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Grid = Array<Item[]>

Board struct {
	key uuid @key
	grids map<string, Grid>
}
`,
			true,
			[]string{"return migrateGrid(ctx, old)"},
			[]string{"Grid(old)"},
		),
		Entry("auto-copies value types without migrate entries",
			"color",
			`Color struct {
	hex string
	attrs map<string, string>
	tags string[]

	@go marshal
}
`,
			`Color struct {
	hex string
	attrs map<string, string>
	tags string[]
	opacity uint8

	@go marshal
}
`,
			`Color struct {
	hex string
	attrs map<string, string>
	tags string[]
	opacity uint8
}
`,
			true,
			[]string{
				"package v1",
				"func autoMigrateColor",
				"Hex: old.Hex",
				"Attrs: old.Attrs",
				"Tags: old.Tags",
			},
			[]string{"Opacity"},
		),
		Entry("emits nothing into a tombstoned chain",
			"channel",
			`Channel struct {
	key uuid @key
	name string

	@go marshal
	@go migrate
}
`,
			"// Tombstone: channel stopped persisting at v1.\n",
			`Channel struct {
	key uuid @key
	name string
}
`,
			false, nil, nil,
		),
		Entry("decorates generic migrations with their type params",
			"box",
			`Box struct<T extends record> {
	value T
	label string

	@go marshal
}
`,
			`Box struct<T extends record> {
	value T
	label string
	extra string

	@go marshal
}
`,
			`Box struct<T extends record> {
	value T
	label string
	extra string
}
`,
			true,
			[]string{
				"func autoMigrateBox[T record]",
				"Box[T]",
				"Value: old.Value",
				"Label: old.Label",
			},
			nil,
		),
		Entry("emits nothing when the incoming version aliases everything",
			"channel",
			`Channel struct {
	key uuid @key
	name string

	@go marshal
	@go migrate
}
`,
			"Channel = v0.Channel\n",
			`Channel struct {
	key uuid @key
	name string
}
`,
			false, nil, nil,
		),
		Entry("converts a union variant by variant through a type switch",
			"board",
			`Base struct {
	key uuid

	@go marshal
}

View struct {
	type string
	args record = {}

	@go marshal
}

Tab union on variant extends Base {
	view View
	link {
		name string
	}

	@go marshal
}

Board struct {
	key uuid @key
	tabs Tab[]

	@go marshal
	@go migrate
}
`,
			`Base = v0.Base

View struct {
	type string

	@go marshal
}

Tab union on variant extends v0.Base {
	view View
	link {
		name string
	}

	@go marshal
}

Board struct {
	key uuid @key
	tabs Tab[]

	@go marshal
	@go migrate
}
`,
			`Base struct {
	key uuid
}

View struct {
	type string
}

Tab union on variant extends Base {
	view View
	link {
		name string
	}
}

Board struct {
	key uuid @key
	tabs Tab[]
}
`,
			true,
			[]string{
				"lo.MapErr(old.Tabs, func(v v0.Tab, _ int) (Tab, error)",
				"autoMigrateTab(ctx, v)",
				"func autoMigrateTab(ctx context.Context, old v0.Tab) (Tab, error)",
				"switch variant := old.Variant.(type)",
				"case nil:",
				"case v0.ViewTab:",
				"view, err := MigrateView(ctx, variant.View)",
				"return Tab{Variant: ViewTab{",
				"Base: variant.Base,",
				"View: view,",
				"case v0.LinkTab:",
				"return Tab{Variant: LinkTab{",
				"Name: variant.Name,",
				`errors.Newf("unknown Tab variant %T", variant)`,
				`"github.com/synnaxlabs/x/errors"`,
			},
			[]string{"Tab(old)"},
		),
		Entry("copies a field of a union the incoming version aliases",
			"board",
			`Link struct {
	name string

	@go marshal
}

Edge union on variant {
	link Link

	@go marshal
}

Board struct {
	key uuid @key
	edge Edge

	@go marshal
	@go migrate
}
`,
			`Link = v0.Link
Edge = v0.Edge

Board struct {
	key uuid @key
	name string
	edge Edge

	@go marshal
	@go migrate
}
`,
			`Link struct {
	name string
}

Edge union on variant {
	link Link
}

Board struct {
	key uuid @key
	name string
	edge Edge
}
`,
			true,
			[]string{"Edge: old.Edge"},
			nil,
		),
		Entry("leaves a field to the hand-written migration when an alias of a union "+
			"becomes a struct",
			"board",
			`Link struct {
	name string

	@go marshal
}

Edge union on variant {
	link Link

	@go marshal
}

Wire = Edge

Board struct {
	key uuid @key
	wire Wire

	@go marshal
	@go migrate
}
`,
			`Wire struct {
	name string

	@go marshal
}

Board struct {
	key uuid @key
	wire Wire

	@go marshal
	@go migrate
}
`,
			`Wire struct {
	name string
}

Board struct {
	key uuid @key
	wire Wire
}
`,
			true,
			[]string{"Key: old.Key"},
			[]string{"autoMigrateWire", "Wire: "},
		),
		Entry("pairs variant embeds by declaration when a union drops a base",
			"board",
			`Base struct {
	key uuid

	@go marshal
}

View struct {
	type string
	args record = {}

	@go marshal
}

Tab union on variant extends Base {
	view View

	@go marshal
}

Board struct {
	key uuid @key
	tab Tab

	@go marshal
	@go migrate
}
`,
			`View struct {
	type string

	@go marshal
}

Tab union on variant {
	view View

	@go marshal
}

Board struct {
	key uuid @key
	tab Tab

	@go marshal
	@go migrate
}
`,
			`View struct {
	type string
}

Tab union on variant {
	view View
}

Board struct {
	key uuid @key
	tab Tab
}
`,
			true,
			[]string{
				"view, err := MigrateView(ctx, variant.View)",
				"View: view,",
			},
			[]string{"Base: variant.Base"},
		),
		Entry("keeps a field variable off the type switch's bound name",
			"board",
			`View struct {
	type string
	args record = {}

	@go marshal
}

Tab union on kind {
	panel {
		variant View
	}

	@go marshal
}

Board struct {
	key uuid @key
	tab Tab

	@go marshal
	@go migrate
}
`,
			`View struct {
	type string

	@go marshal
}

Tab union on kind {
	panel {
		variant View
	}

	@go marshal
}

Board struct {
	key uuid @key
	tab Tab

	@go marshal
	@go migrate
}
`,
			`View struct {
	type string
}

Tab union on kind {
	panel {
		variant View
	}
}

Board struct {
	key uuid @key
	tab Tab
}
`,
			true,
			[]string{
				"variantVal, err := MigrateView(ctx, variant.Variant)",
				"Variant: variantVal,",
			},
			[]string{"variant, err :="},
		),
		Entry("leaves a variant the incoming version drops to the generated error",
			"board",
			`Tab union on variant {
	text {
		value string
	}
	link {
		name string
	}

	@go marshal
}

Board struct {
	key uuid @key
	tab Tab

	@go marshal
	@go migrate
}
`,
			`Tab union on variant {
	text {
		value string
	}

	@go marshal
}

Board struct {
	key uuid @key
	tab Tab

	@go marshal
	@go migrate
}
`,
			`Tab union on variant {
	text {
		value string
	}
}

Board struct {
	key uuid @key
	tab Tab
}
`,
			true,
			[]string{
				"func autoMigrateTab(_ context.Context, old v0.Tab) (Tab, error)",
				"case v0.TextTab:",
				"Value: variant.Value,",
			},
			[]string{"LinkTab"},
		),
		Entry("converts a recursive union through its own migration",
			"board",
			`Leaf struct {
	name string
	note string

	@go marshal
}

Node union on variant {
	leaf Leaf
	split {
		first Node
		last Node
	}

	@go marshal
}

Board struct {
	key uuid @key
	root Node

	@go marshal
	@go migrate
}
`,
			`Leaf struct {
	name string

	@go marshal
}

Node union on variant {
	leaf Leaf
	split {
		first Node
		last Node
	}

	@go marshal
}

Board struct {
	key uuid @key
	root Node

	@go marshal
	@go migrate
}
`,
			`Leaf struct {
	name string
}

Node union on variant {
	leaf Leaf
	split {
		first Node
		last Node
	}
}

Board struct {
	key uuid @key
	root Node
}
`,
			true,
			[]string{
				"root, err := autoMigrateNode(ctx, old.Root)",
				"case v0.SplitNode:",
				"first, err := autoMigrateNode(ctx, variant.First)",
				"last, err := autoMigrateNode(ctx, variant.Last)",
				"return Node{Variant: SplitNode{",
				"leaf, err := MigrateLeaf(ctx, variant.Leaf)",
			},
			[]string{"Node(old)"},
		),
		Entry(
			"migrates a named variant whose payload changed through the generated switch",
			"payload",
			`Text struct {
	value string

	@go marshal
}

Payload union on type {
	text Text

	@go marshal
}

Config struct {
	key uuid @key
	payloads Payload[]

	@go marshal
	@go migrate
}
`,
			`Text struct {
	value string
	size int32 = 0

	@go marshal
}

Payload union on type {
	text Text

	@go marshal
}

Config struct {
	key uuid @key
	payloads Payload[]

	@go marshal
	@go migrate
}
`,
			`Text struct {
	value string
	size int32 = 0
}

Payload union on type {
	text Text
}

Config struct {
	key uuid @key
	payloads Payload[]
}
`,
			true,
			[]string{"return autoMigratePayload(ctx, v)", "case v0.TextPayload:"},
			nil,
		),
		Entry("routes a union whose variants changed through its hand migration",
			"channel",
			`Payload union on type {
	text {
		value string
	}

	@go marshal
}
Channel struct {
	key uuid @key
	payloads Payload[]

	@go marshal
	@go migrate
}
`,
			`Payload union on type {
	binary {
		data bytes
	}

	@go marshal
}
Channel struct {
	key uuid @key
	payloads Payload[]

	@go marshal
	@go migrate
}
`,
			`Payload union on type {
	binary {
		data bytes
	}
}
Channel struct {
	key uuid @key
	payloads Payload[]
}
`,
			true,
			[]string{
				"func autoMigrateChannel",
				"return MigratePayload(ctx, v)",
				"func autoMigratePayload",
			},
			[]string{"Payload(old)"},
		),
		Entry("leaves a field whose union-ness changed to the hand migration",
			"channel",
			`Text struct {
	value string

	@go marshal
}
Binary struct {
	data bytes

	@go marshal
}
Payload struct {
	text Text

	@go marshal
}
Channel struct {
	key uuid @key
	name string
	payload Payload
	backups Payload[]

	@go marshal
	@go migrate
}
`,
			`Text struct {
	value string

	@go marshal
}
Binary struct {
	data bytes

	@go marshal
}
Payload union on type {
	text Text
	binary Binary

	@go marshal
}
Channel struct {
	key uuid @key
	name string
	payload Payload
	backups Payload[]

	@go marshal
	@go migrate
}
`,
			`Text struct {
	value string
}
Binary struct {
	data bytes
}
Payload union on type {
	text Text
	binary Binary
}
Channel struct {
	key uuid @key
	name string
	payload Payload
	backups Payload[]
}
`,
			true,
			[]string{"Name: old.Name"},
			[]string{"Payload:", "Backups"},
		),
		Entry("leaves a field retargeted to another declaration to the hand migration",
			"channel",
			`Details struct {
	a string

	@go marshal
}
Channel struct {
	key uuid @key
	name string
	details Details

	@go marshal
	@go migrate
}
`,
			`Info struct {
	a string

	@go marshal
}
Channel struct {
	key uuid @key
	name string
	details Info

	@go marshal
	@go migrate
}
`,
			`Info struct {
	a string
}
Channel struct {
	key uuid @key
	name string
	details Info
}
`,
			true,
			[]string{"Key: old.Key", "Name: old.Name"},
			[]string{"Details"},
		),
		Entry("migrates slice elements through the developer wrapper",
			"group",
			`Member struct {
	name string

	@go marshal
}
Group struct {
	key uuid @key
	members Member[]

	@go marshal
	@go migrate
}
`,
			`Member struct {
	name string
	role string

	@go marshal
}
Group struct {
	key uuid @key
	members Member[]

	@go marshal
	@go migrate
}
`,
			`Member struct {
	name string
	role string
}
Group struct {
	key uuid @key
	members Member[]
}
`,
			true,
			[]string{
				"lo.MapErr",
				"MigrateMember(ctx, v)",
				"Members: members",
				"func autoMigrateMember",
				"v0.Member",
			},
			nil,
		),
		Entry("migrates an alias-of-array element-wise",
			"member",
			`Member struct {
	name string

	@go marshal
}
Members = Member[]
`,
			`Member struct {
	name string
	role string

	@go marshal
}
Members = Member[]
`,
			`Member struct {
	name string
	role string
}
Members = Member[]
`,
			true,
			[]string{
				"func autoMigrateMembers",
				"lo.MapErr",
				"MigrateMember(ctx, v)",
				"func autoMigrateMember",
			},
			nil,
		),
		Entry("migrates a fixed-size array field element-wise",
			"board",
			`Item struct {
	name string

	@go marshal
}

Pair = Item[2]

Board struct {
	key uuid @key
	items Item[2]
	maybe Item[2]?
	pair Pair

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Pair = Item[2]

Board struct {
	key uuid @key
	items Item[2]
	maybe Item[2]?
	pair Pair

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Pair = Item[2]

Board struct {
	key uuid @key
	items Item[2]
	maybe Item[2]?
	pair Pair
}
`,
			true,
			[]string{
				"var items [2]Item",
				"for i, v := range old.Items {",
				"items[i] = nv",
				"var maybe *[2]Item",
				"maybe = new([2]Item)",
				"for i, v := range old.Maybe {",
				"var pair Pair",
				"for i, v := range old.Pair {",
			},
			[]string{"lo.", "samber/lo"},
		),
		Entry("migrates an alias of a fixed-size array element-wise",
			"member",
			`Member struct {
	name string

	@go marshal
}
Members = Member[3]
`,
			`Member struct {
	name string
	role string

	@go marshal
}
Members = Member[3]
`,
			`Member struct {
	name string
	role string
}
Members = Member[3]
`,
			true,
			[]string{
				"func autoMigrateMembers",
				"var migrated Members",
				"for i, v := range old {",
				"nv, err := MigrateMember(ctx, v)",
				"migrated[i] = nv",
			},
			[]string{"lo.", "samber/lo"},
		),
		Entry("migrates a distinct fixed-size array field through its own type",
			"board",
			`Item struct {
	name string

	@go marshal
}

Pair Item[2]

Board struct {
	key uuid @key
	pair Pair
	maybe Pair?


	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Pair Item[2]

Board struct {
	key uuid @key
	pair Pair
	maybe Pair?


	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Pair Item[2]

Board struct {
	key uuid @key
	pair Pair
	maybe Pair?

}
`,
			true,
			[]string{
				"var pair Pair",
				"for i, v := range old.Pair {",
				"var maybe *Pair",
				"maybe = new(Pair)",
				"for i, v := range old.Maybe {",
			},
			[]string{"*[2]Item", "lo."},
		),
		Entry("migrates a distinct of a fixed-size array element-wise",
			"member",
			`Member struct {
	name string

	@go marshal
}
Members Member[3]
`,
			`Member struct {
	name string
	role string

	@go marshal
}
Members Member[3]
`,
			`Member struct {
	name string
	role string
}
Members Member[3]
`,
			true,
			[]string{
				"func autoMigrateMembers",
				"var migrated Members",
				"nv, err := MigrateMember(ctx, v)",
				"migrated[i] = nv",
			},
			[]string{"lo."},
		),
		Entry("converts the enum elements of a fixed-size array without an error",
			"board",
			`Mode enum {
	a = "a"
}

Modes = Mode[2]

Board struct {
	key uuid @key
	modes map<string, Modes>

	@go marshal
	@go migrate
}
`,
			`Mode enum {
	a = "a"
}

Modes = Mode[2]

Board struct {
	key uuid @key
	modes map<string, Modes>
	color string

	@go marshal
	@go migrate
}
`,
			`Mode enum {
	a = "a"
}

Modes = Mode[2]

Board struct {
	key uuid @key
	modes map<string, Modes>
	color string
}
`,
			true,
			[]string{
				"func autoMigrateModes(_ context.Context",
				"var migrated Modes",
				"migrated[i] = Mode(v)",
			},
			[]string{"lo.", "nv, err := Mode"},
		),
		Entry("routes an alias of a fixed-size array whose size changes to a "+
			"hand-written step",
			"member",
			`Member struct {
	name string

	@go marshal
}
Members = Member[3]
`,
			`Member struct {
	name string
	role string

	@go marshal
}
Members = Member[2]
`,
			`Member struct {
	name string
	role string
}
Members = Member[2]
`,
			true,
			[]string{
				"func autoMigrateMembers(ctx context.Context",
				"return migrateMembers(ctx, old)",
			},
			[]string{"Members(old)", "migrated[i]", "lo."},
		),
		Entry("routes a resized fixed-size array of an unchanged element to a "+
			"hand-written step",
			"board",
			`Item struct {
	name string

	@go marshal
}

Pair = Item[3]

Board struct {
	key uuid @key
	crews map<string, Pair>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string

	@go marshal
}

Pair = Item[2]

Board struct {
	key uuid @key
	crews map<string, Pair>
	color string

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string

	@go marshal
}

Pair = Item[2]

Board struct {
	key uuid @key
	crews map<string, Pair>
	color string
}
`,
			true,
			[]string{
				"nv, err := autoMigratePair(ctx, v)",
				"return migratePair(ctx, old)",
			},
			[]string{"Pair(old)"},
		),
		Entry("routes a resized fixed-size array of a primitive to a hand-written "+
			"step",
			"board",
			`Pair = float64[3]

Board struct {
	key uuid @key
	crews map<string, Pair>

	@go marshal
	@go migrate
}
`,
			`Pair = float64[2]

Board struct {
	key uuid @key
	crews map<string, Pair>
	color string

	@go marshal
	@go migrate
}
`,
			`Pair = float64[2]

Board struct {
	key uuid @key
	crews map<string, Pair>
	color string
}
`,
			true,
			[]string{
				"nv, err := autoMigratePair(ctx, v)",
				"return migratePair(ctx, old)",
			},
			[]string{"Pair(old)"},
		),
		Entry("routes a slice that becomes a fixed-size array to a hand-written step",
			"board",
			`Item struct {
	name string

	@go marshal
}

Pair = Item[]

Board struct {
	key uuid @key
	crews map<string, Pair>

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string

	@go marshal
}

Pair = Item[2]

Board struct {
	key uuid @key
	crews map<string, Pair>
	color string

	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string

	@go marshal
}

Pair = Item[2]

Board struct {
	key uuid @key
	crews map<string, Pair>
	color string
}
`,
			true,
			[]string{
				"nv, err := autoMigratePair(ctx, v)",
				"return migratePair(ctx, old)",
			},
			[]string{"Pair(old)"},
		),
		Entry("routes a map value of a resized fixed-size array to a hand-written "+
			"step",
			"board",
			`Member struct {
	name string

	@go marshal
}

Members = Member[3]

Board struct {
	key uuid @key
	crews map<string, Members>

	@go marshal
	@go migrate
}
`,
			`Member struct {
	name string
	role string

	@go marshal
}

Members = Member[2]

Board struct {
	key uuid @key
	crews map<string, Members>

	@go marshal
	@go migrate
}
`,
			`Member struct {
	name string
	role string
}

Members = Member[2]

Board struct {
	key uuid @key
	crews map<string, Members>
}
`,
			true,
			[]string{
				"nv, err := autoMigrateMembers(ctx, v)",
				"return migrateMembers(ctx, old)",
			},
			[]string{"Members(old)"},
		),
		Entry("leaves a fixed-size array field whose size changes to the hand-written "+
			"migration",
			"board",
			`Item struct {
	name string

	@go marshal
}

Pair = Item[2]

Board struct {
	key uuid @key
	items Item[2]
	pair Pair


	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string

	@go marshal
}

Pair = Item[]

Board struct {
	key uuid @key
	items Item[3]
	pair Pair


	@go marshal
	@go migrate
}
`,
			`Item struct {
	name string
	color string
}

Pair = Item[]

Board struct {
	key uuid @key
	items Item[3]
	pair Pair

}
`,
			true,
			[]string{"func autoMigrateBoard("},
			[]string{"old.Items", "old.Pair", "Pair(old)"},
		),
		Entry("migrates the union elements of an alias-of-array element-wise",
			"board",
			`Tab union on variant {
	link {
		name string
	}

	@go marshal
}

Tabs = Tab[]

Board struct {
	key uuid @key
	tabs map<string, Tabs>

	@go marshal
	@go migrate
}
`,
			`Tab union on variant {
	link {
		name string
	}

	@go marshal
}

Tabs = Tab[]

Board struct {
	key uuid @key
	tabs map<string, Tabs>
	color string

	@go marshal
	@go migrate
}
`,
			`Tab union on variant {
	link {
		name string
	}
}

Tabs = Tab[]

Board struct {
	key uuid @key
	tabs map<string, Tabs>
	color string
}
`,
			true,
			[]string{
				"lo.MapErr(old, func(v v0.Tab, _ int) (Tab, error)",
				"autoMigrateTab(ctx, v)",
				"func autoMigrateTab(",
			},
			[]string{"Tab(v)"},
		),
		Entry("migrates a distinct-of-array element-wise",
			"keyset",
			`Member struct {
	name string

	@go marshal
}
Keys Member[] {
	@doc value "is a set of members."
}
`,
			`Member struct {
	name string
	role string

	@go marshal
}
Keys Member[] {
	@doc value "is a set of members."
}
`,
			`Member struct {
	name string
	role string
}
Keys Member[] {
	@doc value "is a set of members."
}
`,
			true,
			[]string{"func autoMigrateKeys", "lo.MapErr"},
			nil,
		),
		Entry(
			"migrates an alias of an array alias element-wise",
			"member",
			`Member struct {
	name string

	@go marshal
}
Members = Member[]
Crew = Members
`,
			`Member struct {
	name string
	role string

	@go marshal
}
Members = Member[]
Crew = Members
`,
			`Member struct {
	name string
	role string
}
Members = Member[]
Crew = Members
`,
			true,
			[]string{
				"func autoMigrateCrew",
				"lo.MapErr(old, func(v v0.Member, _ int) (Member, error) {",
			},
			[]string{"Crew(old)"},
		),
		Entry(
			"migrates a distinct over an array alias element-wise",
			"member",
			`Member struct {
	name string

	@go marshal
}
Members = Member[]
Keys Members
`,
			`Member struct {
	name string
	role string

	@go marshal
}
Members = Member[]
Keys Members
`,
			`Member struct {
	name string
	role string
}
Members = Member[]
Keys Members
`,
			true,
			[]string{
				"func autoMigrateKeys",
				"lo.MapErr(old, func(v v0.Member, _ int) (Member, error) {",
			},
			[]string{"Keys(old)"},
		),
		Entry(
			"migrates a field of an alias of a distinct array element-wise",
			"panel",
			`Member struct {
	name string

	@go marshal
}
Keys Member[]
Crew = Keys
Panel struct {
	key uuid @key
	crew Crew

	@go marshal
	@go migrate
}
`,
			`Member struct {
	name string
	role string

	@go marshal
}
Keys Member[]
Crew = Keys
Panel struct {
	key uuid @key
	crew Crew

	@go marshal
	@go migrate
}
`,
			`Member struct {
	name string
	role string
}
Keys Member[]
Crew = Keys
Panel struct {
	key uuid @key
	crew Crew
}
`,
			true,
			[]string{
				"crew, err := lo.MapErr(old.Crew, " +
					"func(v v0.Member, _ int) (Member, error) {",
			},
			[]string{"Crew(old)"},
		),
		Entry("copies a field whose alias of a primitive becomes the primitive",
			"member",
			`Name = string

Member struct {
	name Name
	role string

	@go marshal
}
`,
			`Member struct {
	name string
	role string
	rank int32

	@go marshal
}
`,
			`Member struct {
	name string
	role string
	rank int32
}
`,
			true,
			[]string{"Name: old.Name", "Role: old.Role"},
			nil,
		),
		Entry("copies a field whose primitive becomes an alias of it",
			"member",
			`Member struct {
	name string
	role string

	@go marshal
}
`,
			`Name = string

Member struct {
	name Name
	role string
	rank int32

	@go marshal
}
`,
			`Name = string

Member struct {
	name Name
	role string
	rank int32
}
`,
			true,
			[]string{"Name: old.Name", "Role: old.Role"},
			nil,
		),
		Entry("migrates an alias of a struct alias through the target's fields",
			"member",
			`Member struct {
	name string

	@go marshal
}
Wrapper = Member
Outer = Wrapper
`,
			`Member struct {
	name string
	role string

	@go marshal
}
Wrapper = Member
Outer = Wrapper
`,
			`Member struct {
	name string
	role string
}
Wrapper = Member
Outer = Wrapper
`,
			true,
			[]string{"func autoMigrateOuter", "Name: old.Name"},
			[]string{"Outer(old)"},
		),
		Entry("migrates an alias of a generic alias with its type arguments",
			"pair",
			`Tag struct {
	name string

	@go marshal
}
Pair struct<A, B> {
	first A
	second B

	@go marshal
}
Wrapper<T> = Pair<Tag, T>
Outer = Wrapper<string>
`,
			`Tag struct {
	name string

	@go marshal
}
Pair struct<A, B> {
	first A
	second B
	third bool

	@go marshal
}
Wrapper<T> = Pair<Tag, T>
Outer = Wrapper<string>
`,
			`Tag struct {
	name string
}
Pair struct<A, B> {
	first A
	second B
	third bool
}
Wrapper<T> = Pair<Tag, T>
Outer = Wrapper<string>
`,
			true,
			[]string{
				"func autoMigrateOuter(" +
					"ctx context.Context, old v0.Outer) (Outer, error) {\n" +
					"\tfirst, err := autoMigrateTag(ctx, old.First)",
			},
			nil,
		),
		Entry(
			"migrates an alias of a union variant by variant",
			"panel",
			`Pipe struct {
	length float64

	@go marshal
}
Edge union on variant {
	pipe Pipe

	@go marshal
}
Link = Edge
Panel struct {
	key uuid @key
	link Link

	@go marshal
	@go migrate
}
`,
			`Pipe struct {
	length float64
	width float64

	@go marshal
}
Edge union on variant {
	pipe Pipe

	@go marshal
}
Link = Edge
Panel struct {
	key uuid @key
	link Link

	@go marshal
	@go migrate
}
`,
			`Pipe struct {
	length float64
	width float64
}
Edge union on variant {
	pipe Pipe
}
Link = Edge
Panel struct {
	key uuid @key
	link Link
}
`,
			true,
			[]string{
				"func autoMigrateLink",
				"case v0.PipeEdge:",
				"MigratePipe(ctx, variant.Pipe)",
			},
			[]string{"Link(old)"},
		),
		Entry("migrates an alias-of-struct through the target's fields",
			"wrapper",
			`Base struct {
	name string

	@go marshal
}
Wrapper = Base
`,
			`Base struct {
	name string
	extra string

	@go marshal
}
Wrapper = Base
`,
			`Base struct {
	name string
	extra string
}
Wrapper = Base
`,
			true,
			[]string{
				"func autoMigrateWrapper",
				"func autoMigrateBase",
				"Name: old.Name",
			},
			nil,
		),
		Entry("routes a renumbered enum field through its cast helper",
			"device",
			`State enum {
	idle = 0
	running = 1
}
Device struct {
	key uuid @key
	state State

	@go marshal
	@go migrate
}
`,
			`State enum {
	idle = 0
	running = 2
}
Device struct {
	key uuid @key
	state State

	@go marshal
	@go migrate
}
`,
			`State enum {
	idle = 0
	running = 2
}
Device struct {
	key uuid @key
	state State
}
`,
			true,
			[]string{
				"state, err := autoMigrateState(ctx, old.State)",
				"func autoMigrateState",
				"State: state",
				"(old), nil",
			},
			nil,
		),
		Entry("migrates a redeclared extends parent through its auto-copy",
			"node",
			`Base struct {
	name string

	@go marshal
}
Node struct extends Base {
	key uuid @key

	@go marshal
	@go migrate
}
`,
			`Base struct {
	name string

	@go marshal
}
Node struct extends Base {
	key uuid @key
	virtual bool

	@go marshal
	@go migrate
}
`,
			`Base struct {
	name string
}
Node struct extends Base {
	key uuid @key
	virtual bool
}
`,
			true,
			[]string{
				"base, err := autoMigrateBase(ctx, old.Base)",
				"func autoMigrateBase",
				"Key: old.Key",
			},
			nil,
		),
		Entry("copies the kept fields of a parent the new version flattens",
			"node",
			`Base struct {
	a string
	b string

	@go marshal
}
Node struct extends Base {
	key uuid @key

	@go marshal
	@go migrate
}
`,
			`Base struct {
	a string
	b string

	@go marshal
}
Node struct extends Base {
	-b
	key uuid @key

	@go marshal
	@go migrate
}
`,
			`Base struct {
	a string
	b string
}
Node struct extends Base {
	-b
	key uuid @key
}
`,
			true,
			[]string{"A: old.A", "Key: old.Key"},
			[]string{"Base:", "old.Base", "B: old.B"},
		),
		Entry("copies the kept fields of an aliased struct that flattens a parent",
			"wrapper",
			`Base struct {
	a string
	b string

	@go marshal
}
Node struct extends Base {
	-b
	key uuid @key

	@go marshal
}
Wrapper = Node
`,
			`Base struct {
	a string
	b string

	@go marshal
}
Node struct extends Base {
	-b
	key uuid @key
	virtual bool

	@go marshal
}
Wrapper = Node
`,
			`Base struct {
	a string
	b string
}
Node struct extends Base {
	-b
	key uuid @key
	virtual bool
}
Wrapper = Node
`,
			true,
			[]string{"func autoMigrateWrapper", "A: old.A", "Key: old.Key"},
			[]string{"old.Base", "B: old.B"},
		),
		Entry("requires a hand step for a parent the old version flattens",
			"node",
			`Base struct {
	a string
	b string

	@go marshal
}
Node struct extends Base {
	-b
	key uuid @key

	@go marshal
	@go migrate
}
`,
			`Base struct {
	a string
	b string

	@go marshal
}
Node struct extends Base {
	key uuid @key

	@go marshal
	@go migrate
}
`,
			`Base struct {
	a string
	b string
}
Node struct extends Base {
	key uuid @key
}
`,
			true,
			[]string{"migrateNodeBase(ctx, old)", "Key: old.Key"},
			[]string{"old.Base", "A: old.A"},
		),
		Entry("leaves a parent's default override to the parent's copy",
			"reader",
			`Base struct {
	rate int32 = 10

	@go marshal
}
Reader struct extends Base {
	key uuid @key
	rate = 50

	@go marshal
	@go migrate
}
`,
			`Base struct {
	rate int32 = 10

	@go marshal
}
Reader struct extends Base {
	key uuid @key
	rate = 50
	enabled bool

	@go marshal
	@go migrate
}
`,
			`Base struct {
	rate int32 = 10
}
Reader struct extends Base {
	key uuid @key
	rate = 50
	enabled bool
}
`,
			true,
			[]string{"\t\tBase: base,\n\t\tKey: old.Key,\n\t}, nil"},
			nil,
		),
		Entry("migrates a changed extends parent through its wrapper",
			"shape",
			`Base struct {
	name string

	@go marshal
}
Shape struct extends Base {
	key uuid @key

	@go marshal
	@go migrate
}
`,
			`Base struct {
	name string
	extra string

	@go marshal
}
Shape struct extends Base {
	key uuid @key

	@go marshal
	@go migrate
}
`,
			`Base struct {
	name string
	extra string
}
Shape struct extends Base {
	key uuid @key
}
`,
			true,
			[]string{
				"base, err := MigrateBase(ctx, old.Base)",
				"Base: base",
				"func autoMigrateBase",
			},
			nil,
		),
		Entry("leaves a field whose optionality appeared to the hand migration",
			"log",
			`Log struct {
	key uuid @key
	name string
	desc string

	@go marshal
	@go migrate
}
`,
			`Log struct {
	key uuid @key
	name string
	desc string?

	@go marshal
	@go migrate
}
`,
			`Log struct {
	key uuid @key
	name string
	desc string?
}
`,
			true,
			[]string{"Name: old.Name"},
			[]string{"Desc"},
		),
		Entry("guards an optional struct field with a nil check",
			"task",
			`Details struct {
	a string

	@go marshal
}
Task struct {
	key uuid @key
	details Details?

	@go marshal
	@go migrate
}
`,
			`Details struct {
	a string
	b string

	@go marshal
}
Task struct {
	key uuid @key
	details Details?

	@go marshal
	@go migrate
}
`,
			`Details struct {
	a string
	b string
}
Task struct {
	key uuid @key
	details Details?
}
`,
			true,
			[]string{
				"var details *Details",
				"MigrateDetails(ctx, *old.Details)",
				"Details: details",
				"func autoMigrateDetails",
			},
			nil,
		),
		Entry("routes a nested migrate entry through its unexported wrapper",
			"rack",
			`Rack struct {
	name string

	@go marshal
	@go migrate
}
Controller struct {
	key uuid @key
	rack Rack

	@go marshal
	@go migrate
}
`,
			`Rack struct {
	name string
	extra string

	@go marshal
	@go migrate
}
Controller struct {
	key uuid @key
	rack Rack

	@go marshal
	@go migrate
}
`,
			`Rack struct {
	name string
	extra string
}
Controller struct {
	key uuid @key
	rack Rack
}
`,
			true,
			[]string{
				"rack, err := migrateRack(ctx, old.Rack)",
				"func autoMigrateRack",
			},
			nil,
		),
		Entry("emits nothing for an entry the incoming version aliases",
			"ni",
			`Channel struct {
	port uint8

	@go marshal
}

Read struct {
	key uuid @key
	channels Channel[]

	@go marshal
	@go migrate
}

Scan struct {
	key uuid @key
	models string[]

	@go marshal
	@go migrate
}
`,
			`Channel = v0.Channel

Read = v0.Read

Scan struct {
	key uuid @key

	@go marshal
	@go migrate
}
`,
			`Channel struct {
	port uint8
}

Read struct {
	key uuid @key
	channels Channel[]
}

Scan struct {
	key uuid @key
}
`,
			true,
			[]string{"func autoMigrateScan"},
			[]string{"autoMigrateRead", "autoMigrateChannel"},
		),
		Entry("migrates a nested type whose own fields did not change",
			"ni",
			`Leaf struct {
	value uint8

	@go marshal
}

Inner struct {
	leaf Leaf

	@go marshal
}

Read struct {
	key uuid @key
	inner Inner

	@go marshal
	@go migrate
}

Scan struct {
	key uuid @key

	@go marshal
	@go migrate
}
`,
			`Leaf struct {
	value uint8
	unit string

	@go marshal
}

Inner struct {
	leaf Leaf

	@go marshal
}

Read struct {
	key uuid @key
	inner Inner

	@go marshal
	@go migrate
}

Scan = v0.Scan
`,
			`Leaf struct {
	value uint8
	unit string
}

Inner struct {
	leaf Leaf
}

Read struct {
	key uuid @key
	inner Inner
}

Scan struct {
	key uuid @key
}
`,
			true,
			[]string{
				"func autoMigrateRead",
				"func autoMigrateInner",
				"func autoMigrateLeaf",
			},
			[]string{"autoMigrateScan"},
		),
		Entry("substitutes defaulted type params before classification",
			"status",
			`Status struct<Data? = record> {
	msg string
	data Data?

	@go marshal
	@go migrate
}
`,
			`Status struct<Data? = record> {
	msg string
	cmd string
	data Data?

	@go marshal
	@go migrate
}
`,
			`Status struct<Data? = record> {
	msg string
	cmd string
	data Data?
}
`,
			true,
			[]string{"Msg: old.Msg", "Data: old.Data"},
			nil,
		),
		Entry("migrates a struct whose type parameter default changed",
			"channel",
			`Channel struct<T extends numeric = int32> {
	key uuid @key
	value T

	@go marshal
	@go migrate
}
`,
			`Channel struct<T extends numeric = float64> {
	key uuid @key
	value T

	@go marshal
	@go migrate
}
`,
			`Channel struct<T extends numeric = float64> {
	key uuid @key
	value T
}
`,
			true,
			[]string{"func autoMigrateChannel", "Key: old.Key"},
			[]string{"Value:"},
		),
		Entry("migrates an alias whose type parameter default changed",
			"channel",
			`Box struct<T> {
	value T

	@go marshal
}

X<T = int32> = Box<T>

Channel struct {
	key uuid @key
	data X

	@go marshal
	@go migrate
}
`,
			`Box struct<T> {
	value T

	@go marshal
}

X<T = float64> = Box<T>

Channel struct {
	key uuid @key
	data X

	@go marshal
	@go migrate
}
`,
			`Box struct<T> {
	value T
}

X<T = float64> = Box<T>

Channel struct {
	key uuid @key
	data X
}
`,
			true,
			[]string{"return migrateX(ctx, old)", "Key: old.Key"},
			[]string{"return X{", "X(old)"},
		),
		Entry("migrates a distinct type whose type parameter default changed",
			"channel",
			`Box struct<T> {
	value T

	@go marshal
}

X<T = int32> Box<T>

Channel struct {
	key uuid @key
	data X

	@go marshal
	@go migrate
}
`,
			`Box struct<T> {
	value T

	@go marshal
}

X<T = float64> Box<T>

Channel struct {
	key uuid @key
	data X

	@go marshal
	@go migrate
}
`,
			`Box struct<T> {
	value T
}

X<T = float64> Box<T>

Channel struct {
	key uuid @key
	data X
}
`,
			true,
			[]string{"return migrateX(ctx, old)", "Key: old.Key"},
			[]string{"return X{", "X(old)"},
		),
	)

	It("Should keep a member with another live output in a frozen migration", func() {
		root := GinkgoT().TempDir()
		write := func(rel, content string) {
			GinkgoHelper()
			full := filepath.Join(root, rel)
			Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
			Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
		}
		write("schemas/synnax/versions/channel/v0.oracle", `
Tag struct {
	name string

	@go marshal
	@go migrate
}

Channel struct {
	key uuid @key

	@go marshal
	@go migrate
}
`)
		write("schemas/synnax/versions/channel/v1.oracle", `
Tag struct {
	name string
	color string

	@go marshal
	@go migrate
}

Channel struct {
	key uuid @key
	name string

	@go marshal
	@go migrate
}
`)
		write("schemas/synnax/versions/channel/v2.oracle", `
Tag = v1.Tag

Channel struct {
	key uuid @key
	name string
	virtual bool

	@go marshal
	@go migrate
}
`)
		chains := MustSucceed(versions.Discover(root))
		resolver := versions.NewResolver(
			chains, analyzer.NewStandardFileLoader(root),
		)
		table := resolution.NewTable()
		diag := analyzer.AnalyzeSeeded(
			`
@go output "core/pkg/service/channel"

Channel struct {
	key uuid @key
	name string
	virtual bool
}

Tag struct {
	name string
	color string

	@go output "core/pkg/service/tag"
}
`,
			"schemas/synnax/channel.oracle", "channel",
			analyzer.NewStandardFileLoader(root), table,
		)
		Expect(diag).To(HaveNoDiagnostics())
		resp := MustSucceed(migrate.New().Generate(&plugin.Request{
			Resolutions: table, RepoRoot: root, Versions: resolver,
		}))
		files := make(map[string]string, len(resp.Files))
		for _, f := range resp.Files {
			files[f.Path] = string(f.Content)
		}
		frozen := files["core/pkg/service/channel/versions/v1/migrate.gen.go"]
		Expect(frozen).To(ContainSubstring("func autoMigrateTag"))
		Expect(frozen).To(ContainSubstring("func autoMigrateChannel"))
	})
})

// generateMove builds a node chain whose v1 moves fields onto the types of a shared
// resource. hand, when given, is the hand-written migrate.go of node v1. It returns the
// generated v1 migration, or the error Generate returns.
func generateMove(shared, nodeV0, nodeV1, live string, hand ...string) (string, error) {
	GinkgoHelper()
	root := GinkgoT().TempDir()
	write := func(rel, content string) {
		GinkgoHelper()
		full := filepath.Join(root, rel)
		Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
		Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
	}
	Expect(len(hand)).To(BeNumerically("<=", 1))
	if len(hand) == 1 {
		write("core/pkg/service/node/versions/v1/migrate.go", hand[0])
	}
	write("schemas/synnax/versions/shared/v0.oracle", shared)
	write("schemas/synnax/shared.oracle", "@go output \"core/pkg/service/shared\"\n\n"+
		shared)
	write("schemas/synnax/versions/node/v0.oracle", nodeV0)
	write("schemas/synnax/versions/node/v1.oracle",
		"import \"schemas/synnax/versions/shared/v0\"\n\n"+nodeV1)
	chains := MustSucceed(versions.Discover(root))
	resolver := versions.NewResolver(chains, analyzer.NewStandardFileLoader(root))
	table := resolution.NewTable()
	diag := analyzer.AnalyzeSeeded(
		"import \"schemas/synnax/shared\"\n\n@go output \"core/pkg/service/node\"\n\n"+
			live,
		"schemas/synnax/node.oracle", "node",
		analyzer.NewStandardFileLoader(root), table,
	)
	Expect(diag).To(HaveNoDiagnostics())
	resp, err := migrate.New().Generate(&plugin.Request{
		Resolutions: table, RepoRoot: root, Versions: resolver,
	})
	if err != nil {
		return "", err
	}
	for _, f := range resp.Files {
		if f.Path == "core/pkg/service/node/versions/v1/migrate.gen.go" {
			return string(f.Content), nil
		}
	}
	return "", nil
}

var _ = Describe("Moving a field type to another resource", func() {
	const types = `
Format enum {
	iso = "iso"
	unix = "unix"
}

Entry struct {
	label string
	value float64

	@go marshal
}

Reading struct {
	format Format

	@go marshal
}

Tree struct {
	name string
	children Tree[]

	@go marshal
}
`
	const nodeV0 = types + `
Node struct {
	key uuid @key
	format Format?
	mode Format
	modes Format[]
	entry Entry
	maybe Entry?
	entries Entry[]
	reading Reading
	tree Tree

	@go marshal
	@go migrate
}
`
	const node = `
Node struct {
	key uuid @key
	format shared.Format?
	mode shared.Format
	modes shared.Format[]
	entry shared.Entry
	maybe shared.Entry?
	entries shared.Entry[]
	reading shared.Reading
	tree shared.Tree
`
	const nodeV1 = node + "\n\t@go marshal\n\t@go migrate\n}\n"
	const live = node + "}\n"

	It("Should copy every field whose type keeps its shape", func() {
		content := MustSucceed(generateMove(types, nodeV0, nodeV1, live))
		Expect(content).To(ContainSubstring("v := shared.Format(*old.Format)"))
		Expect(content).To(MatchRegexp(`Format:\s+format,`))
		Expect(content).To(MatchRegexp(`Mode:\s+shared\.Format\(old\.Mode\),`))
		Expect(content).To(ContainSubstring(
			"lo.Map(old.Modes, func(v v0.Format, _ int) shared.Format",
		))
		Expect(content).To(MatchRegexp(`Modes:\s+modes,`))
		Expect(content).To(ContainSubstring(
			"entry, err := autoMigrateV0EntryToSharedEntry(ctx, old.Entry)",
		))
		Expect(content).To(ContainSubstring(
			"v, err := autoMigrateV0EntryToSharedEntry(ctx, *old.Maybe)",
		))
		Expect(content).To(MatchRegexp(`Maybe:\s+maybe,`))
		Expect(content).To(ContainSubstring(
			"func(v v0.Entry, _ int) (shared.Entry, error)",
		))
		Expect(content).To(MatchRegexp(`Entries:\s+entries,`))
		Expect(content).To(ContainSubstring("func autoMigrateV0EntryToSharedEntry(" +
			"_ context.Context, old v0.Entry) (shared.Entry, error)"))
		Expect(content).To(MatchRegexp(`Label:\s+old\.Label,`))
		Expect(content).To(MatchRegexp(`Value:\s+old\.Value,`))
	})

	It(
		"Should leave nothing of a wrapper copy that a hand-written step replaces",
		func() {
			const box = `
Box struct<T, E> {
	value T
	item E
	items E[]

	@go marshal
}
`
			const fixed = `
Box struct<T, E> {
	value T
	item E
	items E[]
}

Wrapped Box<string, shared.Entry> {}

Node struct {
	key uuid @key
	wrapped Wrapped
}
`
			content := MustSucceed(generateMove(types, types+box+`
Wrapped Box<int32, Entry> {}

Node struct {
	key uuid @key
	wrapped Wrapped

	@go marshal
	@go migrate
}
`, box+`
Wrapped Box<string, shared.Entry> {}

Node struct {
	key uuid @key
	wrapped Wrapped

	@go marshal
	@go migrate
}
`, fixed))
			Expect(content).To(ContainSubstring("return migrateWrapped(ctx, old)"))
			Expect(content).ToNot(ContainSubstring("samber/lo"))
			Expect(content).ToNot(ContainSubstring("shared"))
			Expect(content).ToNot(ContainSubstring("autoMigrateV0EntryToSharedEntry"))
		},
	)

	It("Should copy each element of a moved fixed-size array", func() {
		const fixed = `
Node struct {
	key uuid @key
	modes shared.Format[2]
	slots shared.Entry[2]?
`
		content := MustSucceed(generateMove(types, types+`
Node struct {
	key uuid @key
	modes Format[2]
	slots Entry[2]?

	@go marshal
	@go migrate
}
`, fixed+"\n\t@go marshal\n\t@go migrate\n}\n", fixed+"}\n"))
		Expect(content).To(ContainSubstring("var modes [2]shared.Format"))
		Expect(content).To(ContainSubstring("modes[i] = shared.Format(v)"))
		Expect(content).To(ContainSubstring("var slots *[2]shared.Entry"))
		Expect(content).To(ContainSubstring("slots = new([2]shared.Entry)"))
		Expect(content).To(ContainSubstring(
			"nv, err := autoMigrateV0EntryToSharedEntry(ctx, v)",
		))
		Expect(content).ToNot(ContainSubstring("lo."))
	})

	It("Should require a hand-written step when a moved fixed-size array resizes",
		func() {
			const fixed = `
Node struct {
	key uuid @key
	entries shared.Entry[3]
`
			content := MustSucceed(generateMove(types, types+`
Node struct {
	key uuid @key
	entries Entry[2]

	@go marshal
	@go migrate
}
`, fixed+"\n\t@go marshal\n\t@go migrate\n}\n", fixed+"}\n"))
			Expect(content).To(ContainSubstring(
				"entries, err := migrateNodeEntries(ctx, old.Entries)",
			))
			Expect(content).ToNot(ContainSubstring("for i, v := range old.Entries"))
		})

	It("Should copy a moved type nested in a moved struct", func() {
		content := MustSucceed(generateMove(types, nodeV0, nodeV1, live))
		Expect(
			content,
		).To(ContainSubstring("func autoMigrateV0ReadingToSharedReading("))
		Expect(content).To(MatchRegexp(`Format:\s+shared\.Format\(old\.Format\),`))
	})

	It("Should copy a moved struct that refers to itself", func() {
		content := MustSucceed(generateMove(types, nodeV0, nodeV1, live))
		Expect(content).To(ContainSubstring("func autoMigrateV0TreeToSharedTree("))
		Expect(content).To(ContainSubstring(
			"return autoMigrateV0TreeToSharedTree(ctx, v)",
		))
	})

	It("Should keep the local step apart from the moved step", func() {
		content := MustSucceed(generateMove(
			types,
			types+`
Node struct {
	key uuid @key
	kept Entry
	moved Entry

	@go marshal
	@go migrate
}
`,
			`
Entry struct {
	label string
	value float64
	note string

	@go marshal
}

Node struct {
	key uuid @key
	kept Entry
	moved shared.Entry

	@go marshal
	@go migrate
}
`,
			`
Entry struct {
	label string
	value float64
	note string
}

Node struct {
	key uuid @key
	kept Entry
	moved shared.Entry
}
`,
		))
		Expect(content).To(ContainSubstring(
			"func autoMigrateEntry(_ context.Context, old v0.Entry) (Entry, error)",
		))
		Expect(content).To(ContainSubstring("func autoMigrateV0EntryToSharedEntry(" +
			"_ context.Context, old v0.Entry) (shared.Entry, error)"))
	})

	It("Should name a moved field's variable apart from the receiver", func() {
		content := MustSucceed(generateMove(
			types,
			types+`
Node struct {
	key uuid @key
	old Format?

	@go marshal
	@go migrate
}
`,
			`
Node struct {
	key uuid @key
	old shared.Format?

	@go marshal
	@go migrate
}
`,
			`
Node struct {
	key uuid @key
	old shared.Format?
}
`,
		))
		Expect(content).To(ContainSubstring("var oldVal *shared.Format"))
		Expect(content).To(MatchRegexp(`Old:\s+oldVal,`))
	})

	Describe("a parent that moved", func() {
		const (
			extended = `
Node struct extends Entry {
	key uuid @key

	@go marshal
	@go migrate
}
`
			moved = `
Node struct extends shared.Entry {
	key uuid @key
`
		)
		generateParent := func(shared string) (string, error) {
			return generateMove(
				shared, types+extended, moved+"\n\t@go marshal\n\t@go migrate\n}\n",
				moved+"}\n",
			)
		}

		It("Should copy a parent of the same shape", func() {
			content := MustSucceed(generateParent(types))
			Expect(content).To(ContainSubstring(
				"entry, err := autoMigrateV0EntryToSharedEntry(ctx, old.Entry)",
			))
			Expect(content).To(MatchRegexp(`Entry:\s+entry,`))
		})

		It("Should require a hand-written step when the parent changes shape", func() {
			content := MustSucceed(generateParent(
				strings.Replace(types, "value float64", "value int64", 1),
			))
			Expect(content).To(ContainSubstring(
				"entry, err := migrateNodeEntry(ctx, old.Entry)",
			))
			Expect(content).To(MatchRegexp(`Entry:\s+entry,`))
		})
	})

	Describe("a union variant payload that moved", func() {
		const shape = `
Shape union on type {
	entry shared.Entry

	@go marshal
}
`
		oldShape := strings.Replace(shape, "shared.Entry", "Entry", 1)
		liveShape := strings.Replace(shape, "\n\t@go marshal\n", "", 1)
		node := func(field string) string {
			return "\nNode struct {\n\tkey uuid @key\n\tshape " + field + "\n"
		}
		stored := func(field string) string {
			return node(field) + "\n\t@go marshal\n\t@go migrate\n}\n"
		}

		It("Should copy a payload of the same shape", func() {
			content := MustSucceed(generateMove(
				types,
				types+oldShape+stored("Shape"),
				shape+stored("Shape"),
				liveShape+node("Shape")+"}\n",
			))
			Expect(content).To(ContainSubstring(
				"entry, err := autoMigrateV0EntryToSharedEntry(ctx, variant.Entry)",
			))
			Expect(content).To(MatchRegexp(`Entry:\s+entry,`))
		})

		It("Should require a hand-written step when the payload changes shape", func() {
			content := MustSucceed(generateMove(
				strings.Replace(types, "value float64", "value int64", 1),
				types+oldShape+stored("Shape"),
				shape+stored("Shape"),
				liveShape+node("Shape")+"}\n",
			))
			Expect(content).To(ContainSubstring(
				"entry, err := migrateEntryShapeEntry(ctx, variant.Entry)",
			))
			Expect(content).To(MatchRegexp(`Entry:\s+entry,`))
		})

		It("Should copy the payload through a wrapper of the union", func() {
			const wrapped = "\nWrapped Shape {}\n"
			content := MustSucceed(generateMove(
				types,
				types+oldShape+wrapped+stored("Wrapped"),
				shape+wrapped+stored("Wrapped"),
				liveShape+wrapped+node("Wrapped")+"}\n",
			))
			Expect(content).To(ContainSubstring(
				"entry, err := autoMigrateV0EntryToSharedEntry(ctx, variant.Entry)",
			))
			Expect(content).ToNot(ContainSubstring("migrateWrapped(ctx, old)"))
		})
	})

	DescribeTable("Should require a hand-written step when a moved type changes shape",
		func(shared, call string) {
			content := MustSucceed(generateMove(shared, nodeV0, nodeV1, live))
			Expect(content).To(ContainSubstring(call))
		},
		Entry("an enum member is renamed",
			strings.Replace(types, "unix = \"unix\"", "unix_ms = \"unix_ms\"", 1),
			"format, err := migrateNodeFormat(ctx, old.Format)",
		),
		Entry("enum members swap values",
			strings.Replace(
				types,
				"iso = \"iso\"\n\tunix = \"unix\"",
				"iso = \"unix\"\n\tunix = \"iso\"",
				1,
			),
			"format, err := migrateNodeFormat(ctx, old.Format)",
		),
		Entry("a struct field changes type",
			strings.Replace(types, "value float64", "value int64", 1),
			"entry, err := migrateNodeEntry(ctx, old.Entry)",
		),
		Entry("a nested field names a renamed declaration",
			strings.Replace(types, "format Format\n", "format Mode\n", 1)+`
Mode enum {
	iso = "iso"
	unix = "unix"
}
`,
			"reading, err := migrateNodeReading(ctx, old.Reading)",
		),
	)

	It("Should call a hand-written step that returns no error without a check", func() {
		content := MustSucceed(generateMove(
			strings.Replace(types, "unix = \"unix\"", "unix_ms = \"unix_ms\"", 1),
			nodeV0,
			nodeV1,
			live,
			`package v1

func migrateNodeFormat(_ context.Context, old v0.Format) shared.Format {
	return shared.Format(old)
}

func migrateNodeOther(_ context.Context, old v0.Format) (shared.Format, error) {
	return shared.Format(old), nil
}
`,
		))
		Expect(
			content,
		).To(ContainSubstring("format := migrateNodeFormat(ctx, old.Format)"))
		Expect(content).ToNot(ContainSubstring("format, err :="))
	})

	It("Should check the error of a hand-written step that returns one", func() {
		content := MustSucceed(generateMove(
			strings.Replace(types, "unix = \"unix\"", "unix_ms = \"unix_ms\"", 1),
			nodeV0,
			nodeV1,
			live,
			`package v1

func migrateNodeFormat(_ context.Context, old v0.Format) (shared.Format, error) {
	return shared.Format(old), nil
}
`,
		))
		Expect(
			content,
		).To(ContainSubstring("format, err := migrateNodeFormat(ctx, old.Format)"))
	})

	It("Should require a hand-written step when a moved field turns optional", func() {
		content := MustSucceed(generateMove(
			types,
			nodeV0,
			strings.Replace(nodeV1, "mode shared.Format", "mode shared.Format?", 1),
			strings.Replace(live, "mode shared.Format", "mode shared.Format?", 1),
		))
		Expect(
			content,
		).To(ContainSubstring("mode, err := migrateNodeMode(ctx, old.Mode)"))
	})

	It("Should name the hand-written step of an inline variant field after the variant",
		func() {
			const shape = `
Shape union on type {
	circle {
		format Format
	}

	@go marshal
}
`
			content := MustSucceed(generateMove(
				types,
				types+shape+`
Node struct {
	key uuid @key
	shape Shape

	@go marshal
	@go migrate
}
`,
				strings.Replace(shape, "format Format", "format shared.Format?", 1)+`
Node struct {
	key uuid @key
	shape Shape

	@go marshal
	@go migrate
}
`,
				strings.Replace(shape, "format Format", "format shared.Format?", 1)+`
Node struct {
	key uuid @key
	shape Shape
}
`,
			))
			Expect(content).To(ContainSubstring(
				"format, err := migrateCircleShapeFormat(ctx, variant.Format)",
			))
		})
})

var _ = Describe("Plugin", func() {
	It("Should describe itself", func() {
		p := migrate.New()
		Expect(p.Name()).To(Equal("go/migrate"))
		Expect(p.Domains()).To(Equal([]string{"go"}))
		Expect(p.Requires()).To(Equal([]string{"go/types"}))
	})

	It("Should generate nothing without a versions resolver", func() {
		resp := MustSucceed(migrate.New().Generate(&plugin.Request{}))
		Expect(resp.Files).To(BeEmpty())
	})
})
