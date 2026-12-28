// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package control_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/control"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	framertestutil "github.com/synnaxlabs/synnax/pkg/service/framer/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestControl(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Control Suite", SuiteConfig())
}

var (
	dist       testutil.Node
	channelSvc *channel.Service
	framerSvc  *framer.Service
	controlSvc *control.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	dist = testutil.NewNode(ctx)
	svcs := framertestutil.OpenServices(ctx, dist)
	channelSvc = svcs.Channel
	framerSvc = svcs.OpenFramer(ctx, dist)
	sigs := MustSucceed(signals.New(signals.Config{
		DB:      dist.DB,
		Channel: channelSvc,
		Framer:  dist.Framer,
	}))
	controlSvc = MustOpen(control.OpenService(ctx, control.ServiceConfig{
		Control: dist.Control,
		Signals: sigs,
	}))
	StartRun(sigs.Run)
})

var _ = ShouldNotLeakGoroutinesPerSpec()
