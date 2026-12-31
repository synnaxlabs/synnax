// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot_test

import (
	"context"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func TestLinePlot(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Line Plot Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db         *gorp.DB
	channelSvc *channel.Service
	colorSvc   *color.Service
	textSvc    *text.Service
	rangerSvc  *ranger.Service
	groupSvc   *group.Service
	proj       project.Project
	projectSvc *project.Service
	svc        *lineplot.Service
	imexSvc    *imex.Service
	// ch1 through ch99 are channels that the specs plot.
	ch1, ch2, ch3, ch4, ch5, ch6, ch7, ch9, ch10, ch20, ch42, ch43, ch99 channel.Key
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	groupSvc = channeltestutil.OpenGroups(ctx, db)
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	// The hook reads svc as it runs, as the Core's layer does, because the line plot
	// service opens after the channel service.
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
		DataTypeChanged: func(
			ctx context.Context,
			tx gorp.Tx,
			key channel.Key,
			_ telem.DataType,
		) error {
			if svc == nil {
				return nil
			}
			return svc.NewWriter(tx).SyncKinds(ctx, key)
		},
	}))
	StartRun(channelSvc.Run)
	chs := []*channel.Key{
		&ch1,
		&ch2,
		&ch3,
		&ch4,
		&ch5,
		&ch6,
		&ch7,
		&ch9,
		&ch10,
		&ch20,
		&ch42,
		&ch43,
		&ch99,
	}
	keys := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, len(chs)))
	for i, ch := range chs {
		*ch = keys[i]
	}
	colorSvc = MustOpen(color.OpenService(ctx, color.ServiceConfig{
		DB:    db,
		Group: groupSvc,
	}))
	textSvc = MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
	imexSvc = imex.NewService()
	projectSvc = MustOpen(project.OpenService(ctx, project.ServiceConfig{
		DB: db,
	}))
	rangerSvc = MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
		DB:    db,
		Group: groupSvc,
	}))
	svc = MustOpen(lineplot.OpenService(ctx, lineplot.ServiceConfig{
		DB:      db,
		ImEx:    imexSvc,
		Color:   colorSvc,
		Ranger:  rangerSvc,
		Channel: channelSvc,
	}))
})

// Each spec gets a project of its own, because a name is unique in its project.
var _ = BeforeEach(func(ctx SpecContext) {
	proj = project.Project{Name: uuid.New().String()}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return projectSvc.NewWriter(tx).Create(ctx, &proj)
	})).To(Succeed())
}, OncePerOrdered)

// dispatch runs Writer.Apply in a transaction of its own.
func dispatch(
	ctx context.Context,
	key lineplot.Key,
	dispatchKey string,
	acts []lineplot.Action,
) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := svc.NewWriter(tx).
			WithDispatchKey(dispatchKey).
			Apply(ctx, key, acts...)
		return err
	})
}
