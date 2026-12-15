// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	"github.com/synnaxlabs/synnax/pkg/api"
	grpccertificate "github.com/synnaxlabs/synnax/pkg/transport/grpc/certificate"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	transport api.Transport
	conn      *fgrpc.ClientConn
)

func TestCertificate(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Transport gRPC Certificate Suite", SuiteConfig())
}

var _ = BeforeSuite(func() {
	ShouldNotLeakGoroutines()
	conn = Connect(grpccertificate.New(&transport, api.NewErrorCodec()).BindTo)
})

var _ = ShouldNotLeakGoroutinesPerSpec()
