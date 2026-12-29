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
	"context"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	siftv0 "github.com/synnaxlabs/synnax/pkg/service/sift/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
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
			Name:       "Production " + uuid.New().String(),
			Properties: props,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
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
		dev := create(ctx, "sift", map[string]any{
			"uri":     "https://api.siftstack.com:443/",
			"api_key": apiKey,
		})
		run(ctx)
		e := MustSucceed(retrieve(ctx, dev))
		Expect(e.Name).To(Equal(dev.Name))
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
		Entry("an IPv4 loopback with leading zeros", "127.000.000.001:50051"),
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
			return statusSvc.NewMigrationWriter(tx).Set(ctx, new(prev.ToAny()))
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
				Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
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
				Name:       "Production " + uuid.New().String(),
				Properties: props(),
			}
			prev := legacydevicev2.Status{
				Owner:   new(dev.ResourceID()),
				Name:    dev.Name,
				Time:    telem.TimeStamp(42),
				Variant: status.VariantSuccess,
				Message: "Connected",
			}
			Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
				To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewMigrationWriter(tx).Set(ctx, new(prev.ToAny()))
			})).To(Succeed())
			run(ctx)
			e := MustSucceed(retrieve(ctx, dev))
			Expect(e.Name).To(Equal(dev.Name))
			Expect(e.APIKey).To(BeNil())
			var got environment.Status
			Expect(statusSvc.NewRetrieve[environment.StatusDetails]().
				Where(status.MatchOwners[environment.StatusDetails](e.ResourceID())).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Variant).To(Equal(status.VariantError))
			Expect(got.Name).To(Equal(dev.Name))
			Expect(got.Message).To(Equal("API key not set"))
			Expect(got.Description).To(ContainSubstring("Set an API key"))
			Expect(got.Details.Environment).To(Equal(e.Key))
			Expect(got.Details.Rack).To(Equal(rackKey))
			Expect(deviceSvc.NewRetrieve().
				Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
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
		Expect(MustSucceed(retrieve(ctx, dev)).Name).To(Equal(dev.Name))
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
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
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
				Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
				Exists(ctx, db)).To(BeFalse())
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
			Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
			Exists(ctx, db)).To(BeFalse())
	})

	Describe("Stream configs", func() {
		store := func(ctx SpecContext, dev device.Device) uuid.UUID {
			GinkgoHelper()
			key := device.TypedKey(dev.Key)
			cfg := sift.StreamConfig{
				Key:    uuid.New(),
				Device: &key,
			}
			Expect(gorp.WrapWriter[uuid.UUID, *sift.StreamConfig](db).Set(ctx, &cfg)).
				To(Succeed())
			return cfg.Key
		}
		stored := func(ctx SpecContext, key uuid.UUID) sift.StreamConfig {
			GinkgoHelper()
			var cfg sift.StreamConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *sift.StreamConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *sift.StreamConfig](key)), &cfg).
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

// uploadRecord is the stored status of an upload that a v0.62.1 Core stopped halfway.
// The upload named four channels: the index 1048583, its data channels 1048585 and
// 1048586, and 1048587 on the index 1048584. Sift had confirmed the first 100,000 of
// the 150,000 samples on the first index, and none on the second.
const uploadRecord = "ORC\x00\x00\x000sift_upload:01a2a1cb-03ed-7958-a33c-720d9086ed04" +
	"\x00\x00\x00\x05stand\x00\x00\x00\aloading\x00\x00\x00\x11Uploading to Sift" +
	"\x00\x00\x00$Sent 200,000 samples to asset stand." +
	"\x18\xf3\xd1F\xbb\x96\xd4\xa0\x00\x00\x014" +
	`{"device":"9219f4a0-d6cc-428c-b82d-d5cdf9c51f9a",` +
	`"time_range":{"start":"1798007166000000000","end":"1798007226000000000"},` +
	`"channels":[1048583,1048585,1048586,1048587],"asset":"stand",` +
	`"positions":[{"index":1048583,"time":"1798007176000199998"},` +
	`{"index":1048584,"time":"1798007166000000000"}],"samples":200000}` +
	"\x00\x00"

