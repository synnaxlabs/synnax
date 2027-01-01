// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol_test

import (
	"encoding/json/v2"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding"
	xjson "github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// errEncode is the failure failEncoder reports.
var errEncode = errors.New("the encoder refused the value")

// failEncoder encodes as JSON but refuses half of a bundle: the manifest when
// onManifest is true, every symbol envelope otherwise.
type failEncoder struct{ onManifest bool }

var _ encoding.FileEncoder = failEncoder{}

func (e failEncoder) refuses(value any) bool {
	_, isManifest := value.(imex.Manifest)
	return isManifest == e.onManifest
}

func (e failEncoder) Encode(value any) ([]byte, error) {
	if e.refuses(value) {
		return nil, errEncode
	}
	return xjson.Codec.Encode(value)
}

func (e failEncoder) EncodeStream(w io.Writer, value any) error {
	if e.refuses(value) {
		return errEncode
	}
	return xjson.Codec.EncodeStream(w, value)
}

func (failEncoder) Extension() string { return xjson.Codec.Extension() }

// ExportGroup reads committed data, so every fixture below is deleted afterwards to
// keep the shared DB's counts intact.
var _ = Describe("ExportGroup", func() {
	createGroup := func(ctx SpecContext, name string, parent *resource.ID) group.Group {
		GinkgoHelper()
		g := group.Group{
			Name:   name,
			Scope:  resource.TypeSchematicSymbol,
			Parent: parent,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Delete(ctx, g.Key)
			})).To(Succeed())
		})
		return g
	}
	createRoot := func(ctx SpecContext, name string) group.Group {
		GinkgoHelper()
		return createGroup(ctx, name, nil)
	}
	createSymbol := func(ctx SpecContext, g group.Group, name string) symbol.Symbol {
		GinkgoHelper()
		sym := defaults.Fill(symbol.Symbol{
			Name:  name,
			Data:  symbol.Spec{Drawing: svg("<svg/>")},
			Group: &g.Key,
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &sym)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, sym.Key)
			})).To(Succeed())
		})
		return sym
	}
	exportFiles := func(ctx SpecContext, key group.Key) zip.Files {
		GinkgoHelper()
		files, _ := MustSucceed2(svc.ExportGroup(ctx, db, key, xjson.Codec))
		return files
	}
	filenames := func(files zip.Files) []string {
		return slices.Collect(maps.Keys(files))
	}
	manifestOf := func(files zip.Files) imex.Manifest {
		GinkgoHelper()
		var m imex.Manifest
		Expect(json.Unmarshal(files["manifest.json"], &m)).To(Succeed())
		return m
	}

	It("Should write one file per symbol beside the manifest", func(ctx SpecContext) {
		g := createRoot(ctx, "Valves")
		createSymbol(ctx, g, "Inlet")
		createSymbol(ctx, g, "Outlet")
		Expect(filenames(exportFiles(ctx, g.Key))).
			To(ConsistOf("inlet.json", "outlet.json", "manifest.json"))
	})
	It("Should stamp the manifest with the group's name", func(ctx SpecContext) {
		g := createRoot(ctx, "Valves")
		createSymbol(ctx, g, "Inlet")
		Expect(manifestOf(exportFiles(ctx, g.Key))).To(Equal(
			imex.Manifest{Version: 2, Type: "symbol_group", Name: "Valves"},
		))
	})
	It("Should write each member as its leaf export envelope", func(ctx SpecContext) {
		g := createRoot(ctx, "Valves")
		sym := createSymbol(ctx, g, "Inlet")
		env := MustSucceed(svc.Export(ctx, db, symbol.ResourceID(sym.Key)))
		Expect(exportFiles(ctx, g.Key)["inlet.json"]).
			To(MatchJSON(MustSucceed(xjson.Codec.Encode(env))))
	})
	It("Should report every exported symbol as a member", func(ctx SpecContext) {
		g := createRoot(ctx, "Valves")
		sym := createSymbol(ctx, g, "Inlet")
		_, members := MustSucceed2(svc.ExportGroup(ctx, db, g.Key, xjson.Codec))
		Expect(members).To(ConsistOf(symbol.ResourceID(sym.Key)))
	})
	It("Should export an empty group as a manifest alone", func(ctx SpecContext) {
		g := createRoot(ctx, "Empty")
		files, members := MustSucceed2(svc.ExportGroup(ctx, db, g.Key, xjson.Codec))
		Expect(filenames(files)).To(ConsistOf("manifest.json"))
		Expect(members).To(BeEmpty())
		Expect(manifestOf(files).Name).To(Equal("Empty"))
	})
	It("Should replace characters a filename cannot hold", func(ctx SpecContext) {
		g := createRoot(ctx, "Valves")
		createSymbol(ctx, g, "in/let:1")
		Expect(exportFiles(ctx, g.Key)).To(HaveKey("in_let_1.json"))
	})
	DescribeTable("Should name a symbol a filename cannot hold with an underscore",
		func(ctx SpecContext, name string) {
			g := createRoot(ctx, "Valves")
			createSymbol(ctx, g, name)
			Expect(exportFiles(ctx, g.Key)).To(HaveKey("_.json"))
		},
		Entry("dots alone", "..."),
		Entry("dots around a space", ". ."),
	)
	It("Should push a symbol off a Windows device name", func(ctx SpecContext) {
		g := createRoot(ctx, "Valves")
		createSymbol(ctx, g, "NUL")
		Expect(exportFiles(ctx, g.Key)).To(HaveKey("_nul.json"))
	})
	It("Should shorten a name a filename cannot hold whole", func(ctx SpecContext) {
		g := createRoot(ctx, "Valves")
		createSymbol(ctx, g, strings.Repeat("a", 400))
		Expect(filenames(exportFiles(ctx, g.Key))).
			To(ConsistOf("manifest.json", HaveLen(255)))
	})
	It("Should return not found for a missing group", func(ctx SpecContext) {
		Expect(svc.ExportGroup(ctx, db, uuid.New(), xjson.Codec)).Error().
			To(MatchError(query.ErrNotFound))
	})
	It("Should skip a child that is not a schematic symbol", func(ctx SpecContext) {
		g := createRoot(ctx, "Valves")
		createGroup(ctx, "Nested", new(g.ResourceID()))
		sym := createSymbol(ctx, g, "Ball Valve")
		files, members := MustSucceed2(svc.ExportGroup(ctx, db, g.Key, xjson.Codec))
		Expect(filenames(files)).To(ConsistOf("manifest.json", "ball valve.json"))
		Expect(members).To(ConsistOf(symbol.ResourceID(sym.Key)))
	})
	DescribeTable("Should suffix the second of two symbols taking one filename",
		func(ctx SpecContext, first, second, firstFile, secondFile string) {
			g := createRoot(ctx, "Valves")
			createSymbol(ctx, g, first)
			createSymbol(ctx, g, second)
			files, _ := MustSucceed2(svc.ExportGroup(ctx, db, g.Key, xjson.Codec))
			Expect(filenames(files)).
				To(ConsistOf("manifest.json", firstFile, secondFile))
		},
		Entry("differing past the filename limit",
			strings.Repeat("a", 300)+"one", strings.Repeat("a", 300)+"two",
			strings.Repeat("a", 250)+".json", strings.Repeat("a", 246)+" (1).json"),
		Entry("differing only in case", "Inlet", "inlet",
			"inlet.json", "inlet (1).json"),
		Entry("sanitized to the same name", "in/let", `in\let`,
			"in_let.json", "in_let (1).json"),
		Entry("sanitized to nothing", "...", ". .", "_.json", "_ (1).json"),
	)
	DescribeTable("Should suffix a symbol taking a reserved filename",
		func(ctx SpecContext, name, file string) {
			g := createRoot(ctx, "Valves")
			createSymbol(ctx, g, name)
			files, _ := MustSucceed2(svc.ExportGroup(ctx, db, g.Key, xjson.Codec))
			Expect(filenames(files)).To(ConsistOf("manifest.json", file))
		},
		Entry("manifest", "manifest", "manifest (1).json"),
		Entry("MANIFEST", "MANIFEST", "manifest (1).json"),
	)
	It("Should return the encoder's error when a symbol fails to encode", func(
		ctx SpecContext,
	) {
		g := createRoot(ctx, "Valves")
		createSymbol(ctx, g, "Inlet")
		Expect(svc.ExportGroup(ctx, db, g.Key, failEncoder{})).Error().
			To(MatchError(errEncode))
	})
	It("Should return the encoder's error when the manifest fails to encode", func(
		ctx SpecContext,
	) {
		g := createRoot(ctx, "Valves")
		createSymbol(ctx, g, "Inlet")
		Expect(svc.ExportGroup(ctx, db, g.Key, failEncoder{onManifest: true})).Error().
			To(MatchError(errEncode))
	})
})

