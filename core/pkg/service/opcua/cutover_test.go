// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	v1 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	taskv2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	taskv3 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v3"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Cutover", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = openEnv(ctx) })

	open := func(ctx SpecContext) *opcua.Service {
		GinkgoHelper()
		return MustOpen(opcua.OpenService(ctx, opcua.ServiceConfig{
			DB:          e.db,
			Status:      e.statuses,
			Secret:      e.secrets,
			Certificate: e.certs,
			Legacy:      e.devices,
			Channel:     e.channels,
		}))
	}

	move := func(ctx SpecContext, conn map[string]any) (device.Device, server.Server) {
		GinkgoHelper()
		dev := e.create(ctx, opcMake, conn)
		var s server.Server
		Expect(open(ctx).Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&s).
			Exec(ctx, e.db)).To(Succeed())
		Expect(e.devices.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		return dev, s
	}

	secured := func(s server.Server) server.SecuredChannel {
		GinkgoHelper()
		switch v := s.Connection.Security.Variant.(type) {
		case server.SignSecurity:
			return v.SecuredChannel
		case server.SignAndEncryptSecurity:
			return v.SecuredChannel
		}
		Fail("the connection is not secured")
		return server.SecuredChannel{}
	}

	It("Should move the endpoint and timeouts of a device", func(ctx SpecContext) {
		_, s := move(ctx, map[string]any{
			"endpoint":                   "localhost:4840",
			"client_timeout_ms":          50,
			"secure_channel_lifetime_ms": 0,
			"session_timeout_ms":         30000,
		})
		Expect(s.Name).To(Equal("Pump PLC"))
		Expect(s.Rack).To(Equal(e.racks.EmbeddedKey))
		Expect(s.Connection.Endpoint).To(Equal("opc.tcp://localhost:4840"))
		Expect(s.Connection.ClientTimeout).To(Equal(100 * telem.Millisecond))
		Expect(s.Connection.SecureChannelLifetime).To(Equal(10 * telem.Minute))
		Expect(s.Connection.SessionTimeout).To(Equal(30 * telem.Second))
		Expect(s.Connection.ReadNodeTimeout).To(BeNil())
		Expect(s.Connection.Auth.Variant).To(Equal(server.AnonymousAuth{}))
		Expect(s.Connection.Security.Variant).To(Equal(server.NoneSecurity{}))
	})

	It("Should keep the group of a device", func(ctx SpecContext) {
		dev := e.create(ctx, opcMake, map[string]any{"endpoint": "opc.tcp://plc:4840"})
		g := group.Group{Name: "Pumps", Parent: new(e.racks.EmbeddedKey.ResourceID())}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := e.groups.NewWriter(tx).Create(ctx, &g); err != nil {
				return err
			}
			return e.devices.NewWriter(tx).SetGroup(ctx, &g.Key, dev.Key)
		})).To(Succeed())
		var s server.Server
		Expect(open(ctx).Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&s).
			Exec(ctx, e.db)).To(Succeed())
		Expect(s.Group).To(Equal(&g.Key))
	})

	It("Should move a user name and password into a secret", func(ctx SpecContext) {
		_, s := move(ctx, map[string]any{
			"endpoint": "opc.tcp://localhost:4840",
			"username": "operator",
			"password": "hunter2",
		})
		auth, ok := s.Connection.Auth.Variant.(server.UsernameAuth)
		Expect(ok).To(BeTrue())
		Expect(auth.Username).To(Equal("operator"))
		Expect(auth.Password).ToNot(BeNil())
		Expect(e.secrets.Reveal(ctx, e.db, *auth.Password)).
			To(HaveKeyWithValue(*auth.Password, []byte("hunter2")))
	})

	It("Should drop a password that has no user name", func(ctx SpecContext) {
		_, s := move(ctx, map[string]any{
			"endpoint": "opc.tcp://localhost:4840",
			"password": "hunter2",
		})
		Expect(s.Connection.Auth.Variant).To(Equal(server.AnonymousAuth{}))
		Expect(e.secrets.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should sign a connection with no mode and a policy", func(ctx SpecContext) {
		_, s := move(ctx, map[string]any{
			"endpoint":        "opc.tcp://localhost:4840",
			"security_mode":   "None",
			"security_policy": "Basic256",
		})
		_, ok := s.Connection.Security.Variant.(server.SignSecurity)
		Expect(ok).To(BeTrue())
		Expect(secured(s).Policy).To(Equal(server.SecurityPolicyBasic256))
		Expect(secured(s).ServerTrust.Variant).To(Equal(server.FirstUseTrust{}))
	})

	It("Should give a secured connection with no policy Basic256Sha256", func(
		ctx SpecContext,
	) {
		_, s := move(ctx, map[string]any{
			"endpoint":                        "opc.tcp://localhost:4840",
			"security_mode":                   "SignAndEncrypt",
			"security_policy":                 "None",
			"certificate_validation_disabled": true,
		})
		_, ok := s.Connection.Security.Variant.(server.SignAndEncryptSecurity)
		Expect(ok).To(BeTrue())
		Expect(secured(s).Policy).To(Equal(server.SecurityPolicyBasic256Sha256))
		Expect(secured(s).ServerTrust.Variant).
			To(Equal(server.ValidationDisabledTrust{}))
	})

	It("Should pin the stored server certificate", func(ctx SpecContext) {
		pem, _ := certtestutil.NewPair()
		_, s := move(ctx, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"security_mode":      "Sign",
			"security_policy":    "Basic256Sha256",
			"server_certificate": pem,
		})
		pinned, ok := secured(s).ServerTrust.Variant.(server.PinnedTrust)
		Expect(ok).To(BeTrue())
		var c certificate.Certificate
		Expect(e.certs.NewRetrieve().
			Where(certificate.MatchKeys(pinned.Certificate)).
			Entry(&c).
			Exec(ctx, e.db)).To(Succeed())
		Expect(c.Base().Name).To(Equal("Pump PLC server certificate"))
	})

	It("Should trust the first certificate when the stored one does not parse", func(
		ctx SpecContext,
	) {
		_, s := move(ctx, map[string]any{
			"endpoint":        "opc.tcp://localhost:4840",
			"security_mode":   "Sign",
			"security_policy": "Basic256Sha256",
			"server_certificate": "-----BEGIN CERTIFICATE-----\nAAAA\n" +
				"-----END CERTIFICATE-----\n",
		})
		Expect(secured(s).ServerTrust.Variant).To(Equal(server.FirstUseTrust{}))
		Expect(e.certs.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should move a client certificate and key into a file certificate", func(
		ctx SpecContext,
	) {
		_, s := move(ctx, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"security_mode":      "SignAndEncrypt",
			"security_policy":    "Basic256Sha256",
			"client_certificate": "/pki/own/certs/client.der",
			"client_private_key": "/pki/own/private/private.pem",
		})
		key := secured(s).ClientCertificate
		Expect(key).ToNot(BeNil())
		var c certificate.Certificate
		Expect(e.certs.NewRetrieve().
			Where(certificate.MatchKeys(*key)).
			Entry(&c).
			Exec(ctx, e.db)).To(Succeed())
		file, ok := c.Variant.(certificate.FileCertificate)
		Expect(ok).To(BeTrue())
		Expect(file.Path).To(Equal("/pki/own/certs/client.der"))
		Expect(file.PrivateKeyFile).ToNot(BeNil())
	})

	It("Should use the Driver certificate when the private key is missing", func(
		ctx SpecContext,
	) {
		_, s := move(ctx, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"security_mode":      "Sign",
			"security_policy":    "Basic256Sha256",
			"client_certificate": "/pki/own/certs/client.der",
		})
		Expect(secured(s).ClientCertificate).To(BeNil())
		Expect(e.certs.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should carry the status of a device", func(ctx SpecContext) {
		dev := e.create(ctx, opcMake, map[string]any{
			"endpoint": "opc.tcp://localhost:4840",
		})
		prev := device.Status{
			Owner:   new(dev.ResourceID()),
			Name:    dev.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Connected",
		}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.statuses.NewWriter(tx).Set(ctx, &prev)
		})).To(Succeed())
		open(ctx)
		var got server.Status
		Expect(e.statuses.NewRetrieve[server.StatusDetails]().
			Where(status.MatchOwners[server.StatusDetails](
				server.ResourceID(device.TypedKey(dev.Key)),
			)).
			Entry(&got).
			Exec(ctx, e.db)).To(Succeed())
		Expect(got.Time).To(Equal(telem.TimeStamp(42)))
		Expect(got.Message).To(Equal("Connected"))
	})

	It("Should shorten a client timeout that reaches the session timeout", func(
		ctx SpecContext,
	) {
		_, s := move(ctx, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"client_timeout_ms":  60000,
			"session_timeout_ms": 30000,
		})
		Expect(s.Connection.SessionTimeout).To(Equal(30 * telem.Second))
		Expect(s.Connection.ClientTimeout).
			To(Equal(30*telem.Second - telem.Millisecond))
	})

	It("Should match the make without regard to case and skip other makes", func(
		ctx SpecContext,
	) {
		opc := e.create(ctx, "OPC", map[string]any{
			"endpoint": "opc.tcp://localhost:4840",
		})
		other := e.create(ctx, "NI", map[string]any{})
		svc := open(ctx)
		Expect(svc.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(opc.Key))).
			Exists(ctx, e.db)).To(BeTrue())
		Expect(e.devices.NewRetrieve().
			Where(device.MatchKeys(other.Key)).
			Exists(ctx, e.db)).To(BeTrue())
	})

	It("Should quarantine a device whose properties do not decode", func(
		ctx SpecContext,
	) {
		dev := device.Device{
			Key:        "bad",
			Location:   "opc.tcp://localhost:4840",
			Rack:       e.racks.EmbeddedKey,
			Make:       opcMake,
			Model:      "OPC UA",
			Name:       "Pump PLC",
			Properties: msgpack.EncodedJSON{"connection": 5},
		}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.devices.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
		svc := open(ctx)
		b, closer := MustSucceed2(e.db.Get([]byte("sy_device_quarantine/bad")))
		DeferClose(closer)
		Expect(string(b)).To(ContainSubstring("bad"))
		Expect(svc.Servers.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should quarantine a device whose endpoint is not OPC UA", func(
		ctx SpecContext,
	) {
		dev := e.create(ctx, opcMake, map[string]any{
			"endpoint": "http://localhost:4840",
			"username": "operator",
			"password": "hunter2",
		})
		svc := open(ctx)
		b, closer := MustSucceed2(e.db.Get([]byte("sy_device_quarantine/" + dev.Key)))
		DeferClose(closer)
		Expect(string(b)).To(ContainSubstring(dev.Key))
		Expect(svc.Servers.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		Expect(e.secrets.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		Expect(e.devices.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should delete the certificates of a secured device it quarantines", func(
		ctx SpecContext,
	) {
		pem, _ := certtestutil.NewPair()
		dev := e.create(ctx, opcMake, map[string]any{
			"endpoint":           "http://localhost:4840",
			"security_mode":      "Sign",
			"security_policy":    "Basic256Sha256",
			"server_certificate": pem,
			"client_certificate": "/pki/own/certs/client.der",
			"client_private_key": "/pki/own/private/private.pem",
		})
		svc := open(ctx)
		b, closer := MustSucceed2(e.db.Get([]byte("sy_device_quarantine/" + dev.Key)))
		DeferClose(closer)
		Expect(string(b)).To(ContainSubstring(dev.Key))
		Expect(svc.Servers.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		Expect(e.certs.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		var statuses []status.Status[any]
		Expect(e.statuses.NewRetrieve[any]().
			Entries(&statuses).
			Exec(ctx, e.db)).To(Succeed())
		Expect(statuses).ToNot(ContainElement(
			HaveField("Message", "Private key file renamed"),
		))
	})
	It("Should require a channel service when it moves legacy devices", func(
		ctx SpecContext,
	) {
		Expect(opcua.OpenService(ctx, opcua.ServiceConfig{
			DB:          e.db,
			Status:      e.statuses,
			Secret:      e.secrets,
			Certificate: e.certs,
			Legacy:      e.devices,
		})).Error().To(MatchError(ContainSubstring("channel")))
	})

	Describe("Bindings", func() {
		var index, temp, valve channel.Channel
		BeforeEach(func(ctx SpecContext) {
			index = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.channels.NewWriter(tx).Create(ctx, &index)
			})).To(Succeed())
			temp = channel.Channel{
				Name:       channeltestutil.UniqueChannelName(),
				DataType:   telem.Float64T,
				LocalIndex: index.LocalKey,
			}
			valve = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Uint8T,
				Virtual:  true,
			}
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				w := e.channels.NewWriter(tx)
				if err := w.Create(ctx, &temp); err != nil {
					return err
				}
				return w.Create(ctx, &valve)
			})).To(Succeed())
		})

		bind := func(
			ctx SpecContext,
			read, write map[string]any,
			cfgs ...any,
		) server.Server {
			GinkgoHelper()
			dev := device.Device{
				Key:      uuid.New().String(),
				Rack:     e.racks.EmbeddedKey,
				Location: "opc.tcp://localhost:4840",
				Make:     opcMake,
				Model:    "OPC UA",
				Name:     "Pump PLC",
				Properties: msgpack.EncodedJSON{
					"connection": map[string]any{
						"endpoint": "opc.tcp://localhost:4840",
					},
					"read":  read,
					"write": write,
				},
			}
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := e.devices.NewWriter(tx).Create(ctx, &dev); err != nil {
					return err
				}
				for _, c := range cfgs {
					var err error
					switch c := c.(type) {
					case v1.ReadConfig:
						if c.Key == (uuid.UUID{}) {
							c.Key = uuid.New()
						}
						c.Device = dev.Key
						err = gorp.NewCreate[uuid.UUID, v1.ReadConfig]().
							Entry(&c).Exec(ctx, tx)
					case v2.WriteConfig:
						c.Key, c.Device = uuid.New(), dev.Key
						err = gorp.NewCreate[uuid.UUID, v2.WriteConfig]().
							Entry(&c).Exec(ctx, tx)
					case taskv2.Task:
						if c.Key == (uuid.UUID{}) {
							c.Key = uuid.New()
						}
						if c.Config != nil {
							c.Config["device"] = dev.Key
						}
						err = gorp.NewCreate[taskv2.Key, taskv2.Task]().
							Entry(&c).Exec(ctx, tx)
					case taskv3.Task:
						err = gorp.NewCreate[taskv3.Key, taskv3.Task]().
							Entry(&c).Exec(ctx, tx)
					}
					if err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
			var s server.Server
			Expect(open(ctx).Servers.NewRetrieve().
				Where(server.MatchKeys(device.TypedKey(dev.Key))).
				Entry(&s).
				Exec(ctx, e.db)).To(Succeed())
			return s
		}

		It("Should bind reads with the index of their channel and writes", func(
			ctx SpecContext,
		) {
			s := bind(ctx, map[string]any{
				"channels": map[string]any{"nsu=urn:plc;s=Pump_temp": temp.Key()},
				"fields": []any{map[string]any{
					"node_id": "nsu=urn:plc;s=Clock",
					"field":   "Time",
					"channel": index.Key(),
				}},
			}, map[string]any{
				"channels": map[string]any{"i=2258": valve.Key()},
			})
			Expect(s.Reads).To(ConsistOf(
				server.Read{
					Key:     temp.Key().String(),
					Node:    "nsu=urn:plc;s=PumpTemp",
					Index:   index.Key(),
					Channel: temp.Key(),
				},
				server.Read{
					Key:     index.Key().String(),
					Node:    "nsu=urn:plc;s=Clock",
					Field:   "Time",
					Index:   index.Key(),
					Channel: index.Key(),
				},
			))
			Expect(s.Writes).To(ConsistOf(server.Write{
				Key:     valve.Key().String(),
				Node:    "i=2258",
				Channel: valve.Key(),
			}))
		})

		It("Should park a binding that names its namespace by index", func(
			ctx SpecContext,
		) {
			s := bind(ctx, map[string]any{
				"channels": map[string]any{"ns=2;s=Temp": temp.Key()},
			}, map[string]any{
				"channels": map[string]any{"ns=3;s=Valve": valve.Key()},
			})
			Expect(s.Reads).To(BeEmpty())
			Expect(s.Writes).To(BeEmpty())
			Expect(s.Unresolved).To(ConsistOf(
				server.Unresolved{Variant: server.ReadUnresolved{Read: server.Read{
					Key:     temp.Key().String(),
					Node:    "ns=2;s=Temp",
					Index:   index.Key(),
					Channel: temp.Key(),
				}}},
				server.Unresolved{Variant: server.WriteUnresolved{Write: server.Write{
					Key:     valve.Key().String(),
					Node:    "ns=3;s=Valve",
					Channel: valve.Key(),
				}}},
			))
		})

		It("Should drop bindings to missing, unindexed, and bound channels", func(
			ctx SpecContext,
		) {
			s := bind(ctx, map[string]any{
				"channels": map[string]any{
					"i=1": 999999,
					"i=2": valve.Key(),
					"i=3": temp.Key(),
					"i=4": temp.Key(),
				},
			}, nil)
			Expect(s.Reads).To(ConsistOf(server.Read{
				Key:     temp.Key().String(),
				Node:    "i=3",
				Index:   index.Key(),
				Channel: temp.Key(),
			}))
		})

		It("Should let a channel that a refused binding named bind again", func(
			ctx SpecContext,
		) {
			s := bind(ctx, nil, map[string]any{
				"channels": map[string]any{"a=1": valve.Key(), "i=5": valve.Key()},
			})
			Expect(s.Writes).To(ConsistOf(HaveField("Node", "i=5")))
		})

		It("Should park one binding of a channel that a read and a write name", func(
			ctx SpecContext,
		) {
			s := bind(ctx, map[string]any{
				"channels": map[string]any{"ns=2;s=Temp": temp.Key()},
			}, map[string]any{
				"channels": map[string]any{"ns=2;s=Set": temp.Key()},
			})
			Expect(s.Unresolved).To(HaveLen(1))
		})

		readCfg := func(node string, ch channel.Key) v1.ReadConfig {
			return v1.ReadConfig{Channels: []v1.ReadChannel{{
				Key:     uuid.New().String(),
				NodeID:  node,
				Channel: ch,
			}}}
		}

		writeCfg := func(node string, ch channel.Key) v2.WriteConfig {
			return v2.WriteConfig{Channels: []v2.WriteChannel{{
				Key:        uuid.New().String(),
				NodeID:     node,
				CmdChannel: ch,
			}}}
		}

		It("Should take the node of a read from the read task of its channel", func(
			ctx SpecContext,
		) {
			s := bind(ctx, map[string]any{
				"channels": map[string]any{"nsu=urn:plc;s=tank_level": temp.Key()},
			}, nil, readCfg("nsu=urn:plc;s=tank_level", temp.Key()))
			Expect(s.Reads).To(ConsistOf(
				HaveField("Node", "nsu=urn:plc;s=tank_level"),
			))
		})

		It("Should take the node of a write from the write task of its channel", func(
			ctx SpecContext,
		) {
			s := bind(ctx, nil, map[string]any{
				"channels": map[string]any{"nsu=urn:plc;s=set_point": valve.Key()},
			}, writeCfg("nsu=urn:plc;s=set_point", valve.Key()))
			Expect(s.Writes).To(ConsistOf(
				HaveField("Node", "nsu=urn:plc;s=set_point"),
			))
		})

		Describe("Inline task configs", func() {
			migrateTasks := func(ctx SpecContext, more ...gorp.Migration) {
				GinkgoHelper()
				Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
					DB:        e.db,
					Namespace: "Task",
					Migrations: append(taskversions.NewInlineMigrations(
						taskversions.MigrationsConfig{Status: e.statuses},
					), more...),
				})).To(Succeed())
			}

			inline := func(typ string, ch map[string]any) taskv2.Task {
				ch["key"], ch["enabled"] = "a", true
				ch["nodeId"] = "nsu=urn:plc;s=tank_level"
				return taskv2.Task{
					Name: "Tank",
					Type: typ,
					Config: msgpack.EncodedJSON{
						"sampleRate": 10,
						"streamRate": 5,
						"channels":   []any{ch},
					},
				}
			}

			It("Should take the node of a read from a config that a task holds", func(
				ctx SpecContext,
			) {
				migrateTasks(ctx)
				s := bind(ctx, map[string]any{
					"channels": map[string]any{"nsu=urn:plc;s=tank_level": temp.Key()},
				}, nil, inline("opc_read", map[string]any{"channel": temp.Key()}))
				Expect(s.Reads).To(ConsistOf(
					HaveField("Node", "nsu=urn:plc;s=tank_level"),
				))
			})

			It("Should take the node of a write from a config that a task holds", func(
				ctx SpecContext,
			) {
				migrateTasks(ctx)
				s := bind(ctx, nil, map[string]any{
					"channels": map[string]any{"nsu=urn:plc;s=tank_level": valve.Key()},
				}, inline("opc_write", map[string]any{"cmdChannel": valve.Key()}))
				Expect(s.Writes).To(ConsistOf(
					HaveField("Node", "nsu=urn:plc;s=tank_level"),
				))
			})

			It("Should read no task once the snapshots are deleted", func(
				ctx SpecContext,
			) {
				migrateTasks(ctx, migrate.New(
					taskv4.SnapshotMigrationKey,
					func(context.Context, gorp.Tx, alamos.Instrumentation) error {
						return nil
					},
				))
				s := bind(ctx, map[string]any{
					"channels": map[string]any{"nsu=urn:plc;s=tank_level": temp.Key()},
				}, nil, inline("opc_read", map[string]any{"channel": temp.Key()}))
				Expect(s.Reads).To(ConsistOf(
					HaveField("Node", "nsu=urn:plc;s=tankLevel"),
				))
			})

			It("Should skip the inline config of a snapshot", func(ctx SpecContext) {
				migrateTasks(ctx)
				snap := inline("opc_read", map[string]any{"channel": temp.Key()})
				snap.Snapshot = true
				s := bind(ctx, map[string]any{
					"channels": map[string]any{"nsu=urn:plc;s=tank_level": temp.Key()},
				}, nil, snap)
				Expect(s.Reads).To(ConsistOf(
					HaveField("Node", "nsu=urn:plc;s=tankLevel"),
				))
			})

			It("Should skip the config record of a snapshot with a range", func(
				ctx SpecContext,
			) {
				migrateTasks(ctx, migrate.New(
					taskv3.Migration.Key(),
					func(context.Context, gorp.Tx, alamos.Instrumentation) error {
						return nil
					},
				))
				key := uuid.New()
				cfg := readCfg("nsu=urn:plc;s=tank_level", temp.Key())
				cfg.Key = key
				s := bind(ctx, map[string]any{
					"channels": map[string]any{"nsu=urn:plc;s=tank_level": temp.Key()},
				}, nil, cfg, taskv3.Task{
					Key:      key,
					Name:     "Tank",
					Type:     "opc_read",
					Snapshot: true,
				})
				Expect(s.Reads).To(ConsistOf(
					HaveField("Node", "nsu=urn:plc;s=tankLevel"),
				))
			})

			It("Should skip the config record of a snapshot", func(ctx SpecContext) {
				migrateTasks(ctx)
				key := uuid.New()
				cfg := readCfg("nsu=urn:plc;s=tank_level", temp.Key())
				cfg.Key = key
				s := bind(ctx, map[string]any{
					"channels": map[string]any{"nsu=urn:plc;s=tank_level": temp.Key()},
				}, nil, cfg, taskv2.Task{
					Key:      key,
					Name:     "Tank",
					Type:     "opc_read",
					Snapshot: true,
				})
				Expect(s.Reads).To(ConsistOf(
					HaveField("Node", "nsu=urn:plc;s=tankLevel"),
				))
			})
		})

		It("Should camel case the node of a channel that no task names", func(
			ctx SpecContext,
		) {
			s := bind(ctx, map[string]any{
				"channels": map[string]any{"nsu=urn:plc;s=tank_level": temp.Key()},
			}, nil, writeCfg("nsu=urn:plc;s=tank_level", temp.Key()))
			Expect(s.Reads).To(ConsistOf(
				HaveField("Node", "nsu=urn:plc;s=tankLevel"),
			))
		})

		It("Should prefer the task node that matches the key, then the smallest", func(
			ctx SpecContext,
		) {
			s := bind(ctx, map[string]any{
				"channels": map[string]any{"nsu=urn:plc;s=tank_level": temp.Key()},
			}, nil,
				readCfg("nsu=urn:plc;s=a", temp.Key()),
				readCfg("nsu=urn:plc;s=tankLevel", temp.Key()),
				readCfg("nsu=urn:plc;s=tank_level", temp.Key()),
			)
			Expect(s.Reads).To(ConsistOf(
				HaveField("Node", "nsu=urn:plc;s=tankLevel"),
			))
		})

		It("Should drop a binding that the server refuses", func(ctx SpecContext) {
			s := bind(ctx, nil, map[string]any{
				"channels": map[string]any{"x=1": valve.Key()},
			})
			Expect(s.Writes).To(BeEmpty())
			Expect(e.devices.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		})
	})

	It("Should clear the server of a stored config whose device did not move", func(
		ctx SpecContext,
	) {
		dev := e.create(ctx, opcMake, map[string]any{"endpoint": "localhost:4840"})
		var moved, gone v2.WriteConfig
		moved.Key = uuid.New()
		moved.Device = dev.Key
		gone.Key = uuid.New()
		gone.Device = "missing"
		stored := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[
			uuid.UUID,
			v2.WriteConfig,
		]{DB: e.db, Name: config.TableName("opc_write")}))
		Expect(gorp.NewCreate[uuid.UUID, v2.WriteConfig]().
			Entries(&[]v2.WriteConfig{moved, gone}).
			Exec(ctx, e.db)).To(Succeed())
		Expect(stored.Close()).To(Succeed())
		svc := open(ctx)
		Expect(MustSucceed(svc.Write.Read(ctx, e.db, moved.Key))["device"]).
			To(Equal(device.TypedKey(dev.Key).String()))
		Expect(MustSucceed(svc.Write.Read(ctx, e.db, gone.Key))["device"]).
			To(BeNil())
	})

	DescribeTable("Should refuse to delete a moved server that a task config uses",
		func(ctx SpecContext, store func(*opcua.Service) config.Store) {
			dev := e.create(ctx, opcMake, map[string]any{"endpoint": "localhost:4840"})
			svc := open(ctx)
			key := device.TypedKey(dev.Key)
			tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
				DB:     e.db,
				Status: e.statuses,
				Rack:   e.racks,
				Device: e.devices,
				Stores: svc.Stores(),
			}))
			MustSucceed(tasks.Create(ctx, store(svc), msgpack.EncodedJSON{
				"device": key.String(),
			}))
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Servers.NewWriter(tx).Delete(ctx, key)
			})).To(MatchError(validate.ErrValidation))
			Expect(svc.Servers.NewRetrieve().
				Where(server.MatchKeys(key)).
				Exists(ctx, e.db)).To(BeTrue())
		},
		Entry("read", func(s *opcua.Service) config.Store { return s.Read }),
		Entry("write", func(s *opcua.Service) config.Store { return s.Write }),
	)
})
