// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package legacy_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestLegacy(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Project Legacy Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db         *gorp.DB
	groupSvc   *group.Service
	panelSvc   *panel.Service
	logSvc     *log.Service
	imexSvc    *imex.Service
	projectSvc *project.Service
	tx         gorp.Tx
)

var (
	_ = BeforeSuite(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		groupSvc = channeltestutil.OpenGroups(ctx, db)
		MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
		panelSvc = MustOpen(panel.OpenService(ctx, panel.ServiceConfig{
			DB: db,
		}))
		imexSvc = imex.NewService()
		logSvc = MustOpen(log.OpenService(ctx, log.ServiceConfig{
			DB:   db,
			ImEx: imexSvc,
		}))
		projectSvc = MustOpen(project.OpenService(ctx, project.ServiceConfig{
			DB: db,
		}))
	})
	_ = BeforeEach(func() { tx = DeferClose(db.OpenTx()) })
)
