// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimex "github.com/synnaxlabs/synnax/pkg/api/imex"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Export of a calculation", Ordered, func() {
	var (
		db             *gorp.DB
		layer          *service.Layer
		exportOne      freighter.UnaryHandler[apiimex.ExportRequest, apiimex.ExportResponse]
		source, output channel.Channel
		calc           calculation.Calculation
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		n := testutil.NewNode(ctx)
		db = n.DB
		layer = MustOpenContext(svclayer.Open(ctx, n))
		svc := MustSucceed(apiimex.NewService(apiimex.ServiceConfig{
			ImEx:     layer.ImEx,
			Channel:  layer.Channel,
			Resource: layer.Resource,
			Status:   layer.Status,
		}))
		binder := MustSucceed(bind.NewService(bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           layer.TaskHolders,
			DB:                db,
			RBAC:              layer.RBAC,
			Held:              apiauth.HeldTables(),
			Mirrors:           channel.MirrorTables(),
		}))
		exportOne = bind.Read(binder, svc.Export)
		source = channel.Channel{
			Name: "helium_supply", DataType: telem.Float32T, Virtual: true,
		}
		calc = calculation.Calculation{Expression: "return helium_supply * 2"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &source); err != nil {
				return err
			}
			created, err := layer.Calculation.NewWriter(tx).CreateOutput(
				ctx, &calc, channel.Channel{Name: "helium_double"},
			)
			if err != nil {
				return err
			}
			output = created[0]
			return nil
		})).To(Succeed())
	})
	req := func() apiimex.ExportRequest {
		return apiimex.ExportRequest(calculation.ResourceID(calc.Key))
	}

	It("Should export it to a subject that can read its channels", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, layer)
		GrantRetrieve(ctx, db, layer, u,
			calculation.ResourceID(calc.Key), source.ResourceID(), output.ResourceID(),
		)
		env := MustSucceed(exportOne(subjectCtx(ctx, u), req()))
		Expect(env.Name).To(Equal("helium_double"))
		Expect(env.Type).To(Equal(string(resource.TypeCalculation)))
	})

	It("Should refuse a subject that cannot read a channel of the expression", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, layer)
		GrantRetrieve(ctx, db, layer, u,
			calculation.ResourceID(calc.Key), output.ResourceID(),
		)
		Expect(exportOne(subjectCtx(ctx, u), req())).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			Not(MatchError(ContainSubstring("helium_supply"))),
			Not(MatchError(ContainSubstring(source.ResourceID().String()))),
		))
	})
})
