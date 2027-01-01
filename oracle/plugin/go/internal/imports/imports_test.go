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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/internal/imports"
)

var _ = Describe("Manager", func() {
	var mgr *imports.Manager

	BeforeEach(func() {
		mgr = imports.NewManager()
	})

	Describe("HasImports", func() {
		It("should return false when empty", func() {
			Expect(mgr.HasImports()).To(BeFalse())
		})

		It("should return true after adding an external import", func() {
			mgr.AddExternal("fmt")
			Expect(mgr.HasImports()).To(BeTrue())
		})

		It("should return true after adding an internal import", func() {
			mgr.AddInternal("user", "core/pkg/user")
			Expect(mgr.HasImports()).To(BeTrue())
		})
	})

	Describe("AddInternal", func() {
		It("should keep the first binding when two paths request one alias", func() {
			mgr.AddInternal("user", "core/pkg/user")
			mgr.AddInternal("user", "core/pkg/other/user")
			result := mgr.NonStdImports()
			Expect(result).To(HaveLen(1))
			Expect(result[0].Path).To(Equal("core/pkg/user"))
		})

		It("should not record a conflict for a repeated identical binding", func() {
			mgr.AddInternal("user", "core/pkg/user")
			mgr.AddInternal("user", "core/pkg/user")
			Expect(mgr.Conflicts()).To(BeNil())
			Expect(mgr.NonStdImports()).To(HaveLen(1))
		})
	})

	Describe("Conflicts", func() {
		It("should return nil when no alias is contested", func() {
			mgr.AddInternal("user", "core/pkg/user")
			Expect(mgr.Conflicts()).To(BeNil())
		})

		It("should return the sorted paths that requested one alias", func() {
			mgr.AddInternal("user", "core/pkg/user")
			mgr.AddInternal("user", "core/pkg/other/user")
			mgr.AddInternal("user", "core/pkg/another/user")
			Expect(mgr.Conflicts()).To(Equal(map[string][]string{
				"user": {
					"core/pkg/another/user",
					"core/pkg/other/user",
					"core/pkg/user",
				},
			}))
		})

		It("should return an external import that an internal alias shadows", func() {
			mgr.AddExternal("github.com/synnaxlabs/x/telem")
			mgr.AddInternal("telem", "core/pkg/telem")
			Expect(mgr.Conflicts()).To(Equal(map[string][]string{
				"telem": {"core/pkg/telem", "github.com/synnaxlabs/x/telem"},
			}))
		})

		It(
			"should not read the major version of an external import as its name",
			func() {
				mgr.AddExternal("github.com/vmihailenco/msgpack/v5")
				mgr.AddInternal("v5", "core/pkg/user/versions/v5")
				Expect(mgr.Conflicts()).To(BeNil())
				Expect(mgr.NonStdImports()).To(HaveLen(2))
			},
		)

		It("should return nil when an external and an internal import share a path",
			func() {
				mgr.AddExternal("github.com/synnaxlabs/x/telem")
				mgr.AddInternal("telem", "github.com/synnaxlabs/x/telem")
				Expect(mgr.Conflicts()).To(BeNil())
			},
		)
	})

	Describe("StdImports", func() {
		It("should return only sorted standard-library paths", func() {
			mgr.AddExternal("strings")
			mgr.AddExternal("github.com/samber/lo")
			mgr.AddExternal("encoding/json")
			mgr.AddExternal("fmt")
			Expect(mgr.StdImports()).To(Equal([]string{
				"encoding/json", "fmt", "strings",
			}))
		})

		It("should return empty when only external paths exist", func() {
			mgr.AddExternal("github.com/samber/lo")
			Expect(mgr.StdImports()).To(BeEmpty())
		})

		It("should deduplicate imports", func() {
			mgr.AddExternal("fmt")
			mgr.AddExternal("fmt")
			Expect(mgr.StdImports()).To(HaveLen(1))
		})
	})

	Describe("NonStdImports", func() {
		It("should return internal imports sorted by path with their aliases", func() {
			mgr.AddInternal("user", "core/pkg/user")
			mgr.AddInternal("pkgchannel", "core/pkg/channel")
			Expect(mgr.NonStdImports()).To(Equal([]imports.InternalImportData{
				{Path: "core/pkg/channel", Alias: "pkgchannel"},
				{Path: "core/pkg/user", Alias: "user"},
			}))
		})

		It("should sort the aliases of one path", func() {
			for _, alias := range []string{"f", "e", "d", "c", "b", "a"} {
				mgr.AddInternal(alias, "core/pkg/user")
			}
			aliases := make([]string, 0, len(mgr.NonStdImports()))
			for _, imp := range mgr.NonStdImports() {
				aliases = append(aliases, imp.Alias)
			}
			Expect(aliases).To(Equal([]string{"a", "b", "c", "d", "e", "f"}))
		})

		It("should merge non-std external and internal imports sorted by path",
			func() {
				mgr.AddExternal("fmt")
				mgr.AddExternal("github.com/samber/lo")
				mgr.AddInternal("user", "core/pkg/user")
				Expect(mgr.NonStdImports()).To(Equal([]imports.InternalImportData{
					{Path: "core/pkg/user", Alias: "user"},
					{Path: "github.com/samber/lo"},
				}))
			})

		It("should drop an external import shadowed by an internal alias", func() {
			mgr.AddExternal("github.com/synnaxlabs/x/telem")
			mgr.AddInternal("telem", "core/pkg/telem")
			Expect(mgr.NonStdImports()).To(Equal([]imports.InternalImportData{
				{Path: "core/pkg/telem", Alias: "telem"},
			}))
		})

		It("should emit one entry when internal and external share a path", func() {
			mgr.AddExternal("github.com/synnaxlabs/x/telem")
			mgr.AddInternal("telem", "github.com/synnaxlabs/x/telem")
			Expect(mgr.NonStdImports()).To(Equal([]imports.InternalImportData{
				{Path: "github.com/synnaxlabs/x/telem"},
			}))
		})
	})

	Describe("AddImport", func() {
		It("should route external category to external imports", func() {
			mgr.AddImport("external", "fmt", "")
			Expect(mgr.StdImports()).To(ContainElement("fmt"))
		})

		It("should route imports without alias to external imports", func() {
			mgr.AddImport("internal", "fmt", "")
			Expect(mgr.StdImports()).To(ContainElement("fmt"))
		})

		It("should route aliased internal imports to internal imports", func() {
			mgr.AddImport("internal", "core/pkg/user", "user")
			result := mgr.NonStdImports()
			Expect(result).To(HaveLen(1))
			Expect(result[0].Alias).To(Equal("user"))
		})
	})

	Describe("NeedsAlias", func() {
		It("should return true when alias differs from base path", func() {
			data := imports.InternalImportData{
				Path:  "core/pkg/channel",
				Alias: "pkgchannel",
			}
			Expect(data.NeedsAlias()).To(BeTrue())
		})

		It("should return false when alias matches base path", func() {
			data := imports.InternalImportData{
				Path:  "core/pkg/channel",
				Alias: "channel",
			}
			Expect(data.NeedsAlias()).To(BeFalse())
		})

		It("should return false when alias is empty", func() {
			data := imports.InternalImportData{
				Path:  "core/pkg/channel",
				Alias: "",
			}
			Expect(data.NeedsAlias()).To(BeFalse())
		})

		It("should return true for a version directory matching its alias", func() {
			data := imports.InternalImportData{
				Path:  "core/pkg/task/types/v6",
				Alias: "v6",
			}
			Expect(data.NeedsAlias()).To(BeTrue())
		})

		It("should return false for a module major version matching its alias", func() {
			data := imports.InternalImportData{
				Path:  "github.com/vmihailenco/msgpack/v5",
				Alias: "msgpack",
			}
			Expect(data.NeedsAlias()).To(BeFalse())
		})
	})
})
