// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// Services is a database with the services that the records on a rack need.
type Services struct {
	// DB is the database.
	DB *gorp.DB
	// Group stores the folders of the records, with the folder name rules of channels.
	Group *group.Service
	// Status stores the statuses of the records.
	Status *status.Service
	// Rack stores the racks that the records sit on.
	Rack *rack.Service
}

// OpenServices opens an in-memory database with the services of OpenServicesOn on it.
// The database closes when the spec or the container ends, and the rack service runs
// on host 1.
func OpenServices(ctx context.Context) *Services {
	ginkgo.GinkgoHelper()
	db := testutil.DeferClose(gorp.Wrap(memkv.New()))
	testutil.StartRun(db.Run)
	return OpenServicesOn(ctx, db, 1)
}

// OpenServicesOn opens a group, label, status, role, and rack service on db. The rack
// service runs on host.
func OpenServicesOn(ctx context.Context, db *gorp.DB, host node.Key) *Services {
	ginkgo.GinkgoHelper()
	groups := channeltestutil.OpenGroups(ctx, db)
	testutil.MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
	stat := testutil.MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	roles := testutil.MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
	return &Services{
		DB:     db,
		Group:  groups,
		Status: stat,
		Rack: testutil.MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    host,
			Status:     stat,
			DriverRole: testutil.MustSucceed(CreateDriverRole(ctx, db, roles)),
		})),
	}
}

// CreateRacks creates a rack with each of the given keys.
func (r *Services) CreateRacks(ctx context.Context, keys ...rack.Key) {
	ginkgo.GinkgoHelper()
	for _, k := range keys {
		rk := rack.Rack{Key: k, Name: "Rack"}
		gomega.Expect(r.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return r.Rack.NewWriter(tx).Create(ctx, &rk)
		})).To(gomega.Succeed())
	}
}
