// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestWriter(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Framer Writer Suite", SuiteConfig())
}

var testSubject = control.Subject{Name: "test_writer"}

var (
	mockNode   testutil.Node
	channelSvc *channel.Service
	writerSvc  *writer.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	mockNode = testutil.NewNode(ctx)

	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: mockNode.DB,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: mockNode.DB,
	}))
	groupSvc := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        mockNode.DB,
		NameRules: channeltestutil.NameRules(),
	}))
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: mockNode.Channel,
		TS:      mockNode.Storage.TS,
		Framer:  mockNode.Framer,
		DB:      mockNode.DB,
		HostKey: mockNode.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	}))
	writerSvc = MustSucceed(writer.NewService(writer.ServiceConfig{
		DB:      mockNode.DB,
		Framer:  mockNode.Framer,
		Channel: channelSvc,
	}))
})

var _ = ShouldNotLeakGoroutinesPerSpec()
