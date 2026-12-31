// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v2 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions/v3"
	access "github.com/synnaxlabs/synnax/pkg/service/access/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	It("Should keep each field of a stored policy and leave its handle empty", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v2.Key, *v2.Policy]{DB: db}))
		old := v2.Policy{
			Key:      uuid.New(),
			Name:     "Test Lead",
			Internal: true,
			Role:     uuid.New(),
			Objects:  []resource.ID{{Type: resource.TypeChannel, Key: "1"}},
			Actions:  []access.Action{access.ActionRetrieve},
		}
		Expect(gorp.NewCreate[v2.Key, *v2.Policy]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v3.Key, *v3.Policy]{
			DB: db, Migrations: []gorp.Migration{v3.Migration},
		}))
		var got v3.Policy
		Expect(gorp.BindValue(gorp.NewRetrieve[v3.Key, *v3.Policy]().
			Where(gorp.MatchKeys[v3.Key, *v3.Policy](old.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		Expect(got).To(Equal(v3.Policy{
			Key:      old.Key,
			Name:     "Test Lead",
			Internal: true,
			Role:     old.Role,
			Objects:  old.Objects,
			Actions:  old.Actions,
		}))
	})
})
