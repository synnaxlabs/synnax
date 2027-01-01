// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/testutil"
)

// Groups holds the parts of a service whose entries sit on a rack and can sit in a
// group under that rack.
type Groups[K, A any] struct {
	// Tx is the transaction that the specs write in.
	Tx gorp.Tx
	// Racks creates the rack that the specs move entries to.
	Racks *rack.Service
	// Integrations are the integrations of the rack that the specs move entries to.
	Integrations []rack.Integration
	// Create creates an entry in the group g, or in no group when g is nil, and returns
	// its key and its rack. It returns zero values with an error.
	Create func(ctx context.Context, g *group.Key) (K, rack.Key, error)
	// Apply applies acts to the entry with the given key.
	Apply func(ctx context.Context, key K, acts ...A) error
	// Set returns the action that sets the field at path to value.
	Set func(path string, value any) A
	// Group returns the group of the entry with the given key.
	Group func(ctx context.Context, key K) *group.Key
}

// DescribeGroups adds the specs of the groups that an entry on a rack can sit in. noun
// names one entry in the spec text. groups runs in each spec, after the suite setup.
func DescribeGroups[K, A any](noun string, groups func() Groups[K, A]) {
	ginkgo.GinkgoHelper()
	ginkgo.Describe("Group", func() {
		ginkgo.It(
			"Should keep a "+noun+" only in a group under its rack",
			func(ctx ginkgo.SpecContext) { groups().keepUnderRack(ctx) },
		)
		ginkgo.It(
			"Should take a "+noun+" out of its group when it moves to another rack",
			func(ctx ginkgo.SpecContext) { groups().leaveOnRackMove(ctx) },
		)
	})
}

func (g Groups[K, A]) keepUnderRack(ctx context.Context) {
	ginkgo.GinkgoHelper()
	key, r := testutil.MustSucceed2(g.Create(ctx, nil))
	under := g.createGroup(ctx, "Pumps", new(r.ResourceID()))
	top := g.createGroup(ctx, "Top", nil)
	gomega.Expect(g.Apply(ctx, key, g.Set("group", under))).To(gomega.Succeed())
	gomega.Expect(g.Group(ctx, key)).To(gomega.Equal(&under))
	notUnder := gomega.MatchError(gomega.ContainSubstring("does not sit under rack"))
	gomega.Expect(g.Apply(ctx, key, g.Set("group", top))).To(notUnder)
	gomega.Expect(g.Create(ctx, &top)).Error().To(notUnder)
}

func (g Groups[K, A]) leaveOnRackMove(ctx context.Context) {
	ginkgo.GinkgoHelper()
	key, r := testutil.MustSucceed2(g.Create(ctx, nil))
	other := rack.Rack{Name: "Other", Integrations: g.Integrations}
	gomega.Expect(g.Racks.NewWriter(g.Tx).Create(ctx, &other)).To(gomega.Succeed())
	pumps := g.createGroup(ctx, "Pumps", new(r.ResourceID()))
	valves := g.createGroup(ctx, "Valves", new(other.ResourceID()))
	gomega.Expect(g.Apply(ctx, key, g.Set("group", pumps))).To(gomega.Succeed())
	gomega.Expect(g.Apply(ctx, key, g.Set("rack", other.Key))).To(gomega.Succeed())
	gomega.Expect(g.Group(ctx, key)).To(gomega.BeNil())
	gomega.Expect(g.Apply(ctx, key, g.Set("rack", r))).To(gomega.Succeed())
	gomega.Expect(g.Apply(
		ctx,
		key,
		g.Set("rack", other.Key),
		g.Set("group", valves),
	)).To(gomega.Succeed())
	gomega.Expect(g.Group(ctx, key)).To(gomega.Equal(&valves))
}

func (g Groups[K, A]) createGroup(
	ctx context.Context,
	name string,
	parent *resource.ID,
) group.Key {
	ginkgo.GinkgoHelper()
	gr := group.Group{
		Key:    uuid.New(),
		Name:   name,
		Parent: parent,
		Scope:  resource.TypeDevice,
	}
	gomega.Expect(gorp.NewCreate[group.Key, *group.Group]().
		Entry(&gr).
		Exec(ctx, g.Tx)).To(gomega.Succeed())
	return gr.Key
}
