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
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/configuration"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

func TestConfiguration(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Ranger Configuration Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// Each spec opens its own layer, because an attach covers every project of the Core.
var (
	db    *gorp.DB
	clock *timetestutil.Clock
	l     *service.Layer
	svc   *configuration.Service
)

var _ = BeforeEach(func(ctx SpecContext) {
	node := disttestutil.NewNode(ctx)
	db = node.DB
	clock = timetestutil.NewClock(time.Unix(1_700_000_000, 0))
	l = MustOpenContext(layer.Open(ctx, node))
	svc = open()
})

// open opens the service under test, which waits long enough for a slow computer. cfgs
// override its config.
func open(cfgs ...configuration.ServiceConfig) *configuration.Service {
	GinkgoHelper()
	return MustSucceed(configuration.NewService(append([]configuration.ServiceConfig{{
		DB:         db,
		Ranger:     l.Ranger,
		Project:    l.Project,
		Commit:     l.Commit,
		Git:        l.Git,
		Remote:     l.GitRemote,
		Unit:       l.GitUnit,
		Task:       l.Task,
		Status:     l.Status,
		MaxPrepare: time.Minute,
		MaxFetch:   time.Minute,
		Clock:      clock,
	}}, cfgs...)...))
}
