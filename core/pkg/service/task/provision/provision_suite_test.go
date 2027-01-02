// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package provision_test

import (
	"slices"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	"github.com/synnaxlabs/synnax/pkg/service/modbus"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/task/provision"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	db         *gorp.DB
	groups     *group.Service
	projects   *project.Service
	channels   *channel.Service
	racks      *rack.Service
	scales     *scale.Service
	labjackSvc *labjack.Service
	modbusSvc  *modbus.Service
	niSvc      *ni.Service
	tasks      *task.Service
	configs    config.Registry
	statuses   *status.Service
	svc        *provision.Service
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
	groups = channeltestutil.OpenGroups(ctx, db)
	projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
	channels = channeltestutil.OpenService(ctx, node, statuses, groups)
	scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
	labjackSvc = MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
		DB: db, Status: statuses, Scale: scales,
	}))
	modbusSvc = MustOpen(modbus.OpenService(ctx, modbus.ServiceConfig{
		DB: db, Status: statuses, Scale: scales,
	}))
	niSvc = MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
		DB: db, Status: statuses, Scale: scales,
	}))
	configs = MustSucceed(config.NewRegistry(slices.Concat(
		labjackSvc.Stores(), modbusSvc.Stores(), niSvc.Stores(),
	)...))
	tasks = MustOpen(task.OpenService(ctx, task.ServiceConfig{
		DB:      db,
		Rack:    racks,
		RackOf:  rack.Of,
		Status:  statuses,
		Channel: channels,
		ImEx:    imex.NewService(),
		Configs: configs,
	}))
	svc = MustSucceed(provision.NewService(provision.ServiceConfig{
		Task: tasks, Channel: channels, Scale: scales, Configs: configs,
		Status: statuses,
	}))
})

func TestProvision(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Task Provision Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