// streamRecord is the stored progress of a stream that a v0.62.1 Core stopped halfway.
// The stream sent the data channels 1048590 and 1048591 on the index 1048588, and
// 1048592 on the index 1048589. Sift had confirmed every sample but those of 1048591,
// which was written without its index while Sift was down.
const streamRecord = "ORC\x00\x00\x000sift_stream:fee22317-452d-48e7-b67e-ab0e59a64578" +
	"\x00\x00\x00\x06Stream\x00\x00\x00\x04info\x00\x00\x00\fSent to Sift" +
	"\x00\x00\x005Sent 5 samples to asset stand since the task started." +
	"\x18\xf3\xd1I\x19\xce8\xb8\x00\x00\x00\xec" +
	`{"start":"1798010778092433000",` +
	`"positions":[{"index":1048588,"time":"1798010778105804008"},` +
	`{"index":1048589,"time":"1798010778106804010"}],` +
	`"runs_through":"1798010778092433000",` +
	`"behind":[{"channel":1048591,"time":"1798010778092433000"}]}` +
	"\x00\x00"

var _ = Describe("PositionMigration", func() {
	var (
		server    *fake.Server
		dev       device.Device
		env       environment.Key
		namespace string
		a, b, c   channel.Channel
		ab, other channel.Channel
	)

	BeforeEach(func(ctx SpecContext) {
		server = MustOpen(fake.Open(fake.Config{APIKey: fakeKey}))
		dev = device.Device{
			Key:      uuid.New().String(),
			Rack:     rackSvc.EmbeddedKey,
			Location: "Sift",
			Make:     "sift",
			Model:    "Sift",
			Name:     "Sift",
			Properties: map[string]any{
				"uri":     server.Address(),
				"api_key": createAPIKey(ctx, fakeKey),
			},
		}
		env = device.TypedKey(dev.Key)
		Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
			To(Succeed())
		namespace = "sift_" + uuid.New().String()
		a, b, c = createData(ctx), createData(ctx), createData(ctx)
		ab, other = createIndex(ctx, a.Key(), b.Key()), createIndex(ctx, c.Key())
	})

	// upgrade runs the migrations as each start of a Core does.
	upgrade := func(ctx context.Context) {
		GinkgoHelper()
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:        db,
			Namespace: namespace,
			Migrations: []gorp.Migration{
				siftSvc.DeviceMigration(deviceSvc),
				siftSvc.PositionMigration(),
			},
		})).To(Succeed())
	}

	// restore stores record under key, with each old string of oldnew replaced by the
	// new one after it. Each pair has one length, so the record stays valid.
	restore := func(ctx context.Context, record, key string, oldnew ...string) {
		GinkgoHelper()
		for i := 0; i < len(oldnew); i += 2 {
			Expect(oldnew[i+1]).To(HaveLen(len(oldnew[i])))
		}
		Expect(db.Set(
			ctx,
			[]byte("gorp.Status"+key),
			[]byte(strings.NewReplacer(oldnew...).Replace(record)),
		)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})
	}

	restoreUpload := func(ctx context.Context) status.Key {
		GinkgoHelper()
		id := uuid.NewV7().String()
		restore(ctx, uploadRecord, "sift_upload:"+id,
			"01a2a1cb-03ed-7958-a33c-720d9086ed04", id,
			"9219f4a0-d6cc-428c-b82d-d5cdf9c51f9a", dev.Key,
			"1048583", ab.Key().String(),
			"1048584", other.Key().String(),
			"1048585", a.Key().String(),
			"1048586", b.Key().String(),
			"1048587", c.Key().String(),
		)
		return "sift_upload:" + id
	}

	// restoreStream stores a stream task that names the channels as v0.62.1 did, its
	// index included, and its progress.
	restoreStream := func(ctx context.Context) task.Task {
		GinkgoHelper()
		cfg := sift.StreamConfig{
			Device:    &env,
			Asset:     "stand",
			Channels:  channel.Keys{ab.Key(), a.Key(), b.Key(), c.Key()},
			AutoStart: true,
		}
		t := newTask(ctx, sift.StreamTaskType, toJSON(cfg))
		cfg.Key = t.Key
		Expect(gorp.WrapWriter[uuid.UUID, *sift.StreamConfig](db).Set(ctx, &cfg)).
			To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(gorp.WrapWriter[uuid.UUID, *sift.StreamConfig](db).
				Delete(ctx, cfg.Key)).To(Succeed())
		})
		restore(ctx, streamRecord, sift.ProgressKey(t.Key),
			"fee22317-452d-48e7-b67e-ab0e59a64578", t.Key.String(),
			"1048588", ab.Key().String(),
			"1048589", other.Key().String(),
			"1048590", a.Key().String(),
			"1048591", b.Key().String(),
			"1048592", c.Key().String(),
		)
		return t
	}

	progressOf := func(ctx context.Context, t task.Task) sift.ProgressStatus {
		GinkgoHelper()
		var s sift.ProgressStatus
		Expect(statusSvc.NewRetrieve[sift.StreamDetails]().
			Where(status.MatchKeys[sift.StreamDetails](sift.ProgressKey(t.Key))).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}

	points := func(ch channel.Channel) []fake.Point {
		return server.Points("stand", ch.Name)
	}

	point := func(t telem.TimeStamp, v float64) fake.Point {
		return fake.Point{Time: time.Unix(0, int64(t)).UTC(), Value: v}
	}

	It("Should keep the progress of a v0.62.1 upload by data channel",
		func(ctx SpecContext) {
			key := restoreUpload(ctx)
			upgrade(ctx)
			s := MustSucceed(uploadStatus(ctx, key))
			Expect(s.Name).To(Equal("stand"))
			Expect(s.Variant).To(Equal(status.VariantLoading))
			Expect(s.Message).To(Equal("Uploading to Sift"))
			Expect(s.Description).To(Equal("Sent 200,000 samples to asset stand."))
			Expect(s.Time).To(Equal(telem.TimeStamp(1798010777976100000)))
			Expect(s.Details).To(Equal(sift.UploadDetails{
				Device: env,
				TimeRange: telem.TimeRange{
					Start: 1798007166000000000,
					End:   1798007226000000000,
				},
				Channels: channel.Keys{a.Key(), b.Key(), c.Key()},
				Asset:    "stand",
				Positions: []sift.Position{
					{Channel: a.Key(), Time: 1798007176000199998},
					{Channel: b.Key(), Time: 1798007176000199998},
					{Channel: c.Key(), Time: 1798007166000000000},
				},
				Samples: 200_000,
			}))
		},
	)

	It("Should keep the progress of a v0.62.1 stream by data channel",
		func(ctx SpecContext) {
			t := restoreStream(ctx)
			upgrade(ctx)
			s := progressOf(ctx, t)
			Expect(s.Name).To(Equal("Stream"))
			Expect(s.Message).To(Equal("Sent to Sift"))
			Expect(s.Details).To(Equal(sift.StreamDetails{
				Start: 1798010778092433000,
				Positions: []sift.Position{
					{Channel: a.Key(), Time: 1798010778105804008},
					{Channel: b.Key(), Time: 1798010778092433000},
					{Channel: c.Key(), Time: 1798010778106804010},
				},
				RunsThrough: 1798010778092433000,
				Fills:       []late.Fill{},
			}))
		},
	)

	It(
		"Should leave out the position of a channel that had none",
		func(ctx SpecContext) {
			t := restoreStream(ctx)
			added := createData(ctx)
			createIndex(ctx, added.Key())
			Expect(gorp.WrapWriter[uuid.UUID, *sift.StreamConfig](db).Set(
				ctx,
				&sift.StreamConfig{
					Key:      t.Key,
					Device:   &env,
					Asset:    "stand",
					Channels: channel.Keys{added.Key(), c.Key()},
				},
			)).To(Succeed())
			upgrade(ctx)
			Expect(progressOf(ctx, t).Details.Positions).To(Equal([]sift.Position{
				{Channel: c.Key(), Time: 1798010778106804010},
			}))
		},
	)

	It("Should change nothing at the second start", func(ctx SpecContext) {
		key, t := restoreUpload(ctx), restoreStream(ctx)
		upgrade(ctx)
		upload, stream := MustSucceed(uploadStatus(ctx, key)), progressOf(ctx, t)
		upgrade(ctx)
		Expect(uploadStatus(ctx, key)).To(Equal(upload))
		Expect(progressOf(ctx, t)).To(Equal(stream))
	})

	It("Should resume a v0.62.1 upload where it stopped", func(ctx SpecContext) {
		// The samples that v0.62.1 stored, at the ends of what Sift confirmed.
		const start = telem.TimeStamp(1798007166000000000)
		abAt := func(i int) telem.TimeStamp {
			return start + telem.TimeStamp(i)*100_003
		}
		cAt := func(i int) telem.TimeStamp {
			return start + 501 + telem.TimeStamp(i)*2_000_007
		}
		writeTogether(ctx,
			channel.Keys{a.Key(), b.Key()},
			[]telem.TimeStamp{
				abAt(0), abAt(99_998), abAt(99_999), abAt(100_000), abAt(149_999),
			},
			telem.NewSeriesV(0.0, 99_998, 99_999, 100_000, 149_999),
			telem.NewSeriesV(0.0, 999_980, 999_990, 1_000_000, 1_499_990),
		)
		write(ctx, c,
			[]telem.TimeStamp{cAt(0), cAt(9_999)},
			telem.NewSeriesV(0.0, 999_900),
		)
		key := restoreUpload(ctx)
		upgrade(ctx)
		upgrade(ctx)
		f := openFactory(factoryConfig())
		dt := MustSucceed(f.ConfigureTask(
			ctx,
			newTask(ctx, sift.ScanTaskType, msgpack.EncodedJSON{"rate": 1}),
			driver.NoCommand,
		))
		DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
		StartRun(dt.Run)
		Eventually(uploadStatus).WithArguments(ctx, key).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantSuccess),
				HaveField("Details.Samples", BeEquivalentTo(200_006)),
			))
		Expect(points(a)).To(Equal([]fake.Point{
			point(abAt(100_000), 100_000), point(abAt(149_999), 149_999),
		}))
		Expect(points(b)).To(Equal([]fake.Point{
			point(abAt(100_000), 1_000_000), point(abAt(149_999), 1_499_990),
		}))
		Expect(points(c)).To(Equal([]fake.Point{
			point(cAt(0), 0), point(cAt(9_999), 999_900),
		}))
		// The server keeps one value per time, so only the count shows a repeat.
		Expect(server.Received()).To(Equal(4))
		Expect(server.Invalid()).To(BeEmpty())
	})

	It("Should resume a v0.62.1 stream where it stopped", func(ctx SpecContext) {
		// The samples that v0.62.1 stored, and one more on each index that arrived
		// while the task was stopped.
		abStamps := []telem.TimeStamp{
			1798010778101804001,
			1798010778103804003,
			1798010778105804007,
			1798010778205804007,
		}
		cStamps := []telem.TimeStamp{
			1798010778102804001,
			1798010778106804009,
			1798010778206804009,
		}
		writeTogether(ctx,
			channel.Keys{a.Key(), b.Key()},
			abStamps,
			telem.NewSeriesV(1.0, 2, 3, 4),
			telem.NewSeriesV(10.0, 20, 30, 40),
		)
		write(ctx, c, cStamps, telem.NewSeriesV(100.0, 200, 300))
		t := restoreStream(ctx)
		upgrade(ctx)
		upgrade(ctx)
		f := openFactory(factoryConfig())
		dt := MustSucceed(f.ConfigureTask(ctx, t, driver.NoCommand))
		DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
		StartRun(dt.Run)
		Eventually(points).WithArguments(b).Should(Equal([]fake.Point{
			point(abStamps[0], 10),
			point(abStamps[1], 20),
			point(abStamps[2], 30),
			point(abStamps[3], 40),
		}))
		Eventually(points).WithArguments(c).
			Should(Equal([]fake.Point{point(cStamps[2], 300)}))
		Expect(points(a)).To(Equal([]fake.Point{point(abStamps[3], 4)}))
		// A live sample arrives after every stored one.
		now := telem.Now()
		write(ctx, c, []telem.TimeStamp{now}, telem.NewSeriesV(400.0))
		Eventually(points).WithArguments(c).Should(Equal([]fake.Point{
			point(cStamps[2], 300), point(now, 400),
		}))
		Expect(dt.Stop(ctx)).To(Succeed())
		// The server keeps one value per time, so only the count shows a repeat: four
		// requests for b, one for a, which was ahead of b, and two for c.
		Expect(server.Received()).To(Equal(7))
		Expect(server.Invalid()).To(BeEmpty())
	})

	DescribeTable("Should mark a v0.62.1 upload as ended only when it finished",
		func(ctx SpecContext, variant status.Variant, ended bool) {
			key := "sift_upload:" + uuid.NewV7().String()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Set(
					ctx,
					&status.Status[siftv0.UploadDetails]{
						Key:     key,
						Name:    "stand",
						Variant: variant,
						Time:    telem.Now(),
						Details: siftv0.UploadDetails{
							Device:    dev.Key,
							TimeRange: telem.TimeRange{Start: at(1), End: at(5)},
							Channels:  channel.Keys{a.Key()},
							Asset:     "stand",
						},
					},
				)
			})).To(Succeed())
			upgrade(ctx)
			Expect(MustSucceed(uploadStatus(ctx, key)).Details.Ended).To(Equal(ended))
		},
		Entry("a success", status.VariantSuccess, true),
		Entry("an error", status.VariantError, true),
		Entry("a running upload", status.VariantLoading, false),
		Entry("a retry", status.VariantWarning, false),
	)

	It("Should end an upload that named only an index with a message",
		func(ctx SpecContext) {
			key := "sift_upload:" + uuid.NewV7().String()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Set(
					ctx,
					&status.Status[siftv0.UploadDetails]{
						Key:     key,
						Name:    "stand",
						Variant: status.VariantLoading,
						Message: "Uploading to Sift",
						Time:    telem.Now(),
						Details: siftv0.UploadDetails{
							Device:    dev.Key,
							TimeRange: telem.TimeRange{Start: at(1), End: at(5)},
							Channels:  channel.Keys{ab.Key()},
							Asset:     "stand",
						},
					},
				)
			})).To(Succeed())
			upgrade(ctx)
			f := openFactory(factoryConfig())
			dt := MustSucceed(f.ConfigureTask(
				ctx,
				newTask(ctx, sift.ScanTaskType, msgpack.EncodedJSON{"rate": 1}),
				driver.NoCommand,
			))
			DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
			StartRun(dt.Run)
			Eventually(uploadStatus).WithArguments(ctx, key).
				WithTimeout(10 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantError),
					HaveField("Description", ContainSubstring(
						"The upload has no channels left to send. Start a new upload.",
					)),
				))
			Expect(server.Streams()).To(BeZero())
		},
	)
})
