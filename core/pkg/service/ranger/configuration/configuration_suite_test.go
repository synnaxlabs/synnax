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
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/configuration"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

func TestConfiguration(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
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
	gitSvc     *git.Service
	secretSvc  *secret.Service
	certSvc    *certificate.Service
	remoteSvc  *remote.Service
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
	gitSvc = MustOpen(git.OpenService(ctx, git.ServiceConfig{DB: db}))
	secretSvc = secrettestutil.OpenService(ctx, db)
	statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	certSvc = MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      db,
		Secret:  secretSvc,
		Status:  statuses,
		Rack:    secrettestutil.CoreRack,
		HostKey: 1,
	}))
	remoteSvc = MustOpen(remote.OpenService(ctx, remote.ServiceConfig{
		DB:          db,
		Git:         gitSvc,
		Status:      statuses,
		Secret:      secretSvc,
		Certificate: certSvc,
		Rack:        secrettestutil.CoreRack,
	}))
	svc = open()
})

// open opens the service under test, which waits long enough for a slow computer. cfgs
// override its config.
func open(cfgs ...configuration.ServiceConfig) *configuration.Service {
	GinkgoHelper()
	return MustSucceed(configuration.NewService(append([]configuration.ServiceConfig{{
		DB:       db,
		Ranger:   rangerSvc,
		Project:  projectSvc,
		Commit:   commitSvc,
		Git:      gitSvc,
		Remote:   remoteSvc,
		MaxFetch: time.Minute,
		Clock:    clock,
	}}, cfgs...)...))
}
