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
	"net"
	"strconv"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Typed environment scan", func() {
	const apiKey = "sift-api-key"
	var (
		f        driver.Factory
		server   *fake.Server
		rackKey  rack.Key
		scanTask task.Task
	)
	BeforeEach(func(ctx SpecContext) {
		cfg := factoryConfig()
		cfg.Typed = true
		f = MustOpen(sift.OpenFactory(cfg))
		server = MustOpen(fake.Open(fake.Config{APIKey: apiKey}))
		r := rack.Rack{Name: "Sift", Integrations: []string{environment.Integration}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		rackKey = r.Key
		scanTask = task.Task{
			Key:    uuid.New(),
			Rack:   rackKey,
			Name:   "Sift Scanner",
			Type:   sift.ScanTaskType,
			Config: toJSON(map[string]any{"rate": 20}),
		}
		Expect(gorp.NewCreate[task.Key, task.Task]().Entry(&scanTask).Exec(ctx, db)).
			To(Succeed())
	})
	start := func(ctx SpecContext) driver.Task {
		GinkgoHelper()
		dt := MustSucceed(f.ConfigureTask(ctx, scanTask, driver.NoCommand))
		DeferCleanup(func() { Expect(dt.Stop(false)).To(Succeed()) })
		return dt
	}
	// addressOf returns the address that hostPort names.
	addressOf := func(hostPort string) xnet.Address {
		GinkgoHelper()
		host, port := MustSucceed2(net.SplitHostPort(hostPort))
		p := uint16(MustSucceed(strconv.ParseUint(port, 10, 16)))
		return xnet.Address{Host: host, Port: &p}
	}
	create := func(
		ctx SpecContext,
		addr xnet.Address,
		key string,
	) environment.Environment {
		GinkgoHelper()
		var e environment.Environment
		e.SetDefaults()
		e.Rack = rackKey
		e.Name = "Production"
		e.Address = addr
		e.Transport = environment.Transport{Variant: environment.PlaintextTransport{}}
		e.APIKey = createAPIKey(ctx, key)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return siftSvc.Environments.NewWriter(tx).Create(ctx, &e)
		})).To(Succeed())
		return e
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
			g.Expect(stat.Variant).To(Equal(variant))
		}).WithTimeout(10 * time.Second).Should(Succeed())
		return stat
	}

	It("Should mark a reachable environment as connected", func(ctx SpecContext) {
		e := create(ctx, addressOf(server.Address()), apiKey)
		start(ctx)
		stat := eventualStatus(ctx, e, status.VariantSuccess)
		Expect(stat.Message).To(Equal("Connected to Sift"))
		Expect(stat.Name).To(Equal("Production"))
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
		ln := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
		addr := ln.Addr().String()
		Expect(ln.Close()).To(Succeed())
		e := create(ctx, addressOf(addr), apiKey)
		start(ctx)
		stat := eventualStatus(ctx, e, status.VariantWarning)
		Expect(stat.Description).To(ContainSubstring("Failed to reach Sift"))
	})

	It("Should answer no commands", func(ctx SpecContext) {
		stat := execCommand(ctx, start(ctx), scanTask, "list_assets", map[string]any{})
		Expect(stat.Variant).To(Equal(status.VariantError))
	})
})
