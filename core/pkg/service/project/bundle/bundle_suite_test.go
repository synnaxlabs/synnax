// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bundle_test

import (
	"slices"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	servicetext "github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestBundle(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Project Bundle Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db             *gorp.DB
	channelSvc     *channel.Service
	retentionSvc   *retention.Service
	calculationSvc *calculation.Service
	resourceSvc    *resource.Service
	svc            *bundle.Service
	groupSvc       *group.Service
	colorSvc       *color.Service
	panelSvc       *panel.Service
	logSvc         *log.Service
	imexSvc        *imex.Service
	taskSvc        *task.Service
	arcSvc         *arc.Service
	rackSvc        *rack.Service
	statusSvc      *status.Service
	testRack       rack.Rack
	projectSvc     *project.Service
	tx             gorp.Tx
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	groupSvc = channeltestutil.OpenGroups(ctx, db)
	imexSvc = imex.NewService()
	colorSvc = MustOpen(color.OpenService(ctx, color.ServiceConfig{
		DB:    db,
		Group: groupSvc,
	}))
	MustOpen(servicetext.OpenService(ctx, servicetext.ServiceConfig{DB: db}))
	panelSvc = MustOpen(panel.OpenService(ctx, panel.ServiceConfig{
		DB: db,
	}))
	logSvc = MustOpen(log.OpenService(ctx, log.ServiceConfig{
		DB:   db,
		ImEx: imexSvc,
	}))
	labelSvc := MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{
		DB: db,
	}))
	rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:         db,
		Status:     statusSvc,
		HostKey:    node.Identity.HostKey,
		DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
	}))
	pd := MustOpen(pagerduty.OpenService(ctx, pagerduty.ServiceConfig{
		DB:     db,
		Secret: secrettestutil.OpenService(ctx, db),
		Rack:   secrettestutil.CoreRack,
	}))
	arcTable := MustOpen(arc.OpenTable(ctx, arc.TableConfig{DB: db, Status: statusSvc}))
	arcTaskSvc := MustOpen(arctask.OpenService(ctx, arctask.ServiceConfig{DB: db}))
	taskSvc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
		DB:     db,
		Rack:   rackSvc,
		Status: statusSvc,
		ImEx:   imexSvc,
		Configs: MustSucceed(config.NewRegistry(
			slices.Concat(pd.Stores(), arcTaskSvc.Stores())...,
		)),
		ImExExcluded: []string{arctask.Type},
	}))
	testRack = rack.Rack{Name: "Project Test Rack"}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return rackSvc.NewWriter(tx).Create(ctx, &testRack)
	})).To(Succeed())
	channelSvc = channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
	Expect(imexSvc.RegisterImportExporter(channelSvc)).To(Succeed())
	lineplotSvc := MustOpen(lineplot.OpenService(ctx, lineplot.ServiceConfig{
		DB:      db,
		ImEx:    imex.NewService(),
		Color:   colorSvc,
		Channel: channelSvc,
		Ranger: MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
			DB:    db,
			Group: groupSvc,
		})),
	}))
	calculationSvc = MustOpen(
		calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      db,
			Channel: channelSvc,
		}),
	)
	Expect(imexSvc.RegisterImportExporter(calculationSvc)).To(Succeed())
	arcSvc = MustOpen(arc.OpenService(ctx, arc.ServiceConfig{
		DB:          db,
		Table:       arcTable,
		Channel:     channelSvc,
		Group:       groupSvc,
		Task:        taskSvc,
		MatchTasks:  arcTaskSvc.MatchArcs,
		Status:      statusSvc,
		Calculation: calculationSvc,
		ImEx:        imexSvc,
	}))
	StartRun(arcSvc.Run)
	retentionSvc = MustOpen(
		retention.OpenService(ctx, retention.ServiceConfig{DB: db}),
	)
	Expect(imexSvc.RegisterImportExporter(retentionSvc)).To(Succeed())
	projectSvc = MustOpen(project.OpenService(ctx, project.ServiceConfig{
		DB: db,
	}))
	icdSvc := MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
		DB:   db,
		ImEx: imexSvc,
		Enumeration: MustOpen(
			enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}),
		),
		Scale: MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
	}))
	resourceSvc = MustSucceed(resource.NewService(resource.ServiceConfig{
		Providers: map[resource.Type]resource.Provider{
			resource.TypeArc:           arcSvc.Resources(),
			resource.TypeArcFolder:     arcSvc.FolderResources(),
			resource.TypeCalculation:   calculationSvc.Resources(),
			resource.TypeChannel:       channelSvc.Resources(),
			resource.TypeRetentionRule: retentionSvc.Resources(),
			resource.TypeColor:         colorSvc.Resources(),
			resource.TypeGroup:         groupSvc.Resources(),
			resource.TypeICD:           icdSvc.Resources(),
			resource.TypeLabel:         labelSvc.Resources(),
			resource.TypeLineplot:      lineplotSvc.Resources(),
			resource.TypeLog:           logSvc.Resources(),
			resource.TypePanel:         panelSvc.Resources(),
			resource.TypeProject:       projectSvc.Resources(),
			resource.TypeRack:          rackSvc.Resources(),
			resource.TypeStatus:        statusSvc.Resources(),
			resource.TypeTask:          taskSvc.Resources(),
		},
	}))
	svc = MustSucceed(bundle.NewService(bundle.Config{
		Retention:   retentionSvc,
		Resource:    resourceSvc,
		Project:     projectSvc,
		Group:       groupSvc,
		Panel:       panelSvc,
		ImEx:        imexSvc,
		Channel:     channelSvc,
		Calculation: calculationSvc,
		Arc:         arcSvc,
		Task:        taskSvc,
		Rack:        rackSvc,
		Status:      statusSvc,
		DB:          db,
	}))
})

// textOf returns the text of the text-mode Arc b, failing the spec otherwise.
func textOf(b arc.Base) text.Text {
	GinkgoHelper()
	src, ok := b.Source.Variant.(arc.TextSource)
	Expect(ok).To(BeTrue(), "expected a text source, got %T", b.Source.Variant)
	return src.Text
}

// readAll lets the exporting subject retrieve every record.
func readAll(resource.ID) bool { return true }
