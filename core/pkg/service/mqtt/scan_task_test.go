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
	"context"
	xtls "crypto/tls"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/mochi-mqtt/server/v2/packets"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// createCerts writes a CA and a certificate for the local host to a temporary
// directory. It returns the TLS configuration of a broker and the path of the CA.
func createCerts() (*xtls.Config, string) {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
		CertsDir: dir,
		Hosts:    []string{"127.0.0.1"},
	}))
	Expect(f.CreateCAPair()).To(Succeed())
	Expect(f.CreateNodePair()).To(Succeed())
	pair := MustSucceed(xtls.LoadX509KeyPair(
		filepath.Join(dir, "node.crt"), filepath.Join(dir, "node.key"),
	))
	return &xtls.Config{Certificates: []xtls.Certificate{pair}},
		filepath.Join(dir, "ca.crt")
}

// withTLS sets a broker to connect over TLS and trust a server with trust.
func withTLS(trust tls.ServerTrustVariant) func(*mqttbroker.Broker) {
	return func(b *mqttbroker.Broker) {
		b.Transport = tls.Transport{Variant: tls.TLSTransport{
			TLS: tls.TLS{ServerTrust: tls.ServerTrust{Variant: trust}},
		}}
	}
}

// createCA stores the CA in caFile as a certificate and returns its key.
func createCA(ctx context.Context, caFile string) certificate.Key {
	GinkgoHelper()
	c := certificate.Certificate{Variant: certificate.StoredCertificate{
		Base: certificate.Base{Name: uuid.New().String()},
		Pem:  string(MustSucceed(os.ReadFile(filepath.Clean(caFile)))),
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return certSvc.NewWriter(tx).Create(ctx, &c, nil)
	})).To(Succeed())
	return c.Base().Key
}

// replaceCA replaces the PEM of the certificate ca with the CA in caFile.
func replaceCA(ctx context.Context, ca certificate.Key, caFile string) {
	GinkgoHelper()
	pem := MustSucceed(os.ReadFile(filepath.Clean(caFile)))
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := certSvc.NewWriter(tx).Apply(
			ctx,
			ca,
			certificate.NewReplacePemAction(
				certificate.ReplacePemPayload{Pem: string(pem)},
			),
		)
		return err
	})).To(Succeed())
}

// createPassword stores value as a secret and returns its key.
func createPassword(ctx context.Context, value string) secret.Key {
	GinkgoHelper()
	s := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: uuid.New().String()},
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return secretSvc.NewWriter(tx).Create(ctx, &s, []byte(value))
	})).To(Succeed())
	return s.Base().Key
}

// replacePassword replaces the value of the secret key with value.
func replacePassword(ctx context.Context, key secret.Key, value string) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := secretSvc.NewWriter(tx).Apply(
			ctx,
			key,
			secret.NewReplaceValueAction(secret.ReplaceValuePayload{Value: value}),
		)
		return err
	})).To(Succeed())
}

// withPassword makes a broker log in as username with the password of the secret key.
func withPassword(username string, key secret.Key) func(*mqttbroker.Broker) {
	return func(b *mqttbroker.Broker) {
		b.Auth = mqttbroker.Auth{Variant: mqttbroker.UsernameAuth{
			Username: username, Password: &key,
		}}
	}
}

// noEdit leaves a broker as it is.
func noEdit(context.Context, *mqttbroker.Broker) {}

