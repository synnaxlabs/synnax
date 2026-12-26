// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex_test

import (
	"encoding/json/v2"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Manifest", func() {
	It("Should marshal the bundle headers", func() {
		raw := MustSucceed(json.Marshal(imex.Manifest{
			Version: 1,
			Type:    "project",
			Name:    "Test Stand 12",
		}))
		var m map[string]any
		Expect(json.Unmarshal(raw, &m)).To(Succeed())
		Expect(m).To(Equal(map[string]any{
			"version": float64(1),
			"type":    "project",
			"name":    "Test Stand 12",
		}))
	})
})

var _ = Describe("SortResources", func() {
	newResource := func(name, key string) resource.Resource {
		return resource.Resource{
			ID:   resource.ID{Type: "log", Key: key},
			Name: name,
		}
	}

	It("Should order resources by name", func() {
		resources := []resource.Resource{
			newResource("Thrust", "b"),
			newResource("Pressure", "a"),
		}
		imex.SortResources(resources)
		Expect(resources[0].Name).To(Equal("Pressure"))
		Expect(resources[1].Name).To(Equal("Thrust"))
	})

	It("Should break name ties by ID", func() {
		resources := []resource.Resource{
			newResource("Pressure", "b"),
			newResource("Pressure", "a"),
		}
		imex.SortResources(resources)
		Expect(resources[0].ID.Key).To(Equal("a"))
		Expect(resources[1].ID.Key).To(Equal("b"))
	})
})

var _ = Describe("Claims", func() {
	Describe("File", func() {
		It("Should fold names to lowercase and add the extension", func() {
			claims := imex.NewClaims()
			Expect(claims.File("Pressure", ".json")).To(Equal("pressure.json"))
			Expect(claims.File("Main Valve.v2", ".json")).
				To(Equal("main valve.v2.json"))
		})

		It("Should fold the letters that lowercase leaves apart", func() {
			claims := imex.NewClaims()
			Expect(claims.File("MASSE", ".json")).To(Equal("masse.json"))
			Expect(claims.File("ma\u00dfe", ".json")).To(Equal("masse (1).json"))
		})

		It("Should replace the characters no disk holds", func() {
			claims := imex.NewClaims()
			Expect(claims.File("Tank A/B", ".json")).To(Equal("tank a_b.json"))
			Expect(claims.File("CON", ".json")).To(Equal("_con.json"))
		})

		It("Should suffix a name already claimed", func() {
			claims := imex.NewClaims()
			Expect(claims.File("New panel", ".json")).To(Equal("new panel.json"))
			Expect(claims.File("New Panel", ".json")).To(Equal("new panel (1).json"))
			Expect(claims.File("NEW PANEL", ".json")).To(Equal("new panel (2).json"))
		})

		It("Should suffix a reserved name", func() {
			claims := imex.NewClaims("Manifest.json")
			Expect(claims.File("manifest", ".json")).To(Equal("manifest (1).json"))
		})

		It("Should skip a suffix another member holds", func() {
			claims := imex.NewClaims()
			Expect(claims.File("New panel (1)", ".json")).
				To(Equal("new panel (1).json"))
			Expect(claims.File("New panel", ".json")).To(Equal("new panel.json"))
			Expect(claims.File("New panel", ".json")).To(Equal("new panel (2).json"))
		})

		It("Should refuse an extension that leaves no room for a name", func() {
			Expect(imex.NewClaims().File("a", "."+strings.Repeat("x", 255))).Error().
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Folder", func() {
		It("Should fold the name and replace the characters no disk holds", func() {
			Expect(imex.NewClaims().Folder("Tank A/B")).To(Equal("tank a_b"))
		})

		It("Should suffix names that differ only by case", func() {
			claims := imex.NewClaims()
			Expect(claims.Folder("Valves")).To(Equal("valves"))
			Expect(claims.Folder("VALVES")).To(Equal("valves (1)"))
		})
	})

	Describe("Directory", func() {
		It("Should keep the case of the name", func() {
			Expect(imex.NewClaims().Directory("Main Valves")).
				To(Equal("Main Valves"))
		})

		It("Should replace the characters no disk holds", func() {
			Expect(imex.NewClaims().Directory("Tank A/B")).To(Equal("Tank A_B"))
		})

		It("Should suffix names that differ only by case", func() {
			claims := imex.NewClaims()
			Expect(claims.Directory("Valves")).To(Equal("Valves"))
			Expect(claims.Directory("valves")).To(Equal("valves (1)"))
		})

		It("Should share its names with the files", func() {
			claims := imex.NewClaims()
			Expect(claims.File("Valves", "")).To(Equal("valves"))
			Expect(claims.Directory("Valves")).To(Equal("Valves (1)"))
		})
	})
})
