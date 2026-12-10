// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package control_test

import (
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apicontrol "github.com/synnaxlabs/synnax/pkg/api/control"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/control"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIControl(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Control Suite", SuiteConfig())
}

var (
	db         *gorp.DB
	channelSvc *channel.Service
	framerSvc  *framer.Service
	rbacSvc    *rbac.Service
	userSvc    *user.Service
	apiSvc     *apicontrol.Service
	// retrieve runs the Retrieve route as the API layer binds it.
	retrieve freighter.UnaryHandler[
		apicontrol.RetrieveRequest,
		apicontrol.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	dist := testutil.NewNode(ctx)
	db = dist.DB
	userSvc = MustOpen(user.OpenService(ctx, user.ServiceConfig{
		DB: dist.DB,
	}))
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: dist.DB,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: dist.DB,
	}))
	rbacSvc = MustOpen(rbactestutil.Open(ctx, rbactestutil.Config{
		DB:     dist.DB,
		User:   userSvc,
		Status: statusSvc,
	})).RBAC
	groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        dist.DB,
		NameRules: channeltestutil.NameRules(),
	}))
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: dist.Channel,
		TS:      dist.Storage.TS,
		Framer:  dist.Framer,
		DB:      dist.DB,
		HostKey: dist.Identity.HostKey,
		Status:  statusSvc,
		Group:   groups,
	}))
	calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      dist.DB,
		Channel: channelSvc,
		Framer:  dist.Framer,
		Status:  statusSvc,
	}))
	channelGraph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          dist.DB,
		Calculation: calcSvc,
		Channel:     channelSvc,
		Status:      statusSvc,
		Group:       groups,
	}))
	framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           dist.DB,
		Framer:       dist.Framer,
		Channel:      channelSvc,
		Calculation:  calcSvc,
		ChannelGraph: channelGraph,
	}))
	sigs := MustSucceed(signals.New(signals.Config{
		DB:      dist.DB,
		Channel: channelSvc,
		Framer:  dist.Framer,
	}))
	controlSvc := MustOpen(control.OpenService(ctx, control.ServiceConfig{
		Control: dist.Control,
		Signals: sigs,
	}))
	apiSvc = MustSucceed(apicontrol.NewService(apicontrol.ServiceConfig{
		Control: controlSvc,
	}))
	binder := MustSucceed(
		bind.NewService(bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           taskconfig.NewHolders(),
			DB:                dist.DB,
			RBAC:              rbacSvc,
			Held:              apiauth.HeldTables(),
		}),
	)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
})

var _ = ShouldNotLeakGoroutinesPerSpec()

// authedCtx returns a Freighter context carrying u as the authenticated subject.
func authedCtx(ctx SpecContext, u user.User) freighter.Context {
	fctx := freighter.Context{Context: ctx, Params: freighter.Params{}}
	fctx.Set("Subject", u.ResourceID())
	return fctx
}

// newUser creates a user that can do nothing.
func newUser(ctx SpecContext) user.User {
	GinkgoHelper()
	return MustSucceed(
		rbactestutil.CreateUser(
			ctx,
			db,
			rbacSvc,
			userSvc,
			user.User{Name: "user-" + uuid.New().String()},
		),
	)
}

// grantOn grants the actions on the objects to the subject.
func grantOn(
	ctx SpecContext,
	subject resource.ID,
	actions []access.Action,
	objects ...resource.ID,
) {
	GinkgoHelper()
	key := MustSucceed(user.KeyFromResourceID(subject))
	MustSucceed(rbactestutil.Grant(ctx, db, rbacSvc, userSvc, key, actions, objects...))
}
