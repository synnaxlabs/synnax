// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift_test

import (
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Connection test", func() {
	var (
		server     *fake.Server
		scanTask   task.Task
		configured driver.Task
	)
	BeforeEach(func(ctx SpecContext) {
		server = MustOpen(fake.Open(fake.Config{APIKey: fakeKey}))
		r := rack.Rack{
			Name:         "Sift",
			Integrations: []rack.Integration{environment.Integration},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		scanTask = task.Task{
			Key:    uuid.New(),
			Rack:   new(r.Key),
			Name:   uuid.New().String(),
			Type:   sift.ScanTaskType,
			Config: toJSON(map[string]any{"rate": 20}),
		}
		Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&scanTask).Exec(ctx, db)).
			To(Succeed())
		configured = MustSucceed(
			openFactory(factoryConfig()).ConfigureTask(ctx, scanTask, driver.NoCommand),
		)
		DeferCleanup(func(ctx SpecContext) {
			Expect(configured.Stop(ctx)).To(Succeed())
		})
		StartRun(configured.Run)
	})
	// newEnvironment returns an environment at hostPort that is not stored.
	newEnvironment := func(hostPort string, apiKey *secret.Key) environment.Environment {
		GinkgoHelper()
		host, port := MustSucceed2(net.SplitHostPort(hostPort))
		var e environment.Environment
		e.SetDefaults()
		e.Rack = *scanTask.Rack
		e.Address = xnet.Address{
			Host: host, Port: new(uint16(MustSucceed(strconv.ParseUint(port, 10, 16)))),
		}
		e.Transport = environment.Transport{Variant: environment.PlaintextTransport{}}
		e.APIKey = apiKey
		return e
	}
	// testWith tests e with a grant for the secrets with keys.
	testWith := func(
		ctx SpecContext,
		e environment.Environment,
		keys ...secret.Key,
	) task.Status {
		GinkgoHelper()
		var g grant.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			g, err = secretSvc.Grant(ctx, tx, grant.Grant{
				Subject: scanTask.Rack.ResourceID(),
				Secrets: keys,
				Command: task.Command{
					Task: scanTask.Key,
					Type: "test_connection",
					Args: toJSON(map[string]any{"environment": e}),
				},
			})
			return err
		})).To(Succeed())
		return execCommand(
			ctx, configured, scanTask, "test_connection", map[string]any{"grant": g},
		)
	}
	expectFailure := func(stat task.Status, message, description string) {
		GinkgoHelper()
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Message).To(Equal(message))
		Expect(stat.Description).To(ContainSubstring(description))
	}

	It("Should pass for an environment that is not stored", func(ctx SpecContext) {
		key := createAPIKey(ctx, fakeKey)
		stat := testWith(ctx, newEnvironment(server.Address(), &key), key)
		Expect(stat.Variant).To(Equal(status.VariantSuccess), "%s", stat)
	})

	It("Should fail for an API key that Sift rejects", func(ctx SpecContext) {
		key := createAPIKey(ctx, "wrong-key")
		stat := testWith(ctx, newEnvironment(server.Address(), &key), key)
		expectFailure(stat, "Authentication failed", "Sift rejected the API key")
	})

	It("Should fail for an address that does not answer", func(ctx SpecContext) {
		key := createAPIKey(ctx, fakeKey)
		// A freed port can go to the fake server of a parallel process.
		stat := testWith(ctx, newEnvironment("127.0.0.1:1", &key), key)
		expectFailure(stat, "Failed to reach Sift", "127.0.0.1:1")
	})

	It("Should name the certificate that a server is not trusted for", func(
		ctx SpecContext,
	) {
		untrusted := httptest.NewUnstartedServer(http.NotFoundHandler())
		untrusted.Config.ErrorLog = log.New(io.Discard, "", 0)
		// A gRPC client offers only HTTP/2, and the handshake checks that first.
		untrusted.EnableHTTP2 = true
		untrusted.StartTLS()
		DeferCleanup(untrusted.Close)
		key := createAPIKey(ctx, fakeKey)
		e := newEnvironment(untrusted.Listener.Addr().String(), &key)
		e.Transport = environment.Transport{Variant: environment.TLSTransport{
			TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			},
		}}
		stat := testWith(ctx, e, key)
		expectFailure(stat, "Certificate not trusted", "Set the CA certificate")
	})

	It("Should refuse an API key that the grant does not hold", func(ctx SpecContext) {
		key, other := createAPIKey(ctx, fakeKey), createAPIKey(ctx, fakeKey)
		stat := testWith(ctx, newEnvironment(server.Address(), &key), other)
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Description).To(ContainSubstring("grant does not hold secret"))
	})

	It("Should refuse an environment with no API key", func(ctx SpecContext) {
		stat := execCommand(
			ctx, configured, scanTask, "test_connection",
			map[string]any{"environment": newEnvironment(server.Address(), nil)},
		)
		expectFailure(stat, "Invalid environment settings", "api_key: required")
	})

	It("Should refuse a client certificate that the grant does not hold", func(
		ctx SpecContext,
	) {
		certPEM, keyPEM := certtestutil.NewPair()
		client := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: uuid.New().String()},
			Pem:  certPEM,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return certSvc.NewWriter(tx).Create(ctx, &client, []byte(keyPEM))
		})).To(Succeed())
		key := createAPIKey(ctx, fakeKey)
		e := newEnvironment(server.Address(), &key)
		e.Transport = environment.Transport{Variant: environment.TLSTransport{
			TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{
					Variant: tls.SystemRootsServerTrust{},
				},
				ClientCertificate: new(client.Base().Key),
			},
		}}
		stat := testWith(ctx, e, key)
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Description).
			To(ContainSubstring("grant does not hold client certificate"))
	})
})
