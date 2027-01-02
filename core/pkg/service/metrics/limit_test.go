// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metrics_test

import (
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/metrics"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Channel limit", func() {
	It("Should raise a warning status and record nothing when the limit refuses the "+
		"metrics channels, and delete the status once they fit", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			NameRules: channeltestutil.NameRules(),
			DB:        n.DB,
		}))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: n.DB}))
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: n.DB}))
		var refused atomic.Bool
		refused.Store(true)
		channels := MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: n.Channel,
			TS:      n.Storage.TS,
			Framer:  n.Framer,
			DB:      n.DB,
			HostKey: n.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
			Limit: func(types.Uint20) error {
				if refused.Load() {
					return license.ErrTooMany
				}
				return nil
			},
		}))
		calcs := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      n.DB,
			Channel: channels,
		}))
		open := func() *metrics.Service {
			GinkgoHelper()
			return MustSucceed(metrics.OpenService(ctx, metrics.ServiceConfig{
				Status:             statuses,
				Channel:            channels,
				Calculation:        calcs,
				Group:              groups,
				Framer:             framerSvc,
				DB:                 n.DB,
				HostKey:            n.Identity.HostKey,
				Storage:            n.Storage,
				CollectionInterval: 10 * time.Millisecond,
			}))
		}
		key := node.ResourceID(n.Identity.HostKey).String() + ":metrics:limit"
		limitStatus := func() []status.Status[any] {
			GinkgoHelper()
			var found []status.Status[any]
			Expect(statuses.NewRetrieve[any]().
				WherePrefix(key).
				Entries(&found).
				Exec(ctx, n.DB)).To(Succeed())
			return found
		}
		svc := open()
		Expect(limitStatus()).To(ConsistOf(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Metrics not recorded"),
			HaveField("Description", MatchRegexp(
				"(?i)"+license.ErrTooMany.Error()+`\.$`,
			)),
		)))
		stop := StartRun(svc.Run)
		Eventually(svc.Load).Should(HaveField("Memory", BeNumerically(">", 0)))
		stop()
		Expect(svc.Close()).To(Succeed())
		refused.Store(false)
		Expect(open().Close()).To(Succeed())
		Expect(limitStatus()).To(BeEmpty())
	})
})
