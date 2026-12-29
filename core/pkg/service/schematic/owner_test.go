// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Pages of another project", func() {
	var (
		tx    gorp.Tx
		other project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(db.OpenTx())
		other = project.Project{Name: uuid.New().String()}
		Expect(projectSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
	})
	create := func(
		ctx SpecContext,
		p project.Key,
		nodes ...schematic.Node,
	) schematic.Schematic {
		GinkgoHelper()
		s := schematic.Schematic{
			Name:    uuid.New().String(),
			Project: &p,
			Nodes:   nodes,
		}
		Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		return s
	}
	// link returns an off-page reference to the page with key.
	link := func(key string) schematic.Node {
		return schematic.Node{
			Key: uuid.New().String(),
			Config: defaults.Fill(schematic.NodeConfig{
				Variant: schematic.OffPageReferenceNodeConfig{
					Page: schematic.Page{
						Type: schematic.PageTypeSchematic,
						Key:  key,
					},
				},
			}),
		}
	}
	add := func(n schematic.Node) schematic.Action {
		return schematic.NewSetNodeAction(schematic.SetNodePayload{Node: n})
	}
	// foreignPage matches the error of a link to s, which is in other.
	foreignPage := func(s schematic.Schematic) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"cannot reference schematic "+s.Key.String()+" of project "+
					other.Key.String()+" through nodes.config.page",
			)),
		)
	}

	It("Should refuse a schematic that links to a page of another project", func(
		ctx SpecContext,
	) {
		page := create(ctx, other.Key)
		Expect(svc.NewWriter(tx).Create(ctx, &schematic.Schematic{
			Name:    "Overview",
			Project: &proj.Key,
			Nodes:   []schematic.Node{link(page.Key.String())},
		})).To(foreignPage(page))
	})

	It("Should refuse an edit that links to a page of another project", func(
		ctx SpecContext,
	) {
		s := create(ctx, proj.Key, link(create(ctx, proj.Key).Key.String()))
		page := create(ctx, other.Key)
		Expect(svc.NewWriter(tx).Apply(ctx, s.Key, add(link(page.Key.String())))).
			Error().To(foreignPage(page))
	})

	It("Should keep the pages of a schematic that moves into another project", func(
		ctx SpecContext,
	) {
		page := create(ctx, proj.Key).Key.String()
		s := create(ctx, proj.Key, link(page))
		w := svc.NewWriter(tx)
		MustSucceed(w.Apply(
			ctx,
			s.Key,
			schematic.NewSetAction(schematic.SetPayload{
				Path:  []string{"project"},
				Value: other.Key,
			}),
		))
		MustSucceed(w.Apply(ctx, s.Key, add(link(page))))
	})

	DescribeTable("Should accept a link to",
		func(ctx SpecContext, key string) { create(ctx, proj.Key, link(key)) },
		Entry("no page", ""),
		Entry("a page that is gone", uuid.New().String()),
		Entry("text that is no key", "overview"),
	)
})
