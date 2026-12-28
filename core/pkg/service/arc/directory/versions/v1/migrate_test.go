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
	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/arc/directory/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/arc/directory/versions/v1"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	It("Should lift each directory with its name and parent and no project", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.Directory]{DB: db}))
		root := v0.Directory{Key: uuid.New(), Name: "Arcs"}
		child := v0.Directory{Key: uuid.New(), Name: "valves", Parent: &root.Key}
		Expect(gorp.NewCreate[v0.Key, *v0.Directory]().
			Entries(&[]*v0.Directory{&root, &child}).
			Exec(ctx, db)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Directory",
			Migrations: []gorp.Migration{v1.Migration},
		})).To(Succeed())
		var out []v1.Directory
		Expect(gorp.BindValues(gorp.NewRetrieve[v1.Key, *v1.Directory](), &out).
			Exec(ctx, db)).To(Succeed())
		Expect(out).To(ConsistOf(
			v1.Directory{Key: root.Key, Name: "Arcs"},
			v1.Directory{Key: child.Key, Name: "valves", Parent: &root.Key},
		))
	})
})
