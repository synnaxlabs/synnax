// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package status_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func TestStatus(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Arc Status Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db       *gorp.DB
	groupSvc *group.Service
	labelSvc *label.Service
	statSvc  *status.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	groupSvc = MustOpen(group.OpenService(ctx, group.ServiceConfig{
		NameRules: channeltestutil.NameRules(),
		DB:        db,
	}))
	labelSvc = MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	statSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
})

// setStatus writes st in its own transaction, the way a caller outside an existing
// operation does.
func setStatus(ctx context.Context, st *status.Status[any]) error {
	GinkgoHelper()
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		return statSvc.NewWriter(tx).Set(ctx, st)
	})
}
