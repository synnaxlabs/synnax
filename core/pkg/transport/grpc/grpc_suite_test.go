// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package grpc_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	apiLayer *api.Layer
	// rootToken is the session token of the root user.
	rootToken string
)

func TestGRPC(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Transport gRPC Suite", SuiteConfig())
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	rootCreds := auth.Credentials{Username: "root", Password: "root"}
	svc := MustOpenContext(svctestutil.OpenLayer(
		ctx,
		node,
		service.LayerConfig{RootCredentials: rootCreds},
	))
	apiLayer = MustSucceed(api.NewLayer(api.LayerConfig{
		Service:      svc,
		Distribution: node.Layer,
		Errors:       api.NewErrorCodec(),
	}))
	_, rootToken = MustSucceed2(svc.Auth.LogIn(
		ctx,
		auth.Proof{Variant: auth.PasswordProof{Credentials: rootCreds}},
	))
})

var _ = ShouldNotLeakGoroutinesPerSpec()
