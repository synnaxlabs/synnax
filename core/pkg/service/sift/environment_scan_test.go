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
	xtls "crypto/tls"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Environment scan", func() {
	var (
		f        driver.Factory
		server   *fake.Server
		rackKey  rack.Key
		scanTask task.Task
	)
	BeforeEach(func(ctx SpecContext) {
		cfg := factoryConfig()
		f = openFactory(cfg)
		server = MustOpen(fake.Open(fake.Config{APIKey: fakeKey}))
		r := rack.Rack{
			Name:         "Sift",
			Integrations: []rack.Integration{environment.Integration},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		rackKey = r.Key
		scanTask = task.Task{
			Key:    uuid.New(),
			Rack:   new(rackKey),
			Name:   uuid.New().String(),
			Type:   sift.ScanTaskType,
			Config: toJSON(map[string]any{"rate": 20}),
		}
		Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&scanTask).Exec(ctx, db)).
			To(Succeed())
	})
	start := func(ctx SpecContext) driver.Task {
		GinkgoHelper()
		dt := MustSucceed(f.ConfigureTask(ctx, scanTask, driver.NoCommand))
		DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
		StartRun(dt.Run)
		return dt
	}
	// addressOf returns the address that hostPort names.
	addressOf := func(hostPort string) xnet.Address {
		GinkgoHelper()
		host, port := MustSucceed2(net.SplitHostPort(hostPort))
		p := uint16(MustSucceed(strconv.ParseUint(port, 10, 16)))
		return xnet.Address{Host: host, Port: &p}
	}
	newEnvironment := func(
		ctx SpecContext,
		addr xnet.Address,
		key string,
	) environment.Environment {
		GinkgoHelper()
		var e environment.Environment
		e.SetDefaults()
		e.Rack = rackKey
		e.Name = "Production " + uuid.New().String()
		e.Address = addr
		e.Transport = environment.Transport{Variant: environment.PlaintextTransport{}}
		e.APIKey = new(createAPIKey(ctx, key))
		return e
	}
	store := func(ctx SpecContext, e environment.Environment) environment.Environment {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return siftSvc.Environments.NewWriter(tx).Create(ctx, &e)
		})).To(Succeed())
		return e
	}
	create := func(
		ctx SpecContext,
		addr xnet.Address,
		key string,
	) environment.Environment {
		GinkgoHelper()
		return store(ctx, newEnvironment(ctx, addr, key))
	}
	// closedAddress returns a local address that nothing listens on. A freed ephemeral
	// port can go to the fake server of a parallel process, so it uses port 1.
	closedAddress := func() xnet.Address {
		GinkgoHelper()
		return addressOf("127.0.0.1:1")
	}
	eventualStatus := func(
		ctx SpecContext,
		e environment.Environment,
		variant status.Variant,
	) environment.Status {
		GinkgoHelper()
		var stat environment.Status
		Eventually(func(g Gomega) {
			g.Expect(statusSvc.NewRetrieve[environment.StatusDetails]().
				Where(status.MatchOwners[environment.StatusDetails](e.ResourceID())).
				Entry(&stat).
				Exec(ctx, db)).To(Succeed())
			g.Expect(stat.Message).ToNot(Equal("Waiting for the Driver"))
			g.Expect(stat.Variant).To(Equal(variant))
		}).WithTimeout(10 * time.Second).Should(Succeed())
		return stat
	}

	It("Should mark a reachable environment as connected", func(ctx SpecContext) {
		e := create(ctx, addressOf(server.Address()), fakeKey)
		start(ctx)
		stat := eventualStatus(ctx, e, status.VariantSuccess)
		Expect(stat.Message).To(Equal("Connected to Sift"))
		Expect(stat.Name).To(Equal(e.Name))
		Expect(stat.Details).To(Equal(environment.StatusDetails{
			Rack:        rackKey,
			Environment: e.Key,
			Connected:   true,
		}))
	})

	It("Should report an API key that Sift rejects", func(ctx SpecContext) {
		e := create(ctx, addressOf(server.Address()), "wrong-key")
		start(ctx)
		stat := eventualStatus(ctx, e, status.VariantWarning)
		Expect(stat.Message).To(Equal("Failed to connect to Sift"))
		Expect(stat.Description).To(ContainSubstring("Authentication failed"))
		Expect(stat.Details.Connected).To(BeFalse())
	})

	It("Should report an environment that does not answer", func(ctx SpecContext) {
		e := create(ctx, closedAddress(), fakeKey)
		start(ctx)
		stat := eventualStatus(ctx, e, status.VariantWarning)
		Expect(stat.Description).To(ContainSubstring("Failed to reach Sift"))
	})

	It("Should dial port 443 when the address has no port", func(ctx SpecContext) {
		e := create(ctx, xnet.Address{Host: "127.0.0.1"}, fakeKey)
		start(ctx)
		stat := eventualStatus(ctx, e, status.VariantWarning)
		Expect(stat.Description).To(ContainSubstring("127.0.0.1:443"))
	})

	It("Should connect over TLS with a stored authority", func(ctx SpecContext) {
		pemText, keyText := certtestutil.NewPair()
		ca := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: uuid.New().String()},
			Pem:  pemText,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return certSvc.NewWriter(tx).Create(ctx, &ca, []byte(keyText))
		})).To(Succeed())
		e := newEnvironment(ctx, addressOf(server.Address()), fakeKey)
		e.Transport = environment.Transport{Variant: environment.TLSTransport{
			TLS: tls.TLS{ServerTrust: tls.ServerTrust{
				Variant: tls.CertificateAuthorityServerTrust{
					Certificate: ca.Base().Key,
				},
			}},
		}}
		e = store(ctx, e)
		start(ctx)
		// The fake serves plain text, so the TLS handshake fails.
		stat := eventualStatus(ctx, e, status.VariantWarning)
		Expect(stat.Message).To(Equal("Failed to connect to Sift"))
		Expect(stat.Description).To(ContainSubstring("Failed to reach Sift"))
	})

	It("Should offer a hybrid post-quantum key exchange over TLS",
		func(ctx SpecContext) {
			tlsServer := httptest.NewUnstartedServer(http.NotFoundHandler())
			tlsServer.Config.ErrorLog = log.New(io.Discard, "", 0)
			tlsServer.TLS = &xtls.Config{NextProtos: []string{"h2"}}
			curves := RecordCurves(tlsServer.TLS)
			tlsServer.StartTLS()
			DeferCleanup(tlsServer.Close)
			e := newEnvironment(
				ctx,
				addressOf(tlsServer.Listener.Addr().String()),
				fakeKey,
			)
			e.Transport = environment.Transport{Variant: environment.TLSTransport{
				TLS: tls.TLS{ServerTrust: tls.ServerTrust{
					Variant: tls.SystemRootsServerTrust{},
				}},
			}}
			e = store(ctx, e)
			start(ctx)
			// The system roots do not hold the test server's certificate.
			eventualStatus(ctx, e, status.VariantWarning)
			Eventually(curves).Should(SatisfyAll(
				Not(BeEmpty()),
				HaveEach(xtls.X25519MLKEM768),
			))
		},
	)

	It("Should leave an environment of another rack unchecked", func(
		ctx SpecContext,
	) {
		r := rack.Rack{
			Name:         "Other",
			Integrations: []rack.Integration{environment.Integration},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		e := newEnvironment(ctx, addressOf(server.Address()), fakeKey)
		e.Rack = r.Key
		other := store(ctx, e)
		own := create(ctx, addressOf(server.Address()), fakeKey)
		start(ctx)
		eventualStatus(ctx, own, status.VariantSuccess)
		var stat environment.Status
		Expect(statusSvc.NewRetrieve[environment.StatusDetails]().
			Where(status.MatchOwners[environment.StatusDetails](other.ResourceID())).
			Entry(&stat).
			Exec(ctx, db)).To(Succeed())
		Expect(stat.Message).To(Equal("Waiting for the Driver"))
	})

	It("Should check an environment again when it changes", func(ctx SpecContext) {
		scanTask.Config = toJSON(map[string]any{"rate": 0.001})
		Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&scanTask).Exec(ctx, db)).
			To(Succeed())
		e := create(ctx, closedAddress(), fakeKey)
		start(ctx)
		eventualStatus(ctx, e, status.VariantWarning)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return siftSvc.Environments.NewWriter(tx).Apply(
				ctx,
				e.Key,
				environment.NewSetAction(environment.SetPayload{
					Path:  []string{"address"},
					Value: addressOf(server.Address()),
				}),
			)
		})).To(Succeed())
		eventualStatus(ctx, e, status.VariantSuccess)
	})

	It("Should fail a command that names no environment", func(ctx SpecContext) {
		stat := execCommand(ctx, start(ctx), scanTask, "list_assets", map[string]any{})
		Expect(stat.Variant).To(Equal(status.VariantError))
	})
})
