// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package video_test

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
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestVideo(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Video Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db         *gorp.DB
	channelSvc *channel.Service
	groupSvc   *group.Service
	proj       project.Project
	projectSvc *project.Service
	rangerSvc  *ranger.Service
	svc        *video.Service
	imexSvc    *imex.Service
	// ch is a channel for the video views to show.
	ch channel.Key
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	groupSvc = channeltestutil.OpenGroups(ctx, db)
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	channelSvc = channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
	ch = MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
	imexSvc = imex.NewService()
	projectSvc = MustOpen(project.OpenService(ctx, project.ServiceConfig{
		DB: db,
	}))
	rangerSvc = MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
		DB:    db,
		Group: groupSvc,
	}))
	svc = MustOpen(video.OpenService(ctx, video.ServiceConfig{
		DB:   db,
		ImEx: imexSvc,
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
	key video.Key,
	dispatchKey string,
	acts []video.Action,
) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := svc.NewWriter(tx).
			WithDispatchKey(dispatchKey).
			Apply(ctx, key, acts...)
		return err
	})
}
