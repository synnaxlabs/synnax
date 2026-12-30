// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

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
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestLog(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Log Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db         *gorp.DB
	channelSvc *channel.Service
	groupSvc   *group.Service
	colorSvc   *color.Service
	textSvc    *text.Service
	proj       project.Project
	projectSvc *project.Service
	svc        *log.Service
	imexSvc    *imex.Service
	// ch1 through ch99 are channels that the specs log.
	ch1, ch2, ch3, ch4, ch5, ch10, ch42, ch99 channel.Key
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	groupSvc = channeltestutil.OpenGroups(ctx, db)
	colorSvc = MustOpen(color.OpenService(ctx, color.ServiceConfig{
		DB:    db,
		Group: groupSvc,
	}))
	textSvc = MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	channelSvc = channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
	chs := []*channel.Key{&ch1, &ch2, &ch3, &ch4, &ch5, &ch10, &ch42, &ch99}
	keys := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, len(chs)))
	for i, ch := range chs {
		*ch = keys[i]
	}
	imexSvc = imex.NewService()
	projectSvc = MustOpen(project.OpenService(ctx, project.ServiceConfig{
		DB: db,
	}))
	svc = MustOpen(log.OpenService(ctx, log.ServiceConfig{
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

// fixedColor returns a fixed color reference to the hex color.
func fixedColor(hex string) *color.Ref {
	GinkgoHelper()
	return &color.Ref{Variant: color.FixedRef{Value: MustSucceed(xcolor.Parse(hex))}}
}

// dispatch runs Writer.Apply in a transaction of its own.
func dispatch(
	ctx context.Context,
	key log.Key,
	dispatchKey string,
	acts []log.Action,
) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := svc.NewWriter(tx).
			WithDispatchKey(dispatchKey).
			Apply(ctx, key, acts...)
		return err
	})
}
