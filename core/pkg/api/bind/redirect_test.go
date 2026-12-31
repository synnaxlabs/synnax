// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bind_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	svcauth "github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	opcua "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	wsserver "github.com/synnaxlabs/synnax/pkg/service/websocket/server"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
)

// connector is a stored record that sends a secret to an address.
type connector struct {
	id resource.ID
	// set returns a write that sets the field at path.
	set func(path []string, value any) apply
}

var _ = Describe("Redirected secrets", func() {
	var (
		u          user.User
		rck, other rack.Rack
		key        secret.Key
	)
	stage := func(ctx context.Context, f apply) {
		GinkgoHelper()
		Expect(
			db.WithTx(ctx, func(tx gorp.Tx) error { return f(ctx, tx) }),
		).To(Succeed())
	}
	newRack := func(ctx context.Context) rack.Rack {
		GinkgoHelper()
		r := rack.Rack{
			Name: "rack-" + uuid.New().String(),
			Integrations: []rack.Integration{
				rack.IntegrationKafka,
				rack.IntegrationMqtt,
				rack.IntegrationRTSP,
				rack.IntegrationSift,
			},
		}
		stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
			return svc.Rack.NewWriter(tx).Create(ctx, &r)
		})
		return r
	}
	newSecret := func(ctx context.Context) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
			return svc.Secret.NewWriter(tx).Create(ctx, &s, []byte("value"))
		})
		return s.Base().Key
	}
	BeforeEach(func(ctx SpecContext) {
		u = newUser(ctx)
		rck, other = newRack(ctx), newRack(ctx)
		key = newSecret(ctx)
		grant(ctx, u, access.ActionUpdate, rck.ResourceID(), other.ResourceID())
		grant(ctx, u, access.ActionUpdate, resource.ID{Type: resource.TypeStatus})
		grant(ctx, u, access.ActionCreate, resource.ID{Type: resource.TypeStatus})
	})
	address := xnet.Address{Host: "plant.example.com"}
	name := func() string { return "record-" + uuid.New().String() }
	verified := tls.TLS{ServerTrust: tls.ServerTrust{
		Variant: tls.SystemRootsServerTrust{},
	}}

	makers := map[string]func(context.Context) connector{
		"git": func(ctx context.Context) connector {
			GinkgoHelper()
			r := remote.Remote{
				Key:    uuid.New(),
				URL:    "https://git.example.com/rig.git",
				Branch: "main",
				Auth: remote.Auth{Variant: remote.TokenAuth{
					TLS: verified, Username: "op", Token: key,
				}},
			}
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				return svc.GitRemote.NewWriter(tx).Create(ctx, &r)
			})
			DeferCleanup(func(ctx SpecContext) {
				stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
					return svc.GitRemote.NewWriter(tx).Delete(ctx, r.Key)
				})
			})
			return connector{
				id: remote.ResourceID(r.Key),
				set: func(path []string, value any) apply {
					return func(ctx context.Context, tx gorp.Tx) error {
						return svc.GitRemote.NewWriter(tx).Apply(
							ctx, r.Key, remote.NewSetAction(remote.SetPayload{
								Path: path, Value: value,
							}),
						)
					}
				},
			}
		},
		"sift": func(ctx context.Context) connector {
			GinkgoHelper()
			var r environment.Environment
			r.SetDefaults()
			r.Key, r.Rack, r.Name = uuid.New(), rck.Key, name()
			r.Address = address
			r.APIKey = &key
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				return svc.Sift.Environments.NewWriter(tx).Create(ctx, &r)
			})
			return connector{
				id: environment.ResourceID(r.Key),
				set: func(path []string, value any) apply {
					return func(ctx context.Context, tx gorp.Tx) error {
						return svc.Sift.Environments.NewWriter(tx).Apply(
							ctx, r.Key, environment.NewSetAction(environment.SetPayload{
								Path: path, Value: value,
							}),
						)
					}
				},
			}
		},
		"kafka": func(ctx context.Context) connector {
			GinkgoHelper()
			var r cluster.Cluster
			r.SetDefaults()
			r.Key, r.Rack, r.Name = uuid.New(), rck.Key, name()
			r.Brokers = []xnet.Address{address}
			r.Transport = cluster.Transport{
				Variant: cluster.TLSTransport{TLS: verified},
			}
			r.Auth = cluster.Auth{Variant: cluster.ScramSha256Auth{
				Credentials: cluster.Credentials{Username: "op", Password: key},
			}}
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				return svc.Kafka.Clusters.NewWriter(tx).Create(ctx, &r)
			})
			return connector{
				id: cluster.ResourceID(r.Key),
				set: func(path []string, value any) apply {
					return func(ctx context.Context, tx gorp.Tx) error {
						return svc.Kafka.Clusters.NewWriter(tx).Apply(
							ctx, r.Key, cluster.NewSetAction(cluster.SetPayload{
								Path: path, Value: value,
							}),
						)
					}
				},
			}
		},
		"mqtt": func(ctx context.Context) connector {
			GinkgoHelper()
			var r broker.Broker
			r.SetDefaults()
			r.Key, r.Rack, r.Name = uuid.New(), rck.Key, name()
			r.Address = address
			r.Transport = tls.Transport{Variant: tls.TLSTransport{TLS: verified}}
			r.Auth = broker.Auth{Variant: broker.UsernameAuth{
				Username: "op", Password: &key,
			}}
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				return svc.MQTT.Brokers.NewWriter(tx).Create(ctx, &r)
			})
			return connector{
				id: broker.ResourceID(r.Key),
				set: func(path []string, value any) apply {
					return func(ctx context.Context, tx gorp.Tx) error {
						return svc.MQTT.Brokers.NewWriter(tx).Apply(
							ctx, r.Key, broker.NewSetAction(broker.SetPayload{
								Path: path, Value: value,
							}),
						)
					}
				},
			}
		},
		"rtsp": func(ctx context.Context) connector {
			GinkgoHelper()
			var r camera.Camera
			r.SetDefaults()
			r.Key, r.Rack, r.Name = uuid.New(), rck.Key, name()
			r.Address = address
			r.Transport = tls.Transport{Variant: tls.TLSTransport{TLS: verified}}
			r.Auth = camera.Auth{Variant: camera.UsernameAuth{
				Username: "op", Password: &key,
			}}
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				return svc.RTSP.Cameras.NewWriter(tx).Create(ctx, &r)
			})
			return connector{
				id: camera.ResourceID(r.Key),
				set: func(path []string, value any) apply {
					return func(ctx context.Context, tx gorp.Tx) error {
						return svc.RTSP.Cameras.NewWriter(tx).Apply(
							ctx, r.Key, camera.NewSetAction(camera.SetPayload{
								Path: path, Value: value,
							}),
						)
					}
				},
			}
		},
		"http": func(ctx context.Context) connector {
			GinkgoHelper()
			var r httpserver.Server
			r.SetDefaults()
			r.Key, r.Rack, r.Name = uuid.New(), rck.Key, name()
			r.Address = address
			r.Auth = auth.Auth{Variant: auth.BearerAuth{Token: key}}
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				return svc.HTTP.Servers.NewWriter(tx).Create(ctx, &r)
			})
			return connector{
				id: httpserver.ResourceID(r.Key),
				set: func(path []string, value any) apply {
					return func(ctx context.Context, tx gorp.Tx) error {
						return svc.HTTP.Servers.NewWriter(tx).Apply(
							ctx, r.Key, httpserver.NewSetAction(httpserver.SetPayload{
								Path: path, Value: value,
							}),
						)
					}
				},
			}
		},
		"websocket": func(ctx context.Context) connector {
			GinkgoHelper()
			var r wsserver.Server
			r.SetDefaults()
			r.Key, r.Rack, r.Name = uuid.New(), rck.Key, name()
			r.Address = address
			r.Auth = auth.Auth{Variant: auth.BearerAuth{Token: key}}
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				return svc.WebSocket.Servers.NewWriter(tx).Create(ctx, &r)
			})
			return connector{
				id: wsserver.ResourceID(r.Key),
				set: func(path []string, value any) apply {
					return func(ctx context.Context, tx gorp.Tx) error {
						return svc.WebSocket.Servers.NewWriter(tx).Apply(
							ctx, r.Key, wsserver.NewSetAction(wsserver.SetPayload{
								Path: path, Value: value,
							}),
						)
					}
				},
			}
		},
		"opcua": func(ctx context.Context) connector {
			GinkgoHelper()
			var r opcua.Server
			r.SetDefaults()
			r.Key, r.Rack, r.Name = uuid.New(), rck.Key, name()
			r.Connection.Endpoint = "opc.tcp://plc:4840"
			r.Connection.Auth = opcua.Auth{Variant: opcua.UsernameAuth{
				Username: "op", Password: &key,
			}}
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				return svc.OPCUA.Servers.NewWriter(tx).Create(ctx, &r)
			})
			return connector{
				id: opcua.ResourceID(r.Key),
				set: func(path []string, value any) apply {
					return func(ctx context.Context, tx gorp.Tx) error {
						return svc.OPCUA.Servers.NewWriter(tx).Apply(
							ctx, r.Key, opcua.NewSetAction(opcua.SetPayload{
								Path: path, Value: value,
							}),
						)
					}
				},
			}
		},
	}
	makers["link"] = func(ctx context.Context) connector {
		GinkgoHelper()
		l := link.Link{
			Name: name(),
			Route: link.Route{Variant: link.DialRoute{
				Address:   address,
				Transport: tls.Transport{Variant: tls.TLSTransport{TLS: verified}},
			}},
			Secret: key,
		}
		stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
			// A Core with no name holds no link.
			if err := svc.Core.NewWriter(tx).Rename(ctx, "Core B"); err != nil {
				return err
			}
			return svc.Link.NewWriter(tx).Create(ctx, &l)
		})
		return connector{
			id: link.ResourceID(l.Key),
			set: func(path []string, value any) apply {
				return func(ctx context.Context, tx gorp.Tx) error {
					return svc.Link.NewWriter(tx).Apply(
						ctx, l.Key, link.NewSetAction(link.SetPayload{
							Path: path, Value: value,
						}),
					)
				}
			},
		}
	}
	// open makes a connector of a kind that uses key, which u can update.
	open := func(ctx context.Context, kind string) connector {
		GinkgoHelper()
		c := makers[kind](ctx)
		grant(ctx, u, access.ActionUpdate, c.id)
		return c
	}
	plaintext := map[string]any{"type": "plaintext"}
	unverified := map[string]any{
		"type":         "tls",
		"server_trust": map[string]any{"type": "validation_disabled"},
	}
	moved := map[string]any{"host": "other.example.com"}

	DescribeTable("Should need retrieve on the secret to change where or how it goes",
		func(ctx SpecContext, kind string, path []string, value any) {
			c := open(ctx, kind)
			Expect(write(ctx, u, c.set(path, value))).
				To(denied(u, access.ActionRetrieve, secret.ResourceID(key)))
			grant(ctx, u, access.ActionRetrieve, secret.ResourceID(key))
			Expect(write(ctx, u, c.set(path, value))).To(Succeed())
		},
		Entry("the URL of a Git remote",
			"git", []string{"url"}, "https://other.example.com/rig.git"),
		Entry("the certificate checks of a Git remote",
			"git", []string{"auth", "server_trust"},
			map[string]any{"type": "validation_disabled"}),
		Entry("the address of a Sift environment", "sift", []string{"address"}, moved),
		Entry("the transport of a Sift environment",
			"sift", []string{"transport"}, plaintext),
		Entry("the certificate checks of a Sift environment",
			"sift", []string{"transport"}, unverified),
		Entry("the brokers of a Kafka cluster",
			"kafka", []string{"brokers"}, []any{moved}),
		Entry("the transport of a Kafka cluster",
			"kafka", []string{"transport"}, plaintext),
		Entry("the mechanism of a Kafka cluster",
			"kafka", []string{"auth", "mechanism"}, "plain"),
		Entry("the address of an MQTT broker", "mqtt", []string{"address"}, moved),
		Entry("the transport of an MQTT broker",
			"mqtt", []string{"transport"}, plaintext),
		Entry("the address of an RTSP camera", "rtsp", []string{"address"}, moved),
		Entry("the transport of an RTSP camera",
			"rtsp", []string{"transport"}, plaintext),
		Entry("the address of an HTTP server", "http", []string{"address"}, moved),
		Entry("the port of an HTTP server",
			"http", []string{"address", "port"}, 8443),
		Entry("the base path of an HTTP server",
			"http", []string{"base_path"}, "/v2"),
		Entry("the certificate checks of an HTTP server",
			"http", []string{"transport"}, unverified),
		Entry("the address of a WebSocket server",
			"websocket", []string{"address"}, moved),
		Entry("the transport of a WebSocket server",
			"websocket", []string{"transport"}, plaintext),
		Entry("the endpoint of an OPC UA server",
			"opcua", []string{"connection", "endpoint"}, "opc.tcp://other:4840"),
		Entry("the address of a link", "link", []string{"route", "address"}, moved),
		Entry("the certificate checks of a link",
			"link", []string{"route", "transport"}, unverified),
	)

	DescribeTable("Should need retrieve on the secret to move its record to a rack",
		func(ctx SpecContext, kind string) {
			c := open(ctx, kind)
			move := c.set([]string{"rack"}, other.Key)
			Expect(write(ctx, u, move)).
				To(denied(u, access.ActionRetrieve, secret.ResourceID(key)))
			grant(ctx, u, access.ActionRetrieve, secret.ResourceID(key))
			Expect(write(ctx, u, move)).To(Succeed())
		},
		Entry("a Sift environment", "sift"),
		Entry("a Kafka cluster", "kafka"),
		Entry("an MQTT broker", "mqtt"),
		Entry("an RTSP camera", "rtsp"),
		Entry("an HTTP server", "http"),
		Entry("a WebSocket server", "websocket"),
		Entry("an OPC UA server", "opcua"),
	)

	DescribeTable("Should need no access to the secret for any other change",
		func(ctx SpecContext, kind string, path []string, value any) {
			c := open(ctx, kind)
			Expect(write(ctx, u, c.set(path, value))).To(Succeed())
		},
		Entry("the branch of a Git remote", "git", []string{"branch"}, "develop"),
		Entry("the folder of a Git remote", "git", []string{"folder"}, "synnax"),
		Entry("the name of a Sift environment", "sift", []string{"name"}, "Flight"),
		Entry("the name of a Kafka cluster", "kafka", []string{"name"}, "Plant"),
		Entry("the name of an MQTT broker", "mqtt", []string{"name"}, "Broker"),
		Entry("the keep alive of an MQTT broker",
			"mqtt", []string{"keep_alive"}, 60*telem.Second),
		Entry("the client ID of an MQTT broker",
			"mqtt", []string{"client_id"}, "synnax"),
		Entry("the name of an RTSP camera", "rtsp", []string{"name"}, "Pad"),
		Entry("the name of an HTTP server", "http", []string{"name"}, "Weather"),
		Entry("the timeout of an HTTP server",
			"http", []string{"timeout"}, 2*telem.Second),
		Entry("the health check of an HTTP server",
			"http", []string{"health_check", "path"}, "/health"),
		Entry("the name of a WebSocket server", "websocket", []string{"name"}, "Feed"),
		Entry("the message size of a WebSocket server",
			"websocket", []string{"max_message_size"}, 1024),
		Entry("the name of an OPC UA server", "opcua", []string{"name"}, "PLC"),
		Entry("the client timeout of an OPC UA server",
			"opcua", []string{"connection", "client_timeout"}, 6*telem.Second),
		Entry("the name of a link", "link", []string{"name"}, "Core C"),
	)

	It("Should need no access to a secret that the change takes out", func(
		ctx SpecContext,
	) {
		c := open(ctx, "http")
		Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
			if err := c.set([]string{"auth"}, map[string]any{"type": "none"})(
				ctx, tx,
			); err != nil {
				return err
			}
			return c.set([]string{"address"}, moved)(ctx, tx)
		})).To(Succeed())
	})

	It("Should let a rack change a record that stays on it", func(ctx SpecContext) {
		c := open(ctx, "http")
		Expect(writeAs(ctx, rck.ResourceID(), c.set([]string{"address"}, moved))).
			To(Succeed())
	})

	It("Should need retrieve on the secret in a narrowed session of the rack", func(
		ctx SpecContext,
	) {
		c := open(ctx, "http")
		Expect(writeIn(ctx, svcauth.Session{
			Subject: rck.ResourceID(),
			Scope: &svcauth.Scope{
				Name: "Alice",
				Permissions: []svcauth.Permission{{
					Types: []resource.Type{
						c.id.Type, resource.TypeRack, resource.TypeStatus,
					},
					Actions: access.AllActions,
				}},
			},
		}, c.set([]string{"address"}, moved))).To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(
				"cannot %s %s", access.ActionRetrieve, secret.ResourceID(key),
			)),
		))
	})

	Describe("OPC UA trust", func() {
		var (
			s      opcua.Server
			client certificate.Key
		)
		createCertificate := func(ctx context.Context, withKey bool) certificate.Key {
			GinkgoHelper()
			certPEM, keyPEM := certtestutil.NewPair()
			if !withKey {
				keyPEM = ""
			}
			c := certificate.Certificate{Variant: certificate.StoredCertificate{
				Base: certificate.Base{Name: uuid.New().String()},
				Pem:  certPEM,
			}}
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				return svc.Certificate.NewWriter(tx).Create(ctx, &c, []byte(keyPEM))
			})
			return c.Base().Key
		}
		run := func(a opcua.Action) apply {
			return func(ctx context.Context, tx gorp.Tx) error {
				return svc.OPCUA.Servers.NewWriter(tx).Apply(ctx, s.Key, a)
			}
		}
		var pinned certificate.Key
		BeforeEach(func(ctx SpecContext) {
			client, pinned = createCertificate(ctx, true), createCertificate(ctx, false)
			var ch opcua.SecuredChannel
			ch.SetDefaults()
			ch.Policy = opcua.SecurityPolicyBasic256Sha256
			ch.ClientCertificate = &client
			ch.ServerTrust = opcua.Trust{Variant: opcua.PinnedTrust{
				Certificate: pinned, Unconfirmed: true,
			}}
			s = opcua.Server{Key: uuid.New(), Rack: rck.Key, Name: name()}
			s.Connection.SetDefaults()
			s.Connection.Endpoint = "opc.tcp://plc:4840"
			s.Connection.Security = opcua.Security{
				Variant: opcua.SignAndEncryptSecurity{SecuredChannel: ch},
			}
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				return svc.OPCUA.Servers.NewWriter(tx).Create(ctx, &s)
			})
			grant(ctx, u, access.ActionUpdate, opcua.ResourceID(s.Key))
		})

		It("Should need retrieve on the client certificate to disable validation",
			func(ctx SpecContext) {
				disable := run(opcua.NewDisableValidationAction(
					opcua.DisableValidationPayload{},
				))
				Expect(write(ctx, u, disable)).To(denied(
					u, access.ActionRetrieve, certificate.ResourceID(client),
				))
				grant(ctx, u, access.ActionRetrieve, certificate.ResourceID(client))
				Expect(write(ctx, u, disable)).To(Succeed())
			},
		)

		It("Should need no access to the client certificate to confirm a pin",
			func(ctx SpecContext) {
				Expect(write(ctx, u, run(opcua.NewPinAction(opcua.PinPayload{
					Endpoint:    s.Connection.Endpoint,
					Policy:      opcua.SecurityPolicyBasic256Sha256,
					Certificate: pinned,
				})))).To(Succeed())
			},
		)
	})

	Describe("Trusted certificates", func() {
		var (
			ca   certificate.Key
			conn cluster.Cluster
		)
		newPEM := func() string {
			GinkgoHelper()
			certPEM, _ := certtestutil.NewPair()
			return certPEM
		}
		stored := func(k certificate.Key) certificate.Certificate {
			GinkgoHelper()
			return certificate.Certificate{Variant: certificate.StoredCertificate{
				Base: certificate.Base{Key: k, Name: uuid.New().String()},
				Pem:  newPEM(),
			}}
		}
		trust := func(k certificate.Key) cluster.Transport {
			return cluster.Transport{Variant: cluster.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{
					Variant: tls.CertificateAuthorityServerTrust{Certificate: k},
				},
			}}}
		}
		BeforeEach(func(ctx SpecContext) {
			c := stored(uuid.New())
			ca = c.Base().Key
			conn = cluster.Cluster{}
			conn.SetDefaults()
			conn.Key, conn.Rack, conn.Name = uuid.New(), rck.Key, name()
			conn.Brokers = []xnet.Address{address}
			conn.Transport = trust(ca)
			conn.Auth = cluster.Auth{Variant: cluster.PlainAuth{
				Credentials: cluster.Credentials{Username: "op", Password: key},
			}}
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				if err := svc.Certificate.NewWriter(tx).
					Create(ctx, &c, nil); err != nil {
					return err
				}
				return svc.Kafka.Clusters.NewWriter(tx).Create(ctx, &conn)
			})
			grant(ctx, u, access.ActionUpdate, certificate.ResourceID(ca))
		})
		certificateAction := func(a certificate.Action) apply {
			return func(ctx context.Context, tx gorp.Tx) error {
				_, err := svc.Certificate.NewWriter(tx).Apply(ctx, ca, a)
				return err
			}
		}
		replacePEM := func() apply {
			GinkgoHelper()
			return certificateAction(certificate.NewReplacePemAction(
				certificate.ReplacePemPayload{Pem: newPEM()},
			))
		}
		setCluster := func(path string, value any) apply {
			return func(ctx context.Context, tx gorp.Tx) error {
				return svc.Kafka.Clusters.NewWriter(tx).Apply(
					ctx, conn.Key, cluster.NewSetAction(cluster.SetPayload{
						Path: []string{path}, Value: value,
					}),
				)
			}
		}
		inOne := func(writes ...apply) apply {
			return func(ctx context.Context, tx gorp.Tx) error {
				for _, w := range writes {
					if err := w(ctx, tx); err != nil {
						return err
					}
				}
				return nil
			}
		}

		It(
			"Should need retrieve on the secret of a connection to replace the PEM",
			func(
				ctx SpecContext,
			) {
				Expect(write(ctx, u, replacePEM())).To(MatchError(access.ErrDenied))
				grant(ctx, u, access.ActionRetrieve, secret.ResourceID(key))
				Expect(write(ctx, u, replacePEM())).To(Succeed())
			},
		)

		It("Should name the connection only when the user can retrieve it", func(
			ctx SpecContext,
		) {
			Expect(write(ctx, u, replacePEM())).To(MatchError(SatisfyAll(
				ContainSubstring("a record that uses %s", certificate.ResourceID(ca)),
				Not(ContainSubstring(conn.Key.String())),
				Not(ContainSubstring(key.String())),
			)))
			grant(ctx, u, access.ActionRetrieve, cluster.ResourceID(conn.Key))
			Expect(write(ctx, u, replacePEM())).To(SatisfyAll(
				denied(u, access.ActionRetrieve, secret.ResourceID(key)),
				MatchError(ContainSubstring(cluster.ResourceID(conn.Key).String())),
			))
		})

		It("Should need no access to the secret to rename the certificate", func(
			ctx SpecContext,
		) {
			grant(ctx, u, access.ActionUpdate, resource.ID{Type: resource.TypeStatus})
			Expect(write(ctx, u, certificateAction(certificate.NewSetAction(
				certificate.SetPayload{Path: []string{"name"}, Value: name()},
			)))).To(Succeed())
		})

		It("Should check a certificate and a connection that one write changes", func(
			ctx SpecContext,
		) {
			grant(ctx, u, access.ActionUpdate, cluster.ResourceID(conn.Key))
			both := inOne(replacePEM(), setCluster("name", name()))
			Expect(write(ctx, u, both)).To(MatchError(access.ErrDenied))
			grant(ctx, u, access.ActionRetrieve, secret.ResourceID(key))
			Expect(write(ctx, u, both)).To(Succeed())
		})

		It("Should check a certificate that one write deletes and makes again", func(
			ctx SpecContext,
		) {
			grant(ctx, u, access.ActionUpdate, cluster.ResourceID(conn.Key))
			grant(ctx, u, access.ActionDelete, resource.ID{Type: resource.TypeStatus})
			next := certificate.Certificate{Variant: certificate.FileCertificate{
				Base: certificate.Base{Key: ca, Name: name()},
				Path: "/certs/ca.pem",
				Rack: rck.Key,
			}}
			grant(ctx, u, access.ActionRetrieve, rck.ResourceID())
			again := inOne(
				setCluster("transport", plaintext),
				func(ctx context.Context, tx gorp.Tx) error {
					w := svc.Certificate.NewWriter(tx)
					if err := w.Delete(ctx, ca); err != nil {
						return err
					}
					return w.Create(ctx, &next, nil)
				},
				setCluster("transport", map[string]any{
					"type": "tls",
					"server_trust": map[string]any{
						"type": "certificate_authority", "certificate": ca,
					},
				}),
			)
			Expect(write(ctx, u, again)).To(MatchError(access.ErrDenied))
			grant(ctx, u, access.ActionRetrieve, secret.ResourceID(key))
			Expect(write(ctx, u, again)).To(Succeed())
		})

		It("Should need no secret when no connection uses the certificate", func(
			ctx SpecContext,
		) {
			c := stored(uuid.New())
			stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
				return svc.Certificate.NewWriter(tx).Create(ctx, &c, nil)
			})
			ca = c.Base().Key
			grant(ctx, u, access.ActionUpdate, certificate.ResourceID(ca))
			Expect(write(ctx, u, replacePEM())).To(Succeed())
		})
	})

	It("Should let a rack pin the certificate of a server on it", func(
		ctx SpecContext,
	) {
		var ch opcua.SecuredChannel
		ch.SetDefaults()
		ch.Policy = opcua.SecurityPolicyBasic256Sha256
		var s opcua.Server
		s.SetDefaults()
		s.Key, s.Rack, s.Name = uuid.New(), rck.Key, name()
		s.Connection.Endpoint = "opc.tcp://plc:4840"
		s.Connection.Auth = opcua.Auth{Variant: opcua.UsernameAuth{
			Username: "op", Password: &key,
		}}
		s.Connection.Security = opcua.Security{
			Variant: opcua.SignAndEncryptSecurity{SecuredChannel: ch},
		}
		stage(ctx, func(ctx context.Context, tx gorp.Tx) error {
			return svc.OPCUA.Servers.NewWriter(tx).Create(ctx, &s)
		})
		certPEM, _ := certtestutil.NewPair()
		c := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: name()}, Pem: certPEM,
		}}
		Expect(writeAs(ctx, rck.ResourceID(), func(
			ctx context.Context, tx gorp.Tx,
		) error {
			if err := svc.Certificate.NewWriter(tx).Create(ctx, &c, nil); err != nil {
				return err
			}
			return svc.OPCUA.Servers.NewWriter(tx).Apply(
				ctx, s.Key, opcua.NewPinAction(opcua.PinPayload{
					Endpoint:    s.Connection.Endpoint,
					Policy:      opcua.SecurityPolicyBasic256Sha256,
					Certificate: c.Base().Key,
					Unconfirmed: true,
				}),
			)
		})).To(Succeed())
	})
})
