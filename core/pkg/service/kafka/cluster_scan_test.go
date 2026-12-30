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
	xtls "crypto/tls"
	"net"
	"runtime"
	"strconv"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	xfs "github.com/synnaxlabs/x/io/fs"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

var _ = Describe("Cluster scan", func() {
	var (
		f        driver.Factory
		rackKey  rack.Key
		scanTask task.Task
	)
	// createRack creates a rack that runs the Kafka integration.
	createRack := func(ctx SpecContext) rack.Key {
		GinkgoHelper()
		r := rack.Rack{
			Name:         "Kafka",
			Integrations: []rack.Integration{kcluster.Integration},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		return r.Key
	}
	BeforeEach(func(ctx SpecContext) {
		f = newFactory()
		rackKey = createRack(ctx)
		scanTask = task.Task{
			Key:    uuid.New(),
			Rack:   new(rackKey),
			Name:   "Kafka Scanner",
			Type:   kafka.ScanTaskType,
			Config: toJSON(map[string]any{"rate": 20}),
		}
		Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&scanTask).Exec(ctx, db)).
			To(Succeed())
	})
	// start configures and starts the scan task, and stops it when the spec ends.
	start := func(ctx SpecContext) driver.Task {
		GinkgoHelper()
		dt := MustSucceed(f.ConfigureTask(ctx, scanTask, driver.NoCommand))
		DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
		StartRun(dt.Run)
		return dt
	}
	// addresses parses each host and port of listen into a broker address.
	addresses := func(listen ...string) []xnet.Address {
		GinkgoHelper()
		addrs := make([]xnet.Address, 0, len(listen))
		for _, a := range listen {
			host, port := MustSucceed2(net.SplitHostPort(a))
			p := uint16(MustSucceed(strconv.ParseUint(port, 10, 16)))
			addrs = append(addrs, xnet.Address{Host: host, Port: &p})
		}
		return addrs
	}
	// brokers returns the addresses that the brokers of fake listen on.
	brokers := func(fake *kfake.Cluster) []xnet.Address {
		GinkgoHelper()
		return addresses(fake.ListenAddrs()...)
	}
	create := func(ctx SpecContext, c kcluster.Cluster) kcluster.Cluster {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return kafkaSvc.Clusters.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		return c
	}
	newCluster := func(addrs []xnet.Address) kcluster.Cluster {
		var c kcluster.Cluster
		c.SetDefaults()
		c.Rack = rackKey
		c.Name = "Plant Cluster " + uuid.New().String()
		c.Brokers = addrs
		return c
	}
	// eventualStatus waits until the scan task writes a status of c with the variant
	// and the connected flag, and returns it.
	eventualStatus := func(
		ctx SpecContext,
		c kcluster.Cluster,
		variant status.Variant,
		connected bool,
	) kcluster.Status {
		GinkgoHelper()
		var stat kcluster.Status
		Eventually(func(g Gomega) {
			g.Expect(statusSvc.NewRetrieve[kcluster.StatusDetails]().
				Where(status.MatchOwners[kcluster.StatusDetails](c.ResourceID())).
				Entry(&stat).
				Exec(ctx, db)).To(Succeed())
			g.Expect(stat.Message).ToNot(Equal("Waiting for the Driver"))
			g.Expect(stat.Variant).To(Equal(variant))
			g.Expect(stat.Details.Connected).To(Equal(connected))
		}).WithTimeout(10 * time.Second).Should(Succeed())
		return stat
	}

	It("Should mark a reachable cluster as connected", func(ctx SpecContext) {
		c := create(ctx, newCluster(brokers(cluster)))
		start(ctx)
		stat := eventualStatus(ctx, c, status.VariantSuccess, true)
		Expect(stat.Message).To(Equal("Cluster connected"))
		Expect(stat.Name).To(Equal(c.Name))
		Expect(stat.Details.Cluster).To(Equal(c.Key))
		Expect(stat.Details.Rack).To(HaveValue(Equal(rackKey)))
	})

	It("Should mark an unreachable cluster as disconnected", func(ctx SpecContext) {
		host, port := MustSucceed2(net.SplitHostPort(closedAddress()))
		p := uint16(MustSucceed(strconv.ParseUint(port, 10, 16)))
		c := create(ctx, newCluster([]xnet.Address{{Host: host, Port: &p}}))
		start(ctx)
		stat := eventualStatus(ctx, c, status.VariantWarning, false)
		Expect(stat.Message).To(Equal("Failed to connect"))
		if runtime.GOOS != "windows" {
			Expect(stat.Description).To(ContainSubstring("connection refused"))
			return
		}
		// Windows says that the target machine actively refused the connection, and
		// retries a refused dial for about as long as the ping timeout.
		Expect(stat.Description).To(Or(
			ContainSubstring("actively refused"),
			ContainSubstring("context deadline exceeded"),
		))
	})

	// createPassword stores value as a secret and returns its key.
	createPassword := func(ctx SpecContext, value string) secret.Key {
		GinkgoHelper()
		password := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return secretSvc.NewWriter(tx).Create(ctx, &password, []byte(value))
		})).To(Succeed())
		return password.Base().Key
	}
	creds := func(password secret.Key) kcluster.Credentials {
		return kcluster.Credentials{Username: "admin", Password: password}
	}

	DescribeTable("Should authenticate with the password that a secret holds",
		func(ctx SpecContext, mechanism string, auth func(secret.Key) kcluster.Auth) {
			fake := MustSucceed(newFakeCluster(
				kfake.NumBrokers(1),
				kfake.EnableSASL(),
				kfake.Superuser(mechanism, "admin", "hunter2"),
			))
			DeferCleanup(fake.Close)
			c := newCluster(brokers(fake))
			c.Auth = auth(createPassword(ctx, "hunter2"))
			c = create(ctx, c)
			start(ctx)
			eventualStatus(ctx, c, status.VariantSuccess, true)
		},
		Entry("PLAIN", "PLAIN", func(p secret.Key) kcluster.Auth {
			return kcluster.Auth{Variant: kcluster.PlainAuth{Credentials: creds(p)}}
		}),
		Entry("SCRAM-SHA-256", "SCRAM-SHA-256", func(p secret.Key) kcluster.Auth {
			return kcluster.Auth{Variant: kcluster.ScramSha256Auth{
				Credentials: creds(p),
			}}
		}),
		Entry("SCRAM-SHA-512", "SCRAM-SHA-512", func(p secret.Key) kcluster.Auth {
			return kcluster.Auth{Variant: kcluster.ScramSha512Auth{
				Credentials: creds(p),
			}}
		}),
	)

	It("Should mark a cluster whose password cannot be read as disconnected", func(
		ctx SpecContext,
	) {
		password := secret.Secret{Variant: secret.FileSecret{
			Base:     secret.Base{Name: uuid.New().String()},
			Filename: "missing-password.txt",
			Rack:     rackKey,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return secretSvc.NewWriter(tx).Create(ctx, &password, nil)
		})).To(Succeed())
		c := newCluster(brokers(cluster))
		c.Auth = kcluster.Auth{Variant: kcluster.PlainAuth{
			Credentials: creds(password.Base().Key),
		}}
		c = create(ctx, c)
		start(ctx)
		stat := eventualStatus(ctx, c, status.VariantWarning, false)
		Expect(stat.Description).
			To(ContainSubstring("reads it from its own secrets folder"))
	})

	Describe("TLS", func() {
		// createCertificate stores a new certificate and returns its key and its pair.
		createCertificate := func(ctx SpecContext) (certificate.Key, xtls.Certificate) {
			GinkgoHelper()
			pemText, keyText := certtestutil.NewPair()
			c := certificate.Certificate{Variant: certificate.StoredCertificate{
				Base: certificate.Base{Name: uuid.New().String()},
				Pem:  pemText,
			}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return certSvc.NewWriter(tx).Create(ctx, &c, []byte(keyText))
			})).To(Succeed())
			pair := MustSucceed(xtls.X509KeyPair([]byte(pemText), []byte(keyText)))
			return c.Base().Key, pair
		}
		tlsCluster := func(
			ctx SpecContext,
			trust tls.ServerTrustVariant,
		) kcluster.Cluster {
			GinkgoHelper()
			_, pair := createCertificate(ctx)
			fake := MustSucceed(newFakeCluster(
				kfake.NumBrokers(1),
				kfake.TLS(&xtls.Config{Certificates: []xtls.Certificate{pair}}),
			))
			DeferCleanup(fake.Close)
			c := newCluster(brokers(fake))
			c.Transport = kcluster.Transport{Variant: kcluster.TLSTransport{
				TLS: tls.TLS{ServerTrust: tls.ServerTrust{Variant: trust}},
			}}
			return create(ctx, c)
		}

		It("Should connect over TLS", func(ctx SpecContext) {
			c := tlsCluster(ctx, tls.ValidationDisabledServerTrust{})
			start(ctx)
			eventualStatus(ctx, c, status.VariantSuccess, true)
		})

		It("Should negotiate a hybrid post-quantum key exchange with each broker",
			func(ctx SpecContext) {
				_, pair := createCertificate(ctx)
				serverCfg := &xtls.Config{Certificates: []xtls.Certificate{pair}}
				curves := RecordCurves(serverCfg)
				fake := MustSucceed(newFakeCluster(
					kfake.NumBrokers(1),
					kfake.TLS(serverCfg),
				))
				DeferCleanup(fake.Close)
				c := newCluster(brokers(fake))
				c.Transport = kcluster.Transport{Variant: kcluster.TLSTransport{
					TLS: tls.TLS{ServerTrust: tls.ServerTrust{
						Variant: tls.ValidationDisabledServerTrust{},
					}},
				}}
				c = create(ctx, c)
				start(ctx)
				eventualStatus(ctx, c, status.VariantSuccess, true)
				Eventually(curves).Should(SatisfyAll(
					Not(BeEmpty()),
					HaveEach(xtls.X25519MLKEM768),
				))
			},
		)

		It("Should refuse a broker that another authority signs", func(
			ctx SpecContext,
		) {
			ca, _ := createCertificate(ctx)
			certs := MustSucceed(cert.NewFactory(cert.FactoryConfig{FS: xfs.NewMem()}))
			Expect(certs.CreateCAPair()).To(Succeed())
			leaf := MustSucceed(certs.SignNodeCert([]string{"127.0.0.1"}))
			fake := MustSucceed(newFakeCluster(
				kfake.NumBrokers(1),
				kfake.TLS(&xtls.Config{Certificates: []xtls.Certificate{*leaf}}),
			))
			DeferCleanup(fake.Close)
			c := newCluster(brokers(fake))
			c.Transport = kcluster.Transport{Variant: kcluster.TLSTransport{
				TLS: tls.TLS{ServerTrust: tls.ServerTrust{
					Variant: tls.CertificateAuthorityServerTrust{Certificate: ca},
				}},
			}}
			c = create(ctx, c)
			start(ctx)
			stat := eventualStatus(ctx, c, status.VariantWarning, false)
			Expect(stat.Description).
				To(ContainSubstring("x509: certificate signed by unknown authority"))
		})
	})

	It("Should check a cluster again when it changes", func(ctx SpecContext) {
		scanTask.Config = toJSON(map[string]any{"rate": 0.001})
		Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&scanTask).Exec(ctx, db)).
			To(Succeed())
		host, port := MustSucceed2(net.SplitHostPort(closedAddress()))
		p := uint16(MustSucceed(strconv.ParseUint(port, 10, 16)))
		c := create(ctx, newCluster([]xnet.Address{{Host: host, Port: &p}}))
		start(ctx)
		eventualStatus(ctx, c, status.VariantWarning, false)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return kafkaSvc.Clusters.NewWriter(tx).Apply(
				ctx,
				c.Key,
				kcluster.NewSetAction(kcluster.SetPayload{
					Path:  []string{"brokers"},
					Value: brokers(cluster),
				}),
			)
		})).To(Succeed())
		eventualStatus(ctx, c, status.VariantSuccess, true)
	})

	It("Should leave a cluster of another rack unchecked", func(ctx SpecContext) {
		c := newCluster(brokers(cluster))
		c.Rack = createRack(ctx)
		other := create(ctx, c)
		own := create(ctx, newCluster(brokers(cluster)))
		start(ctx)
		eventualStatus(ctx, own, status.VariantSuccess, true)
		var stat kcluster.Status
		Expect(statusSvc.NewRetrieve[kcluster.StatusDetails]().
			Where(status.MatchOwners[kcluster.StatusDetails](other.ResourceID())).
			Entry(&stat).
			Exec(ctx, db)).To(Succeed())
		Expect(stat.Details.Connected).To(BeFalse())
	})

	// command runs a command of typ with args on dt and returns the status that
	// answers it. It decodes the data of a success into res.
	command := func(
		ctx SpecContext,
		dt driver.Task,
		typ string,
		args any,
		res any,
	) task.Status {
		GinkgoHelper()
		key := uuid.New().String()
		Expect(dt.Exec(ctx, task.Command{
			Task: scanTask.Key, Type: typ, Key: key, Args: toJSON(args),
		})).To(Succeed())
		var stat task.Status
		Eventually(func(g Gomega) {
			stat = retrieveTaskStatus(ctx, g, scanTask)
			g.Expect(stat.Details.Cmd).To(Equal(key))
		}).WithTimeout(15 * time.Second).Should(Succeed())
		if res != nil && stat.Variant == status.VariantSuccess {
			Expect(stat.Details.Data.Unmarshal(res)).To(Succeed())
		}
		return stat
	}
	// expectAnswered checks that stat answers a command that succeeded.
	expectAnswered := func(stat task.Status) {
		GinkgoHelper()
		Expect(stat.Description).To(BeEmpty())
		Expect(stat.Variant).To(Equal(status.VariantSuccess))
	}
	// withTopic starts a cluster that holds topic with one record.
	withTopic := func(ctx SpecContext, topic string) *kfake.Cluster {
		GinkgoHelper()
		fake := MustSucceed(
			newFakeCluster(kfake.NumBrokers(1), kfake.SeedTopics(1, topic)),
		)
		DeferCleanup(fake.Close)
		cl := newKafkaClient(kgo.SeedBrokers(fake.ListenAddrs()...))
		produceJSON(ctx, cl, topic, "", map[string]int{"v": 1})
		return fake
	}

	// grantTest lets the scan task test c once with the secrets with keys. It returns
	// the arguments of a test_connection command that carries the grant.
	grantTest := func(
		ctx SpecContext,
		c kcluster.Cluster,
		keys ...secret.Key,
	) map[string]any {
		GinkgoHelper()
		cmd := task.Command{
			Task: scanTask.Key,
			Type: "test_connection",
			Key:  uuid.New().String(),
			Args: toJSON(map[string]any{"cluster": c}),
		}
		var g grant.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			g, err = secretSvc.Grant(ctx, tx, grant.Grant{
				Subject: rackKey.ResourceID(),
				Secrets: keys,
				Command: cmd,
			})
			return err
		})).To(Succeed())
		return map[string]any{"grant": g}
	}
	// expectSettingsFailure checks that stat answers a command with invalid settings.
	expectSettingsFailure := func(stat task.Status, description string) {
		GinkgoHelper()
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Message).To(Equal("Invalid cluster settings"))
		Expect(stat.Description).To(ContainSubstring(description))
	}
	// saslCluster returns a cluster with PLAIN auth whose password is a secret, on a
	// fake cluster that accepts it, and the key of the password.
	saslCluster := func(ctx SpecContext) (kcluster.Cluster, secret.Key) {
		GinkgoHelper()
		fake := MustSucceed(newFakeCluster(
			kfake.NumBrokers(1),
			kfake.EnableSASL(),
			kfake.Superuser("PLAIN", "admin", "hunter2"),
		))
		DeferCleanup(fake.Close)
		password := createPassword(ctx, "hunter2")
		c := newCluster(brokers(fake))
		c.Auth = kcluster.Auth{
			Variant: kcluster.PlainAuth{Credentials: creds(password)},
		}
		return c, password
	}

	Describe("test_connection", func() {
		It("Should test the connection to a cluster that is not stored", func(
			ctx SpecContext,
		) {
			args := map[string]any{"cluster": newCluster(brokers(cluster))}
			expectAnswered(command(ctx, start(ctx), "test_connection", args, nil))
		})

		It("Should check only the fields that a connection uses", func(
			ctx SpecContext,
		) {
			c := newCluster(brokers(cluster))
			c.Name = ""
			c.Reads = []kcluster.Read{{Topic: "plant"}}
			args := map[string]any{"cluster": c}
			expectAnswered(command(ctx, start(ctx), "test_connection", args, nil))
		})

		It("Should authenticate with a password that the grant holds", func(
			ctx SpecContext,
		) {
			c, password := saslCluster(ctx)
			args := grantTest(ctx, c, password)
			expectAnswered(command(ctx, start(ctx), "test_connection", args, nil))
		})

		It("Should refuse a password with no grant", func(
			ctx SpecContext,
		) {
			c, _ := saslCluster(ctx)
			args := map[string]any{"cluster": c}
			stat := command(ctx, start(ctx), "test_connection", args, nil)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).To(ContainSubstring("grant does not hold"))
		})

		It("Should refuse a granted password that the Core cannot read", func(
			ctx SpecContext,
		) {
			password := secret.Secret{Variant: secret.FileSecret{
				Base:     secret.Base{Name: uuid.New().String()},
				Filename: "password.txt",
				Rack:     rackKey,
			}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return secretSvc.NewWriter(tx).Create(ctx, &password, nil)
			})).To(Succeed())
			c := newCluster(brokers(cluster))
			c.Auth = kcluster.Auth{Variant: kcluster.PlainAuth{
				Credentials: creds(password.Base().Key),
			}}
			args := grantTest(ctx, c, password.Base().Key)
			stat := command(ctx, start(ctx), "test_connection", args, nil)
			expectSettingsFailure(stat, "cannot read password")
		})

		Describe("Client certificates", func() {
			// clientCluster returns a cluster on a TLS broker that presents a stored
			// client certificate, and the secret that holds the private key.
			clientCluster := func(ctx SpecContext) (kcluster.Cluster, secret.Key) {
				GinkgoHelper()
				pemText, keyText := certtestutil.NewPair()
				cert := certificate.Certificate{Variant: certificate.StoredCertificate{
					Base: certificate.Base{Name: uuid.New().String()},
					Pem:  pemText,
				}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return certSvc.NewWriter(tx).Create(ctx, &cert, []byte(keyText))
				})).To(Succeed())
				pair := MustSucceed(xtls.X509KeyPair([]byte(pemText), []byte(keyText)))
				fake := MustSucceed(newFakeCluster(
					kfake.NumBrokers(1),
					kfake.TLS(&xtls.Config{Certificates: []xtls.Certificate{pair}}),
				))
				DeferCleanup(fake.Close)
				key := cert.Base().Key
				c := newCluster(brokers(fake))
				c.Transport = kcluster.Transport{Variant: kcluster.TLSTransport{
					TLS: tls.TLS{
						ServerTrust: tls.ServerTrust{
							Variant: tls.ValidationDisabledServerTrust{},
						},
						ClientCertificate: &key,
					},
				}}
				stored, ok := cert.Variant.(certificate.StoredCertificate)
				Expect(ok).To(BeTrue())
				Expect(stored.PrivateKey).ToNot(BeNil())
				return c, *stored.PrivateKey
			}

			It("Should present a client certificate whose key the grant holds", func(
				ctx SpecContext,
			) {
				c, privateKey := clientCluster(ctx)
				args := grantTest(ctx, c, privateKey)
				expectAnswered(command(ctx, start(ctx), "test_connection", args, nil))
			})

			It("Should refuse a client certificate with no grant", func(
				ctx SpecContext,
			) {
				c, _ := clientCluster(ctx)
				args := map[string]any{"cluster": c}
				stat := command(ctx, start(ctx), "test_connection", args, nil)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Description).
					To(ContainSubstring("grant does not hold client certificate"))
			})

			// clientOn returns a cluster on a TLS broker whose client certificate is
			// key.
			clientOn := func(ctx SpecContext, key certificate.Key) kcluster.Cluster {
				GinkgoHelper()
				c, _ := clientCluster(ctx)
				c.Transport = kcluster.Transport{Variant: kcluster.TLSTransport{
					TLS: tls.TLS{
						ServerTrust: tls.ServerTrust{
							Variant: tls.ValidationDisabledServerTrust{},
						},
						ClientCertificate: &key,
					},
				}}
				return c
			}
			// createFileCertificate stores a certificate file of the task rack with a
			// key file.
			createFileCertificate := func(ctx SpecContext) certificate.Key {
				GinkgoHelper()
				cert := certificate.Certificate{Variant: certificate.FileCertificate{
					Name:           uuid.New().String(),
					Path:           "/certs/client.pem",
					PrivateKeyFile: new("client-key.pem"),
					Rack:           rackKey,
				}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return certSvc.NewWriter(tx).Create(ctx, &cert, nil)
				})).To(Succeed())
				return cert.Base().Key
			}
			// grantFile lets the scan task test c once with the file certificate key.
			grantFile := func(
				ctx SpecContext,
				c kcluster.Cluster,
				key certificate.Key,
			) map[string]any {
				GinkgoHelper()
				var g grant.Key
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					g, err = secretSvc.Grant(ctx, tx, grant.Grant{
						Subject:      rackKey.ResourceID(),
						Certificates: []certificate.Key{key},
						Command: task.Command{
							Task: scanTask.Key,
							Type: "test_connection",
							Key:  uuid.New().String(),
							Args: toJSON(map[string]any{"cluster": c}),
						},
					})
					return err
				})).To(Succeed())
				return map[string]any{"grant": g}
			}

			It("Should accept a file certificate that the grant holds", func(
				ctx SpecContext,
			) {
				key := createFileCertificate(ctx)
				c := clientOn(ctx, key)
				stat := command(
					ctx,
					start(ctx),
					"test_connection",
					grantFile(ctx, c, key),
					nil,
				)
				// The Core cannot read a key file of another rack.
				expectSettingsFailure(stat, "")
				Expect(stat.Description).ToNot(ContainSubstring("grant does not hold"))
			})

			It("Should refuse a file certificate with no grant", func(ctx SpecContext) {
				c := clientOn(ctx, createFileCertificate(ctx))
				args := map[string]any{"cluster": c}
				stat := command(ctx, start(ctx), "test_connection", args, nil)
				Expect(stat.Description).
					To(ContainSubstring("grant does not hold client certificate"))
			})

			It("Should accept a stored certificate with no private key", func(
				ctx SpecContext,
			) {
				pemText, _ := certtestutil.NewPair()
				cert := certificate.Certificate{Variant: certificate.StoredCertificate{
					Base: certificate.Base{Name: uuid.New().String()},
					Pem:  pemText,
				}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return certSvc.NewWriter(tx).Create(ctx, &cert, nil)
				})).To(Succeed())
				c := clientOn(ctx, cert.Base().Key)
				args := map[string]any{"cluster": c}
				stat := command(ctx, start(ctx), "test_connection", args, nil)
				Expect(stat.Description).ToNot(ContainSubstring("grant does not hold"))
			})

			It("Should refuse a client certificate that does not exist", func(
				ctx SpecContext,
			) {
				c := clientOn(ctx, uuid.New())
				args := map[string]any{"cluster": c}
				stat := command(ctx, start(ctx), "test_connection", args, nil)
				expectSettingsFailure(stat, "not found")
			})
		})

		// expectFailure checks that stat answers a test that failed with message.
		expectFailure := func(stat task.Status, message string) {
			GinkgoHelper()
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal(message))
			Expect(stat.Description).ToNot(BeEmpty())
		}
		// testCluster tests c with the secrets with keys and returns the answer.
		testCluster := func(
			ctx SpecContext,
			c kcluster.Cluster,
			keys ...secret.Key,
		) task.Status {
			GinkgoHelper()
			args := map[string]any{"cluster": c}
			if len(keys) > 0 {
				args = grantTest(ctx, c, keys...)
			}
			return command(ctx, start(ctx), "test_connection", args, nil)
		}

		DescribeTable("Should say that authentication failed with a wrong password",
			func(ctx SpecContext, auth func(secret.Key) kcluster.Auth) {
				c, _ := saslCluster(ctx)
				password := createPassword(ctx, "wrong")
				c.Auth = auth(password)
				stat := testCluster(ctx, c, password)
				expectFailure(stat, "Authentication failed")
				Expect(stat.Description).To(MatchRegexp(
					`^[A-Z].*[^.]\. Check the username, the password, and the SASL ` +
						`mechanism\.$`,
				))
			},
			Entry("PLAIN", func(p secret.Key) kcluster.Auth {
				return kcluster.Auth{Variant: kcluster.PlainAuth{Credentials: creds(p)}}
			}),
			// The broker closes the connection on a failed SCRAM exchange.
			Entry("SCRAM-SHA-256", func(p secret.Key) kcluster.Auth {
				return kcluster.Auth{Variant: kcluster.ScramSha256Auth{
					Credentials: creds(p),
				}}
			}),
		)

		It("Should fail to read the metadata of a SASL broker with no credentials",
			func(ctx SpecContext) {
				c, _ := saslCluster(ctx)
				c.Auth = kcluster.Auth{Variant: kcluster.NoneAuth{}}
				stat := testCluster(ctx, c)
				expectFailure(stat, "Failed to read cluster metadata")
				Expect(stat.Description).To(MatchRegexp(
					`^[A-Z].*[^.]\. Check that the TLS and SASL settings match the ` +
						`listener of the broker\.$`,
				))
			},
		)

		It("Should name the grant that a user without access to the metadata needs",
			func(ctx SpecContext) {
				fake := MustSucceed(newFakeCluster(kfake.NumBrokers(1)))
				DeferCleanup(fake.Close)
				fake.ControlKey(
					int16(kmsg.Metadata),
					func(req kmsg.Request) (kmsg.Response, error, bool) {
						fake.KeepControl()
						res := kmsg.NewPtrMetadataResponse()
						res.Version = req.GetVersion()
						res.ErrorCode = kerr.ClusterAuthorizationFailed.Code
						return res, nil, true
					},
				)
				stat := testCluster(ctx, newCluster(brokers(fake)))
				expectFailure(stat, "Not authorized to read metadata")
				Expect(stat.Description).To(MatchRegexp(
					`^[A-Z].*[^.]\. Grant the user the Describe operation on the ` +
						`cluster\.$`,
				))
			},
		)

		It("Should not trust a broker signed by a CA outside the system roots",
			func(ctx SpecContext) {
				certs := MustSucceed(
					cert.NewFactory(cert.FactoryConfig{FS: xfs.NewMem()}),
				)
				Expect(certs.CreateCAPair()).To(Succeed())
				leaf := MustSucceed(certs.SignNodeCert([]string{"127.0.0.1"}))
				fake := MustSucceed(newFakeCluster(
					kfake.NumBrokers(1),
					kfake.TLS(&xtls.Config{Certificates: []xtls.Certificate{*leaf}}),
				))
				DeferCleanup(fake.Close)
				c := newCluster(brokers(fake))
				var t kcluster.TLSTransport
				t.SetDefaults()
				c.Transport = kcluster.Transport{Variant: t}
				expectFailure(testCluster(ctx, c), "Certificate not trusted")
			},
		)

		It("Should fail the TLS handshake of a broker with no TLS",
			func(ctx SpecContext) {
				c := newCluster(addresses(plaintextAddress()))
				var t kcluster.TLSTransport
				t.SetDefaults()
				c.Transport = kcluster.Transport{Variant: t}
				expectFailure(testCluster(ctx, c), "TLS handshake failed")
			},
		)

		It("Should refuse a grant that does not exist", func(ctx SpecContext) {
			args := map[string]any{"grant": uuid.New()}
			stat := command(ctx, start(ctx), "test_connection", args, nil)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).To(ContainSubstring("has ended or does not exist"))
		})

		It("Should refuse to test a cluster with no brokers", func(ctx SpecContext) {
			args := map[string]any{"cluster": newCluster(nil)}
			stat := command(ctx, start(ctx), "test_connection", args, nil)
			Expect(stat.Message).To(Equal("Invalid cluster settings"))
			Expect(stat.Description).To(Equal(
				"brokers: must be non-empty. Edit the cluster settings.",
			))
		})

		It("Should refuse a certificate that does not exist", func(ctx SpecContext) {
			c := newCluster(brokers(cluster))
			c.Transport = kcluster.Transport{Variant: kcluster.TLSTransport{
				TLS: tls.TLS{ServerTrust: tls.ServerTrust{
					Variant: tls.CertificateAuthorityServerTrust{
						Certificate: uuid.New(),
					},
				}},
			}}
			stat := command(
				ctx,
				start(ctx),
				"test_connection",
				map[string]any{"cluster": c},
				nil,
			)
			expectSettingsFailure(stat, "")
		})
	})

	It("Should refuse to browse a cluster whose password cannot be read", func(
		ctx SpecContext,
	) {
		password := secret.Secret{Variant: secret.FileSecret{
			Base:     secret.Base{Name: uuid.New().String()},
			Filename: "password.txt",
			Rack:     rackKey,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return secretSvc.NewWriter(tx).Create(ctx, &password, nil)
		})).To(Succeed())
		c := newCluster(brokers(cluster))
		c.Auth = kcluster.Auth{Variant: kcluster.PlainAuth{
			Credentials: creds(password.Base().Key),
		}}
		c = create(ctx, c)
		stat := command(
			ctx,
			start(ctx),
			"browse",
			map[string]any{"cluster": c.Key},
			nil,
		)
		expectSettingsFailure(stat, "")
	})

	It("Should browse the topics of a stored cluster", func(ctx SpecContext) {
		c := create(ctx, newCluster(brokers(withTopic(ctx, "plant"))))
		var res struct {
			Topics []struct {
				Name string `json:"name"`
			} `json:"topics"`
		}
		stat := command(
			ctx,
			start(ctx),
			"browse",
			map[string]any{"cluster": c.Key},
			&res,
		)
		expectAnswered(stat)
		Expect(res.Topics).To(HaveLen(1))
		Expect(res.Topics[0].Name).To(Equal("plant"))
	})

	It("Should sample the topics of a stored cluster", func(ctx SpecContext) {
		c := create(ctx, newCluster(brokers(withTopic(ctx, "plant"))))
		var res struct {
			Topics []struct {
				Topic   string `json:"topic"`
				Records []any  `json:"records"`
			} `json:"topics"`
		}
		args := map[string]any{"cluster": c.Key, "topics": []string{"plant"}}
		expectAnswered(command(ctx, start(ctx), "sample", args, &res))
		Expect(res.Topics).To(HaveLen(1))
		Expect(res.Topics[0].Topic).To(Equal("plant"))
		Expect(res.Topics[0].Records).To(HaveLen(1))
	})

	It("Should fail to browse a cluster that does not exist", func(ctx SpecContext) {
		args := map[string]any{"cluster": uuid.New()}
		stat := command(ctx, start(ctx), "browse", args, nil)
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Description).To(ContainSubstring("not found"))
	})

	It("Should fail to sample a cluster of another rack", func(ctx SpecContext) {
		c := newCluster(brokers(withTopic(ctx, "plant")))
		c.Rack = createRack(ctx)
		c = create(ctx, c)
		args := map[string]any{"cluster": c.Key, "topics": []string{"plant"}}
		stat := command(ctx, start(ctx), "sample", args, nil)
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Description).To(ContainSubstring("not found"))
	})

	It("Should refuse a command that it does not know", func(ctx SpecContext) {
		stat := command(ctx, start(ctx), "list_assets", map[string]any{}, nil)
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(
			stat.Description,
		).To(Equal("The task does not accept the 'list_assets' command."))
	})
})
