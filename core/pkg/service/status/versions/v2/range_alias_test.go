// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v2 "github.com/synnaxlabs/synnax/pkg/service/status/versions/v2"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("RangeAliasMigration", func() {
	It("Should delete each status that a range alias owns", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		aliasID := resource.ID{Type: "range-alias", Key: "alias"}
		rangeID := resource.ID{Type: resource.TypeRange, Key: "range"}
		Expect(gorp.WrapWriter[string, *v2.Status[json.RawMessage]](db).Set(
			ctx,
			&v2.Status[json.RawMessage]{Key: "alias-status", Owner: &aliasID},
			&v2.Status[json.RawMessage]{Key: "range-status", Owner: &rangeID},
			&v2.Status[json.RawMessage]{Key: "unowned"},
		)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: alamos.New("test"),
			DB:              db,
			Namespace:       "Status",
			Migrations:      []gorp.Migration{v2.RangeAliasMigration},
		})).To(Succeed())
		var statuses []v2.Status[json.RawMessage]
		Expect(
			gorp.BindValues(gorp.NewRetrieve[string, *v2.Status[json.RawMessage]](), &statuses).
				Exec(ctx, db),
		).To(Succeed())
		Expect(statuses).To(ConsistOf(
			HaveField("Key", "range-status"),
			HaveField("Key", "unowned"),
		))
	})
})
