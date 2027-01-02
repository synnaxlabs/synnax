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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiimex "github.com/synnaxlabs/synnax/pkg/api/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("NewExportedFiles", func() {
	It("Should hold the text of each file and each left-out link", func() {
		const at = "projects/stand/panels/operations.json"
		view, fill := panel.ResourceID(uuid.New()), ranger.ResourceID(uuid.New())
		field := []string{"root", "tabs", "0", "resource"}
		env := imex.Envelope{Version: 1, Type: "panel", Name: "Operations"}
		Expect(env.Encode(map[string]any{})).To(Succeed())
		res := MustSucceed(apiimex.NewExportedFiles([]session.TreeFile{
			{Path: "arc/interlock.arc", Text: new("x := 1\n")},
			{
				Path:     at,
				Envelope: env,
				Unnamed: []session.Unnamed{
					{Record: view, Path: field, Target: fill, Name: "Fill 1"},
					{Record: view, Path: field, Target: fill},
				},
			},
		}))
		Expect(res.Files).To(HaveLen(2))
		Expect(res.Files["arc/interlock.arc"]).To(Equal("x := 1\n"))
		Expect(res.Files[at]).To(SatisfyAll(
			MatchJSON(`{"version": 1, "type": "panel", "name": "Operations"}`),
			HaveSuffix("\n}\n"),
		))
		link := apiimex.UnnamedLink{
			Path:   at,
			Record: view,
			Field:  "root.tabs.0.resource",
			Target: fill,
		}
		named := link
		named.Name = new("Fill 1")
		Expect(res.Unnamed).To(Equal([]apiimex.UnnamedLink{named, link}))
	})
})
