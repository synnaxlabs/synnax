// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imports_test

import (
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/ts/internal/imports"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

func TestImports(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin TS Imports Suite", SuiteConfig())
}

var _ = Describe("Manager", func() {
	var m *imports.Manager

	BeforeEach(func() { m = imports.NewManager() })

	It("Should deduplicate repeated names from the same path", func() {
		m.AddImport("@synnaxlabs/x", "color")
		m.AddImport("@synnaxlabs/x", "color")
		m.AddImport("@synnaxlabs/x", "xy")
		s := m.SynnaxImports()
		Expect(s).To(HaveLen(1))
		Expect(s[0].Names).To(Equal([]string{"color", "xy"}))
	})

	It("Should sort names within an import alphabetically", func() {
		m.AddImport("@synnaxlabs/x", "z")
		m.AddImport("@synnaxlabs/x", "a")
		m.AddImport("@synnaxlabs/x", "m")
		s := m.SynnaxImports()
		Expect(s[0].Names).To(Equal([]string{"a", "m", "z"}))
	})

	It("Should sort imports by path", func() {
		m.AddImport("@synnaxlabs/x", "x")
		m.AddImport("@synnaxlabs/pluto", "p")
		m.AddImport("@synnaxlabs/client", "c")
		synnaxImports := m.SynnaxImports()
		paths := make([]string, len(synnaxImports))
		for i, n := range synnaxImports {
			paths[i] = n.Path
		}
		Expect(paths).To(Equal([]string{
			"@synnaxlabs/client",
			"@synnaxlabs/pluto",
			"@synnaxlabs/x",
		}))
	})

	It("Should partition Synnax, external, and internal imports by prefix", func() {
		m.AddImport("@synnaxlabs/x", "x")
		m.AddImport("zod", "z")
		m.AddImport("immer", "produce")
		m.AddImport("@/schematic/types.gen", "Schematic")
		m.AddImport("@/util/keys", "keyZ")

		Expect(m.SynnaxImports()).To(HaveLen(1))
		Expect(m.SynnaxImports()[0].Path).To(Equal("@synnaxlabs/x"))

		ext := m.ExternalNamedImports()
		Expect(ext).To(HaveLen(2))
		Expect(ext[0].Path).To(Equal("immer"))
		Expect(ext[1].Path).To(Equal("zod"))

		internal := m.InternalNamedImports()
		Expect(internal).To(HaveLen(2))
		Expect(internal[0].Path).To(Equal("@/schematic/types.gen"))
		Expect(internal[1].Path).To(Equal("@/util/keys"))
	})

	It("Should return a namespace import alongside named imports", func() {
		m.AddImport("@/channel", "channel")
		m.AddNamespaceImport("@/ranger/types.gen", "ranger")
		Expect(m.InternalNamedImports()).To(Equal([]imports.NamedImport{
			{Path: "@/channel", Names: []string{"channel"}},
			{Path: "@/ranger/types.gen", Namespace: "ranger"},
		}))
	})

	It("Should return nil when no imports were added", func() {
		Expect(m.SynnaxImports()).To(BeNil())
		Expect(m.ExternalNamedImports()).To(BeNil())
		Expect(m.InternalNamedImports()).To(BeNil())
	})

	It("Should render an aliased import", func() {
		m.AddAliasedImport("@synnaxlabs/x", "color", "xcolor")
		Expect(m.SynnaxImports()).To(Equal([]imports.NamedImport{
			{Path: "@synnaxlabs/x", Names: []string{"color as xcolor"}},
		}))
	})

	Describe("Conflicts", func() {
		It("Should return each name that two paths declare", func() {
			m.AddImport("@synnaxlabs/x", "color")
			m.AddImport("@synnaxlabs/x", "telem")
			m.AddNamespaceImport("@/color/types.gen", "color")
			Expect(m.Conflicts()).To(Equal(map[string][]string{
				"color": {"@/color/types.gen", "@synnaxlabs/x"},
			}))
		})

		It("Should return nil when one path declares each name", func() {
			m.AddImport("@synnaxlabs/x", "color")
			m.AddImport("@synnaxlabs/x", "color")
			m.AddAliasedImport("@/color", "color", "xcolor")
			Expect(m.Conflicts()).To(BeNil())
		})
	})

	Describe("RemoveImport", func() {
		It("Should drop one name and keep the others of its path", func() {
			m.AddImport("@synnaxlabs/x", "zod")
			m.AddImport("@synnaxlabs/x", "filter")
			m.RemoveImport("@synnaxlabs/x", "zod")
			Expect(m.SynnaxImports()).To(Equal([]imports.NamedImport{
				{Path: "@synnaxlabs/x", Names: []string{"filter"}},
			}))
		})

		It("Should drop the path when it imports no other name", func() {
			m.AddImport("@synnaxlabs/x", "zod")
			m.RemoveImport("@synnaxlabs/x", "zod")
			Expect(m.SynnaxImports()).To(BeNil())
		})

		It("Should clear the conflict that the name caused", func() {
			m.AddImport("@synnaxlabs/x", "zod")
			m.AddImport("@/zod", "zod")
			Expect(m.Conflicts()).To(HaveKey("zod"))
			m.RemoveImport("@/zod", "zod")
			Expect(m.Conflicts()).To(BeNil())
			m.RemoveImport("@synnaxlabs/x", "zod")
			m.AddImport("@/zod", "zod")
			Expect(m.Conflicts()).To(BeNil())
		})

		It("Should do nothing when the path does not import the name", func() {
			m.AddImport("@synnaxlabs/x", "filter")
			m.RemoveImport("@synnaxlabs/x", "zod")
			m.RemoveImport("@/zod", "zod")
			Expect(m.SynnaxImports()).To(Equal([]imports.NamedImport{
				{Path: "@synnaxlabs/x", Names: []string{"filter"}},
			}))
		})
	})
})

var _ = Describe("Aliases", func() {
	It("Should prefix the name of each path that does not end in it", func() {
		Expect(imports.Aliases(map[string][]string{
			"color": {"@/color/types.gen", "@synnaxlabs/x"},
		})).To(Equal(map[imports.Key]string{
			{Path: "@synnaxlabs/x", Name: "color"}: "xcolor",
		}))
	})

	It("Should rename each other path when one import is fixed", func() {
		fixed := imports.Key{Path: "@synnaxlabs/x", Name: "filter"}
		Expect(imports.Aliases(map[string][]string{
			"filter": {"@/filter", "@/log/filter", "@synnaxlabs/x"},
		}, fixed)).To(Equal(map[imports.Key]string{
			{Path: "@/filter", Name: "filter"}:     "filterModule",
			{Path: "@/log/filter", Name: "filter"}: "filterModule",
		}))
	})
})

var _ = Describe("Render", func() {
	// render imports color from each path and returns the name of each.
	render := func(
		paths ...string,
	) func(map[imports.Key]string) ([]byte, *imports.Manager, error) {
		return func(
			aliases map[imports.Key]string,
		) ([]byte, *imports.Manager, error) {
			m := imports.NewManager()
			names := make([]string, 0, len(paths))
			for _, p := range paths {
				name := "color"
				if alias, ok := aliases[imports.Key{Path: p, Name: name}]; ok {
					m.AddAliasedImport(p, name, alias)
					name = alias
				} else {
					m.AddImport(p, name)
				}
				names = append(names, name)
			}
			return []byte(strings.Join(names, " ")), m, nil
		}
	}

	It("Should render once when no names conflict", func() {
		Expect(imports.Render(render("@/color"))).To(Equal([]byte("color")))
	})

	It("Should render again with the aliases of a conflict", func() {
		Expect(imports.Render(render("@synnaxlabs/x", "@/color"))).
			To(Equal([]byte("xcolor color")))
	})

	It("Should return an error when the aliases conflict", func() {
		Expect(imports.Render(render("@/a/color", "@/b/color"))).Error().
			To(MatchError(ContainSubstring("unresolvable import name conflicts")))
	})

	It("Should return the error of the render with aliases", func() {
		failed := errors.New("no output")
		first := render("@synnaxlabs/x", "@/color")
		Expect(imports.Render(
			func(aliases map[imports.Key]string) ([]byte, *imports.Manager, error) {
				if len(aliases) > 0 {
					return nil, nil, failed
				}
				return first(aliases)
			},
		)).Error().To(MatchError(failed))
	})

	It("Should return the error of a render", func() {
		failed := errors.New("no output")
		Expect(imports.Render(
			func(map[imports.Key]string) ([]byte, *imports.Manager, error) {
				return nil, nil, failed
			},
		)).Error().To(MatchError(failed))
	})
})

var _ = ShouldNotLeakGoroutinesPerSpec()
