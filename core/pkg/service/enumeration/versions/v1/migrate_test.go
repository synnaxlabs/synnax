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
	v0 "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions/v1"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Enumeration migration", func() {
	var (
		stored   v0.Enumeration
		expected v1.Enumeration
	)
	BeforeEach(func() {
		entries := []v0.Entry{
			{Key: "closed", Value: 0, Name: "Closed"},
			{Key: "open", Value: 1, Name: "Open", Abnormal: true},
		}
		stored = v0.Enumeration{Key: uuid.New(), Name: "Relief valve", Entries: entries}
		expected = v1.Enumeration{Key: stored.Key, Name: stored.Name, Entries: entries}
	})

	Describe("MigrateEnumeration", func() {
		It("Should keep each field and set no project", func(ctx SpecContext) {
			Expect(v1.MigrateEnumeration(ctx, stored)).To(Equal(expected))
		})
	})

	Describe("Migration", func() {
		It("Should lift a stored enumeration", func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			Expect(gorp.NewCreate[v0.Key, *v0.Enumeration]().
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  "Enumeration",
				Migrations: []gorp.Migration{v1.Migration},
			})).To(Succeed())
			var got v1.Enumeration
			Expect(gorp.BindValue(gorp.NewRetrieve[v1.Key, *v1.Enumeration]().
				Where(gorp.MatchKeys[v1.Key, *v1.Enumeration](stored.Key)),
				&got).Exec(ctx, db)).To(Succeed())
			Expect(got).To(Equal(expected))
		})
	})
})
