// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rbac_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var (
	db          *gorp.DB
	groupSvc    *group.Service
	rbacSvc     *rbac.Service
	roles       *rbac.Roles
	userSvc     *user.Service
	passwordSvc *password.Service
	rackSvc     *rack.Service
)

// shipped is the one record that every subject of rbacSvc can retrieve.
var shipped = resource.ID{Type: resource.TypeTextStyle, Key: "shipped"}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	groupSvc = channeltestutil.OpenGroups(ctx, db)
	passwordSvc = MustOpen(password.OpenService(ctx, password.ServiceConfig{
		Cipher:     secrettestutil.NewCipher(),
		DB:         db,
		WeakHashes: new(true),
	}))
	userSvc = MustOpen(user.OpenService(ctx, user.ServiceConfig{
		DB: db,
	}))
	roles = MustOpen(rbac.OpenRoles(ctx, rbac.RolesConfig{DB: db}))
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:         db,
		HostKey:    1,
		Status:     statusSvc,
		DriverRole: roles.Builtin.DriverKey,
	}))
	rbacSvc = MustSucceed(rbac.NewService(ctx, rbac.ServiceConfig{
		DB:      db,
		Roles:   roles,
		User:    userSvc,
		Rack:    rackSvc,
		Shipped: []resource.ID{shipped},
	}))
	MustSucceed2(
		user.ProvisionRoot(
			ctx,
			userSvc,
			passwordSvc,
			auth.Credentials{Username: "suite-root", Password: "synnax-password"},
			roles.Builtin.OwnerKey,
		),
	)
})

// newRolesConfig opens a database apart from the suite's database.
func newRolesConfig() rbac.RolesConfig {
	GinkgoHelper()
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	return rbac.RolesConfig{DB: db}
}

func TestRBAC(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Access RBAC Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
