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
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIChannel(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Channel Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	layer      *service.Layer
	db         *gorp.DB
	channelSvc *channel.Service
	groupSvc   *group.Service
	statusSvc  *status.Service
	rbacSvc    *rbac.Service
	userSvc    *user.Service
	apiSvc     *apichannel.Service
	dist       testutil.Node
	// The handlers run their routes as the API layer binds them.
	createChannels freighter.UnaryHandler[
		apichannel.CreateRequest,
		apichannel.CreateResponse,
	]
	deleteChannels freighter.UnaryHandler[
		apichannel.DeleteRequest,
		apichannel.DeleteResponse,
	]
	dispatch freighter.UnaryHandler[
		apichannel.DispatchRequest,
		apichannel.DispatchResponse,
	]
	retrieveChannels freighter.UnaryHandler[
		apichannel.RetrieveRequest,
		apichannel.RetrieveResponse,
	]
	countLimited freighter.UnaryHandler[
		apichannel.CountLimitedRequest,
		apichannel.CountLimitedResponse,
	]
	countWithin freighter.UnaryHandler[
		apichannel.CountWithinRequest,
		apichannel.CountWithinResponse,
	]
	author user.User
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	dist = testutil.NewNode(ctx)
	db = dist.DB
	layer = MustOpenContext(svclayer.Open(ctx, dist))
	StartRun(layer.Channel.Run)
	// The announcement specs read the channel action channel, which Signals.Run writes.
	StartRun(layer.Signals.Run)
	channelSvc, groupSvc, statusSvc, rbacSvc = layer.Channel, layer.Group, layer.Status,
		layer.RBAC
	userSvc = layer.User
	apiSvc = MustSucceed(apichannel.NewService(apichannel.ServiceConfig{
		DB:          db,
		RBAC:        rbacSvc,
		Channel:     channelSvc,
		Calculation: layer.Calculation,
		Holders:     layer.TaskHolders,
		TaskPoints:  layer.TaskPoints,
		Impact:      layer.Impact,
		Tree:        layer.Tree,
	}))
	binder := MustSucceed(
		bind.NewService(bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           layer.TaskHolders,
			DB:                db,
			RBAC:              rbacSvc,
			Held:              apiauth.HeldTables(),
			Mirrors:           channel.MirrorTables(),
		}),
	)
	createChannels = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	deleteChannels = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.WritePrepared(
		binder,
		apiSvc.PrepareDispatch,
		apiSvc.DispatchPrepared,
	)
	retrieveChannels = bind.Read(binder, apiSvc.Retrieve)
	countLimited = bind.Read(binder, apiSvc.CountLimited)
	countWithin = bind.Read(binder, apiSvc.CountWithin)
	author = MustSucceed(
		rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{Name: "test"}),
	)
})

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

// deniedOn matches an error that denies the subject the action on the object.
func deniedOn(
	subject resource.ID,
	action access.Action,
	object resource.ID,
) types.GomegaMatcher {
	return SatisfyAll(
		MatchError(access.ErrDenied),
		MatchError(access.Denied(subject, action, object).Error()),
	)
}

// createSchematic creates a schematic that shows the channel, in its own project.
func createSchematic(ctx SpecContext, ch channel.Key) schematic.Schematic {
	GinkgoHelper()
	proj := project.Project{Name: uuid.New().String()}
	var value schematic.ReadoutNodeConfig
	value.SetDefaults()
	value.Channel = ch
	sch := schematic.Schematic{
		Name: uuid.New().String(),
		Nodes: []schematic.Node{{
			Key:    "value",
			Config: schematic.NodeConfig{Variant: value},
		}},
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := layer.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
			return err
		}
		sch.Project = &proj.Key
		return layer.Schematic.NewWriter(tx).Create(ctx, &sch)
	})).To(Succeed())
	return sch
}
