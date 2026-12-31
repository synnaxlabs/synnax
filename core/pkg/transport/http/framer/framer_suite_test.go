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
	"bytes"
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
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
	openServices(ctx, testutil.NewNode(ctx))
})

// openServices opens the service layer on node and points the specs at it.
func openServices(ctx context.Context, node testutil.Node) {
	GinkgoHelper()
	db = node.DB
	svc := MustOpenContext(layer.Open(ctx, node))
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
		Calculation: svc.Calculation,
		Holders:     svc.TaskHolders,
		TaskPoints:  svc.TaskPoints,
		Impact:      svc.Impact,
		Tree:        svc.Tree,
	}))
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var testSubject = control.Subject{Name: "test_writer"}

// testWriter is what a client writer tells about its subject.
var testWriter = control.WriterSubject{Name: "test_writer"}

// encode writes value with e and returns the body.
func encode(ctx context.Context, e http.Encoder, value any) ([]byte, error) {
	var buf bytes.Buffer
	if err := e.EncodeStream(ctx, &buf, value); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
