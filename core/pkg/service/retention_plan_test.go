// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("The delete plan of a channel with a retention rule", func() {
	It("Should hold the rule once and no record of what the rule covered", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		l := MustOpenContext(layer.Open(ctx, n))
		ch := channel.Channel{Name: "kept", Virtual: true, DataType: telem.Float64T}
		channeltestutil.Create(ctx, n.DB, l.Channel, &ch)
		id := channel.ResourceID(ch.Key())
		rule := retention.Rule{Target: &id, Keep: new(48 * telem.Hour)}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Retention.NewWriter(tx).Create(ctx, &rule)
		})).To(Succeed())
		p := MustSucceed(
			l.Impact.Plan(ctx, n.DB, []resource.ID{id}, impact.PlanOptions{}),
		)
		Expect(p.Entries).To(ConsistOf(impact.Entry{
			Record: retention.ResourceID(rule.Key),
			Effect: impact.EffectCascade,
		}))
	})
})
