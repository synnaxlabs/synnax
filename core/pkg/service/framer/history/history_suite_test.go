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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/history"
	framertestutil "github.com/synnaxlabs/synnax/pkg/service/framer/testutil"
	svcsignals "github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

func TestHistory(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Framer History Suite", SuiteConfig())
}

const flushInterval = 100 * telem.Millisecond

var (
	db         *gorp.DB
	channelSvc *channel.Service
	framerSvc  *framer.Service
	// clock only advances when a spec flushes, so every change before it merges.
	clock = timetestutil.NewClock(time.Now())
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svcs := framertestutil.OpenServices(ctx, node)
	channelSvc = svcs.Channel
	framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           node.DB,
		Framer:       node.Framer,
		Channel:      channelSvc,
		Calculation:  svcs.Calculation,
		ChannelGraph: svcs.ChannelGraph,
	}))
	sigs := MustSucceed(svcsignals.New(svcsignals.Config{
		DB:      node.DB,
		Channel: channelSvc,
		Framer:  node.Framer,
	}))
	MustOpen(history.Publish(ctx, history.Config{
		Framer:        node.Framer,
		Signals:       sigs,
		FlushInterval: flushInterval,
		Clock:         clock,
	}))
	StartRun(sigs.Run)
})

var _ = ShouldNotLeakGoroutinesPerSpec()

var testSubject = control.Subject{Name: "test_writer"}
