// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package broker_test

import (
	"context"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		stat       *status.Service
		rackSvc    *rack.Service
		secrets    *secret.Service
		certs      *certificate.Service
		channelSvc *channel.Service
		svc        *broker.Service
		tx         gorp.Tx
		ch         channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		groups := MustOpen(group.OpenService(
			ctx,
			group.ServiceConfig{DB: db, NameRules: channeltestutil.NameRules()},
		))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		}))
		secrets = secrettestutil.OpenService(
			ctx,
			db,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		certs = MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
			DB:      db,
			Secret:  secrets,
			Status:  stat,
			Rack:    rackSvc.EmbeddedKey,
			HostKey: 1,
		}))
		svc = MustOpen(broker.OpenService(ctx, broker.ServiceConfig{
			DB:          db,
			Status:      stat,
			Secret:      secrets,
			Certificate: certs,
			Rack:        rackSvc,
		}))
		channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  stat,
			Group:   groups,
		}))
		tx = DeferClose(db.OpenTx())
		channels := make([]channel.Channel, 4)
		for i := range channels {
			channels[i] = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
		}
		Expect(channelSvc.NewWriter(tx).CreateMany(ctx, &channels)).To(Succeed())
		ch = channel.KeysFromChannels(channels)
		Expect(rackSvc.NewWriter(tx).Apply(
			ctx,
			rackSvc.EmbeddedKey,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: []string{broker.Integration},
			}),
		)).To(Succeed())
	})

	createRack := func(ctx context.Context, integrations ...string) rack.Key {
		GinkgoHelper()
		r := rack.Rack{Name: "Other", Integrations: integrations}
		Expect(rackSvc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
		return r.Key
	}
	newBroker := func() broker.Broker {
		var b broker.Broker
		b.SetDefaults()
		b.Rack = rackSvc.EmbeddedKey
		b.Name = "Plant Broker"
		b.Address = net.Address{Host: "mqtt.example.com"}
		return b
	}
	plainRead := func(topic, pointer string, message uuid.UUID) broker.Read {
		return broker.Read{Variant: broker.PlainRead{
			Topic:   topic,
			Message: message,
			Pointer: pointer,
			Index:   ch[0],
			Channel: ch[1],
		}}
	}
	sparkplugRead := func(device, tag string) broker.Read {
		return broker.Read{Variant: broker.SparkplugRead{
			Group:    "Plant",
			EdgeNode: "Line1",
			Device:   device,
			Tag:      tag,
			Index:    ch[0],
			Channel:  ch[1],
		}}
	}
	plainWrite := func(topic string, field uuid.UUID) broker.Write {
		return broker.Write{Variant: broker.PlainWrite{
			Topic:   topic,
			Field:   field,
			Channel: ch[2],
		}}
	}
	sparkplugWrite := func(tag string) broker.Write {
		return broker.Write{Variant: broker.SparkplugWrite{
			Group:    "Plant",
			EdgeNode: "Line1",
			Tag:      tag,
			Channel:  ch[2],
		}}
	}
	edgeCommand := func(tag string) broker.EdgeCommand {
		return broker.EdgeCommand{
			Group:    "Plant",
			EdgeNode: "Synnax",
			Tag:      tag,
			Channel:  ch[3],
		}
	}
	createSecret := func(ctx context.Context) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Broker password"},
		}}
		Expect(secrets.NewWriter(tx).Create(ctx, &s, []byte("hunter2"))).To(Succeed())
		return s.Base().Key
	}
	createFileSecret := func(ctx context.Context, r rack.Key) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.FileSecret{
			Base:     secret.Base{Name: "Broker password file"},
			Filename: "password.txt",
			Rack:     r,
		}}
		Expect(secrets.NewWriter(tx).Create(ctx, &s, nil)).To(Succeed())
		return s.Base().Key
	}
	username := func(password secret.Key) broker.Auth {
		return broker.Auth{Variant: broker.UsernameAuth{
			Username: "admin",
			Password: &password,
		}}
	}
	createFileCertificate := func(
		ctx context.Context,
		r rack.Key,
		privateKey bool,
	) certificate.Key {
		GinkgoHelper()
		f := certificate.FileCertificate{
			Name: "Broker CA",
			Path: "/certs/ca.pem",
			Rack: r,
		}
		if privateKey {
			f.PrivateKeyFile = new("client.pem")
		}
		c := certificate.Certificate{Variant: f}
		Expect(certs.NewWriter(tx).Create(ctx, &c, nil)).To(Succeed())
		return c.Base().Key
	}
	transport := func(ca, client *certificate.Key) tls.Transport {
		t := tls.TLS{
			ServerTrust:       tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			ClientCertificate: client,
		}
		if ca != nil {
			t.ServerTrust.Variant = tls.CertificateAuthorityServerTrust{
				Certificate: *ca,
			}
		}
		return tls.Transport{Variant: tls.TLSTransport{TLS: t}}
	}
	create := func(ctx context.Context) broker.Broker {
		GinkgoHelper()
		b := newBroker()
		Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
		return b
	}
	retrieve := func(ctx context.Context, key broker.Key) broker.Broker {
		GinkgoHelper()
		var b broker.Broker
		Expect(svc.NewRetrieve().
			Where(broker.MatchKeys(key)).
			Entry(&b).
			Exec(ctx, tx)).To(Succeed())
		return b
	}
	retrieveStatus := func(ctx context.Context, key broker.Key) broker.Status {
		GinkgoHelper()
		var s broker.Status
		Expect(stat.NewRetrieve[broker.StatusDetails]().
			Where(status.MatchOwners[broker.StatusDetails](broker.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*broker.ServiceConfig)) {
				cfg := broker.ServiceConfig{
					DB:          db,
					Status:      stat,
					Secret:      secrets,
					Certificate: certs,
					Rack:        rackSvc,
				}
				unset(&cfg)
				Expect(broker.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *broker.ServiceConfig) { c.DB = nil }),
			Entry("status", "status", func(c *broker.ServiceConfig) { c.Status = nil }),
			Entry("secret", "secret", func(c *broker.ServiceConfig) { c.Secret = nil }),
			Entry("certificate", "certificate", func(c *broker.ServiceConfig) {
				c.Certificate = nil
			}),
			Entry("rack", "rack", func(c *broker.ServiceConfig) { c.Rack = nil }),
		)

		It("Should let a later config override an earlier one", func() {
			cfg := broker.ServiceConfig{DB: db}.Override(broker.ServiceConfig{
				Status:      stat,
				Secret:      secrets,
				Certificate: certs,
				Rack:        rackSvc,
			})
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Rack).To(BeIdenticalTo(rackSvc))
			Expect(cfg.Validate()).To(Succeed())
		})
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[broker.Key]{
				Keys: []broker.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("Channels", func() {
		It("Should reject a binding to a missing channel", func(ctx SpecContext) {
			b := newBroker()
			b.Writes = []broker.Write{{Variant: broker.PlainWrite{
				Topic:   "plant/valve",
				Field:   uuid.New(),
				Channel: 99999,
			}}}
			Expect(svc.NewWriter(tx).Create(ctx, &b)).
				To(MatchError(ContainSubstring("channel 99999 does not exist")))
		})

		DescribeTable("Should keep a channel that a broker binds from being deleted",
			func(ctx SpecContext, bind func(b *broker.Broker) channel.Key) {
				b := newBroker()
				key := bind(&b)
				Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
				Expect(channelSvc.NewWriter(tx).Delete(ctx, key, false)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"because mqtt_broker %s references it",
						b.Key,
					)),
				))
			},
			Entry("a plain read index", func(b *broker.Broker) channel.Key {
				b.Reads = []broker.Read{plainRead("plant/temp", "/t", uuid.New())}
				return ch[0]
			}),
			Entry("a plain read channel", func(b *broker.Broker) channel.Key {
				b.Reads = []broker.Read{plainRead("plant/temp", "/t", uuid.New())}
				return ch[1]
			}),
			Entry("a Sparkplug read index", func(b *broker.Broker) channel.Key {
				b.Reads = []broker.Read{sparkplugRead("", "Pressure")}
				return ch[0]
			}),
			Entry("a Sparkplug read channel", func(b *broker.Broker) channel.Key {
				b.Reads = []broker.Read{sparkplugRead("", "Pressure")}
				return ch[1]
			}),
			Entry("a plain write channel", func(b *broker.Broker) channel.Key {
				b.Writes = []broker.Write{plainWrite("plant/valve", uuid.New())}
				return ch[2]
			}),
			Entry("a Sparkplug write channel", func(b *broker.Broker) channel.Key {
				b.Writes = []broker.Write{sparkplugWrite("Speed")}
				return ch[2]
			}),
			Entry("an edge command channel", func(b *broker.Broker) channel.Key {
				b.EdgeCommands = []broker.EdgeCommand{edgeCommand("Setpoint")}
				return ch[3]
			}),
		)
	})

	Describe("Create", func() {
		It("Should mint a key, store the broker, and write a pending status", func(
			ctx SpecContext,
		) {
			b := create(ctx)
			Expect(b.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, b.Key)).To(Equal(b))
			st := retrieveStatus(ctx, b.Key)
			Expect(st.Variant).To(Equal(status.VariantInfo))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Name).To(Equal(b.Name))
			Expect(st.Details.Broker).To(Equal(b.Key))
			Expect(st.Details.Rack).To(Equal(b.Rack))
			Expect(st.Details.Connected).To(BeFalse())
		})

		It("Should keep a caller-set key", func(ctx SpecContext) {
			b := newBroker()
			b.Key = uuid.New()
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			Expect(retrieve(ctx, b.Key).Key).To(Equal(b.Key))
		})

		It("Should refuse a key that a stored broker holds", func(ctx SpecContext) {
			b := create(ctx)
			again := newBroker()
			again.Key = b.Key
			again.Name = "Other Broker"
			Expect(svc.NewWriter(tx).Create(ctx, &again)).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, b.Key).Name).To(Equal(b.Name))
		})

		It("Should store every kind of binding", func(ctx SpecContext) {
			b := newBroker()
			b.Sparkplug = broker.Sparkplug{
				Mode: broker.SparkplugMode{
					Variant: broker.PrimarySparkplugMode{HostID: "scada"},
				},
				Groups: []string{"Plant"},
			}
			b.Reads = []broker.Read{
				plainRead("plant/temp", "/t", uuid.New()),
				sparkplugRead("", "Pressure"),
			}
			b.Writes = []broker.Write{
				plainWrite("plant/valve", uuid.New()),
				sparkplugWrite("Speed"),
			}
			b.EdgeCommands = []broker.EdgeCommand{edgeCommand("Setpoint")}
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			Expect(retrieve(ctx, b.Key)).To(Equal(b))
		})

		It("Should accept bindings that differ in one part of their key", func(
			ctx SpecContext,
		) {
			b := newBroker()
			message := uuid.New()
			b.Reads = []broker.Read{
				plainRead("plant/temp", "/t", message),
				plainRead("plant/temp", "/p", message),
				plainRead("plant/temp", "/t", uuid.New()),
				plainRead("plant/other", "/t", message),
				sparkplugRead("", "Pressure"),
				sparkplugRead("Pump", "Pressure"),
			}
			field := uuid.New()
			b.Writes = []broker.Write{
				plainWrite("plant/valve", field),
				plainWrite("plant/valve", uuid.New()),
				plainWrite("plant/pump", field),
				sparkplugWrite("Speed"),
				sparkplugWrite("Mode"),
			}
			b.EdgeCommands = []broker.EdgeCommand{
				edgeCommand("Setpoint"),
				edgeCommand("Mode"),
			}
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
		})

		DescribeTable(
			"Should reject an invalid broker",
			func(ctx SpecContext, change func(*broker.Broker), path string) {
				b := newBroker()
				change(&b)
				Expect(svc.NewWriter(tx).Create(ctx, &b)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path)),
				))
				Expect(svc.NewRetrieve().
					Where(broker.MatchKeys(b.Key)).
					Exists(ctx, tx)).To(BeFalse())
			},
			Entry("no name", func(b *broker.Broker) { b.Name = "" }, "name"),
			Entry("no host", func(b *broker.Broker) { b.Address.Host = "" }, "host"),
			Entry("a keep alive of a fraction of a second", func(b *broker.Broker) {
				b.KeepAlive = 1500 * telem.Millisecond
			}, "keep_alive"),
			Entry("a Sparkplug group with a wildcard", func(b *broker.Broker) {
				b.Sparkplug.Groups = []string{"Plant", "+"}
			}, "groups"),
			Entry("an empty Sparkplug group", func(b *broker.Broker) {
				b.Sparkplug.Groups = []string{""}
			}, "groups"),
			Entry("a duplicate plain read", func(b *broker.Broker) {
				m := uuid.New()
				b.Reads = []broker.Read{
					plainRead("plant/temp", "/t", m),
					plainRead("plant/temp", "/t", m),
				}
			}, "reads.1"),
			Entry("a duplicate Sparkplug read", func(b *broker.Broker) {
				b.Reads = []broker.Read{
					sparkplugRead("Pump", "Pressure"),
					sparkplugRead("Pump", "Pressure"),
				}
			}, "reads.1"),
			Entry("a duplicate plain write", func(b *broker.Broker) {
				f := uuid.New()
				b.Writes = []broker.Write{
					plainWrite("plant/valve", f),
					plainWrite("plant/valve", f),
				}
			}, "writes.1"),
			Entry("a duplicate Sparkplug write", func(b *broker.Broker) {
				b.Writes = []broker.Write{
					sparkplugWrite("Speed"),
					sparkplugWrite("Speed"),
				}
			}, "writes.1"),
			Entry("a duplicate edge command", func(b *broker.Broker) {
				b.EdgeCommands = []broker.EdgeCommand{
					edgeCommand("Setpoint"),
					edgeCommand("Setpoint"),
				}
			}, "edge_commands.1"),
		)

		It("Should reject a rack that does not run MQTT", func(ctx SpecContext) {
			b := newBroker()
			b.Rack = createRack(ctx, "ni")
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("does not run the mqtt integration")),
			))
		})

		It("Should reject a missing rack", func(ctx SpecContext) {
			b := newBroker()
			b.Rack = 999
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("rack 999 does not exist")),
			))
		})
	})

	Describe("Certificates", func() {
		It("Should store TLS with no certificates", func(ctx SpecContext) {
			b := newBroker()
			b.Transport = transport(nil, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			Expect(retrieve(ctx, b.Key).Transport).To(Equal(b.Transport))
		})

		It("Should store a CA and a client certificate of the rack", func(
			ctx SpecContext,
		) {
			ca := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			client := createFileCertificate(ctx, rackSvc.EmbeddedKey, true)
			b := newBroker()
			b.Transport = transport(&ca, &client)
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			Expect(retrieve(ctx, b.Key).Transport).To(Equal(b.Transport))
		})

		It("Should reject a file certificate of another rack", func(ctx SpecContext) {
			other := createRack(ctx, broker.Integration)
			ca := createFileCertificate(ctx, other, false)
			b := newBroker()
			b.Transport = transport(&ca, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"is a file of rack %d, not of rack %d",
					other,
					b.Rack,
				)),
			))
		})

		It("Should reject a client certificate with no private key", func(
			ctx SpecContext,
		) {
			client := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			b := newBroker()
			b.Transport = transport(nil, &client)
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"transport.client_certificate: certificate has no private key",
				)),
			))
		})

		It("Should reject a missing client certificate", func(ctx SpecContext) {
			b := newBroker()
			b.Transport = transport(nil, new(uuid.New()))
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("transport.client_certificate")),
			))
		})

		It("Should reject a missing CA certificate", func(ctx SpecContext) {
			b := newBroker()
			b.Transport = transport(new(uuid.New()), nil)
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("transport.certificates")),
			))
		})

		It("Should refuse to delete a certificate that a broker uses", func(
			ctx SpecContext,
		) {
			ca := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			b := newBroker()
			b.Transport = transport(&ca, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			Expect(certs.NewWriter(tx).Delete(ctx, ca)).To(MatchError(
				ContainSubstring("because mqtt_broker %s references it", b.Key),
			))
		})
	})

	Describe("Secrets", func() {
		It("Should store a user name auth whose password names a secret", func(
			ctx SpecContext,
		) {
			b := newBroker()
			b.Auth = broker.Auth{Variant: broker.UsernameAuth{
				Username: "admin",
				Password: new(createSecret(ctx)),
			}}
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			Expect(retrieve(ctx, b.Key).Auth).To(Equal(b.Auth))
		})

		It("Should refuse to delete a password that a broker uses", func(
			ctx SpecContext,
		) {
			key := createSecret(ctx)
			b := newBroker()
			b.Auth = broker.Auth{Variant: broker.UsernameAuth{
				Username: "admin",
				Password: &key,
			}}
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			Expect(secrets.NewWriter(tx).Delete(ctx, key)).To(MatchError(
				ContainSubstring(
					"because mqtt_broker %s references it through auth.password",
					b.Key,
				),
			))
		})

		It("Should store a file secret of the rack", func(ctx SpecContext) {
			b := newBroker()
			b.Auth = username(createFileSecret(ctx, rackSvc.EmbeddedKey))
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			Expect(retrieve(ctx, b.Key).Auth).To(Equal(b.Auth))
		})

		It("Should reject a file secret of another rack", func(ctx SpecContext) {
			other := createRack(ctx, broker.Integration)
			b := newBroker()
			b.Auth = username(createFileSecret(ctx, other))
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"is a file of rack %d, not of rack %d",
					other,
					b.Rack,
				)),
			))
		})

		It("Should reject a missing password secret", func(ctx SpecContext) {
			b := newBroker()
			b.Auth = broker.Auth{Variant: broker.UsernameAuth{
				Username: "admin",
				Password: new(uuid.New()),
			}}
			Expect(svc.NewWriter(tx).Create(ctx, &b)).
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Apply", func() {
		set := func(path string, value any) broker.Action {
			return broker.NewSetAction(broker.SetPayload{
				Path:  strings.Split(path, "."),
				Value: value,
			})
		}

		It("Should keep edits to different fields from separate dispatches", func(
			ctx SpecContext,
		) {
			b := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, b.Key, set("name", "Mixer"))).
				To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, b.Key, set("address.port", 8883))).
				To(Succeed())
			got := retrieve(ctx, b.Key)
			Expect(got.Name).To(Equal("Mixer"))
			Expect(got.Address.Port).To(HaveValue(Equal(uint16(8883))))
			Expect(got.Address.Host).To(Equal(b.Address.Host))
			Expect(retrieveStatus(ctx, b.Key).Name).To(Equal("Mixer"))
		})

		It("Should clear the port on a nil set", func(ctx SpecContext) {
			b := newBroker()
			b.Address.Port = new(uint16(8883))
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, b.Key, set("address.port", nil))).
				To(Succeed())
			Expect(retrieve(ctx, b.Key).Address.Port).To(BeNil())
		})

		It("Should write the connection and keep the bindings", func(
			ctx SpecContext,
		) {
			b := newBroker()
			b.Reads = []broker.Read{sparkplugRead("", "Pressure")}
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				b.Key,
				set("client_id", "plant-core"),
				set("keep_alive", 60*telem.Second),
			)).To(Succeed())
			got := retrieve(ctx, b.Key)
			Expect(got.ClientID).To(HaveValue(Equal("plant-core")))
			Expect(got.KeepAlive).To(Equal(60 * telem.Second))
			Expect(got.Reads).To(Equal(b.Reads))
		})

		It("Should write the bindings and keep the connection", func(
			ctx SpecContext,
		) {
			b := create(ctx)
			reads := []broker.Read{sparkplugRead("", "Pressure")}
			writes := []broker.Write{sparkplugWrite("Speed")}
			edgeCommands := []broker.EdgeCommand{edgeCommand("Setpoint")}
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				b.Key,
				set("reads", reads),
				set("writes", writes),
				set("edge_commands", edgeCommands),
			)).To(Succeed())
			got := retrieve(ctx, b.Key)
			Expect(got.Address).To(Equal(b.Address))
			Expect(got.Reads).To(Equal(reads))
			Expect(got.Writes).To(Equal(writes))
			Expect(got.EdgeCommands).To(Equal(edgeCommands))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			b := create(ctx)
			r := createRack(ctx, broker.Integration)
			Expect(svc.NewWriter(tx).Apply(ctx, b.Key, set("rack", r))).To(Succeed())
			Expect(retrieveStatus(ctx, b.Key).Details.Rack).To(Equal(r))
		})

		It("Should reject a move to a rack of which a certificate is not a file", func(
			ctx SpecContext,
		) {
			ca := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			b := newBroker()
			b.Transport = transport(&ca, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			r := createRack(ctx, broker.Integration)
			Expect(svc.NewWriter(tx).Apply(ctx, b.Key, set("rack", r))).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, b.Key).Rack).To(Equal(b.Rack))
		})

		It("Should reject a move to a rack of which the password is not a file", func(
			ctx SpecContext,
		) {
			b := newBroker()
			b.Auth = username(createFileSecret(ctx, rackSvc.EmbeddedKey))
			Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
			r := createRack(ctx, broker.Integration)
			Expect(svc.NewWriter(tx).Apply(ctx, b.Key, set("rack", r))).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, b.Key).Rack).To(Equal(b.Rack))
		})

		It("Should reject a move to a rack that does not run MQTT", func(
			ctx SpecContext,
		) {
			b := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, b.Key, set("rack", createRack(ctx)))).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, b.Key).Rack).To(Equal(b.Rack))
		})

		// Each entry builds its action in the spec, after BeforeEach creates the
		// channels that an edge command binds.
		DescribeTable("Should reject an invalid write",
			func(ctx SpecContext, act func() broker.Action) {
				b := create(ctx)
				Expect(svc.NewWriter(tx).Apply(ctx, b.Key, act())).
					To(MatchError(validate.ErrValidation))
				Expect(retrieve(ctx, b.Key)).To(Equal(b))
			},
			Entry("an empty name", func() broker.Action { return set("name", "") }),
			Entry("a fractional keep alive", func() broker.Action {
				return set("keep_alive", 2500*telem.Millisecond)
			}),
			Entry("a duplicate edge command", func() broker.Action {
				return set("edge_commands", []broker.EdgeCommand{
					edgeCommand("Setpoint"),
					edgeCommand("Setpoint"),
				})
			}),
		)

		It("Should apply none of the actions when one fails", func(ctx SpecContext) {
			b := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				b.Key,
				set("name", "Mixer"),
				set("address.host", "tcp://bad host"),
			)).To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, b.Key).Name).To(Equal(b.Name))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			b := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				b.Key,
				broker.NewCreateAction(broker.CreatePayload{Broker: b}),
			)).To(MatchError(validate.ErrValidation))
		})

		It("Should do nothing for an empty action list", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New())).To(Succeed())
		})

		It("Should refuse a broker that does not exist", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New(), set("name", "Mixer"))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("OrderBy", func() {
		var (
			breaker broker.Broker
			keys    []broker.Key
		)
		BeforeEach(func(ctx SpecContext) {
			names := []string{"Valve", "amber", "Breaker"}
			keys = make([]broker.Key, 0, len(names))
			for _, name := range names {
				b := newBroker()
				b.Name = name
				Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
				keys = append(keys, b.Key)
				breaker = b
			}
			// An ordered retrieve reads only committed index state.
			Expect(tx.Commit(ctx)).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, keys...)
				})).To(Succeed())
			})
		})
		names := func(ctx SpecContext, o broker.Order) []string {
			GinkgoHelper()
			var res []broker.Broker
			Expect(svc.NewRetrieve().
				Where(broker.MatchKeys(keys...)).
				OrderBy(o).
				Entries(&res).
				Exec(ctx, db)).To(Succeed())
			return lo.Map(res, func(b broker.Broker, _ int) string {
				return b.Name
			})
		}

		DescribeTable(
			"Should walk the brokers by name, ignoring case",
			func(ctx SpecContext, dir gorp.Direction, expected []string) {
				Expect(names(ctx, broker.OrderByName(dir))).To(Equal(expected))
			},
			Entry(
				"ascending",
				gorp.DirectionAsc,
				[]string{"amber", "Breaker", "Valve"},
			),
			Entry(
				"descending",
				gorp.DirectionDesc,
				[]string{"Valve", "Breaker", "amber"},
			),
		)

		DescribeTable(
			"Should start strictly past the name and key",
			func(ctx SpecContext, dir gorp.Direction, expected []string) {
				o := broker.OrderByNameAfter(dir, breaker.Name, breaker.Key)
				Expect(names(ctx, o)).To(Equal(expected))
			},
			Entry("ascending", gorp.DirectionAsc, []string{"Valve"}),
			Entry("descending", gorp.DirectionDesc, []string{"amber"}),
		)

		DescribeTable(
			"Should match names in their exact case",
			func(ctx SpecContext, match, expected []string) {
				var res []broker.Broker
				Expect(svc.NewRetrieve().
					Where(broker.MatchNames(match...)).
					Entries(&res).
					Exec(ctx, db)).To(Succeed())
				Expect(lo.Map(res, func(b broker.Broker, _ int) string {
					return b.Name
				})).To(ConsistOf(expected))
			},
			Entry(
				"the same case",
				[]string{"Valve", "amber"},
				[]string{"Valve", "amber"},
			),
			Entry("another case", []string{"VALVE", "Amber"}, []string{}),
		)
	})

	Describe("Delete", func() {
		It("Should remove the broker and its status", func(ctx SpecContext) {
			b := create(ctx)
			Expect(svc.NewWriter(tx).Delete(ctx, b.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(broker.MatchKeys(b.Key)).
				Exists(ctx, tx)).To(BeFalse())
			var st broker.Status
			Expect(stat.NewRetrieve[broker.StatusDetails]().
				Where(status.MatchOwners[broker.StatusDetails](broker.ResourceID(b.Key))).
				Entry(&st).
				Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
		})

		It("Should be idempotent", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	It("Should refuse to delete a rack that holds a broker", func(ctx SpecContext) {
		b := newBroker()
		b.Rack = createRack(ctx, broker.Integration)
		Expect(svc.NewWriter(tx).Create(ctx, &b)).To(Succeed())
		Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, b.Rack)).To(MatchError(
			ContainSubstring("because mqtt_broker %s references it", b.Key),
		))
		Expect(retrieve(ctx, b.Key).Rack).To(Equal(b.Rack))
	})

	Describe("Resources", func() {
		It("Should name a broker by its resource ID", func(ctx SpecContext) {
			b := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{b.ResourceID()})).
				To(Equal([]resource.Resource{{ID: b.ResourceID(), Name: b.Name}}))
		})

		It("Should find a broker by its name", func(ctx SpecContext) {
			b := create(ctx)
			res := MustSucceed(svc.Resources().Search(
				ctx,
				tx,
				search.Query[resource.ID]{Term: "plant", Limit: 10},
			))
			Expect(res.Keys).To(ContainElement(b.ResourceID()))
		})

		It("Should reject a resource ID with a malformed key", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeMqttBroker,
				Key:  "broker",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Group", func() {
		It(
			"Should keep a broker only in a group under its rack",
			func(ctx SpecContext) {
				r := create(ctx)
				under := group.Group{
					Key:    uuid.New(),
					Name:   "Pumps",
					Parent: new(r.Rack.ResourceID()),
					Scope:  resource.TypeDevice,
				}
				top := group.Group{
					Key:   uuid.New(),
					Name:  "Top",
					Scope: resource.TypeDevice,
				}
				Expect(gorp.NewCreate[group.Key, group.Group]().
					Entries(&[]group.Group{under, top}).
					Exec(ctx, tx)).To(Succeed())
				move := func(g group.Key) error {
					act := broker.NewSetAction(broker.SetPayload{
						Path:  []string{"group"},
						Value: g,
					})
					return svc.NewWriter(tx).Apply(ctx, r.Key, act)
				}
				Expect(move(under.Key)).To(Succeed())
				var got broker.Broker
				Expect(svc.NewRetrieve().
					Where(broker.MatchKeys(r.Key)).
					Entry(&got).
					Exec(ctx, tx)).To(Succeed())
				Expect(got.Group).To(Equal(&under.Key))
				other := createRack(ctx, broker.Integration)
				toOther := broker.NewSetAction(broker.SetPayload{
					Path:  []string{"rack"},
					Value: other,
				})
				Expect(svc.NewWriter(tx).Apply(ctx, r.Key, toOther)).To(Succeed())
				got = broker.Broker{}
				Expect(svc.NewRetrieve().
					Where(broker.MatchKeys(r.Key)).
					Entry(&got).
					Exec(ctx, tx)).To(Succeed())
				Expect(got.Group).To(BeNil())
				Expect(
					move(top.Key),
				).To(MatchError(ContainSubstring("does not sit under rack")))
				r.Key, r.Group = uuid.Nil(), &top.Key
				Expect(svc.NewWriter(tx).Create(ctx, &r)).
					To(MatchError(ContainSubstring("does not sit under rack")))
			},
		)
	})
})
