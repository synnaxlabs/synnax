// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package history_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distframer "github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	framertestutil "github.com/synnaxlabs/synnax/pkg/service/framer/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func TestHistory(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Framer History Suite", SuiteConfig())
}

const flushInterval = 100 * telem.Millisecond

var (
	distFramer *distframer.Service
	db         *gorp.DB
	channelSvc *channel.Service
	calcSvc    *calculation.Service
	framerSvc  *framer.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	distFramer = node.Framer
	svcs := framertestutil.OpenServices(ctx, node)
	channelSvc = svcs.Channel
	calcSvc = svcs.Calculation
	framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           node.DB,
		Framer:       node.Framer,
		Channel:      channelSvc,
		Calculation:  svcs.Calculation,
		ChannelGraph: svcs.ChannelGraph,
	}))
})

var _ = ShouldNotLeakGoroutinesPerSpec()

var testSubject = control.Subject{Name: "test_writer"}
