// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention_test

import (
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

func TestRetention(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Retention Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db       *gorp.DB
	clock    *timetestutil.Clock
	svc      *retention.Service
	groups   *group.Service
	channels *channel.Service
	labels   *label.Service
	projects *project.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	clock = timetestutil.NewClock(time.Unix(1_000_000, 0))
	projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
	groups = channeltestutil.OpenGroups(ctx, db)
	channels = channeltestutil.OpenService(
		ctx,
		node,
		MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db})),
		groups,
	)
	labels = MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
	svc = MustOpen(
		retention.OpenService(ctx, retention.ServiceConfig{DB: db, Clock: clock}),
	)
})
