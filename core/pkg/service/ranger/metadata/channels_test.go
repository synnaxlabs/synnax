// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metadata_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ChannelMigration", func() {
	It("Should rename the channels of a v0.62 Core so they keep their keys", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: n.DB}))
		channels := channeltestutil.OpenService(
			ctx, n, statusSvc, channeltestutil.OpenGroups(ctx, n.DB),
		)
		renames := map[string]string{
			"sy_range_kv_set":        "sy_range_metadata_set",
			"sy_range_kv_delete":     "sy_range_metadata_delete",
			"sy_range_kv_action_set": metadata.ActionChannelName,
		}
		old := []channel.Channel{
			{Name: "sy_range_kv_set", DataType: telem.JSONT},
			{Name: "sy_range_kv_delete", DataType: telem.StringT},
			{Name: "sy_range_kv_action_set", DataType: telem.JSONT},
		}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			for i := range old {
				old[i].Virtual = true
				old[i].Leaseholder = node.KeyFree
				if err := channels.NewWriter(tx).Declare(ctx, &old[i]); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         n.DB,
			Namespace:  "Composition",
			Migrations: []gorp.Migration{metadata.ChannelMigration(channels)},
		})).To(Succeed())
		sigs := MustSucceed(signals.New(signals.Config{
			DB:      n.DB,
			Channel: channels,
			Framer:  n.Framer,
		}))
		svc := MustOpen(metadata.OpenService(ctx, metadata.ServiceConfig{
			DB:      n.DB,
			Signals: sigs,
		}))
		Expect(sigs.PublishActions(ctx, signals.ActionConfig[string, metadata.Action]{
			Name:     metadata.ActionChannelName,
			Actions:  svc.Actions(),
			Resource: metadata.RangeOf,
		})).To(Succeed())
		for _, o := range old {
			var res []channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchNames(o.Name, renames[o.Name])).
				Entries(&res).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(res).To(HaveLen(1))
			Expect(res[0].Name).To(Equal(renames[o.Name]))
			Expect(res[0].Key()).To(Equal(o.Key()))
			Expect(channels.IsBuiltin(o.Key())).To(BeTrue())
		}
	})
})
