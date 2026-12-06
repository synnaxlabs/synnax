// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	db            *gorp.DB
	channelSvc    *svcchannel.Service
	creator       calctestutil.Creator
	apiChannelSvc *channel.Service
	framerSvc     *svcframer.Service
)

func TestFramer(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Transport HTTP Framer Suite", SuiteConfig())
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc := MustOpenContext(svctestutil.OpenLayer(ctx, node))
	StartRun(svc.Framer.Run)
	channelSvc, framerSvc = svc.Channel, svc.Framer
	creator = calctestutil.Creator{
		DB:          db,
		Channel:     channelSvc,
		Calculation: svc.Calculation,
	}
	apiChannelSvc = MustSucceed(channel.NewService(channel.ServiceConfig{
		DB:          db,
		RBAC:        svc.RBAC,
		Channel:     svc.Channel,
		Status:      svc.Status,
		Calculation: svc.Calculation,
		Holders:     svc.TaskHolders,
		Impact:      svc.Impact,
		Tree:        svc.Tree,
	}))
})

var _ = ShouldNotLeakGoroutinesPerSpec()

var testSubject = control.Subject{Name: "test_writer"}
