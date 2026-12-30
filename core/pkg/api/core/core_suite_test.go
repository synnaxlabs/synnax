// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package core_test

import (
	"context"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	authtestutil "github.com/synnaxlabs/synnax/pkg/api/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apicore "github.com/synnaxlabs/synnax/pkg/api/core"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestCore(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "API Core Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db         *gorp.DB
	coreSvc    *core.Service
	createUser func(context.Context, string, string) user.User
	grant      func(context.Context, user.Key, access.Action, resource.ID)
	// rename handles the route as the API layer binds it.
	rename freighter.UnaryHandler[apicore.RenameRequest, struct{}]
	backup freighter.UnaryHandler[struct{}, apicore.BackupResponse]
	logs   *observer.ObservedLogs
)

// narrowedCtx returns the context of a session of u whose scope allows every action on
// each of types.
func narrowedCtx(
	ctx context.Context,
	u user.User,
	types ...resource.Type,
) context.Context {
	return SessionCtx(ctx, auth.Session{
		Subject: u.ResourceID(),
		Scope: &auth.Scope{
			Name:        "narrowed",
			Permissions: []auth.Permission{{Types: types, Actions: access.AllActions}},
		},
	})
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	services := authtestutil.Open(
		ctx,
		auth.Credentials{Username: "api-core-suite-root", Password: "synnax-password"},
	)
	db = services.DB
	createUser, grant = services.CreateUser, services.Grant
	coreSvc = MustOpen(core.OpenService(ctx, core.ServiceConfig{
		DB:      db,
		Storage: DeferClose(storagetestutil.OpenLayer(ctx)).Layer,
		Key:     uuid.New(),
	}))
	var logCore zapcore.Core
	logCore, logs = observer.New(zapcore.InfoLevel)
	svc := MustSucceed(apicore.NewService(apicore.ServiceConfig{
		Instrumentation: alamos.New("core", alamos.WithLogger(MustSucceed(
			alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(logCore)}),
		))),
		DB:   db,
		Core: coreSvc,
		RBAC: services.RBAC,
	}))
	rename = bind.WriteUnchecked(db, svc.Rename)
	backup = svc.Backup
})
