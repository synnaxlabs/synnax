// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package legacy_test

import (
	"encoding/json/v2"
	"maps"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/project/versions/legacy"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/zip"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func layoutFile(layouts map[string]map[string]any, mosaics map[string]any) []byte {
	GinkgoHelper()
	body := map[string]any{"layouts": layouts}
	if mosaics != nil {
		body["mosaics"] = mosaics
	}
	return MustSucceed(json.Marshal(body))
}

// logState is typeless. It takes its type from the layout record that names it.
func logState(extra map[string]any) []byte {
	GinkgoHelper()
	body := map[string]any{
		"version":       "0.0.0",
		"channels":      []any{4, 5},
		"remoteCreated": false,
	}
	maps.Copy(body, extra)
	return MustSucceed(json.Marshal(body))
}

func leaf(keys ...string) map[string]any {
	tabs := make([]any, len(keys))
	for i, k := range keys {
		tabs[i] = map[string]any{"tabKey": k}
	}
	return map[string]any{"key": 1, "tabs": tabs}
}

var logLayouts = map[string]map[string]any{
	"k1": {"key": "k1", "type": "log", "name": "Metrics"},
	"k2": {"key": "k2", "type": "log", "name": "Pressure"},
}

func logFiles() zip.Files {
	GinkgoHelper()
	return zip.Files{
		"Metrics.json":  logState(nil),
		"Pressure.json": logState(nil),
	}
}

var _ = Describe("Members", func() {
	It("Should decode importable members in layout-key order", func() {
		members := MustSucceed(legacy.Members(
			layoutFile(logLayouts, nil), logFiles(),
		))
		Expect(members).To(HaveLen(2))
		Expect(members[0].LayoutKey).To(Equal("k1"))
		Expect(members[0].Path).To(Equal("Metrics.json"))
		Expect(members[0].Env.Type).To(Equal(string(resource.TypeLog)))
		Expect(members[1].LayoutKey).To(Equal("k2"))
	})

	It("Should type and name a typeless task config from its layout record", func() {
		layouts := map[string]map[string]any{
			"t1": {"key": "t1", "type": "labjack_write", "name": "Valves"},
		}
		members := MustSucceed(legacy.Members(layoutFile(layouts, nil), zip.Files{
			"t1.json": MustSucceed(json.Marshal(map[string]any{
				"device": "dev", "channels": []any{},
			})),
		}))
		Expect(members).To(HaveLen(1))
		Expect(members[0].Env.Type).To(Equal("labjack_write"))
		Expect(members[0].Env.Name).To(Equal("Valves"))
	})

	It("Should name a file with a blank name from its layout record", func() {
		layouts := map[string]map[string]any{
			"t1": {"key": "t1", "type": "labjack_write", "name": " Valves "},
		}
		members := MustSucceed(legacy.Members(layoutFile(layouts, nil), zip.Files{
			"t1.json": MustSucceed(json.Marshal(map[string]any{
				"name": " ", "device": "dev", "channels": []any{},
			})),
		}))
		Expect(members).To(HaveLen(1))
		Expect(members[0].Env.Name).To(Equal("Valves"))
	})

	It("Should skip layouts whose type is not a frozen legacy type", func() {
		layouts := map[string]map[string]any{
			"m1": {"key": "m1", "type": "mosaic", "name": "Main"},
		}
		Expect(legacy.Members(
			layoutFile(layouts, nil), zip.Files{},
		)).To(BeEmpty())
	})

	It("Should reject a layout whose component file is missing", func() {
		Expect(legacy.Members(
			layoutFile(logLayouts, nil), zip.Files{},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`data for layout "k1" not found`)),
		))
	})

	It("Should name a component file that does not decode", func() {
		files := logFiles()
		files["Metrics.json"] = []byte("not json")
		Expect(legacy.Members(layoutFile(logLayouts, nil), files)).Error().
			To(MatchError(HavePrefix(`"Metrics.json": `)))
	})

	It("Should reject an undecodable layout slice", func() {
		Expect(legacy.Members([]byte("garbage"), zip.Files{})).
			Error().To(MatchError(ContainSubstring(legacy.LayoutFilename)))
	})
})

var _ = Describe("CreatePanels", func() {
	var (
		proj project.Key
		refs map[string]resource.ID
	)
	BeforeEach(func(ctx SpecContext) {
		p := project.Project{Name: "Legacy Project"}
		Expect(projectSvc.NewWriter(tx).Create(ctx, &p)).To(Succeed())
		proj = p.Key
		l := defaults.Fill(log.Log{Name: "Metrics", Project: &proj})
		Expect(logSvc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
		refs = map[string]resource.ID{"k1": log.ResourceID(l.Key)}
	})
	panelsOf := func(ctx SpecContext, proj project.Key) []panel.Panel {
		GinkgoHelper()
		var panels []panel.Panel
		Expect(panelSvc.NewRetrieve().
			Where(panel.MatchProjects(proj)).
			Entries(&panels).
			Exec(ctx, tx)).To(Succeed())
		return panels
	}

	It("Should recreate a window's mosaic as a panel named by its layout", func(
		ctx SpecContext,
	) {
		layouts := map[string]map[string]any{
			"main": {"key": "main", "type": "main", "name": " Main "},
		}
		data := layoutFile(layouts, map[string]any{
			"main": map[string]any{"root": leaf("k1")},
		})
		Expect(legacy.CreatePanels(
			ctx, tx, panelSvc, proj, data, refs,
		)).To(Succeed())
		panels := panelsOf(ctx, proj)
		Expect(panels).To(HaveLen(1))
		Expect(panels[0].Name).To(Equal("Main"))
		l, ok := panels[0].Root.Variant.(panel.LeafNode)
		Expect(ok).To(BeTrue())
		Expect(l.Tabs).To(HaveLen(1))
	})

	It("Should name the layout file when a window shows one document twice", func(
		ctx SpecContext,
	) {
		data := layoutFile(nil, map[string]any{
			"main": map[string]any{"root": leaf("k1", "k1")},
		})
		Expect(legacy.CreatePanels(
			ctx, tx, panelSvc, proj, data, refs,
		)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				`"LAYOUT.json": duplicate resource in panel tree`,
			)),
		))
	})

	It("Should create no panels when the tiling does not parse", func(
		ctx SpecContext,
	) {
		data := layoutFile(nil, map[string]any{"main": "garbage"})
		Expect(legacy.CreatePanels(
			ctx, tx, panelSvc, proj, data, refs,
		)).To(Succeed())
		Expect(panelsOf(ctx, proj)).To(BeEmpty())
	})

	It("Should skip windows with no resolvable tabs", func(ctx SpecContext) {
		data := layoutFile(nil, map[string]any{
			"w1": map[string]any{"root": leaf("missing")},
		})
		Expect(legacy.CreatePanels(
			ctx, tx, panelSvc, proj, data, refs,
		)).To(Succeed())
		Expect(panelsOf(ctx, proj)).To(BeEmpty())
	})
})
