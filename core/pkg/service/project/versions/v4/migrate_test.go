// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v3 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v4"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("MigrateProject", func() {
	migrated := func(ctx SpecContext, in v3.Project) v4.Project {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		Expect(gorp.NewCreate[v3.Key, *v3.Project]().Entry(&in).Exec(ctx, db)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Project",
			Migrations: []gorp.Migration{v4.Migration},
		})).To(Succeed())
		var got v4.Project
		Expect(gorp.BindValue(gorp.NewRetrieve[v4.Key, *v4.Project]().
			Where(gorp.MatchKeys[v4.Key, *v4.Project](in.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		return got
	}

	It("Should drop the group and keep the key and name", func(ctx SpecContext) {
		key, folder := uuid.New(), uuid.New()
		Expect(migrated(ctx, v3.Project{Key: key, Name: "Stand", Group: &folder})).
			To(Equal(v4.Project{Key: key, Name: "Stand"}))
	})

	It("Should migrate a project in no group", func(ctx SpecContext) {
		key := uuid.New()
		Expect(migrated(ctx, v3.Project{Key: key, Name: "Rig"})).
			To(Equal(v4.Project{Key: key, Name: "Rig"}))
	})
})
