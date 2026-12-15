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
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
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
		r := rack.Rack{
			Name:         "Sift",
			Integrations: []rack.Integration{environment.Integration},
		}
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
			return gorp.WrapWriter[device.Key, device.Device](tx).Set(ctx, dev)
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
		Expect(e.APIKey).To(HaveValue(Equal(apiKey)))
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
		prev := legacydevicev2.Status{
			Owner:   new(dev.ResourceID()),
			Name:    dev.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Connected",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statusSvc.NewMigrationWriter(tx).Set(ctx, prev.ToAny())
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

	DescribeTable("Should drop and delete a device that cannot move",
		func(ctx SpecContext, props func() map[string]any) {
			dev := create(ctx, "sift", props())
			run(ctx)
			Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
			Expect(deviceSvc.NewRetrieve().
				Where(gorp.MatchKeys[device.Key, device.Device](dev.Key)).
				Exists(ctx, db)).To(BeFalse())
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
	)

	DescribeTable("Should keep a device with no usable API key and set an error status",
		func(ctx SpecContext, props func() map[string]any) {
			dev := device.Device{
				Key:        uuid.New().String(),
				Rack:       rackKey,
				Location:   "Sift",
				Make:       "sift",
				Model:      "Sift",
				Name:       "Production",
				Properties: props(),
			}
			prev := legacydevicev2.Status{
				Owner:   new(dev.ResourceID()),
				Name:    dev.Name,
				Time:    telem.TimeStamp(42),
				Variant: status.VariantSuccess,
				Message: "Connected",
			}
			Expect(gorp.WrapWriter[device.Key, device.Device](db).Set(ctx, dev)).
				To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewMigrationWriter(tx).Set(ctx, prev.ToAny())
			})).To(Succeed())
			run(ctx)
			e := MustSucceed(retrieve(ctx, dev))
			Expect(e.Name).To(Equal("Production"))
			Expect(e.APIKey).To(BeNil())
			var got environment.Status
			Expect(statusSvc.NewRetrieve[environment.StatusDetails]().
				Where(status.MatchOwners[environment.StatusDetails](e.ResourceID())).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Variant).To(Equal(status.VariantError))
			Expect(got.Name).To(Equal("Production"))
			Expect(got.Message).To(Equal("API key not set"))
			Expect(got.Description).To(ContainSubstring("Set an API key"))
			Expect(got.Details.Environment).To(Equal(e.Key))
			Expect(got.Details.Rack).To(Equal(rackKey))
			Expect(deviceSvc.NewRetrieve().
				Where(gorp.MatchKeys[device.Key, device.Device](dev.Key)).
				Exists(ctx, db)).To(BeFalse())
		},
		Entry("no API key", func() map[string]any {
			return map[string]any{"uri": "api.siftstack.com:443"}
		}),
		Entry("a deleted secret", func() map[string]any {
			return map[string]any{
				"uri":     "api.siftstack.com:443",
				"api_key": uuid.New().String(),
			}
		}),
	)

	It("Should drop a device on a rack without Sift", func(ctx SpecContext) {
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

	It("Should keep the group of a device", func(ctx SpecContext) {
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
			return gorp.WrapWriter[device.Key, device.Device](tx).Set(ctx, dev)
		})).To(Succeed())
		run(ctx)
		Expect(MustSucceed(retrieve(ctx, dev)).Group).To(Equal(&g.Key))
	})

	It("Should keep an environment that already has the key of a device",
		func(ctx SpecContext) {
			dev := create(ctx, "sift", map[string]any{
				"uri":     "api.siftstack.com:443",
				"api_key": apiKey,
			})
			var existing environment.Environment
			existing.SetDefaults()
			existing.Key = device.TypedKey(dev.Key)
			existing.Rack = rackKey
			existing.Name = "Staging"
			existing.APIKey = &apiKey
			existing.Address.Host = "staging.siftstack.com"
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return siftSvc.Environments.NewWriter(tx).Create(ctx, &existing)
			})).To(Succeed())
			run(ctx)
			e := MustSucceed(retrieve(ctx, dev))
			Expect(e.Name).To(Equal("Staging"))
			Expect(e.Address.Host).To(Equal("staging.siftstack.com"))
			Expect(deviceSvc.NewRetrieve().
				Where(gorp.MatchKeys[device.Key, device.Device](dev.Key)).
				Entry(&device.Device{}).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		},
	)

	It("Should leave a device of another make alone", func(ctx SpecContext) {
		dev := create(ctx, "opc", map[string]any{})
		run(ctx)
		Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
		Expect(db.Get([]byte("sy_device_quarantine/" + dev.Key))).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should delete a moved device from the legacy table", func(ctx SpecContext) {
		dev := create(ctx, "sift", map[string]any{
			"uri":     "api.siftstack.com:443",
			"api_key": apiKey,
		})
		run(ctx)
		Expect(deviceSvc.NewRetrieve().
			Where(gorp.MatchKeys[device.Key, device.Device](dev.Key)).
			Entry(&device.Device{}).
			Exec(ctx, db)).To(MatchError(query.ErrNotFound))
	})

	Describe("Stream configs", func() {
		store := func(ctx SpecContext, dev device.Device) uuid.UUID {
			GinkgoHelper()
			key := device.TypedKey(dev.Key)
			cfg := sift.StreamConfig{
				Key:    uuid.New(),
				Device: &key,
			}
			Expect(gorp.WrapWriter[uuid.UUID, sift.StreamConfig](db).Set(ctx, cfg)).
				To(Succeed())
			return cfg.Key
		}
		stored := func(ctx SpecContext, key uuid.UUID) sift.StreamConfig {
			GinkgoHelper()
			var cfg sift.StreamConfig
			Expect(gorp.NewRetrieve[uuid.UUID, sift.StreamConfig]().
				Where(gorp.MatchKeys[uuid.UUID, sift.StreamConfig](key)).
				Entry(&cfg).
				Exec(ctx, db)).To(Succeed())
			return cfg
		}

		It("Should keep the environment of a config whose device moved",
			func(ctx SpecContext) {
				dev := create(ctx, "sift", map[string]any{
					"uri":     "api.siftstack.com:443",
					"api_key": apiKey,
				})
				key := store(ctx, dev)
				run(ctx)
				Expect(stored(ctx, key).Device).
					To(Equal(new(device.TypedKey(dev.Key))))
			},
		)

		It("Should clear the environment of a config whose device did not move",
			func(ctx SpecContext) {
				dev := create(ctx, "sift", map[string]any{
					"uri":     "ftp://api.siftstack.com/path",
					"api_key": apiKey,
				})
				key := store(ctx, dev)
				run(ctx)
				Expect(stored(ctx, key).Device).To(BeNil())
			},
		)
	})

	It("Should point each upload status at the environment of its device",
		func(ctx SpecContext) {
			legacy := status.Status[map[string]any]{
				Key:     "sift_upload:" + uuid.NewV7().String(),
				Name:    "Upload",
				Variant: status.VariantSuccess,
				Time:    telem.Now(),
				Details: map[string]any{"device": "legacy-sift", "asset": "vehicle"},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Set(ctx, &legacy)
			})).To(Succeed())
			run(ctx)
			var s sift.UploadStatus
			Expect(statusSvc.NewRetrieve[sift.UploadDetails]().
				Where(status.MatchKeys[sift.UploadDetails](legacy.Key)).
				Entry(&s).
				Exec(ctx, db)).To(Succeed())
			Expect(s.Details.Device).To(Equal(device.TypedKey("legacy-sift")))
			Expect(s.Details.Asset).To(Equal("vehicle"))
		},
	)
})
