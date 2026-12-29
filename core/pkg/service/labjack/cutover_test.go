// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack_test

import (
	"context"
	"embed"
	"encoding/hex"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	labjackv2 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v2"
	labjackv3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	labjackv4 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v4"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	taskv2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

//go:embed testdata/released/v0.62.1/*.hex
var released embed.FS

// decodeReleased decodes the record that a core/v0.62.1 Core stored in the named file,
// and checks that encoding it again gives the same bytes.
func decodeReleased[T any](name string) T {
	GinkgoHelper()
	raw := MustSucceed(released.ReadFile("testdata/released/v0.62.1/" + name))
	b := MustSucceed(hex.DecodeString(strings.ReplaceAll(string(raw), "\n", "")))
	var v T
	Expect(orc.Codec.Decode(b, &v)).To(Succeed())
	Expect(orc.Codec.Encode(&v)).To(Equal(b))
	return v
}

var _ = Describe("Cutover", func() {
	var (
		node     testutil.Node
		stat     *status.Service
		rackSvc  *rack.Service
		rackKey  rack.Key
		channels *channel.Service
		devices  *legacy.Service
		groups   *group.Service
		scales   *scale.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		env := racktestutil.OpenServicesOn(ctx, node.DB, node.Identity.HostKey)
		groups = env.Group
		stat = env.Status
		rackSvc = env.Rack
		rackKey = rackSvc.EmbeddedKey
		channels = channeltestutil.OpenService(ctx, node, stat, groups)
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: node.DB}))
		devices = MustOpen(legacy.OpenService(ctx, legacy.ServiceConfig{
			DB:     node.DB,
			Status: stat,
		}))
	})

	inTx := func(ctx context.Context, f func(tx gorp.Tx) error) {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, f)).To(Succeed())
	}

	createChannels := func(ctx context.Context, count int) channel.Keys {
		GinkgoHelper()
		chs := make([]channel.Channel, count)
		for i := range chs {
			chs[i] = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).CreateMany(ctx, &chs)
		})
		return channel.KeysFromChannels(chs)
	}

	createLegacy := func(ctx context.Context, d legacy.Device) legacy.Device {
		GinkgoHelper()
		d.Rack = rackKey
		d.Make = "LabJack"
		if d.Location == "" {
			d.Location = "LJM_ctUSB"
		}
		if d.Model == "" {
			d.Model = "LJM_dtT7"
		}
		if d.Name == "" {
			d.Name = "T7-0001"
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[legacy.Key, *legacy.Device](tx).Set(ctx, &d)
		})
		return d
	}

	openLabJack := func(ctx context.Context) *labjack.Service {
		GinkgoHelper()
		return MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:      node.DB,
			Status:  stat,
			Legacy:  devices,
			Channel: channels,
			Scale:   scales,
		}))
	}

	retrieve := func(
		ctx context.Context,
		svc *labjack.Service,
		key legacy.Key,
	) device.Device {
		GinkgoHelper()
		var d device.Device
		Expect(svc.Devices.NewRetrieve().
			Where(device.MatchKeys(legacy.TypedKey(key))).
			Entry(&d).
			Exec(ctx, node.DB)).To(Succeed())
		return d
	}
	// retrievePorts retrieves the device under key from svc and returns its T7 ports.
	retrievePorts := func(
		ctx context.Context,
		svc *labjack.Service,
		key legacy.Key,
	) device.T7Ports {
		GinkgoHelper()
		ports, ok := retrieve(ctx, svc, key).Ports.Variant.(device.T7Ports)
		Expect(ok).To(BeTrue())
		return ports
	}

	It("Should move a T7 with its channels", func(ctx SpecContext) {
		keys := createChannels(ctx, 7)
		createLegacy(ctx, legacy.Device{
			Key: "470010001",
			Properties: msgpack.EncodedJSON{
				"identifier":        "t7",
				"read_index":        keys[0],
				"write_state_index": keys[1],
				"AI": map[string]any{
					"channels": map[string]any{"AIN0": keys[2]},
				},
				"AO": map[string]any{"channels": map[string]any{
					"DAC0": map[string]any{"command": keys[3], "state": keys[4]},
					"DAC1": map[string]any{"command": 0, "state": keys[4]},
				}},
				"DI": map[string]any{"channels": map[string]any{"DIO4": keys[5]}},
				"DO": map[string]any{"channels": map[string]any{
					"DIO5": map[string]any{"command": keys[6]},
				}},
			},
		})
		d := retrieve(ctx, openLabJack(ctx), "470010001")
		Expect(d.Serial).To(Equal(uint32(470010001)))
		Expect(d.Model).To(Equal(device.ModelT7))
		Expect(d.Connection).To(Equal(device.ConnectionUSB))
		Expect(d.Identifier).To(Equal("t7"))
		Expect(d.Ports.Variant).To(Equal(device.T7Ports{
			AnalogInput: map[device.T7AnalogInputPort]channel.Key{"AIN0": keys[2]},
			AnalogOutput: map[device.AnalogOutputPort]channel.CommandStatePair{
				"DAC0": {Command: keys[3], State: &keys[4]},
			},
			DigitalInput: map[device.T7DigitalPort]channel.Key{"DIO4": keys[5]},
			DigitalOutput: map[device.T7DigitalPort]channel.CommandStatePair{
				"DIO5": {Command: keys[6]},
			},
		}))
		Expect(devices.NewRetrieve().Count(ctx, node.DB)).To(BeZero())
	})

	It("Should drop outputs whose command channels no longer exist", func(
		ctx SpecContext,
	) {
		keys := createChannels(ctx, 2)
		createLegacy(ctx, legacy.Device{
			Key: "470010001",
			Properties: msgpack.EncodedJSON{
				"read_index":        999998,
				"write_state_index": 999999,
				"AO": map[string]any{"channels": map[string]any{
					"DAC0": map[string]any{"command": 999997},
					"DAC1": map[string]any{"command": keys[0], "state": 999996},
				}},
				"DO": map[string]any{"channels": map[string]any{
					"DIO5": map[string]any{"command": 999995},
					"DIO6": map[string]any{"command": keys[1]},
				}},
			},
		})
		d := retrieve(ctx, openLabJack(ctx), "470010001")
		ports, ok := d.Ports.Variant.(device.T7Ports)
		Expect(ok).To(BeTrue())
		Expect(ports.AnalogOutput).To(Equal(
			map[device.AnalogOutputPort]channel.CommandStatePair{
				"DAC1": {Command: keys[0]},
			},
		))
		Expect(ports.DigitalOutput).To(Equal(
			map[device.T7DigitalPort]channel.CommandStatePair{
				"DIO6": {Command: keys[1]},
			},
		))
	})

	It("Should move a T8 with a dangling output state", func(ctx SpecContext) {
		keys := createChannels(ctx, 3)
		createLegacy(ctx, legacy.Device{
			Key:   "480010001",
			Model: "LJM_dtT8",
			Properties: msgpack.EncodedJSON{
				"read_index": keys[0],
				"AI": map[string]any{
					"channels": map[string]any{"AIN0": keys[1]},
				},
				"DO": map[string]any{"channels": map[string]any{
					"DIO4": map[string]any{"command": keys[2], "state": 999999},
				}},
			},
		})
		d := retrieve(ctx, openLabJack(ctx), "480010001")
		Expect(d.Model).To(Equal(device.ModelT8))
		ports, ok := d.Ports.Variant.(device.T8Ports)
		Expect(ok).To(BeTrue())
		Expect(ports.AnalogInput).To(Equal(
			map[device.T8AnalogInputPort]channel.Key{"AIN0": keys[1]},
		))
		Expect(ports.DigitalOutput).To(Equal(
			map[device.T8DigitalPort]channel.CommandStatePair{
				"DIO4": {Command: keys[2]},
			},
		))
	})

	It("Should drop an input on a pin that is also an output", func(
		ctx SpecContext,
	) {
		keys := createChannels(ctx, 2)
		createLegacy(ctx, legacy.Device{
			Key: "470010001",
			Properties: msgpack.EncodedJSON{
				"DI": map[string]any{"channels": map[string]any{"DIO4": keys[0]}},
				"DO": map[string]any{"channels": map[string]any{
					"DIO4": map[string]any{"command": keys[1]},
				}},
			},
		})
		ports := retrievePorts(ctx, openLabJack(ctx), "470010001")
		Expect(ports.DigitalInput).To(BeEmpty())
		Expect(ports.DigitalOutput).To(HaveKey(device.T7DigitalPort("DIO4")))
	})

	It("Should keep an input whose output on the same pin no longer exists", func(
		ctx SpecContext,
	) {
		keys := createChannels(ctx, 1)
		createLegacy(ctx, legacy.Device{
			Key: "470010001",
			Properties: msgpack.EncodedJSON{
				"DI": map[string]any{"channels": map[string]any{"DIO4": keys[0]}},
				"DO": map[string]any{"channels": map[string]any{
					"DIO4": map[string]any{"command": 999999},
				}},
			},
		})
		ports := retrievePorts(ctx, openLabJack(ctx), "470010001")
		Expect(ports.DigitalInput).To(HaveKey(device.T7DigitalPort("DIO4")))
		Expect(ports.DigitalOutput).To(BeEmpty())
	})

	It("Should drop a T4 analog input on a pin that is also digital", func(
		ctx SpecContext,
	) {
		keys := createChannels(ctx, 2)
		createLegacy(ctx, legacy.Device{
			Key:   "440010001",
			Model: "LJM_dtT4",
			Properties: msgpack.EncodedJSON{
				"AI": map[string]any{"channels": map[string]any{"AIN4": keys[0]}},
				"DI": map[string]any{"channels": map[string]any{"DIO4": keys[1]}},
			},
		})
		ports, ok := retrieve(ctx, openLabJack(ctx), "440010001").
			Ports.Variant.(device.T4Ports)
		Expect(ok).To(BeTrue())
		Expect(ports.AnalogInput).To(BeEmpty())
		Expect(ports.DigitalInput).To(HaveKey(device.T4DigitalPort("DIO4")))
	})

	It("Should drop a digital port that addresses an attached Mux80", func(
		ctx SpecContext,
	) {
		keys := createChannels(ctx, 2)
		createLegacy(ctx, legacy.Device{
			Key: "470010001",
			Properties: msgpack.EncodedJSON{
				"AI": map[string]any{"channels": map[string]any{"AIN48": keys[0]}},
				"DI": map[string]any{"channels": map[string]any{"DIO20": keys[1]}},
			},
		})
		ports := retrievePorts(ctx, openLabJack(ctx), "470010001")
		Expect(ports.Mux80Attached).To(BeTrue())
		Expect(ports.DigitalInput).To(BeEmpty())
	})

	It("Should attach a Mux80 to a T7 that reads AIN48 and up", func(ctx SpecContext) {
		keys := createChannels(ctx, 1)
		createLegacy(ctx, legacy.Device{
			Key: "470010001",
			Properties: msgpack.EncodedJSON{
				"AI": map[string]any{"channels": map[string]any{"AIN48": keys[0]}},
			},
		})
		ports := retrievePorts(ctx, openLabJack(ctx), "470010001")
		Expect(ports.Mux80Attached).To(BeTrue())
	})

	DescribeTable(
		"Should map the location to a connection",
		func(ctx SpecContext, location string, expected device.Connection) {
			createLegacy(ctx, legacy.Device{Key: "470010001", Location: location})
			Expect(retrieve(ctx, openLabJack(ctx), "470010001").Connection).
				To(Equal(expected))
		},
		Entry("Wi-Fi", "LJM_ctWIFI", device.ConnectionWifi),
		Entry("TCP", "LJM_ctTCP", device.ConnectionEthernet),
		Entry("Ethernet", "LJM_ctETHERNET", device.ConnectionEthernet),
		Entry("network TCP", "LJM_ctNETWORK_TCP", device.ConnectionEthernet),
		Entry("USB", "LJM_ctUSB", device.ConnectionUSB),
		Entry("anything else", "LJM_ctANY", device.ConnectionUSB),
	)

	DescribeTable(
		"Should map the LJM device type to a model",
		func(ctx SpecContext, model string, expected device.Model) {
			createLegacy(ctx, legacy.Device{Key: "470010001", Model: model})
			Expect(retrieve(ctx, openLabJack(ctx), "470010001").Model).
				To(Equal(expected))
		},
		Entry("T4", "LJM_dtT4", device.ModelT4),
		Entry("T7", "LJM_dtT7", device.ModelT7),
		Entry("T8", "LJM_dtT8", device.ModelT8),
	)

	var logs *observer.ObservedLogs

	var ins alamos.Instrumentation

	openObserved := func(ctx context.Context) *labjack.Service {
		GinkgoHelper()
		ins, logs = ObservedInstrumentation(zapcore.WarnLevel)
		return MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:              node.DB,
			Status:          stat,
			Legacy:          devices,
			Channel:         channels,
			Instrumentation: ins,
			Scale:           scales,
		}))
	}

	// putRead stores a config in the shape a 0.62 Core stored, which the cutover reads
	// before the config migrations lift it. A 0.62 Core had already lifted its read
	// configs to v3, so putRead records that migration.
	putRead := func(ctx context.Context, cfg labjackv3.ReadConfig) {
		GinkgoHelper()
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         node.DB,
			Namespace:  types.Name[*labjackv3.ReadConfig](),
			Migrations: []gorp.Migration{labjackv3.ReadMigration},
		})).To(Succeed())
		inTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[uuid.UUID, *labjackv3.ReadConfig]().Entry(&cfg).
				Exec(ctx, tx)
		})
	}

	// putWrite stores a config in the shape a 0.62 Core stored, as putRead does.
	putWrite := func(ctx context.Context, cfg labjackv3.WriteConfig) {
		GinkgoHelper()
		inTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[uuid.UUID, *labjackv3.WriteConfig]().Entry(&cfg).
				Exec(ctx, tx)
		})
	}

	Describe("A port that only the map of the device names a channel for", func() {
		const serial = "470010001"

		var float, bit, gone channel.Keys
		BeforeEach(func(ctx SpecContext) {
			create := func(dt telem.DataType) channel.Keys {
				chs := make([]channel.Channel, 4)
				for i := range chs {
					chs[i] = channel.Channel{
						Name:     channeltestutil.UniqueChannelName(),
						DataType: dt,
						Virtual:  true,
					}
				}
				inTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).CreateMany(ctx, &chs)
				})
				return channel.KeysFromChannels(chs)
			}
			float, bit = create(telem.Float32T), create(telem.Uint8T)
			gone = channel.Keys{999998, 999999}
			pair := func(cmd, state channel.Key) map[string]any {
				return map[string]any{"command": cmd, "state": state}
			}
			createLegacy(ctx, legacy.Device{
				Key: serial,
				Properties: msgpack.EncodedJSON{
					"identifier": "stand",
					"AI": map[string]any{"channels": map[string]any{
						"AIN0": float[0], "AIN1": gone[0], "AIN2": bit[0],
					}},
					"DI": map[string]any{"channels": map[string]any{
						"DIO1": bit[0], "DIO9": bit[1], "DIO10": float[3],
					}},
					"AO": map[string]any{"channels": map[string]any{
						"DAC0": pair(float[1], float[2]),
					}},
					"DO": map[string]any{"channels": map[string]any{
						"DIO3": pair(bit[2], bit[3]),
						"DIO5": pair(gone[0], bit[1]),
						"DIO6": pair(bit[2], gone[1]),
					}},
				},
			})
		})

		in := func(port string, ch channel.Key, disabled bool) labjackv3.ReadChannel {
			b := labjackv3.BaseReadChannel{
				Key: uuid.New().String(), Port: port, Channel: ch, Disabled: disabled,
			}
			if !strings.HasPrefix(port, "AIN") {
				return labjackv3.ReadChannel{
					Variant: labjackv3.DigitalReadChannel{BaseReadChannel: b},
				}
			}
			return labjackv3.ReadChannel{Variant: labjackv3.AnalogReadChannel{
				BaseReadChannel: b,
				Range:           10,
				Scale:           taskv2.Scale{Variant: taskv2.NoneScale{}},
			}}
		}
		out := func(port string, cmd, state channel.Key) labjackv3.WriteChannel {
			b := labjackv3.BaseWriteChannel{
				Key: uuid.New().
					String(),
				Port:         port,
				CmdChannel:   cmd,
				StateChannel: state,
			}
			if strings.HasPrefix(port, "DAC") {
				return labjackv3.WriteChannel{
					Variant: labjackv3.AnalogWriteChannel{BaseWriteChannel: b},
				}
			}
			return labjackv3.WriteChannel{
				Variant: labjackv3.DigitalWriteChannel{BaseWriteChannel: b},
			}
		}
		// read upgrades a read task on the device dev with chs, and returns the channel
		// of each entry.
		read := func(
			ctx SpecContext,
			dev legacy.Key,
			chs ...labjackv3.ReadChannel,
		) []channel.Key {
			GinkgoHelper()
			key := uuid.New()
			putRead(ctx, labjackv3.ReadConfig{Key: key, Device: dev, Channels: chs})
			openObserved(ctx)
			var c labjack.ReadConfig
			Expect(gorp.BindValue(
				gorp.NewRetrieve[uuid.UUID, *labjack.ReadConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *labjack.ReadConfig](key)),
				&c,
			).Exec(ctx, node.DB)).To(Succeed())
			return lo.Map(c.Channels, func(ch labjack.ReadChannel, _ int) channel.Key {
				return ch.Base().Channel
			})
		}
		// write upgrades a write task with chs, and returns the command and the state
		// of
		// each output.
		write := func(
			ctx SpecContext,
			chs ...labjackv3.WriteChannel,
		) [][2]channel.Key {
			GinkgoHelper()
			cfg := labjackv3.WriteConfig{
				Key: uuid.New(), Device: serial, Channels: chs,
			}
			putWrite(ctx, cfg)
			openObserved(ctx)
			var c labjack.WriteConfig
			Expect(gorp.BindValue(
				gorp.NewRetrieve[uuid.UUID, *labjack.WriteConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *labjack.WriteConfig](cfg.Key)),
				&c,
			).Exec(ctx, node.DB)).To(Succeed())
			return lo.Map(c.Channels, func(
				ch labjack.WriteChannel, _ int,
			) [2]channel.Key {
				return [2]channel.Key{ch.Base().CmdChannel, ch.Base().StateChannel}
			})
		}

		It("Should give an input its channel", func(ctx SpecContext) {
			Expect(read(ctx, serial, in("AIN0", 0, false), in("DIO1", 0, false))).
				To(Equal([]channel.Key{float[0], bit[0]}))
		})

		It("Should find a digital line by the name of its terminal", func(
			ctx SpecContext,
		) {
			Expect(read(ctx, serial, in("FIO1", 0, false), in("EIO1", 0, false))).
				To(Equal([]channel.Key{bit[0], bit[1]}))
		})

		It("Should keep the channel that an input holds", func(ctx SpecContext) {
			Expect(read(ctx, serial, in("AIN0", float[3], false))).
				To(Equal([]channel.Key{float[3]}))
		})

		It("Should give no channel that does not exist or does not fit", func(
			ctx SpecContext,
		) {
			Expect(read(
				ctx, serial,
				in("AIN1", 0, false), in("AIN2", 0, false), in("AIN3", 0, false),
			)).To(Equal([]channel.Key{0, 0, 0}))
		})

		It("Should give a digital input a channel of any number type", func(
			ctx SpecContext,
		) {
			Expect(read(ctx, serial, in("DIO10", 0, false))).
				To(Equal([]channel.Key{float[3]}))
		})

		It("Should give an input of a config of 0.60 its channel", func(
			ctx SpecContext,
		) {
			key := uuid.New()
			inTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewCreate[uuid.UUID, *labjackv2.ReadConfig]().
					Entry(&labjackv2.ReadConfig{
						Key:    key,
						Device: serial,
						Channels: []labjackv2.ReadChannel{{
							Variant: labjackv2.AnalogReadChannel{
								BaseReadChannel: labjackv2.BaseReadChannel{
									Key: "a", Port: "AIN0",
								},
								Range:   10,
								NegChan: 199,
								Scale:   taskv2.Scale{Variant: taskv2.NoneScale{}},
							},
						}},
					}).
					Exec(ctx, tx)
			})
			openObserved(ctx)
			var c labjack.ReadConfig
			Expect(gorp.BindValue(
				gorp.NewRetrieve[uuid.UUID, *labjack.ReadConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *labjack.ReadConfig](key)),
				&c,
			).Exec(ctx, node.DB)).To(Succeed())
			Expect(c.Channels).To(HaveLen(1))
			in, ok := c.Channels[0].Variant.(labjack.AnalogReadChannel)
			Expect(ok).To(BeTrue())
			Expect(in.Port).To(Equal("AIN0"))
			Expect(in.NegChan).To(BeNil())
			Expect(in.Channel).To(Equal(float[0]))
		})

		It("Should give a disabled input the channel of an enabled one", func(
			ctx SpecContext,
		) {
			Expect(read(ctx, serial, in("AIN0", 0, true), in("AIN0", 0, false))).
				To(Equal([]channel.Key{float[0], float[0]}))
		})

		It("Should give one channel to one enabled input only", func(ctx SpecContext) {
			Expect(read(ctx, serial, in("AIN0", 0, false), in("AIN0", 0, false))).
				To(Equal([]channel.Key{float[0], 0}))
		})

		It("Should keep two enabled entries on one channel", func(ctx SpecContext) {
			key := uuid.New()
			putRead(ctx, labjackv3.ReadConfig{
				Key: key, Device: serial, Channels: []labjackv3.ReadChannel{
					in("AIN0", float[3], false), in("AIN3", float[3], false),
				},
			})
			openObserved(ctx)
			var c labjack.ReadConfig
			Expect(gorp.BindValue(
				gorp.NewRetrieve[uuid.UUID, *labjack.ReadConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *labjack.ReadConfig](key)),
				&c,
			).Exec(ctx, node.DB)).To(Succeed())
			Expect(c.Channels).To(HaveLen(2))
			for _, ch := range c.Channels {
				Expect(ch.Base().Channel).To(Equal(float[3]))
				Expect(ch.Base().Disabled).To(BeFalse())
			}
		})

		It("Should give nothing to a task on another device", func(ctx SpecContext) {
			Expect(read(ctx, "470010002", in("AIN0", 0, false))).
				To(Equal([]channel.Key{0}))
		})

		It("Should give an output its command and its state", func(ctx SpecContext) {
			Expect(write(ctx, out("DAC0", 0, 0), out("FIO3", 0, 0))).
				To(Equal([][2]channel.Key{{float[1], float[2]}, {bit[2], bit[3]}}))
		})

		It("Should give no state without the command", func(ctx SpecContext) {
			Expect(write(ctx, out("DIO5", 0, 0), out("DAC0", float[3], 0))).
				To(Equal([][2]channel.Key{{0, 0}, {float[3], 0}}))
		})

		It("Should not give a channel that an output took along to another port", func(
			ctx SpecContext,
		) {
			Expect(write(ctx, out("DAC1", float[1], float[2]), out("DAC0", 0, 0))).
				To(Equal([][2]channel.Key{{float[1], float[2]}, {0, 0}}))
		})

		It("Should not give a channel that an input took along to another port", func(
			ctx SpecContext,
		) {
			Expect(
				read(ctx, serial, in("AIN3", float[0], false), in("AIN0", 0, false)),
			).
				To(Equal([]channel.Key{float[0], 0}))
		})

		It("Should leave out a state that does not exist", func(ctx SpecContext) {
			Expect(write(ctx, out("DIO6", 0, 0))).
				To(Equal([][2]channel.Key{{bit[2], 0}}))
		})

		It("Should switch off an output whose command a later one has, then fill", func(
			ctx SpecContext,
		) {
			cfg := labjackv3.WriteConfig{
				Key:    uuid.New(),
				Device: serial,
				Channels: []labjackv3.WriteChannel{
					out("DAC1", float[1], float[2]), out("DAC0", float[1], 0),
					out("FIO3", 0, 0), out("FIO5", 0, 0),
				},
			}
			putWrite(ctx, cfg)
			openObserved(ctx)
			var c labjack.WriteConfig
			Expect(gorp.BindValue(
				gorp.NewRetrieve[uuid.UUID, *labjack.WriteConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *labjack.WriteConfig](cfg.Key)),
				&c,
			).Exec(ctx, node.DB)).To(Succeed())
			Expect(lo.Map(c.Channels, func(ch labjack.WriteChannel, _ int) bool {
				return ch.Base().Disabled
			})).To(Equal([]bool{true, false, false, false}))
			Expect(c.Channels[0].Base().CmdChannel).To(Equal(float[1]))
			Expect(c.Channels[2].Base().CmdChannel).To(Equal(bit[2]))
		})

		It("Should fill the tasks of a device that the cutover drops", func(
			ctx SpecContext,
		) {
			createLegacy(ctx, legacy.Device{
				Key:   "not_a_serial",
				Name:  "T7-0002",
				Model: "LJM_dtT7",
				Properties: msgpack.EncodedJSON{"AI": map[string]any{
					"channels": map[string]any{"AIN0": float[3]},
				}},
			})
			Expect(read(ctx, "not_a_serial", in("AIN0", 0, false))).
				To(Equal([]channel.Key{float[3]}))
		})
	})

	Describe("A stored read config", func() {
		const serial = "470010001"

		analog := func(rng float64) labjackv3.ReadChannel {
			return labjackv3.ReadChannel{Variant: labjackv3.AnalogReadChannel{
				BaseReadChannel: labjackv3.BaseReadChannel{Key: "ai", Port: "AIN0"},
				Range:           rng,
				Scale:           taskv2.Scale{Variant: taskv2.NoneScale{}},
			}}
		}

		// open stores a read config with chs on the device under serial, opens the
		// service, and returns the config that it then holds.
		open := func(
			ctx context.Context,
			chs ...labjackv3.ReadChannel,
		) labjack.ReadConfig {
			GinkgoHelper()
			key := uuid.New()
			putRead(ctx, labjackv3.ReadConfig{Key: key, Device: serial, Channels: chs})
			openObserved(ctx)
			var got labjack.ReadConfig
			Expect(gorp.BindValue(
				gorp.NewRetrieve[uuid.UUID, *labjack.ReadConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *labjack.ReadConfig](key)),
				&got,
			).Exec(ctx, node.DB)).To(Succeed())
			return got
		}

		It("Should fit the model of the device that the cutover moves", func(
			ctx SpecContext,
		) {
			createLegacy(ctx, legacy.Device{Key: serial, Model: "LJM_dtT8"})
			got := open(ctx, analog(10))
			Expect(got.Device).To(HaveValue(Equal(legacy.TypedKey(serial))))
			Expect(got.Channels).To(ConsistOf(
				HaveField("Variant", HaveField("Range", BeNumerically("==", 11))),
			))
		})

		It("Should fit a T7 when the device is missing", func(ctx SpecContext) {
			got := open(ctx, analog(0.5))
			Expect(got.Device).To(BeNil())
			Expect(got.Channels).To(ConsistOf(
				HaveField("Variant", HaveField("Range", BeNumerically("==", 1))),
			))
		})

		It("Should drop a thermocouple channel on a T4 with a warning", func(
			ctx SpecContext,
		) {
			createLegacy(ctx, legacy.Device{Key: serial, Model: "LJM_dtT4"})
			got := open(ctx, labjackv3.ReadChannel{
				Variant: labjackv3.ThermocoupleReadChannel{
					BaseReadChannel: labjackv3.BaseReadChannel{Key: "tc", Port: "AIN4"},
					Scale:           taskv2.Scale{Variant: taskv2.NoneScale{}},
				},
			}, analog(10))
			Expect(got.Channels).To(ConsistOf(
				HaveField("Variant", HaveField("Key", "ai")),
			))
			Expect(logs.FilterMessageSnippet("fit the model of its device").
				FilterField(zap.Stringer("config", got.Key)).
				FilterField(zap.String("channel", "tc")).
				Len()).To(Equal(1))
		})
	})

	Describe("The scales of a stored read config", func() {
		analog := func(
			key string,
			ch channel.Key,
			old taskv2.ScaleVariant,
		) labjackv3.ReadChannel {
			return labjackv3.ReadChannel{Variant: labjackv3.AnalogReadChannel{
				BaseReadChannel: labjackv3.BaseReadChannel{
					Key: key, Port: "AIN0", Channel: ch,
				},
				Range: 10,
				Scale: taskv2.Scale{Variant: old},
			}}
		}
		// held reports whether the database holds a value at key.
		held := func(key []byte) bool {
			GinkgoHelper()
			_, closer, err := node.DB.Get(key)
			if errors.Is(err, query.ErrNotFound) {
				return false
			}
			Expect(err).ToNot(HaveOccurred())
			Expect(closer.Close()).To(Succeed())
			return true
		}
		// move stores a read config with chs, opens the service, moves the scales of
		// the config as the Core does once the tasks open, and returns the channels of
		// the config by key.
		move := func(
			ctx context.Context,
			chs ...labjackv3.ReadChannel,
		) map[string]labjack.ReadChannel {
			GinkgoHelper()
			cfg := labjackv3.ReadConfig{Key: uuid.New(), Channels: chs}
			putRead(ctx, cfg)
			svc := openObserved(ctx)
			staged := []byte(labjackv4.StagedScalesKVPrefix + cfg.Key.String())
			Expect(held(staged)).To(BeTrue())
			inTx(ctx, func(tx gorp.Tx) error {
				return svc.ScaleMigration(func(
					_ context.Context, _ gorp.Tx, keys []uuid.UUID,
				) (map[uuid.UUID]string, error) {
					Expect(keys).To(Equal([]uuid.UUID{cfg.Key}))
					return map[uuid.UUID]string{cfg.Key: "Stand"}, nil
				}).Run(ctx, tx, ins)
			})
			Expect(held(staged)).To(BeFalse())
			var got labjack.ReadConfig
			Expect(gorp.BindValue(
				gorp.NewRetrieve[uuid.UUID, *labjack.ReadConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *labjack.ReadConfig](cfg.Key)),
				&got,
			).Exec(ctx, node.DB)).To(Succeed())
			Expect(got.Inline).To(BeNil())
			return lo.KeyBy(got.Channels, func(ch labjack.ReadChannel) string {
				return ch.Base().Key
			})
		}
		stored := func(ctx context.Context) []scale.Scale {
			GinkgoHelper()
			var found []scale.Scale
			Expect(scales.NewRetrieve().Entries(&found).Exec(ctx, node.DB)).
				To(Succeed())
			return found
		}

		DescribeTable("Should become a record named after the channel",
			func(
				ctx SpecContext,
				old taskv2.ScaleVariant,
				expected curve.CurveVariant,
			) {
				chs := createChannels(ctx, 1)
				var named channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(chs[0])).
					Entry(&named).
					Exec(ctx, node.DB)).To(Succeed())
				got := move(ctx, analog("ai", chs[0], old))
				found := stored(ctx)
				Expect(found).To(HaveLen(1))
				Expect(found[0]).To(Equal(scale.Scale{
					Key:     found[0].Key,
					Name:    named.Name,
					RawUnit: "V",
					Curve:   curve.Curve{Variant: expected},
				}))
				Expect(got["ai"].Variant).To(SatisfyAll(
					HaveField("Scale", HaveValue(Equal(found[0].Key))),
					HaveField("Disabled", BeFalse()),
				))
			},
			Entry("a line",
				taskv2.LinearScale{Slope: 2.25, Offset: -1},
				curve.LinearCurve{Slope: 2.25, Offset: -1},
			),
			Entry("a map",
				taskv2.MapScale{PreScaledMin: 0.5, PreScaledMax: 4.5, ScaledMax: 500},
				curve.MapCurve{
					Raw:    spatial.ClosedBounds{Lower: 0.5, Upper: 4.5},
					Scaled: spatial.Endpoints{Lower: 0, Upper: 500},
				},
			),
			Entry("a table out of order",
				taskv2.TableScale{
					PreScaledVals: []float64{1, 0}, ScaledVals: []float64{10, 0},
				},
				curve.TableCurve{Breakpoints: []curve.Breakpoint{
					{Raw: 0, Scaled: 0}, {Raw: 1, Scaled: 10},
				}},
			),
			Entry("a polynomial",
				taskv2.PolynomialScale{Coeffs: []float64{1, 2}},
				curve.PolynomialCurve{Coeffs: []curve.Coefficient{1, 2}},
			),
		)

		It("Should keep the units of a thermocouple", func(ctx SpecContext) {
			got := move(ctx, labjackv3.ReadChannel{
				Variant: labjackv3.ThermocoupleReadChannel{
					BaseReadChannel: labjackv3.BaseReadChannel{Key: "tc", Port: "AIN4"},
					Units:           labjackv3.TemperatureUnitsFahrenheit,
					Scale: taskv2.Scale{
						Variant: taskv2.LinearScale{Slope: 1, Offset: 0.5},
					},
				},
			})
			Expect(got["tc"].Variant).To(HaveField("Scale", Not(BeNil())))
			Expect(stored(ctx)).To(HaveExactElements(SatisfyAll(
				HaveField("Name", "Stand"),
				HaveField("RawUnit", "°F"),
			)))
		})

		It("Should disable a channel whose scale was not finished, and keep the rest",
			func(ctx SpecContext) {
				got := move(
					ctx,
					analog("open", 0, taskv2.TableScale{}),
					analog("plain", 0, taskv2.NoneScale{}),
					analog("done", 0, taskv2.LinearScale{Slope: 2}),
				)
				disabled := set.New[string]()
				for key, ch := range got {
					if ch.Base().Disabled {
						disabled.Add(key)
					}
				}
				Expect(disabled).To(Equal(set.New("open")))
				Expect(got["open"].Variant).To(HaveField("Scale", BeNil()))
				Expect(got["plain"].Variant).To(HaveField("Scale", BeNil()))
				Expect(stored(ctx)).To(HaveLen(1))
				Expect(logs.FilterMessageSnippet("its scale was not finished").
					FilterField(zap.String("task", "Stand")).
					FilterField(zap.String("key", "open")).
					Len()).To(Equal(1))
			},
		)

		It("Should keep a scale that a config uses from a delete", func(
			ctx SpecContext,
		) {
			move(ctx, analog("ai", 0, taskv2.LinearScale{Slope: 2}))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return scales.NewWriter(tx).Delete(ctx, stored(ctx)[0].Key)
			})).To(MatchError(ContainSubstring("references it through")))
			Expect(stored(ctx)).To(HaveLen(1))
		})

		It("Should stage nothing for a config that a 0.62.1 Core stored with no scale",
			func(ctx SpecContext) {
				read := decodeReleased[labjackv3.ReadConfig]("read_config.hex")
				putRead(ctx, read)
				openObserved(ctx)
				Expect(held(
					[]byte(labjackv4.StagedScalesKVPrefix + read.Key.String()),
				)).To(BeFalse())
			},
		)
	})

	Describe("A channel on several ports", func() {
		dropped := func(port string) int {
			return logs.FilterMessageSnippet("repeats the channel of another port").
				FilterField(zap.String("port", port)).
				Len()
		}

		// createSharedState creates three channels and a legacy device whose outputs
		// DIO0 and DIO1 command the second and third, and share the first as their
		// state.
		createSharedState := func(ctx context.Context) channel.Keys {
			GinkgoHelper()
			keys := createChannels(ctx, 3)
			createLegacy(ctx, legacy.Device{
				Key: "470010001",
				Properties: msgpack.EncodedJSON{"DO": map[string]any{
					"channels": map[string]any{
						"DIO0": map[string]any{"command": keys[1], "state": keys[0]},
						"DIO1": map[string]any{"command": keys[2], "state": keys[0]},
					},
				}},
			})
			return keys
		}

		It("Should keep the first port in numeric order and log the other", func(
			ctx SpecContext,
		) {
			keys := createChannels(ctx, 1)
			createLegacy(ctx, legacy.Device{
				Key: "470010001",
				Properties: msgpack.EncodedJSON{"AI": map[string]any{
					"channels": map[string]any{"AIN10": keys[0], "AIN2": keys[0]},
				}},
			})
			ports := retrievePorts(ctx, openObserved(ctx), "470010001")
			Expect(ports.AnalogInput).To(Equal(
				map[device.T7AnalogInputPort]channel.Key{"AIN2": keys[0]},
			))
			Expect(dropped("AIN10")).To(Equal(1))
		})

		It("Should keep the port that a task reads the channel from", func(
			ctx SpecContext,
		) {
			keys := createChannels(ctx, 1)
			createLegacy(ctx, legacy.Device{
				Key: "470010001",
				Properties: msgpack.EncodedJSON{"AI": map[string]any{
					"channels": map[string]any{"AIN0": keys[0], "AIN1": keys[0]},
				}},
			})
			task := taskv2.Task{
				Key:  uuid.New(),
				Name: "Read",
				Type: "labjack_read",
				Config: msgpack.EncodedJSON{
					"device":      "470010001",
					"sample_rate": 10,
					"stream_rate": 5,
					"channels": []any{map[string]any{
						"key":     "a",
						"type":    "AI",
						"port":    "AIN1",
						"channel": keys[0],
						"enabled": true,
						"range":   10,
					}},
				},
			}
			inTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewCreate[taskv2.Key, *taskv2.Task]().Entry(&task).
					Exec(ctx, tx)
			})
			ports := retrievePorts(ctx, openObserved(ctx), "470010001")
			Expect(ports.AnalogInput).To(Equal(
				map[device.T7AnalogInputPort]channel.Key{"AIN1": keys[0]},
			))
			Expect(dropped("AIN0")).To(Equal(1))
		})

		createTask := func(ctx context.Context, task taskv2.Task) {
			GinkgoHelper()
			inTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewCreate[taskv2.Key, *taskv2.Task]().Entry(&task).
					Exec(ctx, tx)
			})
		}

		readOn := func(port string, ch channel.Key) map[string]any {
			return map[string]any{
				"key":     "a",
				"type":    "AI",
				"port":    port,
				"channel": ch,
				"enabled": true,
				"range":   10,
			}
		}

		storeRead := func(
			ctx context.Context,
			key uuid.UUID,
			ch channel.Key,
			port string,
		) {
			GinkgoHelper()
			cfg := labjackv3.ReadConfig{
				Key:    key,
				Device: "470010001",
				Channels: []labjackv3.ReadChannel{{
					Variant: labjackv3.AnalogReadChannel{
						BaseReadChannel: labjackv3.BaseReadChannel{
							Key:     "a",
							Channel: ch,
							Port:    port,
						},
						Range: 10,
						Scale: taskv2.Scale{Variant: taskv2.NoneScale{}},
					},
				}},
			}
			putRead(ctx, cfg)
		}

		storeWrite := func(
			ctx context.Context,
			cmd channel.Key,
			state channel.Key,
			port string,
		) {
			GinkgoHelper()
			cfg := labjackv3.WriteConfig{
				Key:    uuid.New(),
				Device: "470010001",
				Channels: []labjackv3.WriteChannel{{
					Variant: labjackv3.DigitalWriteChannel{
						BaseWriteChannel: labjackv3.BaseWriteChannel{
							Key:          "a",
							CmdChannel:   cmd,
							StateChannel: state,
							Port:         port,
						},
					},
				}},
			}
			putWrite(ctx, cfg)
		}

		It(
			"Should keep the output whose state a write task pairs with the channel",
			func(
				ctx SpecContext,
			) {
				keys := createSharedState(ctx)
				createTask(ctx, taskv2.Task{
					Key:  uuid.New(),
					Name: "Write",
					Type: "labjack_write",
					Config: msgpack.EncodedJSON{
						"device":     "470010001",
						"state_rate": 10,
						"channels": []any{map[string]any{
							"key":       "a",
							"type":      "DO",
							"port":      "DIO1",
							"cmd_key":   keys[2],
							"state_key": keys[0],
							"enabled":   true,
						}},
					},
				})
				ports := retrievePorts(ctx, openObserved(ctx), "470010001")
				Expect(ports.DigitalOutput).To(Equal(
					map[device.T7DigitalPort]channel.CommandStatePair{
						"DIO0": {Command: keys[1]},
						"DIO1": {Command: keys[2], State: &keys[0]},
					},
				))
				Expect(dropped("DIO0")).To(Equal(1))
			},
		)

		It("Should keep the port of a read config that is already in its table", func(
			ctx SpecContext,
		) {
			keys := createChannels(ctx, 1)
			createLegacy(ctx, legacy.Device{
				Key: "470010001",
				Properties: msgpack.EncodedJSON{"AI": map[string]any{
					"channels": map[string]any{"AIN0": keys[0], "AIN1": keys[0]},
				}},
			})
			storeRead(ctx, uuid.New(), keys[0], "AIN1")
			ports := retrievePorts(ctx, openObserved(ctx), "470010001")
			Expect(ports.AnalogInput).To(Equal(
				map[device.T7AnalogInputPort]channel.Key{"AIN1": keys[0]},
			))
			Expect(dropped("AIN0")).To(Equal(1))
		})

		It(
			"Should keep the output of a write config that is already in its table",
			func(
				ctx SpecContext,
			) {
				keys := createSharedState(ctx)
				storeWrite(ctx, keys[2], keys[0], "DIO1")
				ports := retrievePorts(ctx, openObserved(ctx), "470010001")
				Expect(ports.DigitalOutput).To(Equal(
					map[device.T7DigitalPort]channel.CommandStatePair{
						"DIO0": {Command: keys[1]},
						"DIO1": {Command: keys[2], State: &keys[0]},
					},
				))
				Expect(dropped("DIO0")).To(Equal(1))
			},
		)

		It("Should keep the ports of the configs that a 0.62.1 Core stored", func(
			ctx SpecContext,
		) {
			read := decodeReleased[labjackv3.ReadConfig]("read_config.hex")
			write := decodeReleased[labjackv3.WriteConfig]("write_config.hex")
			in, ok := read.Channels[0].Variant.(labjackv3.AnalogReadChannel)
			Expect(ok).To(BeTrue())
			out, ok := write.Channels[0].Variant.(labjackv3.DigitalWriteChannel)
			Expect(ok).To(BeTrue())
			inTx(ctx, func(tx gorp.Tx) error {
				w := gorp.WrapWriter[channel.Key, *channel.Channel](tx)
				for _, key := range []channel.Key{
					in.Channel, out.CmdChannel, out.StateChannel,
				} {
					if err := w.Set(ctx, &channel.Channel{
						RawKey:   key,
						Name:     channeltestutil.UniqueChannelName(),
						DataType: telem.Float64T,
						Virtual:  true,
					}); err != nil {
						return err
					}
				}
				return nil
			})
			other := createChannels(ctx, 1)[0]
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(in.Channel, out.CmdChannel, out.StateChannel)).
				Count(ctx, node.DB)).To(Equal(3))
			createLegacy(ctx, legacy.Device{
				Key: read.Device,
				Properties: msgpack.EncodedJSON{
					"AI": map[string]any{"channels": map[string]any{
						"AIN0": in.Channel,
						"AIN1": in.Channel,
					}},
					"DO": map[string]any{"channels": map[string]any{
						"DIO0": map[string]any{
							"command": other,
							"state":   out.StateChannel,
						},
						"DIO1": map[string]any{
							"command": out.CmdChannel,
							"state":   out.StateChannel,
						},
					}},
				},
			})
			putRead(ctx, read)
			putWrite(ctx, write)
			ports := retrievePorts(ctx, openObserved(ctx), read.Device)
			Expect(ports.AnalogInput).To(Equal(
				map[device.T7AnalogInputPort]channel.Key{"AIN1": in.Channel},
			))
			Expect(ports.DigitalOutput).To(Equal(
				map[device.T7DigitalPort]channel.CommandStatePair{
					"DIO0": {Command: other},
					"DIO1": {Command: out.CmdChannel, State: &out.StateChannel},
				},
			))
			Expect(dropped("AIN0")).To(Equal(1))
			Expect(dropped("DIO0")).To(Equal(1))
		})

		It("Should not keep the port that only a snapshot reads", func(
			ctx SpecContext,
		) {
			keys := createChannels(ctx, 1)
			createLegacy(ctx, legacy.Device{
				Key: "470010001",
				Properties: msgpack.EncodedJSON{"AI": map[string]any{
					"channels": map[string]any{"AIN0": keys[0], "AIN1": keys[0]},
				}},
			})
			snapshot := uuid.New()
			createTask(ctx, taskv2.Task{
				Key:      snapshot,
				Name:     "Read snapshot",
				Type:     "labjack_read",
				Snapshot: true,
				Config: msgpack.EncodedJSON{
					"device":      "470010001",
					"sample_rate": 10,
					"stream_rate": 5,
					"channels":    []any{readOn("AIN1", keys[0])},
				},
			})
			storeRead(ctx, snapshot, keys[0], "AIN1")
			ports := retrievePorts(ctx, openObserved(ctx), "470010001")
			Expect(ports.AnalogInput).To(Equal(
				map[device.T7AnalogInputPort]channel.Key{"AIN0": keys[0]},
			))
			Expect(dropped("AIN1")).To(Equal(1))
		})

		It("Should keep the command of an output whose state repeats a read", func(
			ctx SpecContext,
		) {
			keys := createChannels(ctx, 2)
			createLegacy(ctx, legacy.Device{
				Key: "470010001",
				Properties: msgpack.EncodedJSON{
					"AI": map[string]any{"channels": map[string]any{"AIN0": keys[0]}},
					"AO": map[string]any{"channels": map[string]any{
						"DAC0": map[string]any{"command": keys[1], "state": keys[0]},
					}},
				},
			})
			ports := retrievePorts(ctx, openObserved(ctx), "470010001")
			Expect(ports.AnalogInput).To(Equal(
				map[device.T7AnalogInputPort]channel.Key{"AIN0": keys[0]},
			))
			Expect(ports.AnalogOutput).To(Equal(
				map[device.AnalogOutputPort]channel.CommandStatePair{
					"DAC0": {Command: keys[1]},
				},
			))
			Expect(dropped("DAC0")).To(Equal(1))
		})
	})

	It("Should keep the group of a device", func(ctx SpecContext) {
		d := createLegacy(ctx, legacy.Device{Key: "470010001"})
		g := group.Group{Name: "Pumps", Parent: new(rackKey.ResourceID())}
		inTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Create(ctx, &g)
		})
		inTx(ctx, func(tx gorp.Tx) error {
			d.Group = &g.Key
			return gorp.WrapWriter[legacy.Key, *legacy.Device](tx).Set(ctx, &d)
		})
		Expect(retrieve(ctx, openLabJack(ctx), d.Key).Group).To(Equal(&g.Key))
	})

	It("Should replace a typed device that already holds the serial", func(
		ctx SpecContext,
	) {
		pre := MustSucceed(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:     node.DB,
			Status: stat,
			Scale:  scales,
		}))
		existing := device.Device{
			Rack:       rackKey,
			Name:       "T7-0001",
			Serial:     470010001,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
			Ports:      device.Ports{Variant: device.T7Ports{}},
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return pre.Devices.NewWriter(tx).Create(ctx, &existing)
		})
		Expect(pre.Close()).To(Succeed())
		createLegacy(ctx, legacy.Device{Key: "470010001", Name: "Bench T7"})
		svc := openLabJack(ctx)
		d := retrieve(ctx, svc, "470010001")
		Expect(d.Key).To(Equal(legacy.TypedKey("470010001")))
		Expect(d.Name).To(Equal("Bench T7"))
		Expect(svc.Devices.NewRetrieve().Count(ctx, node.DB)).To(Equal(1))
	})

	It("Should keep a typed device when its legacy row is dropped", func(
		ctx SpecContext,
	) {
		pre := MustSucceed(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:     node.DB,
			Status: stat,
			Scale:  scales,
		}))
		existing := device.Device{
			Rack:       rackKey,
			Name:       "T4-0001",
			Serial:     440010001,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT4,
			Ports:      device.Ports{Variant: device.T4Ports{}},
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return pre.Devices.NewWriter(tx).Create(ctx, &existing)
		})
		Expect(pre.Close()).To(Succeed())
		createLegacy(ctx, legacy.Device{
			Key:        "440010001",
			Model:      "LJM_dtT4",
			Properties: msgpack.EncodedJSON{"identifier": []any{1}},
		})
		svc := openLabJack(ctx)
		Expect(svc.Devices.NewRetrieve().
			Where(device.MatchKeys(existing.Key)).
			Exists(ctx, node.DB)).To(BeTrue())
	})

	It("Should carry the status of a device", func(ctx SpecContext) {
		d := createLegacy(ctx, legacy.Device{Key: "470010001"})
		s := legacydevicev2.Status{
			Owner:   new(d.ResourceID()),
			Name:    d.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Device present",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return stat.NewMigrationWriter(tx).Set(ctx, new(s.ToAny()))
		})
		typed := retrieve(ctx, openLabJack(ctx), d.Key)
		var got device.Status
		Expect(stat.NewRetrieve[device.StatusDetails]().
			Where(status.MatchOwners[device.StatusDetails](typed.ResourceID())).
			Entry(&got).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(got.Time).To(Equal(telem.TimeStamp(42)))
		Expect(got.Message).To(Equal("Device present"))
	})

	It("Should clear an identifier that a 0.62 Core refuses", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:        "470010001",
			Properties: msgpack.EncodedJSON{"identifier": "1-bad"},
		})
		Expect(retrieve(ctx, openLabJack(ctx), "470010001").Identifier).To(BeEmpty())
	})

	It("Should drop channels that no longer exist", func(ctx SpecContext) {
		keys := createChannels(ctx, 1)
		createLegacy(ctx, legacy.Device{
			Key: "470010001",
			Properties: msgpack.EncodedJSON{
				"AI": map[string]any{"channels": map[string]any{
					"AIN0": keys[0],
					"AIN1": 999999,
				}},
			},
		})
		ports := retrievePorts(ctx, openLabJack(ctx), "470010001")
		Expect(ports.AnalogInput).To(Equal(
			map[device.T7AnalogInputPort]channel.Key{"AIN0": keys[0]},
		))
	})

	It("Should leave devices of other makes in place", func(ctx SpecContext) {
		ni := legacy.Device{
			Key:      "01BB4F2A",
			Rack:     rackKey,
			Location: "Dev1",
			Name:     "NI 9205",
			Make:     "NI",
			Model:    "NI 9205",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[legacy.Key, *legacy.Device](tx).Set(ctx, &ni)
		})
		openLabJack(ctx)
		Expect(devices.NewRetrieve().
			Where(gorp.MatchKeys[legacy.Key, *legacy.Device](ni.Key)).
			Exists(ctx, node.DB)).To(BeTrue())
	})

	DescribeTable(
		"Should drop a device that cannot move",
		func(ctx SpecContext, d legacy.Device) {
			createLegacy(ctx, d)
			svc := openLabJack(ctx)
			Expect(svc.Devices.NewRetrieve().Count(ctx, node.DB)).To(BeZero())
			Expect(devices.NewRetrieve().Count(ctx, node.DB)).To(BeZero())
		},
		Entry("a key that is not a serial number", legacy.Device{Key: "abc"}),
		Entry("a key above uint32", legacy.Device{Key: "4294967296"}),
		Entry("an unknown model", legacy.Device{Key: "470010001", Model: "LJM_dtT9"}),
		Entry("properties that do not decode", legacy.Device{
			Key:        "470010001",
			Properties: msgpack.EncodedJSON{"identifier": []any{1}},
		}),
	)

	// The 0.62.1 Console stored the port of a task before the Driver checked it.
	DescribeTable("Should leave out and report a port that the model does not have",
		func(ctx SpecContext, model, kind, port string) {
			keys := createChannels(ctx, 2)
			ports := map[string]map[string]any{"AI": {}, "DI": {}, "DO": {}}
			ports["AI"]["AIN0"] = keys[0]
			ports[kind][port] = keys[1]
			if kind == "DO" {
				ports[kind][port] = map[string]any{"command": keys[1]}
			}
			d := legacy.Device{
				Key:        "440010001",
				Name:       uuid.New().String(),
				Model:      model,
				Properties: msgpack.EncodedJSON{},
			}
			for k, v := range ports {
				d.Properties[k] = map[string]any{"channels": v}
			}
			createLegacy(ctx, d)
			var moved []device.Device
			Expect(openLabJack(ctx).Devices.NewRetrieve().
				Entries(&moved).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(moved).To(HaveLen(1))
			Expect(device.PortChannels(moved[0].Ports.Variant)).
				To(HaveExactElements(HaveField("Port", "AIN0")))
			var all []status.Status[any]
			Expect(
				stat.NewRetrieve[any]().Entries(&all).Exec(ctx, node.DB),
			).To(Succeed())
			Expect(all).To(ContainElement(And(
				HaveField("Name", d.Name),
				HaveField("Message", "Removed ports in the update"),
				HaveField("Description", ContainSubstring("`"+port+"`")),
			)))
		},
		Entry("DIO0 on a T4", "LJM_dtT4", "DI", "DIO0"),
		Entry("AIN20 on a T4", "LJM_dtT4", "AI", "AIN20"),
		Entry("DIO21 on a T8", "LJM_dtT8", "DO", "DIO21"),
	)

	DescribeTable("Should refuse to delete a moved device that a task config uses",
		func(ctx SpecContext, store func(*labjack.Service) config.Store) {
			createLegacy(ctx, legacy.Device{Key: "470010001"})
			svc := openLabJack(ctx)
			tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
				DB:     node.DB,
				Status: stat,
				Rack:   rackSvc,
				Device: devices,
				Stores: svc.Stores(),
			}))
			key := legacy.TypedKey("470010001")
			MustSucceed(tasks.Create(ctx, store(svc), msgpack.EncodedJSON{
				"device": key.String(),
			}))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Devices.NewWriter(tx).Delete(ctx, key)
			})).To(MatchError(validate.ErrValidation))
			Expect(svc.Devices.NewRetrieve().
				Where(device.MatchKeys(key)).
				Exists(ctx, node.DB)).To(BeTrue())
		},
		Entry("read", func(s *labjack.Service) config.Store { return s.Read }),
		Entry("write", func(s *labjack.Service) config.Store { return s.Write }),
	)
})
