// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package backup_test

import (
	"context"
	"path"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	apicore "github.com/synnaxlabs/synnax/pkg/api/core"
	apibackup "github.com/synnaxlabs/synnax/pkg/api/link/backup"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestAPILinkBackup(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Link Backup Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db     *gorp.DB
	svc    *service.Layer
	stored *storage.Layer
	apiSvc *apibackup.Service
	// coreSvc makes the backups of this Core itself.
	coreSvc *apicore.Service
	logs    *observer.ObservedLogs
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db, stored = node.DB, node.Storage
	svc = MustOpenContext(layer.Open(ctx, node))
	var core zapcore.Core
	core, logs = observer.New(zapcore.InfoLevel)
	apiSvc = MustSucceed(apibackup.NewService(apibackup.ServiceConfig{
		Instrumentation: alamos.New("backup", alamos.WithLogger(MustSucceed(
			alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
		))),
		DB:     db,
		Backup: svc.LinkBackup,
		RBAC:   svc.RBAC,
	}))
	coreSvc = MustSucceed(apicore.NewService(apicore.ServiceConfig{
		DB: db, Core: svc.Core, RBAC: svc.RBAC,
	}))
})

// keep stores a file with the given name and data as a backup of key.
func keep(key uuid.UUID, name, data string) {
	GinkgoHelper()
	folder := MustSucceed(
		stored.Folder(path.Join("linked-backups", key.String())),
	)
	Expect(xfs.WriteFile(folder, name, []byte(data))).To(Succeed())
}

// createWithRole creates a user that holds the built-in role with the given name.
func createWithRole(ctx context.Context, name string) user.User {
	GinkgoHelper()
	var r role.Role
	Expect(svc.RBAC.Role.NewRetrieve().
		Where(role.MatchNames(name)).
		Entry(&r).
		Exec(ctx, db)).To(Succeed())
	var u user.User
	Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		u, err = svc.User.NewWriter(tx).Create(ctx, user.User{
			Name: "user-" + uuid.New().String(), Role: r.Key,
		})
		return err
	})).To(Succeed())
	return u
}

// kept returns the number of backups that this Core keeps of key.
func kept(key uuid.UUID) int {
	GinkgoHelper()
	n := 0
	for _, b := range MustSucceed(svc.LinkBackup.List()) {
		if b.Core == key {
			n++
		}
	}
	return n
}
