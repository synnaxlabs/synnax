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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("DeviceMigration", func() {
	var (
		rackKey rack.Key
		apiKey  uuid.UUID
	)
	BeforeEach(func(ctx SpecContext) {
		r := rack.Rack{Name: "Sift", Integrations: []string{environment.Integration}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		rackKey = r.Key
		apiKey = createAPIKey(ctx, "key")
	})

	create := func(ctx SpecContext, mk string, props map[string]any) device.Device {
		GinkgoHelper()
		dev := device.Device{
			Key:        uuid.New().String(),
			Rack:       rackKey,
			Location:   "Sift",
			Make:       mk,
			Model:      "Sift",
			Name:       "Production",
			Properties: props,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return deviceSvc.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
		return dev
	}

	run := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return siftSvc.DeviceMigration(deviceSvc).
				Run(ctx, tx, alamos.Instrumentation{})
		})).To(Succeed())
	}

	retrieve := func(
		ctx SpecContext,
		dev device.Device,
	) (environment.Environment, error) {
		var e environment.Environment
		err := siftSvc.Environments.NewRetrieve().
			Where(environment.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&e).
			Exec(ctx, db)
		return e, err
	}

	move := func(ctx SpecContext, uri string) environment.Environment {
		GinkgoHelper()
		dev := create(ctx, "sift", map[string]any{"uri": uri, "api_key": apiKey})
		run(ctx)
		return MustSucceed(retrieve(ctx, dev))
	}

	It("Should move a device into an environment over TLS", func(ctx SpecContext) {
		e := move(ctx, "https://api.siftstack.com:443/")
		Expect(e.Name).To(Equal("Production"))
		Expect(e.Rack).To(Equal(rackKey))
		Expect(e.APIKey).To(Equal(apiKey))
		Expect(e.Address).To(Equal(net.Address{
			Host: "api.siftstack.com",
			Port: new(uint16(443)),
		}))
		Expect(e.Transport.Variant).To(BeAssignableToTypeOf(environment.TLSTransport{}))
	})

	It("Should leave the port absent when the URI has none", func(ctx SpecContext) {
		Expect(move(ctx, "api.siftstack.com").Address).
			To(Equal(net.Address{Host: "api.siftstack.com"}))
	})

	DescribeTable("Should use plain text for a loopback host",
		func(ctx SpecContext, uri string) {
			Expect(move(ctx, uri).Transport.Variant).
				To(Equal(environment.PlaintextTransport{}))
		},
		Entry("localhost", "http://localhost:50051"),
		Entry("an IPv4 loopback", "127.0.0.1:50051"),
		Entry("an IPv6 loopback", "[::1]:50051"),
	)

	It("Should carry the status of a device", func(ctx SpecContext) {
		dev := create(ctx, "sift", map[string]any{
			"uri":     "api.siftstack.com:443",
			"api_key": apiKey,
		})
		prev := device.Status{
			Owner:   new(dev.ResourceID()),
			Name:    dev.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Connected",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statusSvc.NewWriter(tx).Set(ctx, &prev)
		})).To(Succeed())
		run(ctx)
		var got environment.Status
		Expect(statusSvc.NewRetrieve[environment.StatusDetails]().
			Where(status.MatchOwners[environment.StatusDetails](
				environment.ResourceID(device.TypedKey(dev.Key)),
			)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Time).To(Equal(telem.TimeStamp(42)))
		Expect(got.Message).To(Equal("Connected"))
	})

	DescribeTable("Should quarantine a device that cannot move",
		func(ctx SpecContext, props func() map[string]any) {
			dev := create(ctx, "sift", props())
			run(ctx)
			Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
			b, closer := MustSucceed2(db.Get([]byte("sy_device_quarantine/" + dev.Key)))
			DeferClose(closer)
			Expect(string(b)).To(ContainSubstring(dev.Key))
			Expect(deviceSvc.NewRetrieve().
				Where(device.MatchKeys(dev.Key)).
				Exists(ctx, db)).To(BeTrue())
		},
		Entry("undecodable properties", func() map[string]any {
			return map[string]any{"uri": 42}
		}),
		Entry("a bad port", func() map[string]any {
			return map[string]any{"uri": "api.siftstack.com:99999", "api_key": apiKey}
		}),
		Entry("a bad host", func() map[string]any {
			return map[string]any{"uri": "a b:443", "api_key": apiKey}
		}),
		Entry("another scheme", func() map[string]any {
			return map[string]any{
				"uri":     "dns:///api.siftstack.com:443",
				"api_key": apiKey,
			}
		}),
		Entry("a path", func() map[string]any {
			return map[string]any{
				"uri":     "https://app.siftstack.com/runs",
				"api_key": apiKey,
			}
		}),
		Entry("no API key", func() map[string]any {
			return map[string]any{"uri": "api.siftstack.com:443"}
		}),
	)

	It("Should quarantine a device on a rack without Sift", func(ctx SpecContext) {
		r := rack.Rack{Name: "Other"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		rackKey = r.Key
		dev := create(ctx, "sift", map[string]any{
			"uri":     "api.siftstack.com:443",
			"api_key": apiKey,
		})
		run(ctx)
		Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
		b, closer := MustSucceed2(db.Get([]byte("sy_device_quarantine/" + dev.Key)))
		DeferClose(closer)
		Expect(string(b)).To(ContainSubstring(dev.Key))
	})

	It("Should move each device once", func(ctx SpecContext) {
		dev := create(ctx, "Sift", map[string]any{
			"uri":     "api.siftstack.com:443",
			"api_key": apiKey,
		})
		run(ctx)
		run(ctx)
		Expect(MustSucceed(retrieve(ctx, dev)).Name).To(Equal("Production"))
	})

	It("Should move a device out of its group", func(ctx SpecContext) {
		g := group.Group{Name: "Environments", Parent: new(rackKey.ResourceID())}
		dev := device.Device{
			Key:      uuid.New().String(),
			Rack:     rackKey,
			Location: "Sift",
			Make:     "sift",
			Model:    "Sift",
			Name:     "Production",
			Properties: map[string]any{
				"uri":     "api.siftstack.com:443",
				"api_key": apiKey,
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := groupSvc.NewWriter(tx).Create(ctx, &g); err != nil {
				return err
			}
			dev.Group = &g.Key
			return deviceSvc.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
		run(ctx)
		Expect(MustSucceed(retrieve(ctx, dev)).Name).To(Equal("Production"))
	})

	It("Should leave a device of another make alone", func(ctx SpecContext) {
		dev := create(ctx, "opc", map[string]any{})
		run(ctx)
		Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
		Expect(db.Get([]byte("sy_device_quarantine/" + dev.Key))).Error().
			To(MatchError(query.ErrNotFound))
	})
})
