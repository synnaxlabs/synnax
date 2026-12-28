// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ranger_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *ranger.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: env.Node.DB}))
		svc = MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
			DB:      env.Node.DB,
			Group:   env.Group,
			Signals: env.Provider,
		}))
		env.Run()
	})

	It("Should announce a range without its configuration", func(ctx SpecContext) {
		r := ranger.Range{Name: "Hot fire", TimeRange: telem.NewRangeSeconds(1, 5)}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		sets := env.OpenStreamer(ctx, "sy_range_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).AttachConfiguration(ctx, r.Key, stand3AtHash)
		})).To(Succeed())
		Expect(svctestutil.ReceiveJSON[map[string]any](sets)).To(SatisfyAll(
			HaveKeyWithValue("key", r.Key.String()),
			HaveKeyWithValue("name", "Hot fire"),
			Not(HaveKey("configuration")),
		))
	})
})