var _ = Describe("Scan task", func() {
	var (
		rackKey rack.Key
		factory driver.Factory
	)

	BeforeEach(func(ctx SpecContext) {
		rackKey = createRack(ctx)
		factory = newFactory(64)
	})

	// scan configures a scan task that checks its devices 50 times each second.
	scan := func(ctx context.Context) (driver.Task, task.Task) {
		GinkgoHelper()
		t := newTask(ctx, rackKey, mqtt.ScanTaskType, msgpack.EncodedJSON{"rate": 50})
		return boot(ctx, factory, t), t
	}

	// configureRead configures a read task on dev, which opens the shared connection
	// when it starts.
	configureRead := func(ctx context.Context, dev mqttbroker.Broker) driver.Task {
		GinkgoHelper()
		ch := createVirtual(ctx, telem.Float64T)
		return configure(ctx, factory, newTask(
			ctx, rackKey, mqtt.ReadTaskType,
			readConfig(ctx, dev, plainEntry("plant/edit", field("v", ch, ""))),
		))
	}
	startRead := func(ctx context.Context, read driver.Task) {
		GinkgoHelper()
		Expect(read.Exec(ctx, task.Command{Type: "start", Key: "start"})).
			To(Succeed())
	}

	Describe("InitialTasks", func() {
		It("Should ask for one scan task", func() {
			initial := factory.InitialTasks()
			Expect(initial).To(HaveLen(1))
			Expect(initial[0].Name).To(Equal("MQTT Scanner"))
			Expect(initial[0].Type).To(Equal(mqtt.ScanTaskType))
		})
	})

	Describe("ConfigureTask", func() {
		It("Should not handle a task of another integration", func(ctx SpecContext) {
			t := newTask(ctx, rackKey, "opc_read", msgpack.EncodedJSON{})
			Expect(factory.ConfigureTask(ctx, t, "configure")).Error().
				To(MatchError(driver.ErrTaskNotHandled))
		})

		It("Should start a scan task on its own", func(ctx SpecContext) {
			_, t := scan(ctx)
			stat := taskStatus(ctx, t)
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
			Expect(stat.Details.Running).To(BeTrue())
		})

		It("Should not start a disabled scan task", func(ctx SpecContext) {
			t := newTask(
				ctx, rackKey, mqtt.ScanTaskType, msgpack.EncodedJSON{"disabled": true},
			)
			boot(ctx, factory, t)
			Expect(taskStatus(ctx, t).Details.Running).To(BeFalse())
		})

		It("Should leave the start of a scan task to its start command",
			func(ctx SpecContext) {
				t := newTask(
					ctx, rackKey, mqtt.ScanTaskType, msgpack.EncodedJSON{"rate": 50},
				)
				configure(ctx, factory, t)
				Expect(taskStatus(ctx, t).Details.Running).To(BeFalse())
			},
		)
	})

	Describe("Device status", func() {
		It("Should follow the broker as it stops and returns", func(ctx SpecContext) {
			broker := startBroker()
			dev := createBroker(ctx, rackKey, broker.port)
			scan(ctx)
			Eventually(func(g Gomega) {
				stat := brokerStatus(ctx, dev)
				g.Expect(stat.Variant).To(Equal(status.VariantSuccess))
				g.Expect(stat.Message).To(Equal("Broker connected"))
				g.Expect(stat.Details.Rack).To(HaveValue(Equal(rackKey)))
			}).Should(Succeed())
			broker.refusing.Store(true)
			Eventually(func(g Gomega) {
				stat := brokerStatus(ctx, dev)
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal("Failed to reach broker"))
				g.Expect(stat.Description).To(HavePrefix("Failed to connect: "))
			}).Should(Succeed())
			broker.refusing.Store(false)
			Eventually(func() status.Variant { return brokerStatus(ctx, dev).Variant }).
				Should(Equal(status.VariantSuccess))
		})

		It("Should probe a broker with a client ID of its own", func(ctx SpecContext) {
			broker := startBroker()
			dev := createBroker(ctx, rackKey, broker.port, withClientID("line-7"))
			scan(ctx)
			Eventually(func() status.Variant {
				return brokerStatus(ctx, dev).Variant
			}).Should(Equal(status.VariantSuccess))
			Expect(broker.connectedIDs()).To(SatisfyAll(
				Not(BeEmpty()), Not(ContainElement("line-7")),
			))
		})

		It("Should report the connection of a running task in place of its own",
			func(ctx SpecContext) {
				broker := startBroker()
				dev := createBroker(ctx, rackKey, broker.port)
				data := createChannels(ctx, telem.Float64T)
				read := configure(ctx, factory, newTask(
					ctx,
					rackKey,
					mqtt.ReadTaskType,
					readConfig(
						ctx,
						dev,
						plainEntry("plant/scan", field("v", data[0], "")),
					),
				))
				Expect(read.Exec(ctx, task.Command{Type: "start", Key: "start"})).
					To(Succeed())
				Eventually(broker.clientCount).Should(Equal(1))
				scan(ctx)
				Eventually(func() status.Variant {
					return brokerStatus(ctx, dev).Variant
				}).Should(Equal(status.VariantSuccess))
				Consistently(broker.clientCount, 200*time.Millisecond).Should(Equal(1))
			},
		)
	})

	Describe("Broker edits", func() {
		It("Should reconnect a running task with the new settings, with no scan task",
			func(ctx SpecContext) {
				broker := startBroker()
				dev := createBroker(ctx, rackKey, broker.port)
				startRead(ctx, configureRead(ctx, dev))
				Eventually(broker.clientCount).Should(Equal(1))
				editBroker(ctx, dev, "client_id", "line-9")
				Eventually(broker.connectedIDs).Should(ContainElement("line-9"))
				Eventually(broker.clientCount).Should(Equal(1))
			},
		)

		It("Should start a task configured before an edit with the new settings",
			func(ctx SpecContext) {
				broker := startBroker()
				dev := createBroker(ctx, rackKey, broker.port)
				read := configureRead(ctx, dev)
				editBroker(ctx, dev, "client_id", "line-9")
				startRead(ctx, read)
				Eventually(broker.connectedIDs).Should(Equal([]string{"line-9"}))
				Consistently(broker.connectedIDs, 300*time.Millisecond).
					Should(Equal([]string{"line-9"}))
			},
		)

		It("Should keep the new settings when a task configured before the edit "+
			"joins the connection",
			func(ctx SpecContext) {
				broker := startBroker()
				dev := createBroker(ctx, rackKey, broker.port)
				first, second := configureRead(ctx, dev), configureRead(ctx, dev)
				startRead(ctx, first)
				Eventually(broker.clientCount).Should(Equal(1))
				editBroker(ctx, dev, "client_id", "line-9")
				Eventually(broker.connectedIDs).Should(ContainElement("line-9"))
				ids := broker.connectedIDs()
				startRead(ctx, second)
				Consistently(broker.connectedIDs, 300*time.Millisecond).
					Should(Equal(ids))
			},
		)

		It("Should report an edit that the connection cannot take, and keep it",
			func(ctx SpecContext) {
				broker := startBroker()
				dev := createBroker(ctx, rackKey, broker.port)
				startRead(ctx, configureRead(ctx, dev))
				Eventually(broker.clientCount).Should(Equal(1))
				scan(ctx)
				// The Core cannot read a file secret of another rack.
				file := secret.Secret{Variant: secret.FileSecret{
					Base:     secret.Base{Name: uuid.New().String()},
					Filename: "password.txt",
					Rack:     rackKey,
				}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return secretSvc.NewWriter(tx).Create(ctx, &file, nil)
				})).To(Succeed())
				password := file.Base().Key
				editBroker(ctx, dev, "auth", mqttbroker.Auth{
					Variant: mqttbroker.UsernameAuth{
						Username: "ops",
						Password: &password,
					},
				})
				Eventually(func(g Gomega) {
					stat := brokerStatus(ctx, dev)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Description).
						To(ContainSubstring("reads it from its own secrets folder"))
				}).Should(Succeed())
				Expect(broker.connectedIDs()).To(HaveLen(1))
				editBroker(ctx, dev, "auth", mqttbroker.Auth{
					Variant: mqttbroker.NoneAuth{},
				})
				Eventually(func() status.Variant {
					return brokerStatus(ctx, dev).Variant
				}).Should(Equal(status.VariantSuccess))
			},
		)
	})

	Describe("Broker settings", func() {
		// check creates a broker after each edit and returns its first status that is
		// not pending.
		check := func(
			ctx context.Context,
			port int,
			edits ...func(*mqttbroker.Broker),
		) mqttbroker.Status {
			GinkgoHelper()
			dev := createBroker(ctx, rackKey, port, edits...)
			scan(ctx)
			var stat mqttbroker.Status
			Eventually(func(g Gomega) {
				stat = brokerStatus(ctx, dev)
				g.Expect(stat.Variant).To(Or(
					Equal(status.VariantSuccess), Equal(status.VariantWarning),
				))
			}).Should(Succeed())
			return stat
		}

		It("Should send the username and the password of a stored secret",
			func(ctx SpecContext) {
				broker := startBrokerWith(brokerOptions{
					username: "operator", password: "valve-7",
				})
				login := func(password string) func(*mqttbroker.Broker) {
					GinkgoHelper()
					s := secret.Secret{Variant: secret.StoredSecret{
						Base: secret.Base{Name: uuid.New().String()},
					}}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return secretSvc.NewWriter(tx).Create(ctx, &s, []byte(password))
					})).To(Succeed())
					key := s.Base().Key
					return func(b *mqttbroker.Broker) {
						b.Auth = mqttbroker.Auth{Variant: mqttbroker.UsernameAuth{
							Username: "operator", Password: &key,
						}}
					}
				}
				Expect(check(ctx, broker.port, login("valve-7")).Variant).
					To(Equal(status.VariantSuccess))
				stat := check(ctx, broker.port, login("wrong"))
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Description).To(HavePrefix("Authentication failed: "))
				Expect(stat.Description).To(ContainSubstring("not Authorized"))
				Expect(stat.Description).
					To(HaveSuffix("Check the username and the password."))
			},
		)

		It("Should reconnect a running task when its password secret changes",
			func(ctx SpecContext) {
				broker := startBrokerWith(brokerOptions{
					username: "operator", password: "valve-7",
				})
				key := createPassword(ctx, "valve-7")
				dev := createBroker(
					ctx, rackKey, broker.port, withPassword("operator", key),
				)
				startRead(ctx, configureRead(ctx, dev))
				Eventually(broker.clientCount).Should(Equal(1))
				replacePassword(ctx, key, "wrong")
				Eventually(broker.clientCount).Should(Equal(0))
			},
		)

		DescribeTable("Should connect to the default port of a broker",
			func(ctx SpecContext, edit func(*mqttbroker.Broker), address string) {
				stat := check(ctx, 0, edit)
				Expect(stat.Message).To(Equal("Failed to reach broker"))
				Expect(stat.Description).To(ContainSubstring(address))
			},
			Entry("a plain broker", func(*mqttbroker.Broker) {}, "127.0.0.1:1883"),
			Entry("a secure broker",
				withTLS(tls.SystemRootsServerTrust{}), "127.0.0.1:8883",
			),
		)

		DescribeTable("Should send the keep-alive of the broker",
			func(ctx SpecContext, keepAlive telem.TimeSpan, seconds uint16) {
				broker := startBroker()
				stat := check(ctx, broker.port, func(b *mqttbroker.Broker) {
					b.KeepAlive = keepAlive
				})
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(broker.connectedKeepAlives()).To(ContainElement(seconds))
			},
			Entry("the default keep-alive", 30*telem.Second, uint16(30)),
			Entry("a keep-alive of 7 seconds", 7*telem.Second, uint16(7)),
		)

		Describe("TLS", func() {
			It("Should negotiate a hybrid post-quantum key exchange with the broker",
				func(ctx SpecContext) {
					tlsCfg, caFile := createCerts()
					curves := RecordCurves(tlsCfg)
					broker := startBrokerWith(brokerOptions{tls: tlsCfg})
					stat := check(
						ctx,
						broker.port,
						withTLS(tls.CertificateAuthorityServerTrust{
							Certificate: createCA(ctx, caFile),
						}),
					)
					Expect(stat.Variant).To(Equal(status.VariantSuccess))
					Eventually(curves).ShouldNot(BeEmpty())
					Expect(curves()).To(HaveEach(xtls.X25519MLKEM768))
				},
			)

			It("Should verify the broker against a stored CA", func(ctx SpecContext) {
				tlsCfg, caFile := createCerts()
				broker := startBrokerWith(brokerOptions{tls: tlsCfg})
				stat := check(
					ctx,
					broker.port,
					withTLS(tls.CertificateAuthorityServerTrust{
						Certificate: createCA(ctx, caFile),
					}),
				)
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
			})

			It("Should reconnect a running task when its CA is replaced",
				func(ctx SpecContext) {
					tlsCfg, caFile := createCerts()
					_, otherCA := createCerts()
					broker := startBrokerWith(brokerOptions{tls: tlsCfg})
					ca := createCA(ctx, caFile)
					dev := createBroker(
						ctx,
						rackKey,
						broker.port,
						withTLS(tls.CertificateAuthorityServerTrust{Certificate: ca}),
					)
					startRead(ctx, configureRead(ctx, dev))
					Eventually(broker.clientCount).Should(Equal(1))
					replaceCA(ctx, ca, otherCA)
					Eventually(broker.clientCount).Should(Equal(0))
				},
			)

			It("Should reject a broker that its roots do not verify",
				func(ctx SpecContext) {
					tlsCfg, _ := createCerts()
					broker := startBrokerWith(brokerOptions{tls: tlsCfg})
					stat := check(
						ctx,
						broker.port,
						withTLS(tls.SystemRootsServerTrust{}),
					)
					Expect(stat.Variant).To(Equal(status.VariantWarning))
					Expect(stat.Description).To(ContainSubstring("certificate"))
				},
			)

			It("Should accept any certificate when validation is disabled",
				func(ctx SpecContext) {
					tlsCfg, _ := createCerts()
					broker := startBrokerWith(brokerOptions{tls: tlsCfg})
					stat := check(
						ctx, broker.port, withTLS(tls.ValidationDisabledServerTrust{}),
					)
					Expect(stat.Variant).To(Equal(status.VariantSuccess))
				},
			)
		})
	})

	Describe("Browse", func() {
		var (
			broker *testBroker
			dev    mqttbroker.Broker
		)

		BeforeEach(func(ctx SpecContext) {
			broker = startBroker()
			dev = createBroker(ctx, rackKey, broker.port)
		})

		browse := func(ctx context.Context, args msgpack.EncodedJSON) task.Status {
			GinkgoHelper()
			args["broker"] = dev.Key
			configured, t := scan(ctx)
			stat := answer(ctx, configured, t, task.Command{
				Type: "browse", Key: "browse", Args: args,
			})
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
			return stat
		}

		// field is a field that holds sample in every message heard.
		field := func(pointer, t, sample string, kind payload.Kind) map[string]any {
			return map[string]any{
				"pointer":     pointer,
				"type":        t,
				"sample":      sample,
				"kind":        string(kind),
				"enum_labels": []any{},
				"optional":    false,
				"constant":    true,
			}
		}

		// varied is f with values that differ across the messages heard, or that are
		// longer than a sample.
		varied := func(f map[string]any) map[string]any {
			f["constant"] = false
			return f
		}

		// unixMS is a timestamp field in Unix milliseconds whose last value is ms.
		unixMS := func(pointer string, ms int64) map[string]any {
			sample := strconv.FormatInt(ms, 10)
			f := field(pointer, "number", sample, payload.KindTimestamp)
			f["time_format"] = "unix_ms"
			return f
		}

		// oneShape matches a topic whose messages all have one shape that matches m.
		oneShape := func(m types.GomegaMatcher) types.GomegaMatcher {
			return HaveKeyWithValue("shapes", HaveExactElements(m))
		}

		It("Should list the retained topics with their payloads, in order",
			func(ctx SpecContext) {
				broker.publish("plant/b", `{"v":2}`, true)
				broker.publish("plant/a", `{"v":1}`, true)
				broker.publish("other/c", "3", true)
				stat := browse(ctx, msgpack.EncodedJSON{
					"filter": "plant/#", "duration": 200,
				})
				Expect(stat.Details.Data).To(HaveKeyWithValue("truncated", false))
				expectTopic := func(t any, name, text, value string) {
					GinkgoHelper()
					Expect(t).To(SatisfyAll(
						HaveKeyWithValue("topic", name),
						HaveKeyWithValue("payload", text),
						HaveKeyWithValue("format", "json"),
						oneShape(HaveKeyWithValue(
							"fields",
							[]any{field("/v", "number", value, payload.KindInteger)},
						)),
						HaveKeyWithValue("retained", true),
					))
				}
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				Expect(topics).To(HaveLen(2))
				expectTopic(topics[0], "plant/a", `{"v":1}`, "1")
				expectTopic(topics[1], "plant/b", `{"v":2}`, "2")
			},
		)

		It("Should count the messages of each topic", func(ctx SpecContext) {
			broker.publish("plant/a", `{"v":1}`, true)
			publishUntilDone(broker, "plant/b", "ON")
			stat := browse(ctx, msgpack.EncodedJSON{
				"filter": "plant/#", "duration": 300,
			})
			var res struct {
				Topics []struct {
					Count    int             `json:"count"`
					Rate     float64         `json:"rate"`
					LastSeen telem.TimeStamp `json:"last_seen"`
					Format   payload.Format  `json:"format"`
				} `json:"topics"`
			}
			Expect(stat.Details.Data.Unmarshal(&res)).To(Succeed())
			Expect(res.Topics).To(HaveLen(2))
			a, b := res.Topics[0], res.Topics[1]
			Expect(a.Count).To(Equal(1))
			Expect(a.Rate).To(BeZero())
			Expect(a.LastSeen).ToNot(BeZero())
			Expect(a.Format).To(Equal(payload.FormatJSON))
			Expect(b.Count).To(BeNumerically(">", 1))
			Expect(b.Rate).To(BeNumerically(">", 0))
			Expect(b.Format).To(Equal(payload.FormatText))
		})

		// fillAnswer publishes retained topics whose shapes do not all fit in the
		// answer of a browse.
		fillAnswer := func() {
			fields := make([]string, 256)
			for i := range fields {
				fields[i] = fmt.Sprintf(`"f%03d":"%s"`, i, strings.Repeat("x", 64))
			}
			body := "{" + strings.Join(fields, ",") + "}"
			for i := range 60 {
				broker.publish(fmt.Sprintf("plant/%02d", i), body, true)
			}
		}

		It("Should answer once the answer is full and leave out what does not fit",
			func(ctx SpecContext) {
				fillAnswer()
				start := time.Now()
				stat := browse(ctx, msgpack.EncodedJSON{
					"filter": "plant/#", "duration": 20000,
				})
				// A browse listens for at least 1 s before it ends early.
				Expect(time.Since(start)).To(SatisfyAll(
					BeNumerically(">=", time.Second),
					BeNumerically("<", 10*time.Second),
				))
				Expect(stat.Details.Data["truncated"]).To(BeTrue())
				Expect(stat.Details.Data["topics"]).To(
					WithTransform(
						func(t []any) int { return len(t) },
						And(BeNumerically(">", 0), BeNumerically("<", 60)),
					),
				)
			},
		)

		It("Should give the rate of a topic over the time that a browse listened",
			func(ctx SpecContext) {
				fillAnswer()
				// The live topic sorts first, so the answer keeps it.
				publishUntilDone(broker, "plant/!live", "ON")
				start := time.Now()
				stat := browse(ctx, msgpack.EncodedJSON{
					"filter": "plant/#", "duration": 20000,
				})
				elapsed := time.Since(start)
				var res struct {
					Topics []struct {
						Topic string  `json:"topic"`
						Count int     `json:"count"`
						Rate  float64 `json:"rate"`
					} `json:"topics"`
				}
				Expect(stat.Details.Data.Unmarshal(&res)).To(Succeed())
				Expect(res.Topics).ToNot(BeEmpty())
				live := res.Topics[0]
				Expect(live.Topic).To(Equal("plant/!live"))
				Expect(live.Count).To(BeNumerically(">", 0))
				// The browse listened for at least 1 s and at most elapsed.
				Expect(live.Rate).To(SatisfyAll(
					BeNumerically(">=", float64(live.Count)/elapsed.Seconds()),
					BeNumerically("<=", float64(live.Count)),
				))
			},
		)

		It("Should give the scalars of each JSON payload in document order",
			func(ctx SpecContext) {
				broker.publish("plant/a", "23.4", true)
				broker.publish("plant/b", `{"state": "ON", "mode": "AUTO"}`, true)
				broker.publish(
					"plant/c",
					`{"out": {"flow/rate~avg": 1.2}, "n": [1], "e": null, "on": true}`,
					true,
				)
				broker.publish("plant/d", "not json", true)
				broker.publish("plant/e", `{"v": 1, "v": 2}`, true)
				broker.publish("plant/f", `{"v": 1} {"v": 2}`, true)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 200})
				fields := func(fields ...any) types.GomegaMatcher {
					return oneShape(HaveKeyWithValue("fields", fields))
				}
				none := HaveKeyWithValue("shapes", BeEmpty())
				Expect(stat.Details.Data["topics"]).To(HaveExactElements(
					fields(field("", "number", "23.4", payload.KindFloat)),
					fields(
						field("/state", "string", `"ON"`, payload.KindString),
						field("/mode", "string", `"AUTO"`, payload.KindString),
					),
					fields(
						field(
							"/out/flow~1rate~0avg",
							"number",
							"1.2",
							payload.KindFloat,
						),
						field("/on", "boolean", "true", payload.KindBoolean),
					),
					none,
					none,
					none,
				))
			},
		)

		It("Should give the labels of a string field that repeats a few values",
			func(ctx SpecContext) {
				broker.publish("plant/a", `{"state": "ON"}`, true)
				publishUntilDone(broker, "plant/a", `{"state": "OFF"}`)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 300})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				Expect(topics[0]).To(oneShape(HaveKeyWithValue("fields", []any{
					map[string]any{
						"pointer":     "/state",
						"type":        "string",
						"sample":      `"OFF"`,
						"kind":        "string",
						"enum_labels": []any{"OFF", "ON"},
						"optional":    false,
						"constant":    false,
					},
				})))
			},
		)

		It("Should give every scalar of a payload longer than its sample",
			func(ctx SpecContext) {
				long := strings.Repeat("x", 300)
				broker.publish("plant/a", `{"text": "`+long+`", "v": 1}`, true)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 200})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				topic := topics[0]
				Expect(topic).To(HaveKeyWithValue("payload", HaveLen(256)))
				Expect(topic).To(oneShape(HaveKeyWithValue("fields", []any{
					varied(field("/text", "string", `"`+long[:63], payload.KindString)),
					field("/v", "number", "1", payload.KindInteger),
				})))
			},
		)

		It("Should give every scalar of a payload past 256, with an index past them",
			func(ctx SpecContext) {
				names := make([]string, 301)
				for i := range 300 {
					names[i] = fmt.Sprintf(`"f%03d": %d`, i, i)
				}
				ms := int64(telem.Now() / telem.MillisecondTS)
				names[300] = fmt.Sprintf(`"ts": %d`, ms)
				broker.publish("plant/a", "{"+strings.Join(names, ", ")+"}", true)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 200})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				Expect(topics[0]).To(oneShape(SatisfyAll(
					HaveKeyWithValue("fields", SatisfyAll(
						HaveLen(301),
						ContainElement(
							field("/f299", "number", "299", payload.KindInteger),
						),
						ContainElement(HaveKeyWithValue("pointer", "/ts")),
					)),
					HaveKeyWithValue("index", "/ts"),
				)))
			},
		)

		It("Should give the shape of the JSON messages when the last one is not JSON",
			func(ctx SpecContext) {
				ms := int64(telem.Now() / telem.MillisecondTS)
				broker.publish("plant/a", fmt.Sprintf(`{"ts":%d}`, ms), true)
				publishUntilDone(broker, "plant/a", "offline")
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 300})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				Expect(topics[0]).To(SatisfyAll(
					HaveKeyWithValue("format", "text"),
					oneShape(HaveKeyWithValue("index", "/ts")),
				))
			},
		)

		It("Should infer the kinds and the index from every message heard",
			func(ctx SpecContext) {
				ms := int64(telem.Now() / telem.MillisecondTS)
				broker.publish("plant/a", fmt.Sprintf(`{"ts":%d,"v":1.5}`, ms), true)
				publishUntilDone(
					broker,
					"plant/a",
					fmt.Sprintf(`{"ts":%d,"v":2}`, ms+1),
				)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 300})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				Expect(topics).To(HaveLen(1))
				Expect(topics[0]).To(oneShape(SatisfyAll(
					HaveKeyWithValue("index", "/ts"),
					HaveKeyWithValue("fields", []any{
						varied(unixMS("/ts", ms+1)),
						varied(field("/v", "number", "2", payload.KindFloat)),
					}),
				)))
			},
		)

		It("Should keep the index when the broker sends the retained message after a "+
			"live one",
			func(ctx SpecContext) {
				ms := int64(telem.Now() / telem.MillisecondTS)
				broker.publish("plant/a", fmt.Sprintf(`{"ts":%d,"v":1.5}`, ms), true)
				live := fmt.Sprintf(`{"ts":%d,"v":2}`, ms+1)
				broker.publishEarly("plant/a", live)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 300})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				Expect(topics).To(HaveExactElements(SatisfyAll(
					HaveKeyWithValue("count", BeEquivalentTo(2)),
					HaveKeyWithValue("retained", false),
					HaveKeyWithValue("payload", live),
					oneShape(SatisfyAll(
						HaveKeyWithValue("index", "/ts"),
						HaveKeyWithValue("fields", []any{
							unixMS("/ts", ms+1),
							field("/v", "number", "2", payload.KindInteger),
						}),
					)),
				)))
			},
		)

		It("Should give each shape heard with the last sample of each of its fields",
			func(ctx SpecContext) {
				ms := int64(telem.Now() / telem.MillisecondTS)
				broker.publish("plant/a", `{"rpm":1.5,"on":true}`, true)
				publishUntilDone(
					broker,
					"plant/a",
					fmt.Sprintf(`{"time":%d,"code":3}`, ms),
				)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 300})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				Expect(topics).To(HaveLen(1))
				// The broker can deliver a live message before the retained one.
				Expect(topics[0]).To(HaveKeyWithValue("shapes", ConsistOf(
					SatisfyAll(
						HaveKeyWithValue("fields", []any{
							field("/rpm", "number", "1.5", payload.KindFloat),
							field("/on", "boolean", "true", payload.KindBoolean),
						}),
						Not(HaveKey("index")),
						HaveKeyWithValue("present", "/rpm"),
						HaveKeyWithValue("count", BeNumerically("==", 1)),
					),
					SatisfyAll(
						HaveKeyWithValue("fields", []any{
							map[string]any{
								"pointer":     "/time",
								"type":        "number",
								"sample":      strconv.FormatInt(ms, 10),
								"kind":        "timestamp",
								"time_format": "unix_ms",
								"enum_labels": []any{},
								"optional":    false,
								"constant":    true,
							},
							field("/code", "number", "3", payload.KindInteger),
						}),
						HaveKeyWithValue("index", "/time"),
						HaveKeyWithValue("present", "/code"),
						HaveKeyWithValue("count", BeNumerically(">", 1)),
					),
				)))
			},
		)

		It("Should give each shape the samples of its own messages",
			func(ctx SpecContext) {
				broker.publish("plant/a", `{"id":1,"value":1.5}`, true)
				publishUntilDone(broker, "plant/a", `{"name":"a","value":"on"}`)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 300})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				value := func(t, sample string) types.GomegaMatcher {
					return ContainElement(SatisfyAll(
						HaveKeyWithValue("pointer", "/value"),
						HaveKeyWithValue("type", t),
						HaveKeyWithValue("sample", sample),
					))
				}
				Expect(topics[0]).To(HaveKeyWithValue("shapes", ConsistOf(
					SatisfyAll(
						HaveKeyWithValue("present", "/id"),
						HaveKeyWithValue("fields", value("number", "1.5")),
					),
					SatisfyAll(
						HaveKeyWithValue("present", "/name"),
						HaveKeyWithValue("fields", value("string", `"on"`)),
					),
				)))
			},
		)

		It("Should give samples and kinds to shapes that differ past 256 scalars",
			func(ctx SpecContext) {
				shared := make([]string, 256)
				for i := range shared {
					shared[i] = fmt.Sprintf(`"s%d":%d`, i, i)
				}
				prefix := "{" + strings.Join(shared, ",")
				broker.publish("plant/a", prefix+`,"b":1}`, true)
				ms := int64(telem.Now() / telem.MillisecondTS)
				publishUntilDone(
					broker,
					"plant/a",
					fmt.Sprintf(`%s,"a":1,"time":%d}`, prefix, ms),
				)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 300})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				sampled := func(n int) OmegaMatcher {
					return HaveKeyWithValue("fields", SatisfyAll(
						HaveLen(n),
						HaveEach(SatisfyAll(
							HaveKeyWithValue("sample", Not(BeEmpty())),
							HaveKeyWithValue("kind", Not(BeEmpty())),
						)),
					))
				}
				Expect(topics[0]).To(HaveKeyWithValue("shapes", ConsistOf(
					SatisfyAll(
						HaveKeyWithValue("present", "/b"),
						Not(HaveKey("index")),
						sampled(257),
					),
					SatisfyAll(
						HaveKeyWithValue("present", "/a"),
						HaveKeyWithValue("index", "/time"),
						sampled(258),
					),
				)))
			},
		)

		It("Should give no shapes for a topic whose messages are not JSON",
			func(ctx SpecContext) {
				broker.publish("plant/a", "ON", true)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 200})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				Expect(topics[0]).To(HaveKeyWithValue("shapes", Equal([]any{})))
			},
		)

		It(
			"Should give one shape with a sample for each of 1,024 fields past the "+
				"field cap of the Inferrer",
			func(ctx SpecContext) {
				for kind := range 4 {
					fields := make([]string, 256)
					for i := range fields {
						fields[i] = fmt.Sprintf(`"k%d_%d":%d`, kind, i, i)
					}
					publishUntilDone(
						broker,
						"plant/a",
						"{"+strings.Join(fields, ",")+"}",
					)
				}
				publishUntilDone(broker, "plant/a", `{"last":1}`)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 1000})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				// A higher cap in the Inferrer gives five shapes.
				Expect(topics[0]).To(HaveKeyWithValue("shapes", HaveExactElements(
					HaveKeyWithValue("fields", SatisfyAll(
						HaveLen(1024),
						HaveEach(HaveKeyWithValue("sample", Not(BeEmpty()))),
					)),
				)))
			},
		)

		It("Should give no index when no field holds a timestamp",
			func(ctx SpecContext) {
				broker.publish("plant/a", `{"time":"soon","v":1}`, true)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 200})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				Expect(topics[0]).To(oneShape(SatisfyAll(
					Not(HaveKey("index")),
					HaveKeyWithValue("fields", []any{
						field("/time", "string", `"soon"`, payload.KindString),
						field("/v", "number", "1", payload.KindInteger),
					}),
				)))
			},
		)

		It("Should report a list cut at the limit", func(ctx SpecContext) {
			broker.publish("plant/a", "1", true)
			broker.publish("plant/b", "2", true)
			broker.publish("plant/c", "3", true)
			start := time.Now()
			stat := browse(ctx, msgpack.EncodedJSON{"duration": 20000, "limit": 2})
			Expect(time.Since(start)).To(BeNumerically("<", 10*time.Second))
			Expect(stat.Details.Data).To(HaveKeyWithValue("truncated", true))
			Expect(stat.Details.Data["topics"]).To(HaveLen(2))
		})

		It("Should listen for the whole duration when the answer is not full",
			func(ctx SpecContext) {
				broker.publish("plant/a", "1", true)
				start := time.Now()
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 1500})
				Expect(time.Since(start)).To(BeNumerically(">=", 1500*time.Millisecond))
				Expect(stat.Details.Data).To(HaveKeyWithValue("truncated", false))
				Expect(stat.Details.Data["topics"]).To(HaveLen(1))
			},
		)

		It("Should listen for the whole of a duration under 1 s when the list is full",
			func(ctx SpecContext) {
				broker.publish("plant/a", "1", true)
				broker.publish("plant/b", "2", true)
				broker.publish("plant/c", "3", true)
				start := time.Now()
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 500, "limit": 2})
				Expect(time.Since(start)).To(BeNumerically(">=", 500*time.Millisecond))
				Expect(stat.Details.Data).To(HaveKeyWithValue("truncated", true))
				Expect(stat.Details.Data["topics"]).To(HaveLen(2))
			},
		)

		It("Should cut a long payload and leave out one that is not text",
			func(ctx SpecContext) {
				broker.publish("plant/long", strings.Repeat("é", 200), true)
				broker.publish("plant/binary", "\xff\xfe\x00", true)
				stat := browse(ctx, msgpack.EncodedJSON{"duration": 200})
				topics, ok := stat.Details.Data["topics"].([]any)
				Expect(ok).To(BeTrue())
				Expect(topics).To(HaveLen(2))
				Expect(topics[0]).To(HaveKeyWithValue("payload", ""))
				Expect(topics[0]).
					To(HaveKeyWithValue("format", string(payload.FormatBinary)))
				Expect(topics[1]).
					To(HaveKeyWithValue("payload", strings.Repeat("é", 128)))
			},
		)

		It("Should leave the broker when the browse ends", func(ctx SpecContext) {
			browse(ctx, msgpack.EncodedJSON{"duration": 50})
			Eventually(broker.clientCount).Should(BeZero())
		})

		It("Should report a filter that the broker refuses", func(ctx SpecContext) {
			broker.refuseTopics("plant/#")
			configured, t := scan(ctx)
			stat := answer(ctx, configured, t, task.Command{
				Type: "browse", Key: "browse",
				Args: msgpack.EncodedJSON{
					"broker": dev.Key, "filter": "plant/#", "duration": 50,
				},
			})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).To(Equal(
				"The broker refused the subscription to plant/#.",
			))
		})

		It("Should report a broker that does not exist", func(ctx SpecContext) {
			configured, t := scan(ctx)
			missing := uuid.New()
			stat := answer(ctx, configured, t, task.Command{
				Type: "browse", Key: "browse",
				Args: msgpack.EncodedJSON{"broker": missing},
			})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).To(Equal(
				"Broker: broker " + missing.String() + " does not exist.",
			))
		})

		It("Should report a broker on another rack", func(ctx SpecContext) {
			other := createBroker(ctx, createRack(ctx), 1883)
			configured, t := scan(ctx)
			stat := answer(ctx, configured, t, task.Command{
				Type: "browse", Key: "browse",
				Args: msgpack.EncodedJSON{"broker": other.Key},
			})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).To(Equal(
				"Broker: broker " + other.Name + " is on another rack.",
			))
		})
	})

	Describe("Browse failures", func() {
		// command sends a command of cmdType about dev to a scan task and returns its
		// answer.
		command := func(
			ctx context.Context,
			dev mqttbroker.Broker,
			cmdType string,
			args msgpack.EncodedJSON,
		) task.Status {
			GinkgoHelper()
			args["broker"] = dev.Key
			args["duration"] = 50
			configured, t := scan(ctx)
			return answer(ctx, configured, t, task.Command{
				Type: cmdType, Key: cmdType, Args: args,
			})
		}

		expectReply := func(
			stat task.Status,
			message string,
			description types.GomegaMatcher,
		) {
			GinkgoHelper()
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal(message))
			Expect(stat.Description).To(description)
		}

		DescribeTable("Should report a broker that it cannot reach",
			func(ctx SpecContext, cmdType string, args msgpack.EncodedJSON) {
				broker := startBroker()
				dev := createBroker(ctx, rackKey, broker.port)
				broker.stop()
				expectReply(
					command(ctx, dev, cmdType, args),
					"Failed to reach broker",
					SatisfyAll(
						HavePrefix(fmt.Sprintf(
							"Could not reach 127.0.0.1:%d: ", broker.port,
						)),
						ContainSubstring("refused"),
					),
				)
			},
			Entry("a browse", "browse", msgpack.EncodedJSON{}),
			Entry("a sample", "sample", msgpack.EncodedJSON{
				"topics": []string{"plant/a"},
			}),
			Entry("a browse of Sparkplug B nodes",
				"browse_sparkplug", msgpack.EncodedJSON{},
			),
			Entry("a browse of Sparkplug B tags",
				"browse_sparkplug",
				msgpack.EncodedJSON{"group": "plant", "edge_node": "line-1"},
			),
		)

		DescribeTable("Should report why the broker refuses a browse",
			func(
				ctx SpecContext,
				options func() brokerOptions,
				edit func(context.Context, *mqttbroker.Broker),
				message string,
				description types.GomegaMatcher,
			) {
				broker := startBrokerWith(options())
				dev := createBroker(
					ctx,
					rackKey,
					broker.port,
					func(b *mqttbroker.Broker) {
						edit(ctx, b)
					},
				)
				expectReply(
					command(ctx, dev, "browse", msgpack.EncodedJSON{}),
					message,
					description,
				)
			},
			Entry("credentials that it rejects",
				func() brokerOptions {
					return brokerOptions{username: "operator", password: "valve-7"}
				},
				func(ctx context.Context, b *mqttbroker.Broker) {
					s := secret.Secret{Variant: secret.StoredSecret{
						Base: secret.Base{Name: uuid.New().String()},
					}}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return secretSvc.NewWriter(tx).Create(ctx, &s, []byte("wrong"))
					})).To(Succeed())
					key := s.Base().Key
					b.Auth = mqttbroker.Auth{Variant: mqttbroker.UsernameAuth{
						Username: "operator", Password: &key,
					}}
				},
				"Authentication failed",
				Equal("The broker rejected the username or password: not Authorized. "+
					"Check the username and the password."),
			),
			Entry("a client ID that it rejects",
				func() brokerOptions {
					return brokerOptions{refusal: packets.ErrClientIdentifierNotValid}
				},
				noEdit,
				"Client ID rejected",
				SatisfyAll(
					HavePrefix("The broker rejected the client ID: "),
					HaveSuffix(". Set a client ID that the broker accepts."),
				),
			),
			Entry("a broker that is not available",
				func() brokerOptions {
					return brokerOptions{refusal: packets.ErrServerUnavailable}
				},
				noEdit,
				"Broker not available",
				SatisfyAll(
					HavePrefix("The broker is not available: "),
					HaveSuffix(". Try again later."),
				),
			),
			Entry(
				"a plain connection to a TLS broker",
				func() brokerOptions {
					tlsCfg, _ := createCerts()
					return brokerOptions{tls: tlsCfg}
				},
				noEdit,
				"Failed to connect",
				HaveSuffix(
					". Check that the TLS setting matches the port of the broker.",
				),
			),
			Entry("a TLS connection to a plain broker",
				func() brokerOptions { return brokerOptions{} },
				func(_ context.Context, b *mqttbroker.Broker) {
					withTLS(tls.SystemRootsServerTrust{})(b)
				},
				"TLS handshake failed",
				HaveSuffix(". Check that this port of the server uses TLS."),
			),
		)

		It("Should report the end of a browse during the dial as the end of the "+
			"command", func(ctx SpecContext) {
			dev := createBroker(
				ctx,
				rackKey,
				startSilentServer(),
				withTLS(tls.SystemRootsServerTrust{}),
			)
			configured, t := scan(ctx)
			limited, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			defer cancel()
			Expect(configured.Exec(limited, task.Command{
				Type: "browse",
				Key:  "browse",
				Args: msgpack.EncodedJSON{"broker": dev.Key, "duration": 50},
			})).To(Succeed())
			expectReply(
				answered(ctx, t, "browse"),
				"Failed to execute command",
				Equal(context.DeadlineExceeded.Error()),
			)
		})
	})

	Describe("Sample", func() {
		var (
			broker *testBroker
			dev    mqttbroker.Broker
		)

		BeforeEach(func(ctx SpecContext) {
			broker = startBroker()
			dev = createBroker(ctx, rackKey, broker.port)
		})

		type sampled struct {
			Topics []struct {
				Topic    string `json:"topic"`
				Messages []struct {
					Format    payload.Format `json:"format"`
					Payload   string         `json:"payload"`
					Truncated bool           `json:"truncated"`
					Retained  bool           `json:"retained"`
				} `json:"messages"`
			} `json:"topics"`
			Shapes    []xjson.Shape `json:"shapes"`
			Truncated bool          `json:"truncated"`
		}

		// sample runs a sample with args on a new scan task and returns the data that
		// answers it.
		sample := func(ctx context.Context, args msgpack.EncodedJSON) sampled {
			GinkgoHelper()
			args["broker"] = dev.Key
			configured, t := scan(ctx)
			stat := answer(ctx, configured, t, task.Command{
				Type: "sample", Key: "sample", Args: args,
			})
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
			var res sampled
			Expect(stat.Details.Data.Unmarshal(&res)).To(Succeed())
			return res
		}

		It("Should end once each exact topic holds its count", func(ctx SpecContext) {
			now := time.Now().UnixMilli()
			for _, topic := range []string{"rig/1/temp", "rig/2/temp"} {
				broker.publish(topic, fmt.Sprintf(`{"value":1.5,"time":%d}`, now), true)
			}
			start := time.Now()
			res := sample(ctx, msgpack.EncodedJSON{
				"topics": []string{"rig/1/temp", "rig/2/temp"},
				"count":  1,
			})
			Expect(time.Since(start)).To(BeNumerically("<", 2*time.Second))
			Expect(res.Topics).To(HaveLen(2))
			Expect(res.Topics[0].Topic).To(Equal("rig/1/temp"))
			Expect(res.Topics[0].Messages[0].Retained).To(BeTrue())
			Expect(res.Topics[0].Messages[0].Format).To(Equal(payload.FormatJSON))
			Expect(res.Topics[0].Messages[0].Payload).
				To(Equal(fmt.Sprintf(`{"value":1.5,"time":%d}`, now)))
			Expect(res.Shapes).To(HaveLen(1))
			shape := res.Shapes[0]
			Expect(shape.Sources).To(Equal([]string{"rig/1/temp", "rig/2/temp"}))
			Expect(shape.Index).To(HaveValue(Equal("/time")))
		})

		It("Should put first a retained message that the broker sends after a live one",
			func(ctx SpecContext) {
				ms := time.Now().UnixMilli()
				old := fmt.Sprintf(`{"value":1.5,"time":%d}`, ms)
				live := fmt.Sprintf(`{"value":2.5,"time":%d}`, ms+1)
				broker.publish("rig/1/temp", old, true)
				broker.publishEarly("rig/1/temp", live)
				res := sample(ctx, msgpack.EncodedJSON{
					"topics": []string{"rig/1/temp"},
					"count":  2,
				})
				Expect(res.Topics).To(HaveLen(1))
				messages := res.Topics[0].Messages
				Expect(messages).To(HaveLen(2))
				Expect(messages[0].Retained).To(BeTrue())
				Expect(messages[0].Payload).To(Equal(old))
				Expect(messages[1].Retained).To(BeFalse())
				Expect(messages[1].Payload).To(Equal(live))
				Expect(res.Shapes).To(HaveExactElements(
					HaveField("Index", HaveValue(Equal("/time"))),
				))
			},
		)

		It("Should give the format and payload of each sampled message",
			func(ctx SpecContext) {
				broker.publish("plant/binary", "\xff\xfe", true)
				broker.publish("plant/json", `{"v":1}`, true)
				broker.publish("plant/text", "open", true)
				res := sample(ctx, msgpack.EncodedJSON{
					"topics": []string{"plant/binary", "plant/json", "plant/text"},
					"count":  1,
				})
				Expect(res.Topics).To(HaveLen(3))
				formats := make([]payload.Format, len(res.Topics))
				payloads := make([]string, len(res.Topics))
				for i, t := range res.Topics {
					Expect(t.Messages).To(HaveLen(1))
					formats[i], payloads[i] = t.Messages[0].Format, t.Messages[0].Payload
				}
				Expect(formats).To(Equal([]payload.Format{
					payload.FormatBinary,
					payload.FormatJSON,
					payload.FormatText,
				}))
				Expect(payloads).To(Equal([]string{"fffe", `{"v":1}`, "open"}))
			},
		)

		It("Should mark a payload that the sample cuts as truncated",
			func(ctx SpecContext) {
				long := strings.Repeat("x", 17<<10)
				broker.publish("plant/long", long, true)
				broker.publish("plant/short", "open", true)
				res := sample(ctx, msgpack.EncodedJSON{
					"topics": []string{"plant/long", "plant/short"},
					"count":  1,
				})
				Expect(res.Topics).To(HaveLen(2))
				Expect(res.Topics[0].Messages).To(HaveExactElements(SatisfyAll(
					HaveField("Payload", long[:16<<10]),
					HaveField("Truncated", BeTrue()),
				)))
				Expect(res.Topics[1].Messages).To(HaveExactElements(SatisfyAll(
					HaveField("Payload", "open"),
					HaveField("Truncated", BeFalse()),
				)))
			},
		)

		It("Should keep at most the count of each topic of a wildcard",
			func(ctx SpecContext) {
				publishUntilDone(broker, "line/a", `{"v":1}`)
				res := sample(ctx, msgpack.EncodedJSON{
					"topics": []string{"line/#"}, "count": 3, "duration": 300,
				})
				Expect(res.Topics).To(HaveLen(1))
				Expect(res.Topics[0].Messages).To(HaveLen(3))
			},
		)

		It("Should stop keeping topics at the most that a sample keeps",
			func(ctx SpecContext) {
				for i := range 501 {
					broker.publish(fmt.Sprintf("many/%03d", i), "1", true)
				}
				res := sample(ctx, msgpack.EncodedJSON{
					"topics": []string{"many/#"}, "count": 1, "duration": 500,
				})
				Expect(res.Truncated).To(BeTrue())
				Expect(res.Topics).To(HaveLen(500))
			},
		)

		It("Should infer shapes from messages that do not fit in the answer",
			func(ctx SpecContext) {
				big := strings.Repeat("x", 15<<10)
				for i := range 80 {
					broker.publish(
						fmt.Sprintf("big/%02d", i),
						fmt.Sprintf(`{"v":%d,"pad":"%s"}`, i, big),
						true,
					)
				}
				res := sample(ctx, msgpack.EncodedJSON{
					"topics": []string{"big/#"}, "count": 1, "duration": 500,
				})
				Expect(res.Truncated).To(BeTrue())
				Expect(res.Topics).To(HaveLen(80))
				var kept int
				for _, t := range res.Topics {
					kept += len(t.Messages)
				}
				Expect(kept).To(BeNumerically("<", 80))
				Expect(res.Shapes).To(HaveLen(1))
				Expect(res.Shapes[0].Count).To(BeEquivalentTo(80))
			},
		)

		It("Should reject a sample with no topics", func(ctx SpecContext) {
			configured, t := scan(ctx)
			stat := answer(ctx, configured, t, task.Command{
				Type: "sample", Key: "sample",
				Args: msgpack.EncodedJSON{"broker": dev.Key},
			})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(
				stat.Description,
			).To(Equal("Topics: must be non-empty."))
		})

		It("Should reject a sample that repeats a topic", func(ctx SpecContext) {
			configured, t := scan(ctx)
			stat := answer(ctx, configured, t, task.Command{
				Type: "sample", Key: "sample",
				Args: msgpack.EncodedJSON{
					"broker": dev.Key,
					"topics": []any{"plant/temp", "plant/temp"},
				},
			})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(
				stat.Description,
			).To(Equal(`Topics: must not repeat "plant/temp".`))
		})
	})

	Describe("Messages after the end", func() {
		// The payload has a timestamp and a label, which each message adds to a map.
		DescribeTable("Should not read what a message after the disconnect changes",
			func(ctx SpecContext, topic, command string, args msgpack.EncodedJSON) {
				broker := startBroker()
				broker.publish(topic, `{"time":1767225600000,"state":"open"}`, true)
				late := &lateMessages{done: make(chan struct{})}
				DeferCleanup(late.end)
				cfg := factoryConfig(64)
				cfg.NewClient = late.newClient
				factory = runFactory(cfg)
				args["broker"] = createBroker(ctx, rackKey, broker.port).Key
				configured, t := scan(ctx)
				stat := answer(ctx, configured, t, task.Command{
					Type: command, Key: command, Args: args,
				})
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				// The second delivery from here on starts after the answer.
				answeredAt := late.delivered.Load()
				Eventually(late.delivered.Load).
					Should(BeNumerically(">", answeredAt+1))
			},
			Entry("in a browse", "plant/a", "browse",
				msgpack.EncodedJSON{"duration": 200},
			),
			Entry("in a sample", "plant/a", "sample",
				msgpack.EncodedJSON{"topics": []string{"plant/#"}, "duration": 200},
			),
			Entry("in a browse of Sparkplug B nodes",
				"spBv1.0/plant/DDATA/edge/device", "browse_sparkplug",
				msgpack.EncodedJSON{"duration": 200},
			),
		)
	})

	Describe("Exec", func() {
		It("Should answer a command it does not support with an error",
			func(ctx SpecContext) {
				configured, t := scan(ctx)
				Expect(configured.Exec(ctx, task.Command{Type: "reboot", Key: "x"})).
					To(Succeed())
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Details.Cmd).To(Equal("x"))
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Description).To(Equal(
						"The task does not accept the 'reboot' command.",
					))
				}).Should(Succeed())
			},
		)
	})
})

// lateMessages builds clients that stay in the handler of their first message until
// Disconnect returns, and then deliver the message again and again until end. A real
// client can also deliver messages after Disconnect stops its wait.
type lateMessages struct {
	done chan struct{}
	once sync.Once
	// delivered counts the messages that a handler took after a disconnect.
	delivered atomic.Int64
}

func (l *lateMessages) end() { l.once.Do(func() { close(l.done) }) }

func (l *lateMessages) newClient(opts *paho.ClientOptions) paho.Client {
	var (
		disconnected = make(chan struct{})
		handle       = opts.DefaultPublishHandler
	)
	if handle != nil {
		opts.SetDefaultPublishHandler(func(c paho.Client, m paho.Message) {
			handle(c, m)
			<-disconnected
			for {
				select {
				case <-l.done:
					return
				default:
					handle(c, m)
					l.delivered.Add(1)
				}
			}
		})
	}
	return &lateClient{Client: paho.NewClient(opts), disconnected: disconnected}
}

// lateClient closes disconnected once its Disconnect returns.
type lateClient struct {
	paho.Client
	disconnected chan struct{}
}

func (c *lateClient) Disconnect(quiesce uint) {
	c.Client.Disconnect(quiesce)
	close(c.disconnected)
}
