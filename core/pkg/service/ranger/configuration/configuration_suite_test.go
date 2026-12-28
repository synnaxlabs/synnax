// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package configuration_test

import (
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/configuration"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

func TestConfiguration(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Ranger Configuration Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// Each spec opens its own services, because an attach covers every project of the Core.
var (
	db         *gorp.DB
	clock      *timetestutil.Clock
	rangerSvc  *ranger.Service
	projectSvc *project.Service
	commitSvc  *commit.Service
	svc        *configuration.Service
)

var _ = BeforeEach(func(ctx SpecContext) {
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	clock = timetestutil.NewClock(time.Unix(1_700_000_000, 0))
	groups := channeltestutil.OpenGroups(ctx, db)
	rangerSvc = MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
		DB:    db,
		Group: groups,
	}))
	projectSvc = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
	commitSvc = MustOpen(commit.OpenService(ctx, commit.ServiceConfig{
		DB:    db,
		Clock: clock,
	}))
	svc = MustSucceed(configuration.NewService(configuration.ServiceConfig{
		Ranger:  rangerSvc,
		Project: projectSvc,
		Commit:  commitSvc,
		Clock:   clock,
	}))
})
