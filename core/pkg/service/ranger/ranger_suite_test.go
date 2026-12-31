// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ranger_test

import (
	"context"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func TestRanger(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Ranger Suite", SuiteConfig())
}

var (
	db       *gorp.DB
	svc      *ranger.Service
	w        ranger.Writer
	tx       gorp.Tx
	labelSvc *label.Service
	colorSvc *color.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	g := channeltestutil.OpenGroups(ctx, db)
	labelSvc = MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	colorSvc = MustOpen(color.OpenService(ctx, color.ServiceConfig{
		DB: db, Group: g,
	}))
	MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
	svc = MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
		DB: db, Group: g,
	}))
})

// stand3AtHash is the configuration of a Core with one unit, a project that no longer
// exists.
var stand3AtHash = ranger.Configuration{
	Time: 1_700_000_000_000_000_000,
	Commits: []ranger.UnitCommit{{
		Project: new(uuid.New()),
		Hash:    "3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e",
		Path:    "projects/stand_3",
	}},
}

func openTx() {
	tx = DeferClose(db.OpenTx())
	w = svc.NewWriter(tx)
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// dispatch runs Writer.Apply in a transaction of its own.
func dispatch(
	ctx context.Context,
	key ranger.Key,
	dispatchKey string,
	acts []ranger.Action,
) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).WithDispatchKey(dispatchKey).Apply(ctx, key, acts...)
	})
}
