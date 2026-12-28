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
	"context"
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
	secretSvc  *secret.Service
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
	secretSvc, remoteSvc = openRemote(ctx)
	svc = MustSucceed(configuration.NewService(configuration.ServiceConfig{
		Ranger:  rangerSvc,
		Project: projectSvc,
		Commit:  commitSvc,
		Remote:  remoteSvc,
		Clock:   clock,
	}))
})

// openRemote opens the service of the Git remote, and the secrets that a remote names.
func openRemote(ctx context.Context) (*secret.Service, *remote.Service) {
	GinkgoHelper()
	statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	secrets := secrettestutil.OpenService(ctx, db)
	return secrets, MustOpen(remote.OpenService(ctx, remote.ServiceConfig{
		DB:     db,
		Git:    MustOpen(git.OpenService(ctx, git.ServiceConfig{DB: db})),
		Status: statuses,
		Secret: secrets,
		Certificate: MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
			DB:      db,
			Secret:  secrets,
			Status:  statuses,
			Rack:    secrettestutil.CoreRack,
			HostKey: 1,
		})),
		Rack: secrettestutil.CoreRack,
	}))
}
