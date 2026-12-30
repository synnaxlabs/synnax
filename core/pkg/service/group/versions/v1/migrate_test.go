// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = DescribeNameMigration(
	v1.NameMigration,
	"Folder",
	func(name string) *v1.Group {
		return &v1.Group{Key: uuid.New(), Name: name, Scope: resource.TypeDevice}
	},
	func(g *v1.Group) string { return g.Name },
)

var _ = Describe("NameMigration of a palette", func() {
	It("Should name a blank palette after its key", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		tx := DeferClose(db.OpenTx())
		g := v1.Group{Key: uuid.New(), Name: "  ", Scope: resource.TypeColor}
		Expect(gorp.WrapWriter[v1.Key, *v1.Group](tx).Set(ctx, &g)).To(Succeed())
		Expect(v1.NameMigration.Run(ctx, tx, alamos.Instrumentation{})).To(Succeed())
		reader := gorp.WrapReader[v1.Key, *v1.Group](tx)
		Expect(MustSucceed(reader.Get(ctx, g.Key)).Name).
			To(Equal("Palette " + g.Key.String()[:8]))
	})
})

var _ = Describe("NameMigration of a channel folder", func() {
	It("Should leave the name to the channel table", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		tx := DeferClose(db.OpenTx())
		g := v1.Group{Key: uuid.New(), Name: " Rigs", Scope: resource.TypeChannel}
		Expect(gorp.WrapWriter[v1.Key, *v1.Group](tx).Set(ctx, &g)).To(Succeed())
		Expect(v1.NameMigration.Run(ctx, tx, alamos.Instrumentation{})).To(Succeed())
		reader := gorp.WrapReader[v1.Key, *v1.Group](tx)
		Expect(reader.Get(ctx, g.Key)).To(Equal(&g))
	})
})
