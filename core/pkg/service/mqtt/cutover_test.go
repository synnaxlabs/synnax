// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt_test

import (
	"os"
	"path/filepath"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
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
		r := rack.Rack{Name: "MQTT", Integrations: []string{broker.Integration}}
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
			Location:   "broker.local",
			Make:       mk,
			Model:      "MQTT broker",
			Name:       "Plant",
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
			return mqttSvc.DeviceMigration(deviceSvc).
				Run(ctx, tx, alamos.Instrumentation{})
		})).To(Succeed())
	}

	retrieve := func(ctx SpecContext, dev device.Device) (broker.Broker, error) {
		var b broker.Broker
		err := mqttSvc.Brokers.NewRetrieve().
			Where(broker.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&b).
			Exec(ctx, db)
		return b, err
	}

	move := func(ctx SpecContext, props map[string]any) broker.Broker {
		GinkgoHelper()
		dev := create(ctx, "mqtt", props)
		run(ctx)
		return MustSucceed(retrieve(ctx, dev))
	}

	reveal := func(ctx SpecContext, key secret.Key) string {
		GinkgoHelper()
		return string(MustSucceed(secretSvc.Reveal(ctx, db, key))[key])
	}

	write := func(name, content string) string {
		GinkgoHelper()
		path := filepath.Join(GinkgoT().TempDir(), name)
		Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
		return path
	}

	asTLS := func(b broker.Broker) tls.TLSTransport {
		GinkgoHelper()
		t, ok := b.Transport.Variant.(tls.TLSTransport)
		Expect(ok).To(BeTrue())
		return t
	}

	It("Should move a plain text device with its defaults", func(ctx SpecContext) {
		b := move(ctx, map[string]any{})
		Expect(b.Name).To(Equal("Plant"))
		Expect(b.Rack).To(Equal(rackKey))
		Expect(b.Address).To(Equal(net.Address{Host: "broker.local"}))
		Expect(b.Transport.Variant).To(Equal(tls.PlaintextTransport{}))
		Expect(b.Auth.Variant).To(Equal(broker.NoneAuth{}))
		Expect(b.KeepAlive).To(Equal(30 * telem.Second))
		Expect(*b.ClientID).To(MatchRegexp(`^synnax-[0-9a-f]{16}$`))
		Expect(b.Sparkplug.Mode.Variant).To(Equal(broker.PassiveSparkplugMode{}))
	})

	It("Should carry the port, client ID, keep-alive, and Sparkplug", func(
		ctx SpecContext,
	) {
		b := move(ctx, map[string]any{
			"port":       1884,
			"client_id":  "plant-1",
			"keep_alive": 10,
			"sparkplug": map[string]any{
				"host_id": "synnax",
				"groups":  []any{"g1", "g2", "g1"},
			},
		})
		Expect(b.Address.Port).To(HaveValue(Equal(uint16(1884))))
		Expect(b.ClientID).To(HaveValue(Equal("plant-1")))
		Expect(b.KeepAlive).To(Equal(10 * telem.Second))
		Expect(b.Sparkplug.Mode.Variant).
			To(Equal(broker.PrimarySparkplugMode{HostID: "synnax"}))
		Expect(b.Sparkplug.Groups).To(Equal([]string{"g1", "g2"}))
	})

	It("Should store the password as a secret", func(ctx SpecContext) {
		b := move(ctx, map[string]any{"username": "user", "password": "pw"})
		a, ok := b.Auth.Variant.(broker.UsernameAuth)
		Expect(ok).To(BeTrue())
		Expect(a.Username).To(Equal("user"))
		Expect(reveal(ctx, *a.Password)).To(Equal("pw"))
	})

	It("Should keep a user name with no password", func(ctx SpecContext) {
		b := move(ctx, map[string]any{"username": "user"})
		Expect(b.Auth.Variant).To(Equal(broker.UsernameAuth{Username: "user"}))
	})

	It("Should drop a password with no user name", func(ctx SpecContext) {
		b := move(ctx, map[string]any{"password": "pw"})
		Expect(b.Auth.Variant).To(Equal(broker.NoneAuth{}))
	})

	It("Should trust the system roots over TLS", func(ctx SpecContext) {
		b := move(ctx, map[string]any{"secure": true})
		Expect(asTLS(b).ServerTrust.Variant).To(Equal(tls.SystemRootsServerTrust{}))
		Expect(asTLS(b).ClientCertificate).To(BeNil())
	})

	It("Should disable validation and drop the CA file", func(ctx SpecContext) {
		b := move(ctx, map[string]any{
			"secure":               true,
			"verification_skipped": true,
			"ca_file":              "/missing/ca.pem",
		})
		Expect(asTLS(b).ServerTrust.Variant).
			To(Equal(tls.ValidationDisabledServerTrust{}))
	})

	It("Should trust the CA file as a file certificate", func(ctx SpecContext) {
		pem, _ := certtestutil.NewPair()
		path := write("ca.pem", pem)
		b := move(ctx, map[string]any{"secure": true, "ca_file": path})
		ca, ok := asTLS(b).ServerTrust.Variant.(tls.CertificateAuthorityServerTrust)
		Expect(ok).To(BeTrue())
		var c certificate.Certificate
		Expect(certSvc.NewRetrieve().
			Where(certificate.MatchKeys(ca.Certificate)).
			Entry(&c).
			Exec(ctx, db)).To(Succeed())
		f, ok := c.Variant.(certificate.FileCertificate)
		Expect(ok).To(BeTrue())
		Expect(f.CertificatePath).To(Equal(path))
		Expect(f.Rack).To(Equal(rackKey))
	})

	It("Should store the client certificate and its key", func(ctx SpecContext) {
		pem, key := certtestutil.NewPair()
		b := move(ctx, map[string]any{
			"secure":    true,
			"cert_file": write("client.pem", pem),
			"key_file":  write("client.key", key),
		})
		Expect(asTLS(b).ClientCertificate).ToNot(BeNil())
		var c certificate.Certificate
		Expect(certSvc.NewRetrieve().
			Where(certificate.MatchKeys(*asTLS(b).ClientCertificate)).
			Entry(&c).
			Exec(ctx, db)).To(Succeed())
		s, ok := c.Variant.(certificate.StoredCertificate)
		Expect(ok).To(BeTrue())
		Expect(reveal(ctx, *s.PrivateKey)).To(Equal(key))
	})

	It("Should split a file that holds the certificate and its key", func(
		ctx SpecContext,
	) {
		pem, key := certtestutil.NewPair()
		path := write("client.pem", pem+key)
		b := move(ctx, map[string]any{
			"secure":    true,
			"cert_file": path,
			"key_file":  path,
		})
		var c certificate.Certificate
		Expect(certSvc.NewRetrieve().
			Where(certificate.MatchKeys(*asTLS(b).ClientCertificate)).
			Entry(&c).
			Exec(ctx, db)).To(Succeed())
		s, ok := c.Variant.(certificate.StoredCertificate)
		Expect(ok).To(BeTrue())
		Expect(s.Pem).ToNot(ContainSubstring("PRIVATE KEY"))
		Expect(s.PrivateKey).ToNot(BeNil())
	})

	It("Should carry the status of a device", func(ctx SpecContext) {
		dev := create(ctx, "mqtt", map[string]any{})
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
		var got broker.Status
		Expect(statusSvc.NewRetrieve[broker.StatusDetails]().
			Where(status.MatchOwners[broker.StatusDetails](
				broker.ResourceID(device.TypedKey(dev.Key)),
			)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Time).To(Equal(telem.TimeStamp(42)))
		Expect(got.Message).To(Equal("Connected"))
	})

	DescribeTable("Should quarantine a device that cannot move",
		func(ctx SpecContext, props func() map[string]any) {
			secrets := MustSucceed(secretSvc.NewRetrieve().Count(ctx, db))
			certs := MustSucceed(certSvc.NewRetrieve().Count(ctx, db))
			dev := create(ctx, "mqtt", props())
			run(ctx)
			Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
			b, closer := MustSucceed2(db.Get([]byte("sy_device_quarantine/" + dev.Key)))
			DeferClose(closer)
			Expect(string(b)).To(ContainSubstring(dev.Key))
			Expect(deviceSvc.NewRetrieve().
				Where(device.MatchKeys(dev.Key)).
				Exists(ctx, db)).To(BeFalse())
			Expect(secretSvc.NewRetrieve().Count(ctx, db)).To(Equal(secrets))
			Expect(certSvc.NewRetrieve().Count(ctx, db)).To(Equal(certs))
		},
		Entry("undecodable properties", func() map[string]any {
			return map[string]any{"port": "high"}
		}),
		Entry("a bad port", func() map[string]any {
			return map[string]any{"port": 70000}
		}),
		Entry("a bad keep alive", func() map[string]any {
			return map[string]any{"keep_alive": 0}
		}),
		Entry("a cert file with no key file", func() map[string]any {
			return map[string]any{"cert_file": "/plant/client.pem"}
		}),
		Entry("a Sparkplug host ID with a slash", func() map[string]any {
			return map[string]any{"sparkplug": map[string]any{"host_id": "a/b"}}
		}),
		Entry("a Sparkplug group with a wildcard", func() map[string]any {
			return map[string]any{"sparkplug": map[string]any{"groups": []string{"#"}}}
		}),
		Entry("an empty Sparkplug group", func() map[string]any {
			return map[string]any{"sparkplug": map[string]any{"groups": []string{""}}}
		}),
		Entry("an unreadable CA file", func() map[string]any {
			return map[string]any{"secure": true, "ca_file": "/missing/ca.pem"}
		}),
		Entry("an unreadable key file", func() map[string]any {
			pem, _ := certtestutil.NewPair()
			return map[string]any{
				"secure":    true,
				"cert_file": write("client.pem", pem),
				"key_file":  "/missing/client.key",
			}
		}),
		Entry("a key that does not match", func() map[string]any {
			pem, _ := certtestutil.NewPair()
			_, other := certtestutil.NewPair()
			return map[string]any{
				"secure":    true,
				"cert_file": write("client.pem", pem),
				"key_file":  write("client.key", other),
			}
		}),
		Entry("a bad user name after a client certificate", func() map[string]any {
			pem, key := certtestutil.NewPair()
			return map[string]any{
				"username":  "a\x00b",
				"password":  "pw",
				"secure":    true,
				"cert_file": write("client.pem", pem),
				"key_file":  write("client.key", key),
			}
		}),
		Entry("a bad user name after a certificate", func() map[string]any {
			pem, _ := certtestutil.NewPair()
			return map[string]any{
				"username": "a\x00b",
				"password": "pw",
				"secure":   true,
				"ca_file":  write("ca.pem", pem),
			}
		}),
	)

	It("Should move each device once", func(ctx SpecContext) {
		dev := create(ctx, "MQTT", map[string]any{"username": "u", "password": "pw"})
		run(ctx)
		secrets := MustSucceed(secretSvc.NewRetrieve().Count(ctx, db))
		run(ctx)
		MustSucceed(retrieve(ctx, dev))
		Expect(secretSvc.NewRetrieve().Count(ctx, db)).To(Equal(secrets))
	})

	It("Should leave a device of another make alone", func(ctx SpecContext) {
		dev := create(ctx, "kafka", map[string]any{})
		run(ctx)
		Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
		Expect(db.Get([]byte("sy_device_quarantine/" + dev.Key))).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should delete each moved device from legacy", func(ctx SpecContext) {
		dev := create(ctx, "mqtt", map[string]any{})
		run(ctx)
		MustSucceed(retrieve(ctx, dev))
		Expect(deviceSvc.NewRetrieve().
			Where(device.MatchKeys(dev.Key)).
			Exists(ctx, db)).To(BeFalse())
	})

	Describe("Task configs", func() {
		readBroker := func(ctx SpecContext, key uuid.UUID) *broker.Key {
			GinkgoHelper()
			var cfg mqtt.ReadConfig
			Expect(gorp.NewRetrieve[uuid.UUID, mqtt.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, mqtt.ReadConfig](key)).
				Entry(&cfg).
				Exec(ctx, db)).To(Succeed())
			return cfg.Device
		}
		writeBroker := func(ctx SpecContext, key uuid.UUID) *broker.Key {
			GinkgoHelper()
			var cfg mqtt.WriteConfig
			Expect(gorp.NewRetrieve[uuid.UUID, mqtt.WriteConfig]().
				Where(gorp.MatchKeys[uuid.UUID, mqtt.WriteConfig](key)).
				Entry(&cfg).
				Exec(ctx, db)).To(Succeed())
			return cfg.Device
		}
		edgeBroker := func(ctx SpecContext, key uuid.UUID) *broker.Key {
			GinkgoHelper()
			var cfg mqtt.EdgeConfig
			Expect(gorp.NewRetrieve[uuid.UUID, mqtt.EdgeConfig]().
				Where(gorp.MatchKeys[uuid.UUID, mqtt.EdgeConfig](key)).
				Entry(&cfg).
				Exec(ctx, db)).To(Succeed())
			return cfg.Device
		}
		// store stores a read, a write, and an edge config on the broker of dev.
		store := func(ctx SpecContext, dev device.Device) (uuid.UUID, uuid.UUID, uuid.UUID) {
			GinkgoHelper()
			key := device.TypedKey(dev.Key)
			var (
				r mqtt.ReadConfig
				w mqtt.WriteConfig
				e mqtt.EdgeConfig
			)
			r.Key, r.Device = uuid.New(), &key
			w.Key, w.Device = uuid.New(), &key
			e.Key, e.Device = uuid.New(), &key
			Expect(gorp.WrapWriter[uuid.UUID, mqtt.ReadConfig](db).Set(ctx, r)).
				To(Succeed())
			Expect(gorp.WrapWriter[uuid.UUID, mqtt.WriteConfig](db).Set(ctx, w)).
				To(Succeed())
			Expect(gorp.WrapWriter[uuid.UUID, mqtt.EdgeConfig](db).Set(ctx, e)).
				To(Succeed())
			return r.Key, w.Key, e.Key
		}

		It("Should keep the broker of a config whose device moved",
			func(ctx SpecContext) {
				dev := create(ctx, "mqtt", map[string]any{})
				r, w, e := store(ctx, dev)
				run(ctx)
				key := device.TypedKey(dev.Key)
				Expect(readBroker(ctx, r)).To(Equal(&key))
				Expect(writeBroker(ctx, w)).To(Equal(&key))
				Expect(edgeBroker(ctx, e)).To(Equal(&key))
			},
		)

		It("Should clear the broker of a config whose device did not move",
			func(ctx SpecContext) {
				dev := create(ctx, "mqtt", map[string]any{"port": 70000})
				r, w, e := store(ctx, dev)
				run(ctx)
				Expect(readBroker(ctx, r)).To(BeNil())
				Expect(writeBroker(ctx, w)).To(BeNil())
				Expect(edgeBroker(ctx, e)).To(BeNil())
			},
		)
	})
})
