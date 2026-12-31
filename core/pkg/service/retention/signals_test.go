// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", func() {
	It("Should publish the sets, deletes, and actions of a rule", func(
		ctx SpecContext,
	) {
		env := svctestutil.OpenSignals(ctx)
		MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: env.Node.DB}))
		rules := MustOpen(retention.OpenService(ctx, retention.ServiceConfig{
			DB:      env.Node.DB,
			Signals: env.Provider,
		}))
		env.Run()
		sets := env.OpenStreamer(ctx, "sy_retention_rule_set")
		deletes := env.OpenStreamer(ctx, "sy_retention_rule_delete")
		acts := env.OpenStreamer(ctx, "sy_retention_rule_action_set")
		r := retention.Rule{Keep: new(48 * telem.Hour)}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return rules.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		Expect(svctestutil.ReceiveSetKey(sets)).To(Equal(r.Key))
		Expect(
			svctestutil.ReceiveJSON[actions.Scoped[retention.Key, retention.Action]](
				acts,
			),
		).To(SatisfyAll(
			HaveField("Key", r.Key),
			HaveField("Actions", HaveExactElements(SatisfyAll(
				HaveField("Type", "create"),
				HaveField("Create.Rule.Key", r.Key),
				HaveField("Create.Rule.Keep", r.Keep),
			))),
		))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return rules.NewWriter(tx).
				WithDispatchKey("dk").
				Apply(ctx, r.Key, set("keep", 24*telem.Hour))
		})).To(Succeed())
		Expect(
			svctestutil.ReceiveJSON[actions.Scoped[retention.Key, retention.Action]](
				acts,
			),
		).To(SatisfyAll(
			HaveField("Key", r.Key),
			HaveField("DispatchKey", "dk"),
			HaveField("Actions", HaveExactElements(
				HaveField("Set.Path", Equal([]string{"keep"})),
			)),
		))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return rules.NewWriter(tx).Delete(ctx, r.Key)
		})).To(Succeed())
		Expect(svctestutil.ReceiveDeletedKeys(deletes)).To(Equal([]uuid.UUID{r.Key}))
	})

	It("Should fail to open when it cannot publish", func(ctx SpecContext) {
		env := svctestutil.OpenSignals(ctx)
		MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: env.Node.DB}))
		env.Run()
		Expect(retention.OpenService(ctx, retention.ServiceConfig{
			DB:      env.Node.DB,
			Signals: env.Provider,
		})).Error().To(MatchError(ContainSubstring("after Run")))
	})
})
