// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package backup_test

import (
	"path"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	apibackup "github.com/synnaxlabs/synnax/pkg/api/link/backup"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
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
	logs   *observer.ObservedLogs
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
})

// keep stores a file with the given name and data as a backup of key.
func keep(key link.Key, name, data string) {
	GinkgoHelper()
	folder := MustSucceed(
		stored.Folder(path.Join("linked-backups", key.String())),
	)
	Expect(xfs.WriteFile(folder, name, []byte(data))).To(Succeed())
}

// kept returns the number of backups that this Core keeps of key.
func kept(key link.Key) int {
	GinkgoHelper()
	n := 0
	for _, b := range MustSucceed(svc.LinkBackup.List()) {
		if b.Link == key {
			n++
		}
	}
	return n
}