// Imports run on the per-spec tx so created rows roll back and the shared DB's counts
// stay intact for the other specs.
var _ = Describe("ImportGroup", func() {
	var tx gorp.Tx
	BeforeEach(func() { tx = DeferClose(db.OpenTx()) })
	manifest := func(name string) []byte {
		GinkgoHelper()
		return MustSucceed(json.Marshal(map[string]any{
			"version": 2, "type": "symbol_group", "name": name,
		}))
	}
	member := func(name string) []byte {
		GinkgoHelper()
		return MustSucceed(json.Marshal(map[string]any{
			"version": 2,
			"type":    "schematic_symbol",
			"name":    name,
			"data":    map[string]any{"svg": "<svg/>", "variant": "valve"},
		}))
	}
	importGroup := func(ctx SpecContext, files zip.Files) group.Group {
		GinkgoHelper()
		return MustSucceed(svc.ImportGroup(ctx, tx, files))
	}
	childNames := func(ctx SpecContext, g group.Group) []string {
		GinkgoHelper()
		var symbols []symbol.Symbol
		Expect(svc.NewRetrieve().
			Where(symbol.MatchGroups(g.Key)).
			Entries(&symbols).
			Exec(ctx, tx)).To(Succeed())
		names := make([]string, len(symbols))
		for i, sym := range symbols {
			names[i] = sym.Name
		}
		return names
	}

	It("Should create a top-level symbol group named by the manifest", func(
		ctx SpecContext,
	) {
		g := importGroup(ctx, zip.Files{"manifest.json": manifest("Valves")})
		Expect(g.Name).To(Equal("Valves"))
		Expect(g.Scope).To(Equal(resource.TypeSchematicSymbol))
		Expect(g.Parent).To(BeNil())
	})
	It("Should remove the whitespace at the ends of the name", func(ctx SpecContext) {
		g := importGroup(ctx, zip.Files{"manifest.json": manifest(" Valves ")})
		Expect(g.Name).To(Equal("Valves"))
	})
	It("Should import every member into the created group", func(ctx SpecContext) {
		g := importGroup(ctx, zip.Files{
			"manifest.json": manifest("Valves"),
			"Inlet.json":    member("Inlet"),
			"Outlet.json":   member("Outlet"),
		})
		Expect(childNames(ctx, g)).To(ConsistOf("Inlet", "Outlet"))
	})
	It("Should import an exported bundle back as an equal group", func(
		ctx SpecContext,
	) {
		src := group.Group{Name: "Valves", Scope: resource.TypeSchematicSymbol}
		Expect(groupSvc.NewWriter(tx).Create(ctx, &src)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Delete(ctx, src.Key)
			})).To(Succeed())
		})
		sym := defaults.Fill(symbol.Symbol{
			Name:  "Inlet",
			Data:  symbol.Spec{Drawing: svg("<svg/>")},
			Group: &src.Key,
		})
		Expect(svc.NewWriter(tx).Create(ctx, &sym)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, sym.Key)
			})).To(Succeed())
		})
		Expect(tx.Commit(ctx)).To(Succeed())
		files, _ := MustSucceed2(svc.ExportGroup(ctx, db, src.Key, xjson.Codec))
		tx = DeferClose(db.OpenTx())
		g := importGroup(ctx, files)
		Expect(g.Key).ToNot(Equal(src.Key))
		Expect(g.Name).To(Equal("Valves (1)"))
		Expect(childNames(ctx, g)).To(ConsistOf("Inlet"))
	})
	It("Should name a nameless member after its file", func(ctx SpecContext) {
		nameless := MustSucceed(json.Marshal(map[string]any{
			"version": 2,
			"type":    "schematic_symbol",
			"data":    map[string]any{"svg": "<svg/>", "variant": "valve"},
		}))
		g := importGroup(ctx, zip.Files{
			"manifest.json":         manifest("Valves"),
			"Standalone Valve.json": nameless,
		})
		Expect(childNames(ctx, g)).To(ConsistOf("Standalone Valve"))
	})
	It("Should import a legacy Console symbol file", func(ctx SpecContext) {
		legacy := MustSucceed(os.ReadFile("versions/testdata/import_console.json"))
		g := importGroup(ctx, zip.Files{
			"manifest.json": manifest("Valves"),
			"Console.json":  legacy,
		})
		Expect(childNames(ctx, g)).To(ConsistOf("Console Symbol"))
	})
	It("Should ignore files that are not members", func(ctx SpecContext) {
		g := importGroup(ctx, zip.Files{
			"manifest.json": manifest("Valves"),
			"Inlet.json":    member("Inlet"),
			"README.md":     []byte("# Valves"),
			".gitignore":    []byte("*.tmp"),
		})
		Expect(childNames(ctx, g)).To(ConsistOf("Inlet"))
	})
	It("Should import a manifest alone as an empty group", func(ctx SpecContext) {
		g := importGroup(ctx, zip.Files{"manifest.json": manifest("Empty")})
		Expect(childNames(ctx, g)).To(BeEmpty())
	})

	Describe("Legacy version 1 manifests", func() {
		v1Manifest := func(name string, memberFiles ...string) []byte {
			GinkgoHelper()
			symbols := make([]map[string]any, len(memberFiles))
			for i, file := range memberFiles {
				symbols[i] = map[string]any{
					"file": file, "key": uuid.New().String(), "name": file,
				}
			}
			return MustSucceed(json.Marshal(map[string]any{
				"version": 1, "type": "symbol_group", "name": name,
				"symbols": symbols,
			}))
		}

		It("Should read membership from the manifest's symbols list", func(
			ctx SpecContext,
		) {
			g := importGroup(ctx, zip.Files{
				"manifest.json": v1Manifest("Valves", "Inlet.json"),
				"Inlet.json":    member("Inlet"),
				"Stray.json":    member("Stray"),
			})
			Expect(g.Name).To(Equal("Valves"))
			Expect(childNames(ctx, g)).To(ConsistOf("Inlet"))
		})
		It("Should replace a lone surrogate in the manifest with U+FFFD", func(
			ctx SpecContext,
		) {
			g := importGroup(ctx, zip.Files{
				"manifest.json": []byte(`{"version":1,"type":"symbol_group",` +
					`"name":"Tank \ud83d","symbols":[{"file":"Inlet.json",` +
					`"key":"` + uuid.New().String() + `","name":"Inlet"}]}`),
				"Inlet.json": member("Inlet"),
			})
			Expect(g.Name).To(Equal("Tank \uFFFD"))
			Expect(childNames(ctx, g)).To(ConsistOf("Inlet"))
		})
		It("Should reject a listed file the bundle does not hold", func(
			ctx SpecContext,
		) {
			files := zip.Files{"manifest.json": v1Manifest("Valves", "Missing.json")}
			Expect(svc.ImportGroup(ctx, tx, files)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("Missing.json")),
			))
		})
		It("Should reject a manifest that lists itself", func(ctx SpecContext) {
			files := zip.Files{"manifest.json": v1Manifest("Valves", "manifest.json")}
			Expect(svc.ImportGroup(ctx, tx, files)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("lists itself")),
			))
		})
	})

	Describe("Golden bundles", func() {
		loadBundle := func(dir string) zip.Files {
			GinkgoHelper()
			bundle := os.DirFS(dir)
			entries := MustSucceed(fs.ReadDir(bundle, "."))
			files := make(zip.Files, len(entries))
			for _, entry := range entries {
				files[entry.Name()] = MustSucceed(fs.ReadFile(bundle, entry.Name()))
			}
			return files
		}
		It("Should import the frozen legacy Console bundle", func(ctx SpecContext) {
			g := importGroup(ctx, loadBundle("versions/testdata/import_group_v1"))
			Expect(g.Name).To(Equal("Legacy Group"))
			Expect(childNames(ctx, g)).To(ConsistOf("Inlet", "Outlet"))
		})
		It("Should import a group bundle a shipped Console wrote", func(
			ctx SpecContext,
		) {
			// The manifest declares membership through a symbols list naming each file,
			// and each file's name carries the symbol's key as a suffix.
			g := importGroup(
				ctx, loadBundle("versions/testdata/import_group_console_v1"),
			)
			Expect(g.Name).To(Equal("custom symbols"))
			Expect(childNames(ctx, g)).To(ConsistOf("1801287"))
		})
		It("Should carry a Console symbol's whole spec", func(ctx SpecContext) {
			g := importGroup(
				ctx, loadBundle("versions/testdata/import_group_console_v1"),
			)
			var symbols []symbol.Symbol
			Expect(svc.NewRetrieve().Entries(&symbols).Exec(ctx, tx)).To(Succeed())
			var imported symbol.Symbol
			for _, sym := range symbols {
				if sym.Name == "1801287" {
					imported = sym
				}
			}
			Expect(imported.Data.Drawing.Variant).
				To(HaveField("Markup", HavePrefix("<svg")))
			Expect(imported.Data.States).To(HaveLen(1))
			Expect(imported.Data.PreviewViewport).ToNot(BeNil())
			Expect(g.Name).To(Equal("custom symbols"))
		})
		It("Should import the frozen server bundle", func(ctx SpecContext) {
			g := importGroup(ctx, loadBundle("versions/testdata/import_group_v2"))
			Expect(g.Name).To(Equal("Server Group"))
			Expect(childNames(ctx, g)).To(ConsistOf("Inlet", "Outlet"))
		})
	})

	DescribeTable("Should reject an invalid bundle",
		func(ctx SpecContext, files zip.Files, reason string) {
			Expect(svc.ImportGroup(ctx, tx, files)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(reason)),
			))
		},
		Entry("no manifest",
			zip.Files{"Inlet.json": []byte("{}")}, "bundle holds no manifest.json"),
		Entry("another bundle kind",
			zip.Files{"manifest.json": []byte(
				`{"version":1,"type":"project","name":"Valves"}`,
			)}, `bundle is a "project"`),
		Entry("a version older than supported",
			zip.Files{"manifest.json": []byte(
				`{"version":0,"type":"symbol_group","name":"Valves"}`,
			)}, "unsupported manifest version 0"),
		Entry("a nameless manifest",
			zip.Files{"manifest.json": []byte(
				`{"version":2,"type":"symbol_group","name":""}`,
			)}, `"manifest.json" names no group`),
		Entry("a manifest with a blank name",
			zip.Files{"manifest.json": []byte(
				`{"version":2,"type":"symbol_group","name":" "}`,
			)}, `"manifest.json" names no group`),
	)
	DescribeTable("Should name the manifest in a decode error",
		func(ctx SpecContext, manifest string) {
			files := zip.Files{"manifest.json": []byte(manifest)}
			Expect(svc.ImportGroup(ctx, tx, files)).Error().
				To(MatchError(ContainSubstring("manifest.json")))
		},
		Entry("a manifest that is not JSON", "garbage"),
		Entry("a version 1 symbols list that is not a list",
			`{"version":1,"type":"symbol_group","name":"Valves","symbols":"Inlet"}`),
	)
	It("Should reject a manifest version newer than supported", func(ctx SpecContext) {
		files := zip.Files{"manifest.json": []byte(
			`{"version":3,"type":"symbol_group","name":"Valves"}`,
		)}
		Expect(svc.ImportGroup(ctx, tx, files)).Error().To(SatisfyAll(
			MatchError(
				ContainSubstring(`this Core supports "symbol_group" up to version`),
			),
			MatchError(ContainSubstring("the file has version 3")),
		))
	})
	It("Should reject two members whose names compare equal case-folded", func(
		ctx SpecContext,
	) {
		files := zip.Files{
			"manifest.json": manifest("Valves"),
			"Inlet.json":    member("Inlet"),
			"inlet.json":    member("inlet"),
		}
		Expect(svc.ImportGroup(ctx, tx, files)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("have the same filename")),
		))
	})
	It("Should reject a member that is not a schematic symbol", func(ctx SpecContext) {
		files := zip.Files{
			"manifest.json": manifest("Valves"),
			"Plot.json": []byte(
				`{"version":1,"type":"lineplot","name":"Plot"}`,
			),
		}
		Expect(svc.ImportGroup(ctx, tx, files)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("not a schematic symbol")),
		))
	})
	It("Should reject a member that does not decode to an envelope", func(
		ctx SpecContext,
	) {
		files := zip.Files{
			"manifest.json": manifest("Valves"),
			"Inlet.json":    []byte("not json"),
		}
		Expect(svc.ImportGroup(ctx, tx, files)).Error().
			To(MatchError(ContainSubstring("Inlet.json")))
	})
	DescribeTable("Should name the file of a member that it refuses",
		func(ctx SpecContext, data, reason string) {
			files := zip.Files{
				"manifest.json": manifest("Valves"),
				"Inlet.json":    []byte(data),
			}
			Expect(svc.ImportGroup(ctx, tx, files)).Error().To(SatisfyAll(
				MatchError(ContainSubstring(`"Inlet.json": `)),
				MatchError(ContainSubstring(reason)),
			))
		},
		Entry("of no known type", `{"notes":"none"}`,
			"file does not match any known resource format"),
		Entry("of a newer version",
			`{"version":99,"type":"schematic_symbol","name":"Inlet"}`,
			"the file has version 99"),
	)
})
