// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apicalculation "github.com/synnaxlabs/synnax/pkg/api/calculation"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// calculationAPI returns the calculation API and a binder configured as the API layer
// configures them.
func calculationAPI() (*apicalculation.Service, *bind.Service) {
	GinkgoHelper()
	svc := MustSucceed(apicalculation.NewService(apicalculation.ServiceConfig{
		Calculation: layer.Calculation,
		Status:      statusSvc,
		RBAC:        rbacSvc,
	}))
	binder := MustSucceed(bind.NewService(bind.ServiceConfig{
		DB:                db,
		RBAC:              rbacSvc,
		Held:              apiauth.HeldTables(),
		Mirrors:           channel.MirrorTables(),
		Compound:          apicalculation.CompoundTables(),
		Holders:           layer.TaskHolders,
		IdempotencySecret: []byte("secret"),
	}))
	return svc, binder
}

// dispatchCalculation applies req through the dispatch of the calculation API, bound as
// the API layer binds it, as the subject of ctx.
func dispatchCalculation(
	ctx context.Context,
	req apicalculation.DispatchRequest,
) (apicalculation.DispatchResponse, error) {
	GinkgoHelper()
	svc, binder := calculationAPI()
	return bind.WriteRetrievable(binder, svc.Dispatch)(ctx, req)
}

// createCalculations creates req through the calculation API, bound as the API layer
// binds it, as the subject of ctx.
func createCalculations(
	ctx context.Context,
	req apicalculation.CreateRequest,
) (apicalculation.CreateResponse, error) {
	GinkgoHelper()
	svc, binder := calculationAPI()
	return bind.WriteRetrievable(binder, svc.Create)(ctx, req)
}

// retrieveCalculations retrieves req through the calculation API, bound as the API
// layer binds it, as the subject of ctx.
func retrieveCalculations(
	ctx context.Context,
	req apicalculation.RetrieveRequest,
) (apicalculation.RetrieveResponse, error) {
	GinkgoHelper()
	svc, binder := calculationAPI()
	return bind.Read(binder, svc.Retrieve)(ctx, req)
}

// calculationOf returns the stored calculation that writes output.
func calculationOf(ctx context.Context, output channel.Key) calculation.Calculation {
	GinkgoHelper()
	var c calculation.Calculation
	Expect(layer.Calculation.NewRetrieve().
		Where(calculation.MatchOutputs(output)).
		Entry(&c).
		Exec(ctx, db)).To(Succeed())
	return c
}

var _ = Describe("Dispatch access check", func() {
	It("Should not name a line plot that the subject cannot retrieve when a new data "+
		"type changes the x axis of the plot", func(ctx SpecContext) {
		u := MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			rbacSvc,
			userSvc,
			user.User{Name: "retype-" + uuid.New().String()},
		))
		x := createChannel(ctx, telem.Float32T)
		proj := project.Project{Name: "retype"}
		plot := lineplot.LinePlot{
			Name:     "hidden",
			Channels: lineplot.Channels{X1: new(x.Key())},
		}
		plot.Axes.X1.Kind = lineplot.XAxisKind{Variant: lineplot.ValueXAxisKind{}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			plot.Project = &proj.Key
			plot = defaults.Fill(plot)
			return layer.LinePlot.NewWriter(tx).Create(ctx, &plot)
		})).To(Succeed())
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{access.ActionRetrieve, access.ActionUpdate},
			channel.ResourceID(x.Key()),
		)
		Expect(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
			Key: x.Key(),
			Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
				Path:  []string{"data_type"},
				Value: telem.TimestampT,
			})},
		})).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			Not(MatchError(ContainSubstring(plot.Key.String()))),
		))
	})

	It("Should not name a task that the subject cannot retrieve when a new data type "+
		"changes the config hash of the task", func(ctx SpecContext) {
		u := MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			rbacSvc,
			userSvc,
			user.User{Name: "rehash-" + uuid.New().String()},
		))
		ch := createChannel(ctx, telem.Float32T)
		t := task.Task{
			Name: "hidden " + uuid.New().String(),
			Rack: new(layer.Rack.EmbeddedKey),
			Type: "labjack_read",
			Config: msgpack.EncodedJSON{"channels": []map[string]any{
				{"key": "a", "type": "analog", "port": "AIN0", "channel": ch.Key()},
			}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{access.ActionRetrieve, access.ActionUpdate},
			channel.ResourceID(ch.Key()),
		)
		Expect(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
			Key: ch.Key(),
			Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
				Path:  []string{"data_type"},
				Value: telem.Float64T,
			})},
		})).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			Not(MatchError(ContainSubstring(t.Key.String()))),
		))
	})

	It("Should refuse a dispatch that reads an unreadable channel through a stored "+
		"calculation", func(ctx SpecContext) {
		u := MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			rbacSvc,
			userSvc,
			user.User{Name: "dispatch-" + uuid.New().String()},
		))
		public := createChannel(ctx, telem.Float32T)
		secret := createChannel(ctx, telem.Float32T)
		creator := calctestutil.Creator{
			DB:          db,
			Channel:     channelSvc,
			Calculation: layer.Calculation,
		}
		stored := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     UniqueChannelName(),
			DataType:   telem.Float32T,
			Expression: fmt.Sprintf("return %s * 2", secret.Handle),
		}))
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     UniqueChannelName(),
			DataType:   telem.Float32T,
			Expression: fmt.Sprintf("return %s * 2", public.Handle),
		}))
		record := MustSucceed(creator.CalculationOf(ctx, calc.Key()))
		grantOn(
			ctx,
			u.ResourceID(),
			access.AllActions,
			resource.ID{Type: resource.TypeCalculation},
		)
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{access.ActionUpdate},
			channel.ResourceID(calc.Key()),
		)
		readable := channel.Keys{public.Key(), stored.Key()}
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{access.ActionRetrieve},
			append(
				framer.ResourceIDs(readable),
				channel.ResourceID(public.Key()),
				channel.ResourceID(stored.Key()),
			)...,
		)
		edit := func(input string) error {
			_, err := dispatchCalculation(
				AuthedCtx(ctx, u),
				apicalculation.DispatchRequest{
					Key: record.Key,
					Actions: []calculation.Action{calculation.NewSetExpressionAction(
						calculation.SetExpressionPayload{
							Expression: fmt.Sprintf("return %s * 3", input),
						},
					)},
				},
			)
			return err
		}
		Expect(edit(public.Handle)).To(Succeed())
		Expect(edit(stored.Handle)).To(MatchError(access.ErrDenied))
		Expect(calculationOf(ctx, calc.Key()).Expression).
			To(Equal(fmt.Sprintf("return %s * 3", public.Handle)))
	})
})
