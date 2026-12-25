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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("DeviceMigration", func() {
	var rackKey rack.Key
	BeforeEach(func(ctx SpecContext) {
		r := rack.Rack{
			Name:         "MQTT",
			Integrations: []rack.Integration{broker.Integration},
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
			Location:   "broker.local",
			Make:       mk,
			Model:      "MQTT broker",
			Name:       "Plant",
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

	It("Should store the normal form of an address", func(ctx SpecContext) {
		dev := create(ctx, "mqtt", map[string]any{})
		dev.Location = "192.168.001.005"
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		run(ctx)
		Expect(MustSucceed(retrieve(ctx, dev)).Address.Host).
			To(BeEquivalentTo("192.168.1.5"))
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
		Expect(f.Path).To(Equal(path))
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

	It("Should trust only a CA file that cannot be read", func(ctx SpecContext) {
		b := move(ctx, map[string]any{"secure": true, "ca_file": "/missing/ca.pem"})
		ca, ok := asTLS(b).ServerTrust.Variant.(tls.CertificateAuthorityServerTrust)
		Expect(ok).To(BeTrue())
		var c certificate.Certificate
		Expect(certSvc.NewRetrieve().
			Where(certificate.MatchKeys(ca.Certificate)).
			Entry(&c).
			Exec(ctx, db)).To(Succeed())
		f, ok := c.Variant.(certificate.FileCertificate)
		Expect(ok).To(BeTrue())
		Expect(f.Path).To(Equal("/missing/ca.pem"))
	})

	DescribeTable(
		"Should move a broker without a client certificate that it cannot use",
		func(ctx SpecContext, files func() (cert, key string)) {
			cert, key := files()
			certs := MustSucceed(certSvc.NewRetrieve().Count(ctx, db))
			dev := create(ctx, "mqtt", map[string]any{
				"secure":    true,
				"ca_file":   "/plant/ca.pem",
				"cert_file": cert,
				"key_file":  key,
			})
			run(ctx)
			t := asTLS(MustSucceed(retrieve(ctx, dev)))
			Expect(t.ClientCertificate).To(BeNil())
			Expect(t.ServerTrust.Variant).
				To(BeAssignableToTypeOf(tls.CertificateAuthorityServerTrust{}))
			Expect(certSvc.NewRetrieve().Count(ctx, db)).To(Equal(certs + 1))
			var all []status.Status[any]
			Expect(statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).
				To(Succeed())
			Expect(all).To(ContainElement(And(
				HaveField("Name", dev.Name),
				HaveField("Message", "Client certificate not moved in the update"),
				HaveField("Description", And(
					ContainSubstring("`"+cert+"`"),
					ContainSubstring("`"+key+"`"),
				)),
			)))
		},
		Entry("no key file", func() (string, string) {
			return "/plant/client.pem", ""
		}),
		Entry("an unreadable key file", func() (string, string) {
			pem, _ := certtestutil.NewPair()
			return write("client.pem", pem), "/missing/client.key"
		}),
		Entry("a key that does not match", func() (string, string) {
			pem, _ := certtestutil.NewPair()
			_, other := certtestutil.NewPair()
			return write("client.pem", pem), write("client.key", other)
		}),
	)

	DescribeTable("Should drop a device that cannot move",
		func(ctx SpecContext, props func() map[string]any) {
			secrets := MustSucceed(secretSvc.NewRetrieve().Count(ctx, db))
			certs := MustSucceed(certSvc.NewRetrieve().Count(ctx, db))
			dev := create(ctx, "mqtt", props())
			run(ctx)
			Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
			Expect(deviceSvc.NewRetrieve().
				Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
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
		Entry("a Sparkplug host ID with a slash", func() map[string]any {
			return map[string]any{"sparkplug": map[string]any{"host_id": "a/b"}}
		}),
		Entry("a Sparkplug group with a wildcard", func() map[string]any {
			return map[string]any{"sparkplug": map[string]any{"groups": []string{"#"}}}
		}),
		Entry("an empty Sparkplug group", func() map[string]any {
			return map[string]any{"sparkplug": map[string]any{"groups": []string{""}}}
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

	It("Should keep the group of a device", func(ctx SpecContext) {
		g := group.Group{
			Key:    uuid.New(),
			Name:   "Brokers",
			Parent: new(rackKey.ResourceID()),
			Scope:  resource.TypeDevice,
		}
		dev := device.Device{
			Key:        uuid.New().String(),
			Rack:       rackKey,
			Location:   "broker.local",
			Make:       "MQTT",
			Model:      "MQTT broker",
			Name:       "Plant",
			Properties: map[string]any{"username": "u", "password": "pw"},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := gorp.NewCreate[group.Key, *group.Group]().
				Entry(&g).
				Exec(ctx, tx); err != nil {
				return err
			}
			dev.Group = &g.Key
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		run(ctx)
		Expect(MustSucceed(retrieve(ctx, dev)).Group).To(Equal(&g.Key))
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
			Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
			Exists(ctx, db)).To(BeFalse())
	})

	Describe("Task configs", func() {
		readBroker := func(ctx SpecContext, key uuid.UUID) *broker.Key {
			GinkgoHelper()
			var cfg mqtt.ReadConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *mqtt.ReadConfig](key)), &cfg).
				Exec(ctx, db)).To(Succeed())
			return cfg.Device
		}
		writeBroker := func(ctx SpecContext, key uuid.UUID) *broker.Key {
			GinkgoHelper()
			var cfg mqtt.WriteConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.WriteConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *mqtt.WriteConfig](key)), &cfg).
				Exec(ctx, db)).To(Succeed())
			return cfg.Device
		}
		edgeBroker := func(ctx SpecContext, key uuid.UUID) *broker.Key {
			GinkgoHelper()
			var cfg mqtt.EdgeConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.EdgeConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *mqtt.EdgeConfig](key)), &cfg).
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
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.ReadConfig](db).Set(ctx, &r)).
				To(Succeed())
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.WriteConfig](db).Set(ctx, &w)).
				To(Succeed())
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.EdgeConfig](db).Set(ctx, &e)).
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

	Describe("Bindings", func() {
		var (
			m       icd.Message
			ic      icd.ICD
			data    []channel.Channel
			cmd     channel.Channel
			dev     device.Device
			key     broker.Key
			virtual channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			m = jsonMessage(
				"m",
				nil,
				jsonField("speed", "/speed", icd.FloatJSONField{}),
			)
			ic = createICD(ctx, m)
			data = createChannels(ctx, telem.Float64T, telem.Float64T)
			cmd = createVirtual(ctx, telem.Float64T)
			virtual = createVirtual(ctx, telem.Float64T)
			dev = create(ctx, "mqtt", map[string]any{})
			key = device.TypedKey(dev.Key)
		})

		plainEntry := func(topic string, ch channel.Channel) mqtt.ReadEntry {
			return mqtt.ReadEntry{Variant: mqtt.PlainReadEntry{
				Topic: topic,
				ICD:   ic.Key,
				Messages: []icd.ReadMessage{
					{
						Message: m.Key,
						Bindings: []icd.ReadBinding{
							{Field: fieldKey(m, 0), Channel: ch.Key()},
						},
					},
				},
			}}
		}
		storeRead := func(
			ctx SpecContext,
			owner *broker.Key,
			entries ...mqtt.ReadEntry,
		) uuid.UUID {
			GinkgoHelper()
			cfg := mqtt.ReadConfig{Key: uuid.New(), Device: owner, Entries: entries}
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.ReadConfig](db).Set(ctx, &cfg)).
				To(Succeed())
			return cfg.Key
		}

		It("Should copy the bound fields of read, write, and edge tasks", func(
			ctx SpecContext,
		) {
			storeRead(ctx, &key, plainEntry("plant/a", data[0]), mqtt.ReadEntry{
				Variant: mqtt.SparkplugReadEntry{
					Group: "g", EdgeNode: "n", Tag: "t", Channel: data[1].Key(),
				},
			})
			w := mqtt.WriteConfig{
				Key:    uuid.New(),
				Device: &key,
				Targets: []mqtt.WriteTarget{
					{Variant: mqtt.PlainWriteTarget{
						Topic: "plant/cmd",
						ICD:   ic.Key,
						Message: icd.WriteMessage{
							Message: m.Key,
							Bindings: []icd.WriteBinding{
								{Variant: icd.ChannelWriteBinding{
									WriteBaseBinding: icd.WriteBaseBinding{
										Field: fieldKey(m, 0),
									},
									Channel: cmd.Key(),
								}},
							},
						},
					}},
					{Variant: mqtt.SparkplugWriteTarget{
						Group: "g", EdgeNode: "n", Tag: "w",
						Command: mqtt.WriteCommand{
							Variant: mqtt.ChannelWriteCommand{Channel: cmd.Key()},
						},
					}},
				},
			}
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.WriteConfig](db).Set(ctx, &w)).
				To(Succeed())
			e := mqtt.EdgeConfig{
				Key:      uuid.New(),
				Device:   &key,
				Group:    "g",
				EdgeNode: "n",
				Tags: []mqtt.EdgeTag{
					{
						Name: "valve",
						Command: mqtt.EdgeCommand{
							Variant: mqtt.ChannelEdgeCommand{Channel: virtual.Key()},
						},
					},
					{
						Name: "off",
						Command: mqtt.EdgeCommand{
							Variant: mqtt.ChannelEdgeCommand{Channel: virtual.Key()},
						},
						Disabled: true,
					},
				},
			}
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.EdgeConfig](db).Set(ctx, &e)).
				To(Succeed())
			run(ctx)
			b := MustSucceed(retrieve(ctx, dev))
			Expect(b.Reads).To(ConsistOf(
				broker.Read{Variant: broker.PlainRead{
					Topic:   "plant/a",
					Message: m.Key,
					Pointer: "/speed",
					Channel: data[0].Key(),
				}},
				broker.Read{Variant: broker.SparkplugRead{
					Group: "g", EdgeNode: "n", Tag: "t",
					Channel: data[1].Key(),
				}},
			))
			Expect(b.Writes).To(ConsistOf(
				broker.Write{Variant: broker.PlainWrite{
					Topic: "plant/cmd", Field: fieldKey(m, 0), Channel: cmd.Key(),
				}},
				broker.Write{Variant: broker.SparkplugWrite{
					Group: "g", EdgeNode: "n", Tag: "w", Channel: cmd.Key(),
				}},
			))
			Expect(b.EdgeCommands).To(ConsistOf(broker.EdgeCommand{
				Group: "g", EdgeNode: "n", Tag: "valve", Channel: virtual.Key(),
			}))
		})

		It("Should name the task in the refusal to delete a channel that both a task "+
			"and its moved broker bind", func(ctx SpecContext) {
			task := storeRead(ctx, &key, plainEntry("plant/a", data[0]))
			run(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, data[0].Key(), false)
			})).To(MatchError(gorp.RestrictError{
				Target:    gorp.NewTarget("channel", data[0].Key()),
				Holder:    gorp.NewTarget("mqtt_read_config", task),
				Reference: "entries.messages.bindings.channel",
			}))
		})

		It("Should keep a read of a virtual channel", func(ctx SpecContext) {
			storeRead(ctx, &key, plainEntry("plant/a", virtual))
			run(ctx)
			reads := MustSucceed(retrieve(ctx, dev)).Reads
			Expect(reads).To(HaveLen(1))
			Expect(reads[0].Variant).To(HaveField("Channel", virtual.Key()))
		})

		It("Should drop a read of a channel that does not exist", func(
			ctx SpecContext,
		) {
			gone := createVirtual(ctx, telem.Float64T)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, gone.Key(), false)
			})).To(Succeed())
			storeRead(ctx, &key, plainEntry("plant/a", gone))
			run(ctx)
			Expect(MustSucceed(retrieve(ctx, dev)).Reads).To(BeEmpty())
		})

		It("Should keep the first of two reads of the same place", func(
			ctx SpecContext,
		) {
			storeRead(ctx, &key, plainEntry("plant/a", data[0]))
			storeRead(ctx, &key, plainEntry("plant/a", data[1]))
			run(ctx)
			reads := MustSucceed(retrieve(ctx, dev)).Reads
			Expect(reads).To(HaveLen(1))
		})

		It("Should keep the first of two reads of one channel", func(
			ctx SpecContext,
		) {
			storeRead(ctx, &key, plainEntry("plant/a", data[0]))
			storeRead(ctx, &key, plainEntry("plant/b", data[0]))
			run(ctx)
			Expect(MustSucceed(retrieve(ctx, dev)).Reads).To(HaveLen(1))
		})

		storeWrite := func(ctx SpecContext, targets ...mqtt.WriteTarget) {
			GinkgoHelper()
			cfg := mqtt.WriteConfig{Key: uuid.New(), Device: &key, Targets: targets}
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.WriteConfig](db).Set(ctx, &cfg)).
				To(Succeed())
		}
		storeEdge := func(ctx SpecContext, tags ...mqtt.EdgeTag) {
			GinkgoHelper()
			cfg := mqtt.EdgeConfig{
				Key: uuid.New(), Device: &key, Group: "g", EdgeNode: "n", Tags: tags,
			}
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.EdgeConfig](db).Set(ctx, &cfg)).
				To(Succeed())
		}
		sparkplugTarget := func(ch channel.Channel) mqtt.WriteTarget {
			return mqtt.WriteTarget{Variant: mqtt.SparkplugWriteTarget{
				Group: "g", EdgeNode: "n", Tag: "w",
				Command: mqtt.WriteCommand{
					Variant: mqtt.ChannelWriteCommand{Channel: ch.Key()},
				},
			}}
		}

		It("Should keep the first of two writes of the same place", func(
			ctx SpecContext,
		) {
			other := createVirtual(ctx, telem.Float64T)
			storeWrite(ctx, sparkplugTarget(cmd))
			storeWrite(ctx, sparkplugTarget(other))
			run(ctx)
			Expect(MustSucceed(retrieve(ctx, dev)).Writes).To(HaveLen(1))
		})

		It("Should keep the first of two edge commands of the same tag", func(
			ctx SpecContext,
		) {
			other := createVirtual(ctx, telem.Float64T)
			storeEdge(
				ctx,
				mqtt.EdgeTag{
					Name: "valve",
					Command: mqtt.EdgeCommand{
						Variant: mqtt.ChannelEdgeCommand{Channel: virtual.Key()},
					},
				},
			)
			storeEdge(
				ctx,
				mqtt.EdgeTag{
					Name: "valve",
					Command: mqtt.EdgeCommand{
						Variant: mqtt.ChannelEdgeCommand{Channel: other.Key()},
					},
				},
			)
			run(ctx)
			Expect(MustSucceed(retrieve(ctx, dev)).EdgeCommands).To(HaveLen(1))
		})

		It("Should copy no disabled write target and no unbound read field", func(
			ctx SpecContext,
		) {
			disabled := mqtt.PlainWriteTarget{
				Disabled: true,
				Topic:    "plant/cmd",
				ICD:      ic.Key,
				Message: icd.WriteMessage{
					Message: m.Key,
					Bindings: []icd.WriteBinding{{Variant: icd.ChannelWriteBinding{
						WriteBaseBinding: icd.WriteBaseBinding{Field: fieldKey(m, 0)},
						Channel:          cmd.Key(),
					}}},
				},
			}
			storeWrite(ctx, mqtt.WriteTarget{Variant: disabled})
			storeRead(ctx, &key, plainEntry("plant/a", channel.Channel{}))
			run(ctx)
			b := MustSucceed(retrieve(ctx, dev))
			Expect(b.Writes).To(BeEmpty())
			Expect(b.Reads).To(BeEmpty())
		})

		It("Should bind each command channel that the device stores and no target has "+
			"to the whole message of its topic", func(ctx SpecContext) {
			off := createVirtual(ctx, telem.Float64T)
			dev.Properties = map[string]any{"write": map[string]any{
				"plant/setPoint": virtual.Key(),
				"plant/cmd":      cmd.Key(),
				"plant/off":      off.Key(),
				"plant/gone":     999999,
				"plant/+":        data[0].Key(),
				"spBv1.0/g/n//w": data[1].Key(),
			}}
			Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
				To(Succeed())
			target := func(topic string, ch channel.Channel) mqtt.PlainWriteTarget {
				return mqtt.PlainWriteTarget{
					Topic: topic,
					ICD:   ic.Key,
					Message: icd.WriteMessage{
						Message: m.Key,
						Bindings: []icd.WriteBinding{{
							Variant: icd.ChannelWriteBinding{
								WriteBaseBinding: icd.WriteBaseBinding{
									Field: fieldKey(m, 0),
								},
								Channel: ch.Key(),
							},
						}},
					},
				}
			}
			disabled := target("plant/off", off)
			disabled.Disabled = true
			storeWrite(
				ctx,
				mqtt.WriteTarget{Variant: target("plant/cmd", cmd)},
				mqtt.WriteTarget{Variant: disabled},
			)
			run(ctx)
			Expect(MustSucceed(retrieve(ctx, dev)).Writes).To(HaveExactElements(
				broker.Write{Variant: broker.PlainWrite{
					Topic:   "plant/cmd",
					Field:   fieldKey(m, 0),
					Channel: cmd.Key(),
				}},
				broker.Write{Variant: broker.MessageWrite{
					Topic:   "plant/setPoint",
					Channel: virtual.Key(),
				}},
			))
		})

		It("Should bind a channel to each topic that it had when no target has it",
			func(ctx SpecContext) {
				// A v0.62.1 Console kept the old topic of a target that a person
				// edited.
				dev.Properties = map[string]any{"write": map[string]any{
					"plant/new": virtual.Key(),
					"plant/old": virtual.Key(),
				}}
				Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
					To(Succeed())
				run(ctx)
				whole := func(topic string) broker.Write {
					return broker.Write{Variant: broker.MessageWrite{
						Topic:   topic,
						Channel: virtual.Key(),
					}}
				}
				Expect(MustSucceed(retrieve(ctx, dev)).Writes).
					To(HaveExactElements(whole("plant/new"), whole("plant/old")))
			})

		It("Should keep the stored reads of a device whose stored writes do not decode",
			func(ctx SpecContext) {
				dev.Properties = map[string]any{
					"read": map[string]any{
						"plant/a#" + m.Key.String(): map[string]any{
							"channels": map[string]any{"/off": data[1].Key()},
						},
					},
					"write": "none",
				}
				Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
					To(Succeed())
				storeRead(ctx, &key, plainEntry("plant/a", data[0]))
				run(ctx)
				read := func(pointer payload.Pointer, ch channel.Channel) broker.Read {
					return broker.Read{Variant: broker.PlainRead{
						Topic:   "plant/a",
						Message: m.Key,
						Pointer: pointer,
						Channel: ch.Key(),
					}}
				}
				b := MustSucceed(retrieve(ctx, dev))
				Expect(b.Reads).To(HaveExactElements(
					read("/speed", data[0]), read("/off", data[1]),
				))
				Expect(b.Writes).To(BeEmpty())
			})

		It("Should keep the stored writes of a device whose stored reads do not decode",
			func(ctx SpecContext) {
				dev.Properties = map[string]any{
					"read":  "none",
					"write": map[string]any{"plant/cmd": cmd.Key()},
				}
				Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
					To(Succeed())
				run(ctx)
				b := MustSucceed(retrieve(ctx, dev))
				Expect(b.Reads).To(BeEmpty())
				Expect(b.Writes).To(HaveExactElements(broker.Write{
					Variant: broker.MessageWrite{
						Topic:   "plant/cmd",
						Channel: cmd.Key(),
					},
				}))
			})

		DescribeTable("Should warn with no value of stored channels that do not decode",
			func(ctx SpecContext, kind string) {
				dev.Properties = map[string]any{kind: "hunter2"}
				Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
					To(Succeed())
				core, logs := observer.New(zapcore.WarnLevel)
				ins := alamos.New("mqtt", alamos.WithLogger(MustSucceed(
					alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
				)))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return mqttSvc.DeviceMigration(deviceSvc).Run(ctx, tx, ins)
				})).To(Succeed())
				entries := logs.FilterMessage(
					"dropped the stored channels of an MQTT device that do not decode",
				).All()
				Expect(entries).To(HaveLen(1))
				Expect(entries[0].ContextMap()).To(Equal(map[string]any{
					"key": dev.Key, "name": dev.Name, "binding": kind,
				}))
			},
			Entry("for the reads", "read"),
			Entry("for the writes", "write"),
		)

		DescribeTable("Should give the broker the channels that the device stores",
			func(ctx SpecContext, disabled bool) {
				idx := createChannels(ctx, telem.TimestampT)[0]
				off := jsonMessage(
					"off", nil, jsonField("level", "/level", icd.FloatJSONField{}),
				)
				source := func(channels map[string]any) map[string]any {
					return map[string]any{"index": idx.Key(), "channels": channels}
				}
				dev.Properties = map[string]any{"read": map[string]any{
					"plant/a#" + m.Key.String(): source(map[string]any{
						"/speed":    data[0].Key(),
						"/maxLevel": data[1].Key(),
						"/ts":       idx.Key(),
						"/gone":     999999,
					}),
					// The message has its own key, so this gives nothing.
					"plant/a": source(map[string]any{"/old": cmd.Key()}),
					// A second source of the channel of a task.
					"plant/b#" + off.Key.String(): source(map[string]any{
						"/speed": data[0].Key(), "/level": virtual.Key(),
					}),
					"spBv1.0/g/n//t": source(map[string]any{"": cmd.Key()}),
				}}
				Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
					To(Succeed())
				entry, ok := plainEntry("plant/a", data[0]).
					Variant.(mqtt.PlainReadEntry)
				Expect(ok).To(BeTrue())
				entry.Disabled = disabled
				storeRead(ctx, &key, mqtt.ReadEntry{Variant: entry})
				run(ctx)
				reads := MustSucceed(retrieve(ctx, dev)).Reads
				got := make([]broker.PlainRead, len(reads))
				for i, r := range reads {
					got[i], ok = r.Variant.(broker.PlainRead)
					Expect(ok).To(BeTrue())
				}
				Expect(got).To(ConsistOf(
					broker.PlainRead{
						Topic:   "plant/a",
						Message: m.Key,
						Pointer: "/speed",
						Channel: data[0].Key(),
					},
					broker.PlainRead{
						Topic:   "plant/a",
						Message: m.Key,
						Pointer: "/maxLevel",
						Channel: data[1].Key(),
					},
					broker.PlainRead{
						Topic:   "plant/b",
						Message: off.Key,
						Pointer: "/level",
						Channel: virtual.Key(),
					},
				))
			},
			Entry("for the disabled fields of an enabled entry", false),
			Entry("for a disabled entry", true),
		)

		// The v0.61 Console stored the channels of a topic under the bare topic.
		DescribeTable(
			"Should give the broker the channels that the device stores by topic",
			func(ctx SpecContext, disabled, binds bool) {
				dev.Properties = map[string]any{"read": map[string]any{
					"plant/a": map[string]any{"index": 0, "channels": map[string]any{
						"/speed":    data[0].Key(),
						"/maxLevel": data[1].Key(),
					}},
					"spBv1.0/g/n//t": map[string]any{
						"index": 0, "channels": map[string]any{"": cmd.Key()},
					},
				}}
				Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
					To(Succeed())
				entry, ok := plainEntry("plant/a", data[0]).
					Variant.(mqtt.PlainReadEntry)
				Expect(ok).To(BeTrue())
				entry.Disabled = disabled
				first := icd.ReadMessage{Message: uuid.New()}
				owner := entry.Messages[0]
				if !binds {
					owner = first
					entry.Messages[0].Bindings = nil
				}
				entry.Messages = append([]icd.ReadMessage{first}, entry.Messages...)
				storeRead(ctx, &key, mqtt.ReadEntry{Variant: entry})
				run(ctx)
				read := func(pointer payload.Pointer, ch channel.Channel) broker.Read {
					return broker.Read{Variant: broker.PlainRead{
						Topic:   "plant/a",
						Message: owner.Message,
						Pointer: pointer,
						Channel: ch.Key(),
					}}
				}
				Expect(MustSucceed(retrieve(ctx, dev)).Reads).To(ConsistOf(
					read("/speed", data[0]), read("/maxLevel", data[1]),
				))
			},
			Entry("in the message of an enabled entry that binds one", false, true),
			Entry("in the message of a disabled entry that binds one", true, true),
			Entry("in the first message when none binds one", true, false),
		)

		It("Should copy no read of a config with no broker", func(ctx SpecContext) {
			storeRead(ctx, nil, plainEntry("plant/a", data[0]))
			run(ctx)
			Expect(MustSucceed(retrieve(ctx, dev)).Reads).To(BeEmpty())
		})
	})
})
