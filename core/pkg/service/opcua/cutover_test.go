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
	"maps"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	v1 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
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

	serviceConfig := func() opcua.ServiceConfig {
		return opcua.ServiceConfig{
			DB:          e.db,
			Status:      e.statuses,
			Secret:      e.secrets,
			Certificate: e.certs,
			Legacy:      e.devices,
			Channel:     e.channels,
		}
	}

	allowAll := func(access.Action, resource.ID) bool { return true }
	open := func(ctx SpecContext) *opcua.Service {
		GinkgoHelper()
		return MustOpen(opcua.OpenService(ctx, serviceConfig()))
	}

	move := func(ctx SpecContext, conn map[string]any) server.Server {
		GinkgoHelper()
		dev := e.create(ctx, opcMake, conn)
		var s server.Server
		Expect(open(ctx).Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&s).
			Exec(ctx, e.db)).To(Succeed())
		Expect(e.devices.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		return s
	}

	// limitReports returns the description of each report of a changed limit.
	limitReports := func(ctx SpecContext) []string {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(
			e.statuses.NewRetrieve[any]().Entries(&all).Exec(ctx, e.db),
		).To(Succeed())
		return lo.FilterMap(all, func(s status.Status[any], _ int) (string, bool) {
			return s.Description, s.Message == "Changed limits in the update"
		})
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
		s := move(ctx, map[string]any{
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
			dev.Group = &g.Key
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		var s server.Server
		Expect(open(ctx).Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&s).
			Exec(ctx, e.db)).To(Succeed())
		Expect(s.Group).To(Equal(&g.Key))
	})

	It("Should move a user name and password into a secret", func(ctx SpecContext) {
		s := move(ctx, map[string]any{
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
		s := move(ctx, map[string]any{
			"endpoint": "opc.tcp://localhost:4840",
			"password": "hunter2",
		})
		Expect(s.Connection.Auth.Variant).To(Equal(server.AnonymousAuth{}))
		Expect(e.secrets.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should sign a connection with no mode and a policy", func(ctx SpecContext) {
		s := move(ctx, map[string]any{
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
		s := move(ctx, map[string]any{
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
		s := move(ctx, map[string]any{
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
		s := move(ctx, map[string]any{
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
		s := move(ctx, map[string]any{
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
		Expect(file.PrivateKeyFile).To(HaveValue(Equal(key.String() + ".pem")))
	})

	It("Should use the Driver certificate when the private key is missing", func(
		ctx SpecContext,
	) {
		s := move(ctx, map[string]any{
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
		prev := legacydevicev2.Status{
			Owner:   new(dev.ResourceID()),
			Name:    dev.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Connected",
		}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.statuses.NewMigrationWriter(tx).Set(ctx, new(prev.ToAny()))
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
		s := move(ctx, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"client_timeout_ms":  60000,
			"session_timeout_ms": 30000,
		})
		Expect(s.Connection.SessionTimeout).To(Equal(30 * telem.Second))
		Expect(s.Connection.ClientTimeout).
			To(Equal(30*telem.Second - telem.Millisecond))
		Expect(limitReports(ctx)).To(HaveExactElements(And(
			ContainSubstring("`client_timeout_ms` 60000 is now 29999"),
			Not(ContainSubstring("session_timeout_ms")),
		)))
	})

	It("Should report the default client timeout that the session timeout cuts", func(
		ctx SpecContext,
	) {
		s := move(ctx, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"session_timeout_ms": 2000,
		})
		Expect(s.Connection.ClientTimeout).To(Equal(1999 * telem.Millisecond))
		Expect(limitReports(ctx)).To(HaveExactElements(And(
			ContainSubstring("`client_timeout_ms` 5000 is now 1999"),
			Not(ContainSubstring("session_timeout_ms")),
		)))
	})

	It("Should report no limit of a device whose timeouts a server accepts", func(
		ctx SpecContext,
	) {
		move(ctx, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"client_timeout_ms":  5000,
			"session_timeout_ms": 30000,
		})
		Expect(limitReports(ctx)).To(BeEmpty())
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
			Where(gorp.MatchKeys[device.Key, *device.Device](other.Key)).
			Exists(ctx, e.db)).To(BeTrue())
	})

	It("Should drop a device whose properties do not decode", func(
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
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		svc := open(ctx)
		Expect(svc.Servers.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should drop a device whose endpoint is not OPC UA", func(
		ctx SpecContext,
	) {
		e.create(ctx, opcMake, map[string]any{
			"endpoint": "http://localhost:4840",
			"username": "operator",
			"password": "hunter2",
		})
		svc := open(ctx)
		Expect(svc.Servers.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		Expect(e.secrets.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		Expect(e.devices.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should delete the certificates of a secured device it drops", func(
		ctx SpecContext,
	) {
		pem, _ := certtestutil.NewPair()
		e.create(ctx, opcMake, map[string]any{
			"endpoint":           "http://localhost:4840",
			"security_mode":      "Sign",
			"security_policy":    "Basic256Sha256",
			"server_certificate": pem,
			"client_certificate": "/pki/own/certs/client.der",
			"client_private_key": "/pki/own/private/private.pem",
		})
		svc := open(ctx)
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

	// The file of a client certificate names the rack, so it fails before the server.
	It("Should drop a device with a client certificate and no rack", func(
		ctx SpecContext,
	) {
		pem, _ := certtestutil.NewPair()
		dev := e.create(ctx, opcMake, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"username":           "operator",
			"password":           "hunter2",
			"security_mode":      "Sign",
			"security_policy":    "Basic256Sha256",
			"server_certificate": pem,
			"client_certificate": "/pki/own/certs/client.der",
			"client_private_key": "/pki/own/private/private.pem",
		})
		dev.Rack += 7
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		svc := open(ctx)
		Expect(svc.Servers.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		Expect(e.devices.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		Expect(e.secrets.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		Expect(e.certs.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		var all []status.Status[any]
		Expect(
			e.statuses.NewRetrieve[any]().Entries(&all).Exec(ctx, e.db),
		).To(Succeed())
		Expect(all).To(ContainElement(And(
			HaveField("Message", "Deleted device in the update"),
			HaveField("Description", ContainSubstring("does not exist")),
			HaveField("Description", Not(ContainSubstring("hunter2"))),
		)))
	})

	Describe("Bindings", func() {
		var index, temp, valve channel.Channel
		BeforeEach(func(ctx SpecContext) {
			index = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.channels.NewWriter(tx).Create(ctx, &index)
			})).To(Succeed())
			temp = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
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
				channeltestutil.StageIndexFacts(ctx, tx, index.Key(), temp.Key())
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
				if err := gorp.WrapWriter[device.Key, *device.Device](
					tx,
				).Set(ctx, &dev); err != nil {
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
						err = gorp.NewCreate[uuid.UUID, *v1.ReadConfig]().
							Entry(&c).Exec(ctx, tx)
					case v2.WriteConfig:
						c.Key, c.Device = uuid.New(), dev.Key
						err = gorp.NewCreate[uuid.UUID, *v2.WriteConfig]().
							Entry(&c).Exec(ctx, tx)
					case taskv2.Task:
						if c.Key == (uuid.UUID{}) {
							c.Key = uuid.New()
						}
						if c.Config != nil {
							c.Config["device"] = dev.Key
						}
						err = gorp.NewCreate[taskv2.Key, *taskv2.Task]().
							Entry(&c).Exec(ctx, tx)
					case taskv3.Task:
						err = gorp.NewCreate[taskv3.Key, *taskv3.Task]().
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

		It("Should bind reads and writes, but not the read of an index channel", func(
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
			Expect(s.Reads).To(ConsistOf(server.Read{
				Key:     temp.Key().String(),
				Node:    "nsu=urn:plc;s=PumpTemp",
				Channel: temp.Key(),
			}))
			Expect(s.Unresolved).To(BeEmpty())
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
					Channel: temp.Key(),
				}}},
				server.Unresolved{Variant: server.WriteUnresolved{Write: server.Write{
					Key:     valve.Key().String(),
					Node:    "ns=3;s=Valve",
					Channel: valve.Key(),
				}}},
			))
		})

		It("Should drop bindings to missing and bound channels", func(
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
			Expect(s.Reads).To(ConsistOf(
				server.Read{
					Key:     valve.Key().String(),
					Node:    "i=2",
					Channel: valve.Key(),
				},
				server.Read{Key: temp.Key().String(), Node: "i=3", Channel: temp.Key()},
			))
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
			*v2.WriteConfig,
		]{DB: e.db, Name: config.TableName("opc_write")}))
		Expect(gorp.NewCreate[uuid.UUID, *v2.WriteConfig]().
			Entries(&[]*v2.WriteConfig{&moved, &gone}).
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

	Describe("Time node", func() {
		var keys map[string]channel.Key
		BeforeEach(func(ctx SpecContext) {
			keys = map[string]channel.Key{"draft": 0, "gone": 999999}
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				w := e.channels.NewWriter(tx)
				for _, name := range []string{"A", "B"} {
					idx := channel.Channel{
						Name:     channeltestutil.UniqueChannelName(),
						DataType: telem.TimestampT,
					}
					if err := w.Create(ctx, &idx); err != nil {
						return err
					}
					data := channel.Channel{
						Name:     channeltestutil.UniqueChannelName(),
						DataType: telem.Float64T,
					}
					if err := w.Create(ctx, &data); err != nil {
						return err
					}
					channeltestutil.StageIndexFacts(ctx, tx, idx.Key(), data.Key())
					keys[name] = idx.Key()
					keys[strings.ToLower(name)] = data.Key()
				}
				virt := channel.Channel{
					Name:     channeltestutil.UniqueChannelName(),
					DataType: telem.Float64T,
					Virtual:  true,
				}
				if err := w.Create(ctx, &virt); err != nil {
					return err
				}
				keys["virt"] = virt.Key()
				return nil
			})).To(Succeed())
		})

		// An entry names its channel: "A" and "B" are index channels, "a" and "b"
		// their data channels, "virt" a virtual channel, "draft" no channel, and
		// "gone" a deleted one.
		type entry struct {
			name              string
			isIndex, disabled bool
		}
		type kept struct {
			Node     string
			Channel  channel.Key
			Disabled bool
		}
		node := func(name string) string { return "ns=2;s=" + name }

		// store stores a v1 config with entries, and returns its key.
		store := func(ctx SpecContext, entries []entry) uuid.UUID {
			GinkgoHelper()
			var old v1.ReadConfig
			old.Key = uuid.New()
			old.SampleRate, old.StreamRate, old.ArraySize = 50, 25, 1
			for _, en := range entries {
				var c v1.ReadChannel
				c.Key = en.name
				c.NodeID = node(en.name)
				c.Disabled = en.disabled
				c.Channel = keys[en.name]
				c.IsIndex = en.isIndex
				old.Channels = append(old.Channels, c)
			}
			stored := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[
				uuid.UUID,
				*v1.ReadConfig,
			]{DB: e.db, Name: config.TableName("opc_read")}))
			Expect(gorp.NewCreate[uuid.UUID, *v1.ReadConfig]().
				Entry(&old).
				Exec(ctx, e.db)).To(Succeed())
			Expect(stored.Close()).To(Succeed())
			return old.Key
		}

		// read returns the stored config with key.
		read := func(ctx SpecContext, key uuid.UUID) opcua.ReadConfig {
			GinkgoHelper()
			got := new(opcua.ReadConfig)
			Expect(gorp.NewRetrieve[uuid.UUID, *opcua.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *opcua.ReadConfig](key)).
				Entry(&got).
				Exec(ctx, e.db)).To(Succeed())
			return *got
		}

		migrate := func(ctx SpecContext, entries []entry) opcua.ReadConfig {
			GinkgoHelper()
			key := store(ctx, entries)
			svc := MustSucceed(opcua.OpenService(ctx, serviceConfig()))
			Expect(svc.Close()).To(Succeed())
			return read(ctx, key)
		}

		// part is a config after TimeMigration: the node of its time, or "" for none,
		// and the nodes of its entries.
		type part struct {
			time    string
			entries []string
		}
		partOf := func(c opcua.ReadConfig) part {
			var p part
			if c.Time != nil {
				p.time = c.Time.NodeID
			}
			for _, ch := range c.Channels {
				p.entries = append(p.entries, ch.NodeID)
			}
			return p
		}

		DescribeTable("Should give each stored config one time",
			func(ctx SpecContext, in []entry, want ...part) {
				key := store(ctx, in)
				svc := open(ctx)
				var added []uuid.UUID
				split := config.SplitTask(func(
					_ context.Context,
					_ gorp.Tx,
					from uuid.UUID,
					count int,
				) ([]uuid.UUID, error) {
					Expect(from).To(Equal(key))
					for range count {
						added = append(added, uuid.New())
					}
					return added, nil
				})
				Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.TimeMigration(split).
						Run(ctx, tx, alamos.Instrumentation{})
				})).To(Succeed())
				first := read(ctx, key)
				got := make([]part, 0, 1+len(added))
				got = append(got, partOf(first))
				for _, k := range added {
					c := read(ctx, k)
					Expect(c.SampleRate).To(Equal(first.SampleRate))
					Expect(c.StreamRate).To(Equal(first.StreamRate))
					Expect(c.AutoStart).To(Equal(first.AutoStart))
					got = append(got, partOf(c))
				}
				for i := range want {
					if want[i].time != "" {
						want[i].time = node(want[i].time)
					}
					for j, name := range want[i].entries {
						want[i].entries[j] = node(name)
					}
				}
				Expect(got).To(Equal(want))
			},
			Entry("with one time node",
				[]entry{{name: "A"}, {name: "a"}},
				part{time: "A", entries: []string{"a"}},
			),
			Entry("with two time nodes that time data, in two tasks",
				[]entry{{name: "A"}, {name: "a"}, {name: "B"}, {name: "b"}},
				part{time: "A", entries: []string{"a"}},
				part{time: "B", entries: []string{"b"}},
			),
			Entry("with a time node and data that the Driver stamped, in two tasks",
				[]entry{{name: "b"}, {name: "A"}, {name: "a"}},
				part{time: "A", entries: []string{"a"}},
				part{entries: []string{"b"}},
			),
			Entry("with data on two indexes that the Driver stamped, in one task",
				[]entry{{name: "a"}, {name: "b"}},
				part{entries: []string{"a", "b"}},
			),
			Entry("with a time node that times no entry, which stays an entry",
				[]entry{{name: "A"}, {name: "b"}},
				part{entries: []string{"A", "b"}},
			),
			Entry("with a time node that times no entry beside one that does",
				[]entry{{name: "B"}, {name: "A"}, {name: "a"}},
				part{time: "A", entries: []string{"B", "a"}},
			),
			Entry("with entries that have no time of their own, in the first task",
				[]entry{
					{name: "draft"},
					{name: "gone"},
					{name: "virt"},
					{name: "A"},
					{name: "a"},
					{name: "B"},
					{name: "b"},
				},
				part{time: "A", entries: []string{"draft", "gone", "virt", "a"}},
				part{time: "B", entries: []string{"b"}},
			),
			Entry("with a disabled time node, whose data the Driver stamped",
				[]entry{
					{name: "A"}, {name: "a"}, {name: "B", disabled: true}, {name: "b"},
				},
				part{time: "A", entries: []string{"a", "B"}},
				part{entries: []string{"b"}},
			),
		)

		labels := map[string]string{"A": "Times", "a": "Pressure", "b": "Flow"}
		// file returns the v2 config of entries, as v0.62 exports it.
		file := func(entries []entry) msgpack.EncodedJSON {
			chs := make([]any, len(entries))
			for i, en := range entries {
				chs[i] = map[string]any{
					"key": en.name, "name": labels[en.name], "node_id": node(en.name),
					"channel": keys[en.name], "is_index": en.isIndex,
					"disabled": en.disabled,
				}
			}
			return msgpack.EncodedJSON{"channels": chs}
		}

		DescribeTable("Should disable the entries of an import that have a second time",
			func(
				ctx SpecContext,
				in []entry,
				time string,
				want []entry,
				disabled func() string,
			) {
				svc := open(ctx)
				decoded := MustSucceed(svc.Read.Decode(ctx, v2.Version, file(in)))
				var out msgpack.EncodedJSON
				Expect(e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					out, err = decoded.Import(
						ctx, tx, "Tank farm", imex.ImportOptions{Allows: allowAll},
					)
					return err
				})).To(Succeed())
				Expect(out["time"]).To(HaveKeyWithValue("node_id", node(time)))
				matchers := make([]any, len(want))
				for i, w := range want {
					matchers[i] = SatisfyAll(
						HaveKeyWithValue("node_id", node(w.name)),
						HaveKeyWithValue("name", labels[w.name]),
						HaveKeyWithValue("channel", BeNumerically("==", keys[w.name])),
						HaveKeyWithValue("disabled", w.disabled),
					)
				}
				Expect(out["channels"]).To(HaveExactElements(matchers...))
				var stats []status.Status[any]
				Expect(e.statuses.NewRetrieve[any]().
					Entries(&stats).
					Exec(ctx, e.db)).To(Succeed())
				warned := HaveField(
					"Message", "Imported a task with some channels disabled",
				)
				if disabled == nil {
					Expect(stats).ToNot(ContainElement(warned))
					return
				}
				Expect(stats).To(ContainElement(SatisfyAll(
					warned,
					HaveField("Name", "Tank farm"),
					HaveField("Variant", status.VariantWarning),
					HaveField("Description", ContainSubstring(
						"disabled: "+disabled()+".",
					)),
				)))
			},
			Entry("from two time nodes with no mark",
				[]entry{{name: "A"}, {name: "a"}, {name: "B"}, {name: "b"}},
				"A",
				[]entry{
					{
						name: "a",
					},
					{name: "B", disabled: true},
					{name: "b", disabled: true},
				},
				func() string { return `"` + node("B") + `", "Flow"` },
			),
			Entry("from two marked time nodes",
				[]entry{
					{name: "A", isIndex: true},
					{name: "a"},
					{name: "B", isIndex: true},
					{name: "b"},
				},
				"A",
				[]entry{
					{
						name: "a",
					},
					{name: "B", disabled: true},
					{name: "b", disabled: true},
				},
				func() string { return `"` + node("B") + `", "Flow"` },
			),
			Entry("from the Driver, beside a marked time node",
				[]entry{{name: "b"}, {name: "A", isIndex: true}, {name: "a"}},
				"A",
				[]entry{{name: "b", disabled: true}, {name: "a"}},
				func() string { return `"Flow"` },
			),
			Entry("but none when the marked node times no entry",
				[]entry{{name: "A", isIndex: true}, {name: "B"}, {name: "b"}},
				"B", []entry{{name: "A"}, {name: "b"}}, nil,
			),
			Entry("but none when one marked node times all the data",
				[]entry{{name: "A", isIndex: true}, {name: "a"}},
				"A", []entry{{name: "a"}}, nil,
			),
		)

		DescribeTable(
			"Should disable the entries of a file from before the upgrade that "+
				"have a second time",
			func(
				ctx SpecContext,
				in []entry,
				time string,
				want []entry,
				disabled func() string,
			) {
				Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
					for _, name := range []string{"A", "B"} {
						data := keys[strings.ToLower(name)]
						if err := gorp.WrapWriter[
							channel.Key, *channel.RetiredClock,
						](tx).Set(ctx, &channel.RetiredClock{
							Key: keys[name], Path: name, Users: []channel.Key{data},
						}); err != nil {
							return err
						}
						if err := channel.ClearIndexFacts(
							ctx, tx, channel.Keys{data, keys[name]},
						); err != nil {
							return err
						}
						if err := gorp.NewDelete[channel.Key, *channel.Channel]().
							Where(gorp.MatchKeys[channel.Key, *channel.Channel](keys[name])).
							Exec(ctx, tx); err != nil {
							return err
						}
					}
					return nil
				})).To(Succeed())
				// The upgrade removed the channels of "A" and "B".
				left := maps.Clone(keys)
				left["A"], left["B"] = 0, 0
				svc := open(ctx)
				decoded := MustSucceed(svc.Read.Decode(ctx, v2.Version, file(in)))
				var out msgpack.EncodedJSON
				Expect(e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					out, err = decoded.Import(
						ctx, tx, "Tank farm", imex.ImportOptions{Allows: allowAll},
					)
					return err
				})).To(Succeed())
				Expect(out["time"]).To(HaveKeyWithValue("node_id", node(time)))
				matchers := make([]any, len(want))
				for i, w := range want {
					matchers[i] = SatisfyAll(
						HaveKeyWithValue("node_id", node(w.name)),
						HaveKeyWithValue("name", labels[w.name]),
						HaveKeyWithValue("channel", BeNumerically("==", left[w.name])),
						HaveKeyWithValue("disabled", w.disabled),
					)
				}
				Expect(out["channels"]).To(HaveExactElements(matchers...))
				var stats []status.Status[any]
				Expect(e.statuses.NewRetrieve[any]().
					Entries(&stats).
					Exec(ctx, e.db)).To(Succeed())
				warned := HaveField(
					"Message", "Imported a task with some channels disabled",
				)
				if disabled == nil {
					Expect(stats).ToNot(ContainElement(warned))
					return
				}
				Expect(stats).To(ContainElement(SatisfyAll(
					warned,
					HaveField("Name", "Tank farm"),
					HaveField("Variant", status.VariantWarning),
					HaveField("Description", ContainSubstring(
						"disabled: "+disabled()+".",
					)),
				)))
			},
			Entry("from two time nodes with no mark",
				[]entry{{name: "A"}, {name: "a"}, {name: "B"}, {name: "b"}},
				"A",
				[]entry{
					{
						name: "a",
					},
					{name: "B", disabled: true},
					{name: "b", disabled: true},
				},
				func() string { return `"` + node("B") + `", "Flow"` },
			),
			Entry("from two marked time nodes",
				[]entry{
					{name: "A", isIndex: true},
					{name: "a"},
					{name: "B", isIndex: true},
					{name: "b"},
				},
				"A",
				[]entry{
					{
						name: "a",
					},
					{name: "B", disabled: true},
					{name: "b", disabled: true},
				},
				func() string { return `"` + node("B") + `", "Flow"` },
			),
			Entry("from the Driver, beside a marked time node",
				[]entry{{name: "b"}, {name: "A", isIndex: true}, {name: "a"}},
				"A",
				[]entry{{name: "b", disabled: true}, {name: "a"}},
				func() string { return `"Flow"` },
			),
			Entry("but none when the marked node times no entry",
				[]entry{{name: "A", isIndex: true}, {name: "B"}, {name: "b"}},
				"B", []entry{{name: "A"}, {name: "b"}}, nil,
			),
			Entry("but none when one marked node times all the data",
				[]entry{{name: "A", isIndex: true}, {name: "a"}},
				"A", []entry{{name: "a"}}, nil,
			),
		)

		It("Should keep both times of a config that a task held", func(
			ctx SpecContext,
		) {
			svc := open(ctx)
			out := MustSucceed(
				MustSucceed(svc.Read.Decode(ctx, v2.Version, file([]entry{
					{name: "A", isIndex: true},
					{name: "a"},
					{name: "B", isIndex: true},
					{name: "b"},
				}))).Normalize(ctx, e.db),
			)
			Expect(out).ToNot(HaveKey("time"))
			Expect(out["channels"]).To(HaveExactElements(
				HaveKeyWithValue("node_id", node("A")),
				HaveKeyWithValue("node_id", node("a")),
				HaveKeyWithValue("node_id", node("B")),
				HaveKeyWithValue("node_id", node("b")),
			))
		})

		DescribeTable("Should keep the time source of a v0.62 task",
			func(ctx SpecContext, in []entry, time string, want []entry) {
				cfg := migrate(ctx, in)
				if time == "" {
					Expect(cfg.Time).To(BeNil())
				} else {
					Expect(cfg.Time).To(HaveValue(HaveField("NodeID", node(time))))
				}
				got := make([]kept, len(cfg.Channels))
				for i, c := range cfg.Channels {
					got[i] = kept{
						Node:     c.NodeID,
						Channel:  c.Channel,
						Disabled: c.Disabled,
					}
				}
				expected := make([]kept, len(want))
				for i, w := range want {
					expected[i] = kept{Node: node(w.name), Disabled: w.disabled}
					if !w.isIndex {
						expected[i].Channel = keys[w.name]
					}
				}
				Expect(got).To(Equal(expected))
			},
			Entry("one enabled index channel that times all the data",
				[]entry{{name: "A", isIndex: true}, {name: "a"}},
				"A", []entry{{name: "a"}},
			),
			Entry("an index channel with the flag off",
				[]entry{{name: "a"}, {name: "A"}},
				"A", []entry{{name: "a"}},
			),
			Entry("an index channel beside a virtual channel",
				[]entry{{name: "A"}, {name: "a"}, {name: "virt"}},
				"A", []entry{{name: "a"}, {name: "virt"}},
			),
			Entry("an index channel beside one that no data channel of the task uses",
				[]entry{{name: "A"}, {name: "a"}, {name: "B"}},
				"A", []entry{{name: "a"}, {name: "B"}},
			),
			Entry("the flag on a data channel",
				[]entry{{name: "a", isIndex: true}},
				"", []entry{{name: "a"}},
			),
			Entry("a disabled index channel",
				[]entry{{name: "A", isIndex: true, disabled: true}, {name: "a"}},
				"", []entry{{name: "A", isIndex: true, disabled: true}, {name: "a"}},
			),
			Entry("only an index channel",
				[]entry{{name: "A", isIndex: true}},
				"", []entry{{name: "A"}},
			),
			Entry("two enabled index channels, each with data",
				[]entry{
					{name: "A", isIndex: true},
					{name: "a"},
					{name: "B", isIndex: true},
					{name: "b"},
				},
				"", []entry{{name: "A"}, {name: "a"}, {name: "B"}, {name: "b"}},
			),
			Entry("an index channel with data on it and on another index",
				[]entry{{name: "A", isIndex: true}, {name: "a"}, {name: "b"}},
				"", []entry{{name: "A"}, {name: "a"}, {name: "b"}},
			),
			Entry("an index channel that no data channel of the task uses",
				[]entry{{name: "A", isIndex: true}, {name: "b"}},
				"", []entry{{name: "A"}, {name: "b"}},
			),
			Entry("data channels on two indexes",
				[]entry{{name: "a"}, {name: "b"}},
				"", []entry{{name: "a"}, {name: "b"}},
			),
			Entry("a flagged draft",
				[]entry{{name: "draft", isIndex: true}, {name: "a"}},
				"draft", []entry{{name: "a"}},
			),
			Entry("a flagged deleted channel",
				[]entry{{name: "gone", isIndex: true}, {name: "a"}},
				"gone", []entry{{name: "a"}},
			),
		)

		It(
			"Should keep the time node of a moved config when the Core opens again",
			func(
				ctx SpecContext,
			) {
				cfg := migrate(ctx, []entry{{name: "A", isIndex: true}, {name: "a"}})
				Expect(cfg.Time).To(HaveValue(HaveField("NodeID", node("A"))))
				open(ctx)
				got := new(opcua.ReadConfig)
				Expect(gorp.NewRetrieve[uuid.UUID, *opcua.ReadConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *opcua.ReadConfig](cfg.Key)).
					Entry(&got).
					Exec(ctx, e.db)).To(Succeed())
				Expect(*got).To(Equal(cfg))
			},
		)

		DescribeTable("Should keep the time node of an import from another Core",
			func(ctx SpecContext, version imex.Version, in msgpack.EncodedJSON) {
				svc := open(ctx)
				out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, version, in)).
					Normalize(ctx, e.db))
				Expect(out["time"]).To(HaveKeyWithValue("node_id", node("A")))
				Expect(out["channels"]).To(ConsistOf(
					HaveKeyWithValue("node_id", node("a")),
				))
			},
			Entry("from v0.62", v2.Version, msgpack.EncodedJSON{"channels": []any{
				map[string]any{
					"key":      "A",
					"node_id":  node("A"),
					"channel":  999998,
					"is_index": true,
				},
				map[string]any{"key": "a", "node_id": node("a"), "channel": 999997},
			}}),
			Entry("held by a task", imex.Version(0), msgpack.EncodedJSON{
				"sampleRate": 10,
				"streamRate": 5,
				"channels": []any{
					map[string]any{
						"key": "A", "enabled": true, "nodeId": node("A"),
						"channel": 999998, "useAsIndex": true,
					},
					map[string]any{
						"key": "a", "enabled": true, "nodeId": node("a"),
						"channel": 999997,
					},
				},
			}),
		)

		It("Should keep the index channel of an import that reads only its index", func(
			ctx SpecContext,
		) {
			svc := open(ctx)
			out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, v2.Version,
				msgpack.EncodedJSON{"channels": []any{map[string]any{
					"key":      "A",
					"node_id":  node("A"),
					"channel":  keys["A"],
					"is_index": true,
				}}},
			)).Normalize(ctx, e.db))
			Expect(out).ToNot(HaveKey("time"))
			Expect(out["channels"]).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("node_id", node("A")),
				HaveKeyWithValue("channel", BeNumerically("==", keys["A"])),
			)))
		})

		It("Should keep each channel of a v0.63 file that reads a v0.62 index as data",
			func(ctx SpecContext) {
				Expect(gorp.WrapWriter[channel.Key, *channel.RetiredClock](e.db).Set(
					ctx,
					&channel.RetiredClock{
						Key: keys["A"], Path: "A", Users: channel.Keys{keys["a"]},
					},
				)).To(Succeed())
				svc := open(ctx)
				out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, v3.Version,
					msgpack.EncodedJSON{"channels": []any{
						map[string]any{
							"key": "A", "node_id": node("A"), "channel": keys["A"],
						},
						map[string]any{
							"key": "a", "node_id": node("a"), "channel": keys["a"],
						},
					}},
				)).Normalize(ctx, e.db))
				Expect(out).ToNot(HaveKey("time"))
				Expect(out["channels"]).To(HaveExactElements(
					SatisfyAll(
						HaveKeyWithValue("node_id", node("A")),
						HaveKeyWithValue("channel", BeNumerically("==", keys["A"])),
					),
					SatisfyAll(
						HaveKeyWithValue("node_id", node("a")),
						HaveKeyWithValue("channel", BeNumerically("==", keys["a"])),
					),
				))
			},
		)

		DescribeTable("Should give a time node to a config that skips the stored steps",
			func(
				ctx SpecContext,
				version imex.Version,
				config func(key func(string) channel.Key) msgpack.EncodedJSON,
			) {
				in := config(func(name string) channel.Key { return keys[name] })
				svc := open(ctx)
				out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, version, in)).
					Normalize(ctx, e.db))
				Expect(out["time"]).To(HaveKeyWithValue("node_id", node("A")))
				Expect(out["channels"]).To(ConsistOf(
					HaveKeyWithValue("node_id", node("a")),
				))
			},
			Entry("an import from v0.62", v2.Version,
				func(key func(string) channel.Key) msgpack.EncodedJSON {
					return msgpack.EncodedJSON{"channels": []any{
						map[string]any{
							"key": "A", "node_id": node("A"), "channel": key("A"),
						},
						map[string]any{
							"key": "a", "node_id": node("a"), "channel": key("a"),
						},
					}}
				},
			),
			Entry("a config that a task held", imex.Version(0),
				func(key func(string) channel.Key) msgpack.EncodedJSON {
					return msgpack.EncodedJSON{
						"sampleRate": 10,
						"streamRate": 5,
						"channels": []any{
							map[string]any{
								"key": "A", "enabled": true, "nodeId": node("A"),
								"channel": key("A"), "useAsIndex": false,
							},
							map[string]any{
								"key": "a", "enabled": true, "nodeId": node("a"),
								"channel": key("a"),
							},
						},
					}
				},
			),
		)
	})
})
