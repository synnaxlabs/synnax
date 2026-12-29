// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package camera_test

import (
	"context"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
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
		svc        *camera.Service
		tx         gorp.Tx
		ch         channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, 1)
		groups := env.Group
		stat = env.Status
		rackSvc = env.Rack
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
		svc = MustOpen(camera.OpenService(ctx, camera.ServiceConfig{
			DB:          db,
			Status:      stat,
			Secret:      secrets,
			Certificate: certs,
			Rack:        rackSvc,
		}))
		channelSvc = channeltestutil.OpenService(ctx, node, stat, groups)
		tx = DeferClose(db.OpenTx())
		// The camera checks only that the channel exists.
		live := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.BytesT,
			Virtual:  true,
		}
		Expect(channelSvc.NewWriter(tx).Create(ctx, &live)).To(Succeed())
		ch = live.Key()
		Expect(rackSvc.NewWriter(tx).Apply(
			ctx,
			rackSvc.EmbeddedKey,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: []string{"rtsp"},
			}),
		)).To(Succeed())
	})

	createRack := func(ctx context.Context, integrations ...rack.Integration) rack.Key {
		GinkgoHelper()
		r := rack.Rack{Name: "Other", Integrations: integrations}
		Expect(rackSvc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
		return r.Key
	}
	newCamera := func() camera.Camera {
		var c camera.Camera
		c.SetDefaults()
		c.Rack = rackSvc.EmbeddedKey
		c.Name = "Test Stand Camera " + uuid.New().String()
		c.Address = net.Address{Host: "camera.example.com"}
		return c
	}
	read := func(path string) camera.Read {
		return camera.Read{Key: uuid.New().String(), Path: path, Channel: ch}
	}
	createSecret := func(ctx context.Context) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		Expect(secrets.NewWriter(tx).Create(ctx, &s, []byte("hunter2"))).To(Succeed())
		return s.Base().Key
	}
	createFileSecret := func(ctx context.Context, r rack.Key) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.FileSecret{
			Base:     secret.Base{Name: uuid.New().String()},
			Filename: "password.txt",
			Rack:     r,
		}}
		Expect(secrets.NewWriter(tx).Create(ctx, &s, nil)).To(Succeed())
		return s.Base().Key
	}
	username := func(password secret.Key) camera.Auth {
		return camera.Auth{Variant: camera.UsernameAuth{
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
			Name: uuid.New().String(),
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
	create := func(ctx context.Context) camera.Camera {
		GinkgoHelper()
		c := newCamera()
		Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
		return c
	}
	retrieve := func(ctx context.Context, key camera.Key) camera.Camera {
		GinkgoHelper()
		var c camera.Camera
		Expect(svc.NewRetrieve().
			Where(camera.MatchKeys(key)).
			Entry(&c).
			Exec(ctx, tx)).To(Succeed())
		return c
	}
	retrieveStatus := func(ctx context.Context, key camera.Key) camera.Status {
		GinkgoHelper()
		var s camera.Status
		Expect(stat.NewRetrieve[camera.StatusDetails]().
			Where(status.MatchOwners[camera.StatusDetails](camera.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	svctestutil.DescribeHandles(func(
		_ SpecContext,
	) svctestutil.Handles[camera.Key, *camera.Camera] {
		return svctestutil.Handles[camera.Key, *camera.Camera]{
			Tx: tx,
			New: func(name string, h handle.Handle) *camera.Camera {
				r := newCamera()
				r.Key, r.Name, r.Handle = uuid.New(), name, h
				return &r
			},
			Handle: func(r *camera.Camera) handle.Handle { return r.Handle },
			Create: func(ctx context.Context, r *camera.Camera) error {
				return svc.NewWriter(tx).Create(ctx, r)
			},
			SetHandle: func(
				ctx context.Context,
				key camera.Key,
				h handle.Handle,
			) error {
				return svc.NewWriter(tx).Apply(ctx, key, camera.NewSetAction(
					camera.SetPayload{Path: []string{"handle"}, Value: h},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*camera.Camera, error) {
				match, err := camera.MatchWhere(camera.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var es []camera.Camera
				err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: svc.FillHandles,
		}
	})

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*camera.ServiceConfig)) {
				cfg := camera.ServiceConfig{
					DB:          db,
					Status:      stat,
					Secret:      secrets,
					Certificate: certs,
					Rack:        rackSvc,
				}
				unset(&cfg)
				Expect(camera.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *camera.ServiceConfig) { c.DB = nil }),
			Entry("status", "status", func(c *camera.ServiceConfig) { c.Status = nil }),
			Entry("secret", "secret", func(c *camera.ServiceConfig) { c.Secret = nil }),
			Entry("certificate", "certificate", func(c *camera.ServiceConfig) {
				c.Certificate = nil
			}),
			Entry("rack", "rack", func(c *camera.ServiceConfig) { c.Rack = nil }),
		)

		It("Should let a later config override an earlier one", func() {
			cfg := camera.ServiceConfig{DB: db}.Override(camera.ServiceConfig{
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
			rec := gorp.IdempotencyRecord[camera.Key]{
				Keys: []camera.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("Channels", func() {
		It("Should reject a binding to a missing channel", func(ctx SpecContext) {
			c := newCamera()
			c.Reads = []camera.Read{{Key: "live", Path: "/live", Channel: 99999}}
			Expect(svc.NewWriter(tx).Create(ctx, &c)).
				To(MatchError(ContainSubstring("channel 99999 does not exist")))
		})

		It("Should keep a channel that a camera binds from being deleted", func(
			ctx SpecContext,
		) {
			c := newCamera()
			c.Reads = []camera.Read{read("/live")}
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(channelSvc.NewWriter(tx).Delete(ctx, ch, false)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"because rtsp_camera %s references it",
					c.Key,
				)),
			))
		})
	})

	Describe("Create", func() {
		It("Should mint a key, store the camera, and write a pending status", func(
			ctx SpecContext,
		) {
			c := create(ctx)
			Expect(c.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, c.Key)).To(Equal(c))
			st := retrieveStatus(ctx, c.Key)
			Expect(st.Variant).To(Equal(status.VariantInfo))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Name).To(Equal(c.Name))
			Expect(st.Details.Camera).To(Equal(c.Key))
			Expect(st.Details.Rack).To(Equal(c.Rack))
			Expect(st.Details.Connected).To(BeFalse())
		})

		It("Should keep a caller-set key", func(ctx SpecContext) {
			c := newCamera()
			c.Key = uuid.New()
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(retrieve(ctx, c.Key).Key).To(Equal(c.Key))
		})

		It("Should refuse a key that a stored camera holds", func(ctx SpecContext) {
			c := create(ctx)
			again := newCamera()
			again.Key = c.Key
			again.Name = "Other Camera"
			Expect(svc.NewWriter(tx).Create(ctx, &again)).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, c.Key).Name).To(Equal(c.Name))
		})

		It("Should store paths that differ only in their query", func(ctx SpecContext) {
			c := newCamera()
			c.Reads = []camera.Read{
				read("/cam/realmonitor?channel=1&subtype=0"),
				read("/cam/realmonitor?channel=1&subtype=1"),
				read("/"),
			}
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(retrieve(ctx, c.Key)).To(Equal(c))
		})

		DescribeTable(
			"Should reject an invalid camera",
			func(ctx SpecContext, change func(*camera.Camera), path string) {
				c := newCamera()
				change(&c)
				Expect(svc.NewWriter(tx).Create(ctx, &c)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path)),
				))
				Expect(svc.NewRetrieve().
					Where(camera.MatchKeys(c.Key)).
					Exists(ctx, tx)).To(BeFalse())
			},
			Entry("no name", func(c *camera.Camera) { c.Name = "" }, "name"),
			Entry("no host", func(c *camera.Camera) { c.Address.Host = "" }, "host"),
			Entry("a user name with a colon", func(c *camera.Camera) {
				c.Auth.Variant = camera.UsernameAuth{Username: "admin:1"}
			}, "username"),
			Entry("a user name with a line break", func(c *camera.Camera) {
				c.Auth.Variant = camera.UsernameAuth{Username: "admin\r\nCSeq: 1"}
			}, "username"),
			Entry("no user name", func(c *camera.Camera) {
				c.Auth.Variant = camera.UsernameAuth{}
			}, "username"),
			Entry("an empty path", func(c *camera.Camera) {
				c.Reads = []camera.Read{read("")}
			}, "path"),
			Entry("a path with no leading slash", func(c *camera.Camera) {
				c.Reads = []camera.Read{read("live")}
			}, "path"),
			Entry("a path with a space", func(c *camera.Camera) {
				c.Reads = []camera.Read{read("/live 1")}
			}, "path"),
			Entry("a path with a line break", func(c *camera.Camera) {
				c.Reads = []camera.Read{read("/live\r\nCSeq: 1")}
			}, "path"),
			Entry("a path that another read binds", func(c *camera.Camera) {
				c.Reads = []camera.Read{read("/live"), read("/live")}
			}, "reads.1"),
		)

		It("Should reject a rack that does not run RTSP", func(ctx SpecContext) {
			c := newCamera()
			c.Rack = createRack(ctx, "ni")
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("does not run the rtsp integration")),
			))
		})

		It("Should reject a missing rack", func(ctx SpecContext) {
			c := newCamera()
			c.Rack = 999
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("rack 999 does not exist")),
			))
		})
	})

	Describe("Certificates", func() {
		It("Should store TLS with no certificates", func(ctx SpecContext) {
			c := newCamera()
			c.Transport = transport(nil, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(retrieve(ctx, c.Key).Transport).To(Equal(c.Transport))
		})

		It("Should store a CA and a client certificate of the rack", func(
			ctx SpecContext,
		) {
			ca := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			client := createFileCertificate(ctx, rackSvc.EmbeddedKey, true)
			c := newCamera()
			c.Transport = transport(&ca, &client)
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(retrieve(ctx, c.Key).Transport).To(Equal(c.Transport))
		})

		It("Should reject a file certificate of another rack", func(ctx SpecContext) {
			other := createRack(ctx, "rtsp")
			ca := createFileCertificate(ctx, other, false)
			c := newCamera()
			c.Transport = transport(&ca, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"is a file of rack %d, not of rack %d",
					other,
					c.Rack,
				)),
			))
		})

		It("Should reject a client certificate with no private key", func(
			ctx SpecContext,
		) {
			client := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			c := newCamera()
			c.Transport = transport(nil, &client)
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"transport.client_certificate: certificate has no private key",
				)),
			))
		})

		It("Should reject a missing client certificate", func(ctx SpecContext) {
			c := newCamera()
			c.Transport = transport(nil, new(uuid.New()))
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("transport.client_certificate")),
			))
		})

		It("Should reject a missing CA certificate", func(ctx SpecContext) {
			c := newCamera()
			c.Transport = transport(new(uuid.New()), nil)
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("transport.server_trust.certificate")),
			))
		})

		It("Should refuse to delete a certificate that a camera uses", func(
			ctx SpecContext,
		) {
			ca := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			c := newCamera()
			c.Transport = transport(&ca, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(certs.NewWriter(tx).Delete(ctx, ca)).To(MatchError(
				ContainSubstring("because rtsp_camera %s references it", c.Key),
			))
		})
	})

	Describe("Secrets", func() {
		It("Should store a user name auth whose password names a secret", func(
			ctx SpecContext,
		) {
			c := newCamera()
			c.Auth = camera.Auth{Variant: camera.UsernameAuth{
				Username: "admin",
				Password: new(createSecret(ctx)),
			}}
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(retrieve(ctx, c.Key).Auth).To(Equal(c.Auth))
		})

		It("Should refuse to delete a password that a camera uses", func(
			ctx SpecContext,
		) {
			key := createSecret(ctx)
			c := newCamera()
			c.Auth = camera.Auth{Variant: camera.UsernameAuth{
				Username: "admin",
				Password: &key,
			}}
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(secrets.NewWriter(tx).Delete(ctx, key)).To(MatchError(
				ContainSubstring(
					"because rtsp_camera %s references it through auth.password",
					c.Key,
				),
			))
		})

		It("Should store a file secret of the rack", func(ctx SpecContext) {
			c := newCamera()
			c.Auth = username(createFileSecret(ctx, rackSvc.EmbeddedKey))
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(retrieve(ctx, c.Key).Auth).To(Equal(c.Auth))
		})

		It("Should reject a file secret of another rack", func(ctx SpecContext) {
			other := createRack(ctx, "rtsp")
			c := newCamera()
			c.Auth = username(createFileSecret(ctx, other))
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"is a file of rack %d, not of rack %d",
					other,
					c.Rack,
				)),
			))
		})

		It("Should reject a missing password secret", func(ctx SpecContext) {
			c := newCamera()
			c.Auth = camera.Auth{Variant: camera.UsernameAuth{
				Username: "admin",
				Password: new(uuid.New()),
			}}
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("auth.password")),
			))
		})
	})

	Describe("Apply", func() {
		set := func(path string, value any) camera.Action {
			return camera.NewSetAction(camera.SetPayload{
				Path:  strings.Split(path, "."),
				Value: value,
			})
		}

		It("Should keep edits to different fields from separate dispatches", func(
			ctx SpecContext,
		) {
			c := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, set("name", "Mixer"))).
				To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, set("address.port", 8554))).
				To(Succeed())
			got := retrieve(ctx, c.Key)
			Expect(got.Name).To(Equal("Mixer"))
			Expect(got.Address.Port).To(HaveValue(Equal(uint16(8554))))
			Expect(got.Address.Host).To(Equal(c.Address.Host))
			Expect(retrieveStatus(ctx, c.Key).Name).To(Equal("Mixer"))
		})

		It("Should clear the port on a nil set", func(ctx SpecContext) {
			c := newCamera()
			c.Address.Port = new(uint16(8554))
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, set("address.port", nil))).
				To(Succeed())
			Expect(retrieve(ctx, c.Key).Address.Port).To(BeNil())
		})

		It("Should write the connection and keep the bindings", func(
			ctx SpecContext,
		) {
			c := newCamera()
			c.Reads = []camera.Read{read("/live")}
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				c.Key,
				set("address.host", "camera2.example.com"),
				set("address.port", 8554),
			)).To(Succeed())
			got := retrieve(ctx, c.Key)
			Expect(got.Address.Host).To(Equal("camera2.example.com"))
			Expect(got.Address.Port).To(HaveValue(Equal(uint16(8554))))
			Expect(got.Reads).To(Equal(c.Reads))
		})

		It("Should write the bindings and keep the connection", func(
			ctx SpecContext,
		) {
			c := create(ctx)
			reads := []camera.Read{read("/live")}
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, set("reads", reads))).
				To(Succeed())
			got := retrieve(ctx, c.Key)
			Expect(got.Address).To(Equal(c.Address))
			Expect(got.Reads).To(Equal(reads))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			c := create(ctx)
			r := createRack(ctx, "rtsp")
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, set("rack", r))).To(Succeed())
			Expect(retrieveStatus(ctx, c.Key).Details.Rack).To(Equal(r))
		})

		It("Should reject a move to a rack of which a certificate is not a file", func(
			ctx SpecContext,
		) {
			ca := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			c := newCamera()
			c.Transport = transport(&ca, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			r := createRack(ctx, "rtsp")
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, set("rack", r))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"is a file of rack %d, not of rack %d",
					c.Rack,
					r,
				)),
			))
			Expect(retrieve(ctx, c.Key).Rack).To(Equal(c.Rack))
		})

		It("Should reject a move to a rack of which the password is not a file", func(
			ctx SpecContext,
		) {
			c := newCamera()
			c.Auth = username(createFileSecret(ctx, rackSvc.EmbeddedKey))
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			r := createRack(ctx, "rtsp")
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, set("rack", r))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"is a file of rack %d, not of rack %d",
					c.Rack,
					r,
				)),
			))
			Expect(retrieve(ctx, c.Key).Rack).To(Equal(c.Rack))
		})

		It("Should reject a move to a rack that does not run RTSP", func(
			ctx SpecContext,
		) {
			c := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, set("rack", createRack(ctx)))).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("does not run the rtsp integration")),
				))
			Expect(retrieve(ctx, c.Key).Rack).To(Equal(c.Rack))
		})

		// Each entry builds its action in the spec, after BeforeEach creates the
		// channel that a read binds.
		DescribeTable("Should reject an invalid write",
			func(ctx SpecContext, act func() camera.Action, message string) {
				c := create(ctx)
				Expect(svc.NewWriter(tx).Apply(ctx, c.Key, act())).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
				Expect(retrieve(ctx, c.Key)).To(Equal(c))
			},
			Entry(
				"an empty name",
				func() camera.Action { return set("name", "") },
				"name: required",
			),
			Entry("a path that another read binds", func() camera.Action {
				return set("reads", []camera.Read{read("/live"), read("/live")})
			}, "duplicates the read of /live"),
			Entry("a key that another read has", func() camera.Action {
				first, second := read("/live"), read("/sub")
				second.Key = first.Key
				return set("reads", []camera.Read{first, second})
			}, "reads.1: duplicates the key"),
		)

		It("Should apply none of the actions when one fails", func(ctx SpecContext) {
			c := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				c.Key,
				set("name", "Mixer"),
				set("address.host", "tcp://bad host"),
			)).To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, c.Key).Name).To(Equal(c.Name))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			c := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				c.Key,
				camera.NewCreateAction(camera.CreatePayload{Camera: c}),
			)).To(MatchError(validate.ErrValidation))
		})

		It("Should do nothing for an empty action list", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New())).To(Succeed())
		})

		It("Should refuse a camera that does not exist", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New(), set("name", "Mixer"))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("OrderBy", func() {
		var (
			breaker camera.Camera
			keys    []camera.Key
		)
		BeforeEach(func(ctx SpecContext) {
			names := []string{"Valve", "amber", "Breaker"}
			keys = make([]camera.Key, 0, len(names))
			for _, name := range names {
				c := newCamera()
				c.Name = name
				Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
				keys = append(keys, c.Key)
				breaker = c
			}
			// An ordered retrieve reads only committed index state.
			Expect(tx.Commit(ctx)).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, keys...)
				})).To(Succeed())
			})
		})
		names := func(ctx SpecContext, o camera.Order) []string {
			GinkgoHelper()
			var res []camera.Camera
			Expect(svc.NewRetrieve().
				Where(camera.MatchKeys(keys...)).
				OrderBy(o).
				Entries(&res).
				Exec(ctx, db)).To(Succeed())
			return lo.Map(res, func(c camera.Camera, _ int) string {
				return c.Name
			})
		}

		svctestutil.DescribeNameOrder(
			"cameras",
			camera.OrderByName,
			func(dir gorp.Direction) camera.Order {
				return camera.OrderByNameAfter(dir, breaker.Name, breaker.Key)
			},
			names,
		)

		DescribeTable(
			"Should match names in their exact case",
			func(ctx SpecContext, match, expected []string) {
				var res []camera.Camera
				Expect(svc.NewRetrieve().
					Where(camera.MatchNames(match...)).
					Entries(&res).
					Exec(ctx, db)).To(Succeed())
				Expect(lo.Map(res, func(c camera.Camera, _ int) string {
					return c.Name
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
		It("Should remove the camera and its status", func(ctx SpecContext) {
			c := create(ctx)
			Expect(svc.NewWriter(tx).Delete(ctx, c.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(camera.MatchKeys(c.Key)).
				Exists(ctx, tx)).To(BeFalse())
			var st camera.Status
			Expect(stat.NewRetrieve[camera.StatusDetails]().
				Where(status.MatchOwners[camera.StatusDetails](camera.ResourceID(c.Key))).
				Entry(&st).
				Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
		})

		It("Should be idempotent", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	It("Should refuse to delete a rack that holds a camera", func(ctx SpecContext) {
		c := newCamera()
		c.Rack = createRack(ctx, "rtsp")
		Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
		Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, c.Rack)).To(MatchError(
			ContainSubstring("because rtsp_camera %s references it", c.Key),
		))
		Expect(retrieve(ctx, c.Key).Rack).To(Equal(c.Rack))
	})

	Describe("Resources", func() {
		It("Should name a camera by its resource ID", func(ctx SpecContext) {
			c := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{c.ResourceID()})).
				To(Equal([]resource.Resource{{ID: c.ResourceID(), Name: c.Name}}))
		})

		It("Should find a camera by its name", func(ctx SpecContext) {
			c := create(ctx)
			res := MustSucceed(svc.Resources().Search(
				ctx,
				tx,
				search.Query[resource.ID]{Term: "stand", Limit: 10},
			))
			Expect(res.Keys).To(ContainElement(c.ResourceID()))
		})

		It("Should reject a resource ID with a malformed key", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeRTSPCamera,
				Key:  "camera",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	racktestutil.DescribeGroups(
		"camera",
		func() racktestutil.Groups[camera.Key, camera.Action] {
			return racktestutil.Groups[camera.Key, camera.Action]{
				Tx:           tx,
				Racks:        rackSvc,
				Integrations: []rack.Integration{"rtsp"},
				Create: func(
					ctx context.Context,
					g *group.Key,
				) (camera.Key, rack.Key, error) {
					e := newCamera()
					e.Group = g
					if err := svc.NewWriter(tx).Create(ctx, &e); err != nil {
						return uuid.Nil(), 0, err
					}
					return e.Key, e.Rack, nil
				},
				Apply: svc.NewWriter(tx).Apply,
				Set: func(path string, value any) camera.Action {
					return camera.NewSetAction(
						camera.SetPayload{Path: []string{path}, Value: value},
					)
				},
				Group: func(ctx context.Context, key camera.Key) *group.Key {
					return retrieve(ctx, key).Group
				},
			}
		},
	)

	Describe("Hash", func() {
		const path = "/live"
		set := func(field string, value any) camera.Action {
			return camera.NewSetAction(
				camera.SetPayload{Path: []string{field}, Value: value},
			)
		}
		hash := func(ctx context.Context, key *camera.Key) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(svc.Hash(ctx, tx, &h, key, path)).To(Succeed())
			return h.Sum()
		}
		// hashes returns the hashes of a camera that binds path before and after a.
		hashes := func(ctx context.Context, a camera.Action) (before, after string) {
			GinkgoHelper()
			c := newCamera()
			c.Reads = []camera.Read{{Key: "live", Path: path, Channel: ch}}
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			before = hash(ctx, &c.Key)
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, a)).To(Succeed())
			return before, hash(ctx, &c.Key)
		}

		It("Should read the camera, certificate, and secret tables", func() {
			Expect(camera.HashedTables()).
				To(ConsistOf("rtsp_camera", "certificate", "secret"))
		})

		DescribeTable("Should change with an edit to the connection or the stream",
			func(ctx SpecContext, a camera.Action) {
				before, after := hashes(ctx, a)
				Expect(after).ToNot(Equal(before))
			},
			Entry("host", set("address", map[string]any{"host": "10.0.0.6"})),
			Entry("login", set("auth", camera.Auth{
				Variant: camera.UsernameAuth{Username: "viewer"},
			})),
			Entry("binding of the stream", set("reads", []camera.Read{})),
		)

		It("Should keep with a rename", func(ctx SpecContext) {
			before, after := hashes(ctx, set("name", "Pad Camera"))
			Expect(after).To(Equal(before))
		})

		It("Should keep with the binding of another stream", func(ctx SpecContext) {
			before, after := hashes(ctx, set("reads", []camera.Read{
				{Key: "live", Path: path, Channel: ch},
				{Key: "other", Path: "/other", Channel: ch},
			}))
			Expect(after).To(Equal(before))
		})

		It("Should hash a missing camera as no camera", func(ctx SpecContext) {
			Expect(hash(ctx, new(uuid.New()))).To(Equal(hash(ctx, nil)))
		})
	})

	Describe("Observe", func() {
		It("Should publish a committed camera", func(ctx SpecContext) {
			names := make(chan string, 1)
			DeferCleanup(svc.Observe().OnChange(func(
				ctx context.Context,
				r gorp.TxReader[camera.Key, *camera.Camera],
			) {
				for change := range r {
					names <- change.Value.Name
				}
			}))
			c := newCamera()
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(tx.Commit(ctx)).To(Succeed())
			Eventually(names).Should(Receive(Equal(c.Name)))
		})
	})
})
