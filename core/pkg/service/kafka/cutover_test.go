// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("DeviceMigration", func() {
	var rackKey rack.Key
	BeforeEach(func(ctx SpecContext) {
		r := rack.Rack{
			Name:         "Kafka",
			Integrations: []rack.Integration{kcluster.Integration},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		rackKey = r.Key
	})

	create := func(ctx SpecContext, mk string, props map[string]any) device.Device {
		GinkgoHelper()
		dev := device.Device{
			Key:        uuid.New().String(),
			Rack:       rackKey,
			Location:   "Kafka",
			Make:       mk,
			Model:      "Kafka",
			Name:       "Plant " + uuid.New().String(),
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
			return kafkaSvc.DeviceMigration(deviceSvc).
				Run(ctx, tx, alamos.Instrumentation{})
		})).To(Succeed())
	}

	retrieve := func(ctx SpecContext, dev device.Device) (kcluster.Cluster, error) {
		var c kcluster.Cluster
		err := kafkaSvc.Clusters.NewRetrieve().
			Where(kcluster.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&c).
			Exec(ctx, db)
		return c, err
	}

	move := func(ctx SpecContext, props map[string]any) kcluster.Cluster {
		GinkgoHelper()
		dev := create(ctx, "kafka", props)
		run(ctx)
		return MustSucceed(retrieve(ctx, dev))
	}

	reveal := func(ctx SpecContext, key secret.Key) string {
		GinkgoHelper()
		return string(MustSucceed(secretSvc.Reveal(ctx, db, key))[key])
	}

	It("Should split and deduplicate the brokers", func(ctx SpecContext) {
		dev := create(ctx, "kafka", map[string]any{
			"brokers": []any{
				"a.local:9092",
				"A.LOCAL:9092",
				"a.local",
				"[::1]:9093",
				"b.local",
				"2001:db8::10",
				"192.168.001.005:9092",
			},
		})
		run(ctx)
		c := MustSucceed(retrieve(ctx, dev))
		Expect(c.Name).To(Equal(dev.Name))
		Expect(c.Rack).To(Equal(rackKey))
		Expect(c.Brokers).To(Equal([]net.Address{
			{Host: "a.local", Port: new(uint16(9092))},
			{Host: "::1", Port: new(uint16(9093))},
			{Host: "b.local"},
			{Host: "2001:db8::10"},
			{Host: "192.168.1.5", Port: new(uint16(9092))},
		}))
		Expect(c.Transport.Variant).To(Equal(kcluster.PlaintextTransport{}))
		Expect(c.Auth.Variant).To(Equal(kcluster.NoneAuth{}))
	})

	It("Should move a bracketed IPv6 broker with no port", func(ctx SpecContext) {
		c := move(ctx, map[string]any{"brokers": []any{"[::1]", "[2001:db8::10]"}})
		Expect(c.Brokers).To(Equal([]net.Address{
			{Host: "::1"},
			{Host: "2001:db8::10"},
		}))
	})

	It("Should trust the system roots over TLS", func(ctx SpecContext) {
		c := move(ctx, map[string]any{"brokers": []any{"a:9092"}, "secure": true})
		t, ok := c.Transport.Variant.(kcluster.TLSTransport)
		Expect(ok).To(BeTrue())
		Expect(t.ServerTrust.Variant).To(Equal(tls.SystemRootsServerTrust{}))
	})

	It("Should store a PEM CA as a certificate", func(ctx SpecContext) {
		pem, _ := certtestutil.NewPair()
		c := move(ctx, map[string]any{
			"brokers":        []any{"a:9092"},
			"secure":         true,
			"ca_certificate": pem,
		})
		t, ok := c.Transport.Variant.(kcluster.TLSTransport)
		Expect(ok).To(BeTrue())
		ca, ok := t.ServerTrust.Variant.(tls.CertificateAuthorityServerTrust)
		Expect(ok).To(BeTrue())
		var cert certificate.Certificate
		Expect(certSvc.NewRetrieve().
			Where(certificate.MatchKeys(ca.Certificate)).
			Entry(&cert).
			Exec(ctx, db)).To(Succeed())
		Expect(cert.Base().Name).To(HavePrefix(c.Name + " CA"))
	})

	It("Should keep only the certificates of a CA that holds more", func(
		ctx SpecContext,
	) {
		pem, key := certtestutil.NewPair()
		c := move(ctx, map[string]any{
			"brokers":        []any{"a:9092"},
			"secure":         true,
			"ca_certificate": key + pem,
		})
		t, ok := c.Transport.Variant.(kcluster.TLSTransport)
		Expect(ok).To(BeTrue())
		ca, ok := t.ServerTrust.Variant.(tls.CertificateAuthorityServerTrust)
		Expect(ok).To(BeTrue())
		var cert certificate.Certificate
		Expect(certSvc.NewRetrieve().
			Where(certificate.MatchKeys(ca.Certificate)).
			Entry(&cert).
			Exec(ctx, db)).To(Succeed())
		Expect(cert.Variant).To(HaveField("Pem", pem))
	})

	DescribeTable("Should store the SASL password as a secret",
		func(ctx SpecContext, mechanism string, expected kcluster.AuthType) {
			c := move(ctx, map[string]any{
				"brokers": []any{"a:9092"},
				"sasl": map[string]any{
					"mechanism": mechanism,
					"username":  "user",
					"password":  "pw",
				},
			})
			Expect(c.Auth.Mechanism()).To(Equal(expected))
			var creds kcluster.Credentials
			switch v := c.Auth.Variant.(type) {
			case kcluster.PlainAuth:
				creds = v.Credentials
			case kcluster.ScramSha256Auth:
				creds = v.Credentials
			case kcluster.ScramSha512Auth:
				creds = v.Credentials
			}
			Expect(creds.Username).To(Equal("user"))
			Expect(reveal(ctx, creds.Password)).To(Equal("pw"))
		},
		Entry("plain", "plain", kcluster.PlainAuthType),
		Entry("SCRAM-SHA-256", "scram_sha_256", kcluster.ScramSha256AuthType),
		Entry("SCRAM-SHA-512", "scram_sha_512", kcluster.ScramSha512AuthType),
	)

	DescribeTable("Should drop credentials that lack a user name or a password",
		func(ctx SpecContext, sasl map[string]any) {
			c := move(ctx, map[string]any{"brokers": []any{"a:9092"}, "sasl": sasl})
			Expect(c.Auth.Variant).To(Equal(kcluster.NoneAuth{}))
		},
		Entry("no user name", map[string]any{"mechanism": "plain", "password": "pw"}),
		Entry("no password", map[string]any{"mechanism": "plain", "username": "u"}),
	)

	It("Should carry the status of a device", func(ctx SpecContext) {
		dev := create(ctx, "kafka", map[string]any{"brokers": []any{"a:9092"}})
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
		var got kcluster.Status
		Expect(statusSvc.NewRetrieve[kcluster.StatusDetails]().
			Where(status.MatchOwners[kcluster.StatusDetails](
				kcluster.ResourceID(device.TypedKey(dev.Key)),
			)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Time).To(Equal(telem.TimeStamp(42)))
		Expect(got.Message).To(Equal("Connected"))
	})

	DescribeTable("Should drop a device that cannot move",
		func(ctx SpecContext, props map[string]any) {
			secrets := MustSucceed(secretSvc.NewRetrieve().Count(ctx, db))
			certs := MustSucceed(certSvc.NewRetrieve().Count(ctx, db))
			dev := create(ctx, "kafka", props)
			run(ctx)
			Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
			Expect(deviceSvc.NewRetrieve().
				Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
				Exists(ctx, db)).To(BeFalse())
			Expect(secretSvc.NewRetrieve().Count(ctx, db)).To(Equal(secrets))
			Expect(certSvc.NewRetrieve().Count(ctx, db)).To(Equal(certs))
		},
		Entry("undecodable properties", map[string]any{"brokers": "a:9092"}),
		Entry("a bad port", map[string]any{"brokers": []any{"a:99999"}}),
		Entry("no brokers", map[string]any{"brokers": []any{}}),
		Entry("an unknown SASL mechanism", map[string]any{
			"brokers": []any{"a:9092"},
			"sasl":    map[string]any{"mechanism": "oauth", "username": "u"},
		}),
		Entry("a CA that is not PEM", map[string]any{
			"brokers":        []any{"a:9092"},
			"secure":         true,
			"ca_certificate": "not a certificate",
		}),
		Entry("a CA whose only certificate does not parse", map[string]any{
			"brokers": []any{"a:9092"},
			"secure":  true,
			"ca_certificate": "-----BEGIN CERTIFICATE-----\nAAAA\n" +
				"-----END CERTIFICATE-----\n",
		}),
		Entry("a host that can mean two addresses", map[string]any{
			"brokers": []any{"192.168.1.010:9092"},
		}),
		Entry("no broker with a valid host", map[string]any{
			"brokers": []any{"a b:9092", "b:0"},
		}),
	)

	It("Should leave no secret of a device that the cluster table refuses", func(
		ctx SpecContext,
	) {
		secrets := MustSucceed(secretSvc.NewRetrieve().Count(ctx, db))
		dev := create(ctx, "kafka", map[string]any{
			"brokers": []any{"a:9092"},
			"sasl": map[string]any{
				"mechanism": "plain",
				"username":  "user",
				"password":  "pw",
			},
		})
		dev.Name = ""
		Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
			To(Succeed())
		run(ctx)
		Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
		Expect(secretSvc.NewRetrieve().Count(ctx, db)).To(Equal(secrets))
	})

	// The client of v0.62.1 went on to the next broker.
	DescribeTable("Should leave out and report a broker that is not valid",
		func(ctx SpecContext, bad, named string) {
			dev := create(ctx, "kafka", map[string]any{
				"brokers": []any{bad, "a:9092"},
			})
			run(ctx)
			Expect(MustSucceed(retrieve(ctx, dev)).Brokers).
				To(HaveExactElements(HaveField("Host", "a")))
			var all []status.Status[any]
			Expect(statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).
				To(Succeed())
			Expect(all).To(ContainElement(And(
				HaveField("Name", dev.Name),
				HaveField("Message", "Removed brokers in the update"),
				HaveField("Description", HaveSuffix("left them out: `"+named+"`.")),
			)))
		},
		Entry("a port above 65535", "b:99092", "b:99092"),
		Entry("port 0", "b:0", "b:0"),
		Entry("a port that is not a number", "b:x", "b:x"),
		Entry("a scheme before the host", "http://b:9092", "http://b:9092"),
		Entry("a login", "me:hunter@b:0", "b:0"),
		Entry("two addresses", "192.168.1.010:9092", "192.168.1.010:9092"),
	)

	It("Should move each device once", func(ctx SpecContext) {
		dev := create(ctx, "Kafka", map[string]any{
			"brokers": []any{"a:9092"},
			"sasl": map[string]any{
				"mechanism": "plain",
				"username":  "user",
				"password":  "pw",
			},
		})
		run(ctx)
		secrets := MustSucceed(secretSvc.NewRetrieve().Count(ctx, db))
		run(ctx)
		MustSucceed(retrieve(ctx, dev))
		Expect(secretSvc.NewRetrieve().Count(ctx, db)).To(Equal(secrets))
	})

	It("Should keep the group of a device", func(ctx SpecContext) {
		g := group.Group{Name: "Brokers", Parent: new(rackKey.ResourceID())}
		dev := device.Device{
			Key:        uuid.New().String(),
			Rack:       rackKey,
			Location:   "Kafka",
			Make:       "kafka",
			Model:      "Kafka",
			Name:       "Plant",
			Properties: map[string]any{"brokers": []any{"a:9092"}},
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

	It("Should leave a device of another make alone", func(ctx SpecContext) {
		dev := create(ctx, "mqtt", map[string]any{})
		run(ctx)
		Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
		Expect(db.Get([]byte("sy_device_quarantine/" + dev.Key))).Error().
			To(MatchError(query.ErrNotFound))
		Expect(deviceSvc.NewRetrieve().
			Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
			Exists(ctx, db)).To(BeTrue())
	})

	It("Should delete each moved device from the legacy table", func(ctx SpecContext) {
		dev := create(ctx, "kafka", map[string]any{"brokers": []any{"a:9092"}})
		run(ctx)
		MustSucceed(retrieve(ctx, dev))
		Expect(deviceSvc.NewRetrieve().
			Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
			Exists(ctx, db)).To(BeFalse())
	})

	Describe("Task configs", func() {
		read := func(ctx SpecContext, key uuid.UUID) kafka.ReadConfig {
			GinkgoHelper()
			var cfg kafka.ReadConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *kafka.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *kafka.ReadConfig](key)), &cfg).
				Exec(ctx, db)).To(Succeed())
			return cfg
		}
		write := func(ctx SpecContext, key uuid.UUID) kafka.WriteConfig {
			GinkgoHelper()
			var cfg kafka.WriteConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *kafka.WriteConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *kafka.WriteConfig](key)), &cfg).
				Exec(ctx, db)).To(Succeed())
			return cfg
		}
		store := func(ctx SpecContext, dev device.Device) (uuid.UUID, uuid.UUID) {
			GinkgoHelper()
			key := device.TypedKey(dev.Key)
			r := kafka.ReadConfig{Key: uuid.New(), Device: &key}
			w := kafka.WriteConfig{Key: uuid.New(), Device: &key}
			Expect(gorp.WrapWriter[uuid.UUID, *kafka.ReadConfig](db).Set(ctx, &r)).
				To(Succeed())
			Expect(gorp.WrapWriter[uuid.UUID, *kafka.WriteConfig](db).Set(ctx, &w)).
				To(Succeed())
			return r.Key, w.Key
		}

		It("Should keep the cluster of a config whose device moved",
			func(ctx SpecContext) {
				dev := create(
					ctx, "kafka", map[string]any{"brokers": []any{"a:9092"}},
				)
				r, w := store(ctx, dev)
				run(ctx)
				key := device.TypedKey(dev.Key)
				Expect(read(ctx, r).Device).To(Equal(&key))
				Expect(write(ctx, w).Device).To(Equal(&key))
			},
		)

		It("Should clear the cluster of a config whose device did not move",
			func(ctx SpecContext) {
				dev := create(ctx, "kafka", map[string]any{"brokers": []any{}})
				r, w := store(ctx, dev)
				run(ctx)
				Expect(read(ctx, r).Device).To(BeNil())
				Expect(write(ctx, w).Device).To(BeNil())
			},
		)
	})
})
