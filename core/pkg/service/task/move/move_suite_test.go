// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package move_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	db         *gorp.DB
	channels   *channel.Service
	racks      *rack.Service
	labjackSvc *labjack.Service
	niSvc      *ni.Service
	tasks      *task.Service
	statuses   *status.Service
	configs    config.Registry
	resources  *resource.Service
	svc        *move.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	statuses = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
	racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:         db,
		HostKey:    1,
		Status:     statuses,
		DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
	}))
	channels = channeltestutil.OpenService(
		ctx, node, statuses, channeltestutil.OpenGroups(ctx, db),
	)
	scales := MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
	labjackSvc = MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
		DB: db, Status: statuses, Scale: scales,
	}))
	niSvc = MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
		DB: db, Status: statuses, Scale: scales,
	}))
	configs = MustSucceed(config.NewRegistry(
		append(labjackSvc.Stores(), niSvc.Stores()...)...,
	))
	tasks = MustOpen(task.OpenService(ctx, task.ServiceConfig{
		DB:      db,
		Rack:    racks,
		RackOf:  rack.Of,
		Status:  statuses,
		Channel: channels,
		ImEx:    imex.NewService(),
		Configs: configs,
	}))
	resources = MustSucceed(resource.NewService(resource.ServiceConfig{
		Providers: map[resource.Type]resource.Provider{
			resource.TypeChannel:       channels.Resources(),
			resource.TypeTask:          tasks.Resources(),
			resource.TypeLabjackDevice: labjackSvc.Devices.Resources(),
			resource.TypeNIDevice:      niSvc.Devices.Resources(),
		},
	}))
	svc = MustSucceed(move.NewService(move.ServiceConfig{
		DB:      db,
		Task:    tasks,
		Configs: configs,
		Names:   resources.Names,
		Named:   resources.Named,
		Status:  statuses,
	}))
})

func TestMove(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Task Move Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
