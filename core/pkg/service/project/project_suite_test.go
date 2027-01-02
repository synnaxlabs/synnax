// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package project_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestProject(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Project Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db           *gorp.DB
	svc          *project.Service
	groupSvc     *group.Service
	schematicSvc *schematic.Service
	lineplotSvc  *lineplot.Service
	logSvc       *log.Service
	tableSvc     *table.Service
	panelSvc     *panel.Service
	rangerSvc    *ranger.Service
	tx           gorp.Tx
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpen(project.OpenService(ctx, project.ServiceConfig{
		DB: db,
	}))
	groupSvc = channeltestutil.OpenGroups(ctx, db)
	MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
	enumSvc := MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	channelSvc := channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
	schematicSvc = MustOpen(schematic.OpenService(ctx, schematic.ServiceConfig{
		DB:          db,
		Group:       groupSvc,
		ImEx:        imex.NewService(),
		Enumeration: enumSvc,
		Channel:     channelSvc,
	}))
	rangerSvc = MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
		DB:    db,
		Group: groupSvc,
	}))
	lineplotSvc = MustOpen(lineplot.OpenService(ctx, lineplot.ServiceConfig{
		DB:      db,
		ImEx:    imex.NewService(),
		Channel: channelSvc,
		Color: MustOpen(color.OpenService(ctx, color.ServiceConfig{
			DB:    db,
			Group: groupSvc,
		})),
		Ranger: rangerSvc,
	}))
	logSvc = MustOpen(log.OpenService(ctx, log.ServiceConfig{
		DB:   db,
		ImEx: imex.NewService(),
	}))
	tableSvc = MustOpen(table.OpenService(ctx, table.ServiceConfig{
		DB:      db,
		ImEx:    imex.NewService(),
		Channel: channelSvc,
	}))
	panelSvc = MustOpen(panel.OpenService(ctx, panel.ServiceConfig{
		DB: db,
	}))
})
