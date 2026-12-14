// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	"github.com/synnaxlabs/synnax/pkg/api"
	grpcslave "github.com/synnaxlabs/synnax/pkg/transport/grpc/ethercat/slave"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	transport api.Transport
	conn      *fgrpc.ClientConn
)

func TestSlave(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Transport gRPC EtherCAT Slave Suite", SuiteConfig())
}

var _ = BeforeSuite(func() {
	ShouldNotLeakGoroutines()
	conn = Connect(grpcslave.New(&transport, api.NewErrorCodec()).BindTo)
})

var _ = ShouldNotLeakGoroutinesPerSpec()
