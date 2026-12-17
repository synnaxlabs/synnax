// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = ShouldNotLeakGoroutinesPerSpec()

func TestServer(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Server Suite", SuiteConfig())
}

// start opens a Server for cfg and runs it until the spec ends. The returned stop ends
// the run and closes the Server.
func start(cfg server.Config) (s *server.Server, stop func(ctx context.Context)) {
	GinkgoHelper()
	s = MustOpenContext(server.Open(cfg))
	stopRun := StartRun(s.Run)
	return s, func(ctx context.Context) {
		stopRun()
		Expect(s.Close(ctx)).To(Succeed())
	}
}

// run is start for a spec that does not stop the Server itself.
func run(cfg server.Config) *server.Server {
	GinkgoHelper()
	s, _ := start(cfg)
	return s
}
