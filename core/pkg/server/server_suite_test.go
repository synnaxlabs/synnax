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
	"net"
	"strconv"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xfs "github.com/synnaxlabs/x/io/fs"
	xnet "github.com/synnaxlabs/x/net"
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
	s = MustOpenContext(server.Open(GinkgoT().Context(), cfg))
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

// localhost is a listen address on a port that the operating system chooses.
var localhost = xnet.Address{Host: "localhost", Port: new(uint16(0))}

// loopbackAddress is the address of a TLS Core in these specs. On macOS, another
// process can bind a loopback address on the port of a Core that binds every interface,
// or [::1] on the port of a Core that binds localhost, and take its connections. No
// process can bind 127.0.0.1 on the port of a Core that binds it.
var loopbackAddress = xnet.Address{Host: "127.0.0.1", Port: new(uint16(0))}

// port returns the port of a resolved address.
func port(a xnet.Address) string { return strconv.FormatUint(uint64(*a.Port), 10) }

// onLoopback returns the IPv4 loopback address on the port of a.
func onLoopback(a xnet.Address) string { return net.JoinHostPort("127.0.0.1", port(a)) }

// secureProvider writes the certificates of a Core to fs, and returns a provider of
// TLS configs that loads them.
func secureProvider(fs xfs.FS) security.Provider {
	GinkgoHelper()
	testutil.GenerateCerts(fs)
	return MustSucceed(security.NewProvider(security.ProviderConfig{
		FS:       fs,
		Insecure: new(false),
	}))
}

// newCA returns a factory of certificates signed by the CA in fs, with small keys.
func newCA(fs xfs.FS) *cert.Factory {
	GinkgoHelper()
	return MustSucceed(cert.NewFactory(cert.FactoryConfig{
		FS:      fs,
		KeySize: testutil.SmallKeySize,
	}))
}
