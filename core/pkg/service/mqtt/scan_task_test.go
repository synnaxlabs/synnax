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
	"crypto/tls"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mochi-mqtt/server/v2/packets"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// createCerts writes a CA and a certificate for the local host to a temporary
// directory. It returns the TLS configuration of a broker and the path of the CA.
func createCerts() (*tls.Config, string) {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
		CertsDir: dir,
		Hosts:    []address.Address{"127.0.0.1"},
	}))
	Expect(f.CreateCAPair()).To(Succeed())
	Expect(f.CreateNodePair()).To(Succeed())
	pair := MustSucceed(tls.LoadX509KeyPair(
		filepath.Join(dir, "node.crt"), filepath.Join(dir, "node.key"),
	))
	return &tls.Config{Certificates: []tls.Certificate{pair}},
		filepath.Join(dir, "ca.crt")
}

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
	configureRead := func(ctx context.Context, dev device.Device) driver.Task {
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
			broker := startBroker(0)
			dev := createBrokerDevice(ctx, rackKey, broker.port, nil)
			scan(ctx)
			Eventually(func(g Gomega) {
				stat := deviceStatus(ctx, dev)
				g.Expect(stat.Variant).To(Equal(status.VariantSuccess))
				g.Expect(stat.Message).To(Equal("Broker connected"))
				g.Expect(stat.Details.Rack).To(Equal(rackKey))
			}).Should(Succeed())
			port := broker.port
			broker.stop()
			Eventually(func(g Gomega) {
				stat := deviceStatus(ctx, dev)
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal("Failed to reach broker"))
				g.Expect(stat.Description).To(ContainSubstring("refused"))
			}).Should(Succeed())
			startBroker(port)
			Eventually(func() status.Variant { return deviceStatus(ctx, dev).Variant }).
				Should(Equal(status.VariantSuccess))
		})

		It("Should report properties that are not valid", func(ctx SpecContext) {
			dev := createBrokerDevice(ctx, rackKey, 70000, nil)
			scan(ctx)
			Eventually(func(g Gomega) {
				stat := deviceStatus(ctx, dev)
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal("Failed to reach broker"))
				g.Expect(stat.Description).To(Equal(
					"Invalid broker settings: The port must be 1 to 65535. Edit the " +
						"broker settings.",
				))
			}).Should(Succeed())
		})

		It("Should probe a broker with a client ID of its own", func(ctx SpecContext) {
			broker := startBroker(0)
			dev := createBrokerDevice(ctx, rackKey, broker.port, msgpack.EncodedJSON{
				"client_id": "line-7",
			})
			scan(ctx)
			Eventually(func() status.Variant {
				return deviceStatus(ctx, dev).Variant
			}).Should(Equal(status.VariantSuccess))
			Expect(broker.connectedIDs()).To(SatisfyAll(
				Not(BeEmpty()), Not(ContainElement("line-7")),
			))
		})

		It("Should not read the TLS files again while the properties stay the same",
			func(ctx SpecContext) {
				tlsCfg, caFile := createCerts()
				broker := startBrokerWith(brokerOptions{tls: tlsCfg})
				properties := msgpack.EncodedJSON{"secure": true, "ca_file": caFile}
				dev := createBrokerDevice(ctx, rackKey, broker.port, properties)
				_, data := createIndexed(ctx, telem.Float64T)
				read := configure(ctx, factory, newTask(
					ctx,
					rackKey,
					mqtt.ReadTaskType,
					readConfig(
						ctx,
						dev,
						plainEntry("plant/tls", field("v", data[0], "")),
					),
				))
				Expect(read.Exec(ctx, task.Command{Type: "start", Key: "start"})).
					To(Succeed())
				Eventually(broker.clientCount).Should(Equal(1))
				scan(ctx)
				variant := func() status.Variant {
					return deviceStatus(ctx, dev).Variant
				}
				Eventually(variant).Should(Equal(status.VariantSuccess))
				Expect(os.Remove(caFile)).To(Succeed())
				Consistently(variant, 300*time.Millisecond).
					Should(Equal(status.VariantSuccess))
			},
		)

		It("Should report the connection of a running task in place of its own",
			func(ctx SpecContext) {
				broker := startBroker(0)
				dev := createBrokerDevice(ctx, rackKey, broker.port, nil)
				_, data := createIndexed(ctx, telem.Float64T)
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
					return deviceStatus(ctx, dev).Variant
				}).Should(Equal(status.VariantSuccess))
				Consistently(broker.clientCount, 200*time.Millisecond).Should(Equal(1))
			},
		)
	})

	Describe("Device edits", func() {
		It("Should reconnect a running task with the new properties, with no scan task",
			func(ctx SpecContext) {
				broker := startBroker(0)
				dev := createBrokerDevice(ctx, rackKey, broker.port, nil)
				startRead(ctx, configureRead(ctx, dev))
				Eventually(broker.clientCount).Should(Equal(1))
				editDevice(ctx, dev, msgpack.EncodedJSON{
					"port": broker.port, "client_id": "line-9",
				})
				Eventually(broker.connectedIDs).Should(ContainElement("line-9"))
				Eventually(broker.clientCount).Should(Equal(1))
			},
		)

		It("Should start a task configured before an edit with the new properties",
			func(ctx SpecContext) {
				broker := startBroker(0)
				dev := createBrokerDevice(ctx, rackKey, broker.port, nil)
				read := configureRead(ctx, dev)
				editDevice(ctx, dev, msgpack.EncodedJSON{
					"port": broker.port, "client_id": "line-9",
				})
				startRead(ctx, read)
				Eventually(broker.connectedIDs).Should(Equal([]string{"line-9"}))
				Consistently(broker.connectedIDs, 300*time.Millisecond).
					Should(Equal([]string{"line-9"}))
			},
		)

		It("Should answer a start with the error of the current properties",
			func(ctx SpecContext) {
				broker := startBroker(0)
				dev := createBrokerDevice(ctx, rackKey, broker.port, nil)
				ch := createVirtual(ctx, telem.Float64T)
				t := newTask(ctx, rackKey, mqtt.ReadTaskType, readConfig(
					ctx, dev,
					plainEntry("plant/edit", field("v", ch, "")),
				))
				read := configure(ctx, factory, t)
				editDevice(ctx, dev, msgpack.EncodedJSON{"port": 0})
				startRead(ctx, read)
				stat := taskStatus(ctx, t)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Description).To(Equal(
					"The port must be 1 to 65535. Edit the broker settings.",
				))
				editDevice(ctx, dev, msgpack.EncodedJSON{"port": broker.port})
				startRead(ctx, read)
				Eventually(broker.clientCount).Should(Equal(1))
			},
		)

		It("Should keep the new properties when a task configured before the edit "+
			"joins the connection",
			func(ctx SpecContext) {
				broker := startBroker(0)
				dev := createBrokerDevice(ctx, rackKey, broker.port, nil)
				first, second := configureRead(ctx, dev), configureRead(ctx, dev)
				startRead(ctx, first)
				Eventually(broker.clientCount).Should(Equal(1))
				editDevice(ctx, dev, msgpack.EncodedJSON{
					"port": broker.port, "client_id": "line-9",
				})
				Eventually(broker.connectedIDs).Should(ContainElement("line-9"))
				ids := broker.connectedIDs()
				startRead(ctx, second)
				Consistently(broker.connectedIDs, 300*time.Millisecond).
					Should(Equal(ids))
			},
		)

		It("Should report an edit that the connection cannot take, and keep it",
			func(ctx SpecContext) {
				broker := startBroker(0)
				dev := createBrokerDevice(ctx, rackKey, broker.port, nil)
				startRead(ctx, configureRead(ctx, dev))
				Eventually(broker.clientCount).Should(Equal(1))
				scan(ctx)
				editDevice(ctx, dev, msgpack.EncodedJSON{
					"port": broker.port, "cert_file": "/certs/client.crt",
				})
				Eventually(func(g Gomega) {
					stat := deviceStatus(ctx, dev)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Failed to reach broker"))
					g.Expect(stat.Description).To(Equal(
						"Invalid broker settings: The client certificate and the " +
							"client key must be set together. Edit the broker settings.",
					))
				}).Should(Succeed())
				Expect(broker.connectedIDs()).To(HaveLen(1))
				editDevice(ctx, dev, msgpack.EncodedJSON{"port": broker.port})
				Eventually(func() status.Variant {
					return deviceStatus(ctx, dev).Variant
				}).Should(Equal(status.VariantSuccess))
			},
		)
	})

	Describe("Test connection", func() {
		// test runs a connection test with args on a new scan task and returns the
		// status that answers it.
		test := func(ctx context.Context, args msgpack.EncodedJSON) task.Status {
			GinkgoHelper()
			configured, t := scan(ctx)
			args["location"] = "127.0.0.1"
			return answer(ctx, configured, t, task.Command{
				Type: "test_connection",
				Key:  "test",
				Args: args,
			})
		}
		testConnection := func(
			ctx context.Context,
			properties msgpack.EncodedJSON,
		) task.Status {
			GinkgoHelper()
			return test(ctx, msgpack.EncodedJSON{"properties": properties})
		}
		expectSuccess := func(stat task.Status) {
			GinkgoHelper()
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
			Expect(stat.Message).To(Equal("Command executed successfully"))
		}
		expectError := func(stat task.Status, description types.GomegaMatcher) {
			GinkgoHelper()
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).To(description)
		}
		expectFailure := func(stat task.Status, message string) {
			GinkgoHelper()
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal(message))
			Expect(stat.Description).ToNot(BeEmpty())
		}

		It("Should connect to a broker that is not a device yet",
			func(ctx SpecContext) {
				broker := startBroker(0)
				expectSuccess(
					testConnection(ctx, msgpack.EncodedJSON{"port": broker.port}),
				)
				Eventually(broker.clientCount).Should(BeZero())
			},
		)

		It("Should report the shared connection of a device with the same settings",
			func(ctx SpecContext) {
				broker := startBroker(0)
				properties := msgpack.EncodedJSON{
					"port": broker.port, "client_id": "line-9",
				}
				dev := createBrokerDevice(ctx, rackKey, 0, properties)
				startRead(ctx, configureRead(ctx, dev))
				Eventually(broker.clientCount).Should(Equal(1))
				expectSuccess(test(ctx, msgpack.EncodedJSON{
					"device": dev.Key, "properties": properties,
				}))
				Expect(broker.connectedIDs()).To(Equal([]string{"line-9"}))
			},
		)

		It("Should not log in with the client ID of a running task",
			func(ctx SpecContext) {
				broker := startBroker(0)
				properties := msgpack.EncodedJSON{
					"port": broker.port, "client_id": "line-9",
				}
				dev := createBrokerDevice(ctx, rackKey, 0, properties)
				startRead(ctx, configureRead(ctx, dev))
				Eventually(broker.clientCount).Should(Equal(1))
				stat := test(ctx, msgpack.EncodedJSON{
					"device": dev.Key,
					"properties": msgpack.EncodedJSON{
						"port": broker.port, "client_id": "line-9", "username": "ops",
					},
				})
				expectFailure(stat, "Client ID in use")
				Expect(stat.Description).To(ContainSubstring(`"line-9"`))
				Expect(broker.connectedIDs()).To(Equal([]string{"line-9"}))
			},
		)

		It("Should report a broker it cannot reach", func(ctx SpecContext) {
			broker := startBroker(0)
			port := broker.port
			broker.stop()
			stat := testConnection(ctx, msgpack.EncodedJSON{"port": port})
			expectFailure(stat, "Failed to reach broker")
			Expect(stat.Description).To(ContainSubstring("refused"))
		})

		It("Should send the username and the password", func(ctx SpecContext) {
			broker := startBrokerWith(brokerOptions{
				username: "operator", password: "valve-7",
			})
			expectSuccess(testConnection(ctx, msgpack.EncodedJSON{
				"port": broker.port, "username": "operator", "password": "valve-7",
			}))
			stat := testConnection(ctx, msgpack.EncodedJSON{
				"port": broker.port, "username": "operator", "password": "wrong",
			})
			expectFailure(stat, "Authentication failed")
			Expect(stat.Description).To(Equal(
				"the broker rejected the username or password: not Authorized. " +
					"Check the username and the password.",
			))
		})

		Describe("Port and keep-alive", func() {
			DescribeTable("Should connect to the default port of a broker",
				func(ctx SpecContext, properties msgpack.EncodedJSON, address string) {
					stat := testConnection(ctx, properties)
					expectFailure(stat, "Failed to reach broker")
					Expect(
						stat.Description,
					).To(HavePrefix("Could not reach " + address + ":"))
				},
				Entry("a plain broker", msgpack.EncodedJSON{}, "127.0.0.1:1883"),
				Entry("a secure broker",
					msgpack.EncodedJSON{"secure": true}, "127.0.0.1:8883",
				),
			)

			DescribeTable("Should send the keep-alive of the properties",
				func(ctx SpecContext, properties msgpack.EncodedJSON, seconds uint16) {
					broker := startBroker(0)
					properties["port"] = broker.port
					expectSuccess(testConnection(ctx, properties))
					Expect(broker.connectedKeepAlives()).To(Equal([]uint16{seconds}))
				},
				Entry("no keep-alive", msgpack.EncodedJSON{}, uint16(30)),
				Entry("a keep-alive of 7 seconds",
					msgpack.EncodedJSON{"keep_alive": 7}, uint16(7),
				),
				Entry("the longest keep-alive",
					msgpack.EncodedJSON{"keep_alive": 65535}, uint16(65535),
				),
			)
		})

		Describe("TLS", func() {
			It("Should verify the broker against a CA file", func(ctx SpecContext) {
				tlsCfg, caFile := createCerts()
				broker := startBrokerWith(brokerOptions{tls: tlsCfg})
				stat := testConnection(ctx, msgpack.EncodedJSON{
					"port": broker.port, "secure": true, "ca_file": caFile,
				})
				expectSuccess(stat)
			})

			It("Should reject a broker that its roots do not verify",
				func(ctx SpecContext) {
					tlsCfg, _ := createCerts()
					broker := startBrokerWith(brokerOptions{tls: tlsCfg})
					stat := testConnection(ctx, msgpack.EncodedJSON{
						"port": broker.port, "secure": true,
					})
					expectFailure(stat, "Certificate not trusted")
					Expect(stat.Description).
						To(ContainSubstring("failed to verify certificate"))
				},
			)

			It("Should accept any certificate when verification is skipped",
				func(ctx SpecContext) {
					tlsCfg, _ := createCerts()
					broker := startBrokerWith(brokerOptions{tls: tlsCfg})
					expectSuccess(testConnection(ctx, msgpack.EncodedJSON{
						"port":                 broker.port,
						"secure":               true,
						"verification_skipped": true,
					}))
				},
			)

			It("Should negotiate a hybrid post-quantum key exchange with the broker",
				func(ctx SpecContext) {
					tlsCfg, caFile := createCerts()
					curves := RecordCurves(tlsCfg)
					broker := startBrokerWith(brokerOptions{tls: tlsCfg})
					expectSuccess(testConnection(ctx, msgpack.EncodedJSON{
						"port": broker.port, "secure": true, "ca_file": caFile,
					}))
					Eventually(curves).Should(Equal([]tls.CurveID{
						tls.X25519MLKEM768, tls.X25519MLKEM768,
					}))
				},
			)

			It("Should report a CA file that does not exist", func(ctx SpecContext) {
				stat := testConnection(ctx, msgpack.EncodedJSON{
					"port": 8883, "secure": true, "ca_file": "/no/such/ca.crt",
				})
				expectFailure(stat, "Invalid broker settings")
				Expect(stat.Description).To(SatisfyAll(
					HavePrefix("Failed to read the CA file: "),
					HaveSuffix(". Edit the broker settings."),
				))
			})
		})

		DescribeTable("Should report the end of the command during a stage",
			func(ctx SpecContext, properties msgpack.EncodedJSON) {
				properties["port"] = startSilentServer()
				configured, t := scan(ctx)
				limited, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
				defer cancel()
				Expect(configured.Exec(limited, task.Command{
					Type: "test_connection",
					Key:  "test",
					Args: msgpack.EncodedJSON{
						"location": "127.0.0.1", "properties": properties,
					},
				})).To(Succeed())
				stat := answered(ctx, t, "test")
				Expect(stat.Message).To(Equal("Failed to execute command"))
				expectError(stat, Equal(context.DeadlineExceeded.Error()))
			},
			Entry("the dial", msgpack.EncodedJSON{"secure": true}),
			Entry("the probe", msgpack.EncodedJSON{}),
		)

		DescribeTable("Should reject properties that are not valid",
			func(
				ctx SpecContext,
				build func() (msgpack.EncodedJSON, string),
			) {
				properties, description := build()
				if _, ok := properties["port"]; !ok {
					properties["port"] = 8883
				}
				stat := testConnection(ctx, properties)
				expectFailure(stat, "Invalid broker settings")
				Expect(stat.Description).To(Equal(description))
			},
			Entry("a certificate with no key", func() (msgpack.EncodedJSON, string) {
				return msgpack.EncodedJSON{"cert_file": "/certs/client.crt"},
					"The client certificate and the client key must be set " +
						"together. Edit the broker settings."
			}),
			Entry("a key with no certificate", func() (msgpack.EncodedJSON, string) {
				return msgpack.EncodedJSON{"key_file": "/certs/client.key"},
					"The client certificate and the client key must be set " +
						"together. Edit the broker settings."
			}),
			Entry("a port of zero", func() (msgpack.EncodedJSON, string) {
				return msgpack.EncodedJSON{"port": 0},
					"The port must be 1 to 65535. Edit the broker settings."
			}),
			Entry("a port above 65535", func() (msgpack.EncodedJSON, string) {
				return msgpack.EncodedJSON{"port": 65536},
					"The port must be 1 to 65535. Edit the broker settings."
			}),
			Entry("a keep-alive of zero", func() (msgpack.EncodedJSON, string) {
				return msgpack.EncodedJSON{"keep_alive": 0},
					"The keep alive must be 1 to 65535 seconds. Edit the broker " +
						"settings."
			}),
			Entry("a negative keep-alive", func() (msgpack.EncodedJSON, string) {
				return msgpack.EncodedJSON{"keep_alive": -1},
					"The keep alive must be 1 to 65535 seconds. Edit the broker " +
						"settings."
			}),
			Entry("a keep-alive above 65535", func() (msgpack.EncodedJSON, string) {
				return msgpack.EncodedJSON{"keep_alive": 65536},
					"The keep alive must be 1 to 65535 seconds. Edit the broker " +
						"settings."
			}),
			Entry("a Sparkplug B host ID that cannot be a topic level",
				func() (msgpack.EncodedJSON, string) {
					return msgpack.EncodedJSON{
						"sparkplug": map[string]any{"host_id": "scada/1"},
					}, "Host ID scada/1 must not hold /, +, or #. Edit the " +
						"broker settings."
				},
			),
			Entry("a Sparkplug B group that cannot be a topic level",
				func() (msgpack.EncodedJSON, string) {
					return msgpack.EncodedJSON{
						"sparkplug": map[string]any{
							"groups": []any{"plant", "l+b"},
						},
					}, "Group ID l+b must not hold /, +, or #. Edit the broker " +
						"settings."
				},
			),
			Entry("a CA file that holds no PEM certificates",
				func() (msgpack.EncodedJSON, string) {
					caFile := filepath.Join(GinkgoT().TempDir(), "ca.crt")
					Expect(os.WriteFile(caFile, []byte("not a certificate"), 0o600)).
						To(Succeed())
					return msgpack.EncodedJSON{"secure": true, "ca_file": caFile},
						"CA file " + caFile + " holds no PEM certificates. Edit " +
							"the broker settings."
				},
			),
		)
	})

	Describe("Browse", func() {
		var (
			broker *testBroker
			dev    device.Device
		)

		BeforeEach(func(ctx SpecContext) {
			broker = startBroker(0)
			dev = createBrokerDevice(ctx, rackKey, broker.port, nil)
		})

		browse := func(ctx context.Context, args msgpack.EncodedJSON) task.Status {
			GinkgoHelper()
			args["device"] = dev.Key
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
			port := broker.port
			broker.stop()
			broker = startBrokerWith(brokerOptions{
				port:    port,
				refused: []string{"plant/#"},
			})
			configured, t := scan(ctx)
			stat := answer(ctx, configured, t, task.Command{
				Type: "browse", Key: "browse",
				Args: msgpack.EncodedJSON{
					"device": dev.Key, "filter": "plant/#", "duration": 50,
				},
			})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).To(Equal(
				"the broker refused the subscription to plant/#",
			))
		})

		It("Should report a device that does not exist", func(ctx SpecContext) {
			configured, t := scan(ctx)
			stat := answer(ctx, configured, t, task.Command{
				Type: "browse", Key: "browse",
				Args: msgpack.EncodedJSON{"device": "missing"},
			})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).To(Equal(
				"Devices with keys [missing] not found: not found: query",
			))
		})
	})

	Describe("Browse failures", func() {
		// command sends a command of cmdType about dev to a scan task and returns its
		// answer.
		command := func(
			ctx context.Context,
			dev device.Device,
			cmdType string,
			args msgpack.EncodedJSON,
		) task.Status {
			GinkgoHelper()
			args["device"] = dev.Key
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
				broker := startBroker(0)
				dev := createBrokerDevice(ctx, rackKey, broker.port, nil)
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
				properties msgpack.EncodedJSON,
				message string,
				description types.GomegaMatcher,
			) {
				broker := startBrokerWith(options())
				dev := createBrokerDevice(ctx, rackKey, broker.port, properties)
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
				msgpack.EncodedJSON{"username": "operator", "password": "wrong"},
				"Authentication failed",
				Equal("the broker rejected the username or password: not Authorized. "+
					"Check the username and the password."),
			),
			Entry("a client ID that it rejects",
				func() brokerOptions {
					return brokerOptions{refusal: packets.ErrClientIdentifierNotValid}
				},
				msgpack.EncodedJSON{},
				"Client ID rejected",
				SatisfyAll(
					HavePrefix("the broker rejected the client ID: "),
					HaveSuffix(". Set a client ID that the broker accepts."),
				),
			),
			Entry("a broker that is not available",
				func() brokerOptions {
					return brokerOptions{refusal: packets.ErrServerUnavailable}
				},
				msgpack.EncodedJSON{},
				"Broker not available",
				SatisfyAll(
					HavePrefix("the broker is not available: "),
					HaveSuffix(". Try again later."),
				),
			),
			Entry(
				"a plain connection to a TLS broker",
				func() brokerOptions {
					tlsCfg, _ := createCerts()
					return brokerOptions{tls: tlsCfg}
				},
				msgpack.EncodedJSON{},
				"Failed to connect",
				HaveSuffix(
					". Check that the TLS setting matches the port of the broker.",
				),
			),
			Entry("a TLS connection to a plain broker",
				func() brokerOptions { return brokerOptions{} },
				msgpack.EncodedJSON{"secure": true},
				"TLS handshake failed",
				HaveSuffix(". Check that this port of the server uses TLS."),
			),
		)

		It("Should report the end of a browse during the dial as the end of the "+
			"command", func(ctx SpecContext) {
			dev := createBrokerDevice(
				ctx,
				rackKey,
				startSilentServer(),
				msgpack.EncodedJSON{
					"secure": true,
				},
			)
			configured, t := scan(ctx)
			limited, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			defer cancel()
			Expect(configured.Exec(limited, task.Command{
				Type: "browse",
				Key:  "browse",
				Args: msgpack.EncodedJSON{"device": dev.Key, "duration": 50},
			})).To(Succeed())
			expectReply(
				answered(ctx, t, "browse"),
				"Failed to execute command",
				Equal(context.DeadlineExceeded.Error()),
			)
		})

		DescribeTable("Should report broker settings that are not valid",
			func(
				ctx SpecContext,
				properties msgpack.EncodedJSON,
				description types.GomegaMatcher,
			) {
				dev := createBrokerDevice(ctx, rackKey, 0, properties)
				expectReply(
					command(ctx, dev, "browse", msgpack.EncodedJSON{}),
					"Invalid broker settings",
					description,
				)
			},
			Entry("a port of zero",
				msgpack.EncodedJSON{"port": 0},
				Equal("The port must be 1 to 65535. Edit the broker settings."),
			),
			Entry("a CA file that does not exist",
				msgpack.EncodedJSON{
					"port": 8883, "secure": true, "ca_file": "/no/such/ca.crt",
				},
				SatisfyAll(
					HavePrefix("Failed to read the CA file: "),
					HaveSuffix(". Edit the broker settings."),
				),
			),
		)
	})

	Describe("Sample", func() {
		var (
			broker *testBroker
			dev    device.Device
		)

		BeforeEach(func(ctx SpecContext) {
			broker = startBroker(0)
			dev = createBrokerDevice(ctx, rackKey, broker.port, nil)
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
			args["device"] = dev.Key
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
				Args: msgpack.EncodedJSON{"device": dev.Key},
			})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(
				stat.Description,
			).To(Equal("topics: must be non-empty: validation error"))
		})

		It("Should reject a sample that repeats a topic", func(ctx SpecContext) {
			configured, t := scan(ctx)
			stat := answer(ctx, configured, t, task.Command{
				Type: "sample", Key: "sample",
				Args: msgpack.EncodedJSON{
					"device": dev.Key,
					"topics": []any{"plant/temp", "plant/temp"},
				},
			})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(
				stat.Description,
			).To(Equal(`topics: must not repeat "plant/temp": validation error`))
		})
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
