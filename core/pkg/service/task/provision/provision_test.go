// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package provision_test

import (
	"context"
	"maps"
	"math/rand/v2"
	"reflect"
	"strconv"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	nidevice "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/provision"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type entry = map[string]any

func analog(key, port string, more ...entry) entry {
	return merge(entry{"key": key, "type": "analog", "port": port}, more...)
}

func digital(key, port string, more ...entry) entry {
	return merge(entry{"key": key, "type": "digital", "port": port}, more...)
}

func merge(e entry, more ...entry) entry {
	for _, m := range more {
		maps.Copy(e, m)
	}
	return e
}

func createDevice(ctx SpecContext, identifier string) device.Key {
	GinkgoHelper()
	d := device.Device{
		Rack:       racks.EmbeddedKey,
		Name:       "T7 " + uuid.New().String(),
		Serial:     rand.Uint32(),
		Connection: device.ConnectionUSB,
		Model:      device.ModelT7,
		Identifier: identifier,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return labjackSvc.Devices.NewWriter(tx).Create(ctx, &d)
	})).To(Succeed())
	return d.Key
}

func createServer(ctx SpecContext, name string) server.Key {
	GinkgoHelper()
	s := server.Server{
		Rack: racks.EmbeddedKey,
		Name: name,
		Connection: server.Connection{Variant: server.TCPConnection{
			Timeout: telem.Second,
			Address: net.Address{Host: "localhost"},
			UnitID:  1,
		}},
	}
	s.RequestPolicy.SetDefaults()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return modbusSvc.Servers.NewWriter(tx).Create(ctx, &s)
	})).To(Succeed())
	return s.Key
}

// newIdentifier returns a prefix of channel names that no other spec uses.
func newIdentifier() string { return "d" + uuid.New().String()[:8] }

func createProject(ctx SpecContext) *project.Key {
	GinkgoHelper()
	p := project.Project{Name: uuid.New().String()}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return projects.NewWriter(tx).Create(ctx, &p)
	})).To(Succeed())
	return &p.Key
}

func createFolder(ctx SpecContext, p *project.Key) *group.Key {
	GinkgoHelper()
	g := group.Group{Name: uuid.New().String(), Scope: resource.TypeChannel}
	if p != nil {
		id := project.ResourceID(*p)
		g.Parent = &id
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return groups.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return &g.Key
}

func retrieveFolder(ctx SpecContext, key *group.Key) (g group.Group) {
	GinkgoHelper()
	Expect(key).ToNot(BeNil())
	Expect(groups.NewRetrieve().
		Where(group.MatchKeys(*key)).
		Entry(&g).
		Exec(ctx, db)).To(Succeed())
	return g
}

func createChannel(ctx SpecContext, ch channel.Channel) channel.Channel {
	GinkgoHelper()
	if ch.Handle == "" {
		ch.Handle = "c" + uuid.New().String()[:8]
	}
	if ch.DataType == "" {
		ch.DataType = telem.Float32T
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channels.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

func retrieveChannel(ctx SpecContext, key channel.Key) (ch channel.Channel) {
	GinkgoHelper()
	Expect(channels.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, db)).To(Succeed())
	return ch
}

// inUnit returns ch once new samples of it are in unit.
func inUnit(ch channel.Channel, unit string) channel.Channel {
	GinkgoHelper()
	return MustSucceed(channel.Reduce(
		ch, channel.NewSetUnitAction(channel.SetUnitPayload{Unit: unit}),
	))
}

func countNamed(ctx SpecContext, names ...string) int {
	GinkgoHelper()
	return MustSucceed(channels.NewRetrieve().
		Where(channel.MatchHandles(names...)).
		Count(ctx, db))
}

func readTask(dev device.Key, entries ...entry) task.Task {
	return newTask("labjack_read", dev, entries)
}

func writeTask(dev device.Key, entries ...entry) task.Task {
	return newTask("labjack_write", dev, entries)
}

func labjackOutput(ctx SpecContext, held entry) task.Task {
	GinkgoHelper()
	return writeTask(createDevice(ctx, newIdentifier()), analog("a", "DAC0", held))
}

func niOutput(ctx SpecContext, held entry) task.Task {
	GinkgoHelper()
	module := nidevice.Device{
		Rack:         racks.EmbeddedKey,
		Name:         "Module " + uuid.New().String(),
		ResourceName: newIdentifier(),
		Model:        "USB-6001",
		Identifier:   new(newIdentifier()),
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return niSvc.Devices.NewWriter(tx).Create(ctx, &module)
	})).To(Succeed())
	return task.Task{
		Name: uuid.New().String(),
		Type: "ni_analog_write",
		Config: msgpack.EncodedJSON{"channels": []entry{merge(entry{
			"key": "a", "type": "ao_voltage", "port": 0, "device": module.Key.String(),
		}, held)}},
	}
}

func newTask(taskType string, dev device.Key, entries []entry) task.Task {
	return task.Task{
		Name: uuid.New().String(),
		Type: taskType,
		Config: msgpack.EncodedJSON{
			"device": dev.String(), "channels": entries,
		},
	}
}

func create(ctx SpecContext, t *task.Task) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Create(ctx, t)
	})
}

func apply(
	ctx SpecContext,
	key task.Key,
	acts ...task.Action,
) (t task.Task, err error) {
	err = db.WithTx(ctx, func(tx gorp.Tx) error {
		t, err = svc.NewWriter(tx).Apply(ctx, key, acts...)
		return err
	})
	return t, err
}

func plan(ctx SpecContext, t task.Task) (slots []task.ChannelSlot, err error) {
	err = db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		slots, err = svc.Slots(ctx, snap, t)
		return err
	})
	return slots, err
}

// store saves t with no deploy.
func store(ctx SpecContext, t *task.Task) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return tasks.NewWriter(tx).Create(ctx, t)
	})).To(Succeed())
}

// setAt returns the action that sets the field at path of the config.
func setAt(value any, path ...string) task.Action {
	return task.NewSetAction(task.SetPayload{
		Path: append([]string{"config"}, path...), Value: value,
	})
}

// setDataType sets the data type of the channel with the given key.
func setDataType(ctx SpecContext, key channel.Key, dt telem.DataType) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := channels.NewWriter(tx).Apply(
			ctx,
			key,
			channel.NewSetAction(channel.SetPayload{
				Path: []string{"data_type"}, Value: string(dt),
			}),
		)
		return err
	})).To(Succeed())
}

// setUnit gives the new samples of the channel with the given key the unit with text.
func setUnit(ctx SpecContext, key channel.Key, text string) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := channels.NewWriter(tx).Apply(
			ctx, key, channel.NewSetUnitAction(channel.SetUnitPayload{Unit: text}),
		)
		return err
	})).To(Succeed())
}

// hashOf returns the stored config hash of the task with the given key.
func hashOf(ctx SpecContext, key task.Key) string {
	GinkgoHelper()
	var t task.Task
	Expect(tasks.NewRetrieve().Where(task.MatchKeys(key)).Entry(&t).
		Exec(ctx, db)).To(Succeed())
	return t.ConfigHash
}

// keyAt returns the channel key at path of the config of t, with entries by key.
func keyAt(t task.Task, entryKey string, path ...string) channel.Key {
	GinkgoHelper()
	list, ok := t.Config["channels"].([]any)
	Expect(ok).To(BeTrue())
	for _, e := range list {
		value, ok := e.(map[string]any)
		Expect(ok).To(BeTrue())
		if value["key"] != entryKey {
			continue
		}
		for _, p := range path[:len(path)-1] {
			value, ok = value[p].(map[string]any)
			Expect(ok).To(BeTrue())
		}
		return channel.Key(
			reflect.ValueOf(value[path[len(path)-1]]).
				Convert(reflect.TypeFor[uint32]()).
				Uint(),
		)
	}
	Fail("the config has no entry " + entryKey)
	return 0
}

var refusedRates = SatisfyAll(
	MatchError(validate.ErrValidation),
	MatchError(ContainSubstring(
		"config.stream_rate: must be less than or equal to the sample rate",
	)),
)

var _ = Describe("Service", func() {
	Describe("NewService", func() {
		DescribeTable("Should refuse a config with no", func(
			field string, unset func(*provision.ServiceConfig),
		) {
			cfg := provision.ServiceConfig{
				Task: tasks, Channel: channels, Scale: scales, Configs: configs,
				Status: statuses,
			}
			unset(&cfg)
			Expect(provision.NewService(cfg)).Error().
				To(MatchError(ContainSubstring(field)))
		},
			Entry("task service", "task", func(c *provision.ServiceConfig) {
				c.Task = nil
			}),
			Entry("channel service", "channel", func(c *provision.ServiceConfig) {
				c.Channel = nil
			}),
			Entry("scale service", "scale", func(c *provision.ServiceConfig) {
				c.Scale = nil
			}),
			Entry("status service", "status", func(c *provision.ServiceConfig) {
				c.Status = nil
			}),
		)
	})

	Describe("Create", func() {
		It("Should make a channel for each input that has none", func(
			ctx SpecContext,
		) {
			id := newIdentifier()
			t := readTask(
				createDevice(ctx, id),
				analog("a", "AIN0"),
				digital("b", "DIO4"),
				analog("c", "AIN2", entry{"name": id + "_tank"}),
			)
			Expect(create(ctx, &t)).To(Succeed())
			ain := retrieveChannel(ctx, keyAt(t, "a", "channel"))
			Expect(ain.Handle).To(Equal(id + "_ain0"))
			Expect(ain.Name).To(Equal(id + "_AIN0"))
			Expect(ain.DataType).To(Equal(telem.Float32T))
			Expect(ain.Virtual).To(BeFalse())
			Expect(ain.Group).To(BeNil())
			Expect(ain.Project).To(BeNil())
			dio := retrieveChannel(ctx, keyAt(t, "b", "channel"))
			Expect(dio.Handle).To(Equal(id + "_dio4"))
			Expect(dio.DataType).To(Equal(telem.Uint8T))
			Expect(retrieveChannel(ctx, keyAt(t, "c", "channel")).Handle).
				To(Equal(id + "_tank"))
		})

		It("Should make a command and a state channel for an output", func(
			ctx SpecContext,
		) {
			id := newIdentifier()
			t := writeTask(
				createDevice(ctx, id),
				analog("a", "DAC0"),
				digital("b", "DIO4", entry{
					"cmd_channel_name":   id + "_vent",
					"state_channel_name": id + "_open",
				}),
			)
			Expect(create(ctx, &t)).To(Succeed())
			expect := func(entry, field, name string, dt telem.DataType) {
				GinkgoHelper()
				ch := retrieveChannel(ctx, keyAt(t, entry, field))
				Expect(ch.Handle).To(Equal(name))
				Expect(ch.DataType).To(Equal(dt))
			}
			expect("a", "cmd_channel", id+"_dac0_cmd", telem.Float32T)
			expect("a", "state_channel", id+"_dac0_state", telem.Float32T)
			expect("b", "cmd_channel", id+"_vent", telem.Uint8T)
			expect("b", "state_channel", id+"_open", telem.Uint8T)
		})

		It("Should return the task as it is stored, with a status", func(
			ctx SpecContext,
		) {
			t := readTask(createDevice(ctx, newIdentifier()), analog("a", "AIN0"))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(t.Status).ToNot(BeNil())
			var stored task.Task
			Expect(tasks.NewRetrieve().
				Where(task.MatchKeys(t.Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(t.ConfigHash).To(Equal(stored.ConfigHash))
			Expect(t.Config).To(Equal(stored.Config))
			Expect(t.Rack).To(Equal(new(racks.EmbeddedKey)))
		})

		It("Should keep typed text that is no handle as the name of the channel", func(
			ctx SpecContext,
		) {
			id := newIdentifier()
			t := readTask(
				createDevice(ctx, id),
				analog("a", "AIN0", entry{"name": id + " Tank pressure"}),
				analog("b", "AIN2", entry{"name": id + " Tank pressure"}),
				analog("c", "AIN4", entry{"name": id + "_vent"}),
			)
			Expect(create(ctx, &t)).To(Succeed())
			var made []channel.Channel
			Expect(channels.NewRetrieve().Where(channel.MatchHandles(
				id+"_tank_pressure", id+"_tank_pressure_2", id+"_vent",
			)).Entries(&made).Exec(ctx, db)).To(Succeed())
			Expect(made).To(ConsistOf(
				SatisfyAll(
					HaveField("Handle", id+"_tank_pressure"),
					HaveField("Name", id+" Tank pressure"),
				),
				SatisfyAll(
					HaveField("Handle", id+"_tank_pressure_2"),
					HaveField("Name", id+" Tank pressure"),
				),
				SatisfyAll(HaveField("Handle", id+"_vent"), HaveField("Name", "")),
			))
		})

		It("Should make nothing when one name gives no handle", func(ctx SpecContext) {
			id := newIdentifier()
			t := readTask(
				createDevice(ctx, id),
				analog("a", "AIN0"),
				analog("b", "AIN2", entry{"name": "!!!"}),
			)
			Expect(create(ctx, &t)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("config.channels.1.name")),
			))
			Expect(countNamed(ctx, id+"_ain0")).To(BeZero())
			Expect(tasks.NewRetrieve().Where(task.MatchNames(t.Name)).Exists(ctx, db)).
				To(BeFalse())
		})

		It("Should put a refused output name on its field", func(ctx SpecContext) {
			t := writeTask(
				createDevice(ctx, newIdentifier()),
				digital("a", "DIO4", entry{"state_channel_name": "!!!"}),
			)
			Expect(create(ctx, &t)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("config.channels.0.state_channel_name")),
			))
		})

		It("Should refuse a new channel of a device with no identifier", func(
			ctx SpecContext,
		) {
			t := readTask(createDevice(ctx, ""), analog("a", "AIN0"))
			Expect(create(ctx, &t)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("config.device: configure device")),
			))
		})

		It("Should refuse a task with no device", func(ctx SpecContext) {
			t := task.Task{Name: uuid.New().String(), Type: "labjack_read"}
			Expect(create(ctx, &t)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("config.device: choose a device")),
			))
		})

		It("Should refuse a stream rate above the sample rate and make nothing", func(
			ctx SpecContext,
		) {
			id := newIdentifier()
			t := readTask(createDevice(ctx, id), analog("a", "AIN0"))
			t.Config["sample_rate"], t.Config["stream_rate"] = 2, 5
			Expect(create(ctx, &t)).To(refusedRates)
			Expect(countNamed(ctx, id+"_ain0")).To(BeZero())
			Expect(tasks.NewRetrieve().Where(task.MatchNames(t.Name)).Exists(ctx, db)).
				To(BeFalse())
		})

		It("Should deploy on a device with no identifier when it makes no name", func(
			ctx SpecContext,
		) {
			held := createChannel(ctx, channel.Channel{}).Key()
			typed := "c" + uuid.New().String()[:8]
			t := readTask(
				createDevice(ctx, ""),
				analog("a", "AIN0", entry{"channel": held}),
				analog("b", "AIN2", entry{"name": typed}),
				analog("c", "AIN4", entry{"disabled": true}),
			)
			Expect(create(ctx, &t)).To(Succeed())
			Expect(keyAt(t, "a", "channel")).To(Equal(held))
			Expect(
				retrieveChannel(ctx, keyAt(t, "b", "channel")).Handle,
			).To(Equal(typed))
			Expect(keyAt(t, "c", "channel")).To(BeZero())
			Expect(plan(ctx, t)).To(HaveLen(3))
		})

		It("Should deploy a task with no entries on a device with no identifier", func(
			ctx SpecContext,
		) {
			t := readTask(createDevice(ctx, ""))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(plan(ctx, t)).To(BeEmpty())
		})
	})

	Describe("Apply", func() {
		var (
			id  string
			dev device.Key
		)
		BeforeEach(func(ctx SpecContext) {
			id = newIdentifier()
			dev = createDevice(ctx, id)
		})

		It("Should keep the channel when the port and the device change", func(
			ctx SpecContext,
		) {
			t := readTask(dev, analog("a", "AIN0"))
			Expect(create(ctx, &t)).To(Succeed())
			before := retrieveChannel(ctx, keyAt(t, "a", "channel"))
			other := createDevice(ctx, newIdentifier())
			after := MustSucceed(apply(
				ctx,
				t.Key,
				setAt("AIN5", "channels", "a", "port"),
				setAt(other, "device"),
			))
			Expect(keyAt(after, "a", "channel")).To(Equal(before.Key()))
			Expect(retrieveChannel(ctx, before.Key())).To(Equal(before))
		})

		It(
			"Should refuse an edit that puts the stream rate above the sample rate",
			func(
				ctx SpecContext,
			) {
				t := readTask(dev, analog("a", "AIN0"))
				Expect(create(ctx, &t)).To(Succeed())
				Expect(apply(
					ctx,
					t.Key,
					setAt([]entry{analog("b", "AIN2")}, "channels"),
					setAt(2, "sample_rate"),
					setAt(5, "stream_rate"),
				)).Error().To(refusedRates)
				Expect(countNamed(ctx, id+"_ain2")).To(BeZero())
			},
		)

		It("Should make the channels of a task that an older Core stored with a "+
			"stream rate above its sample rate", func(ctx SpecContext) {
			t := readTask(dev, analog("a", "AIN0"))
			Expect(create(ctx, &t)).To(Succeed())
			older := func(entries ...entry) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					rec, err := labjackSvc.Read.Convert(
						ctx, tx, t.Key, t.Name, msgpack.EncodedJSON{
							"device":      dev.String(),
							"channels":    entries,
							"sample_rate": 2,
							"stream_rate": 5,
						},
					)
					if err != nil {
						return err
					}
					return rec.Write(ctx, tx)
				})).To(Succeed())
			}
			older(analog("a", "AIN0", entry{"channel": keyAt(t, "a", "channel")}))
			Expect(apply(ctx, t.Key)).Error().ToNot(HaveOccurred())
			older(analog("b", "AIN2"))
			after := MustSucceed(apply(ctx, t.Key))
			Expect(retrieveChannel(ctx, keyAt(after, "b", "channel")).Handle).
				To(Equal(id + "_ain2"))
			Expect(after.Config).To(SatisfyAll(
				HaveKeyWithValue("sample_rate", BeNumerically("==", 2)),
				HaveKeyWithValue("stream_rate", BeNumerically("==", 5)),
			))
			Expect(apply(
				ctx,
				t.Key,
				setAt([]entry{analog("c", "AIN4")}, "channels"),
				setAt(4, "stream_rate"),
			)).Error().To(refusedRates)
			Expect(countNamed(ctx, id+"_ain4")).To(BeZero())
		})

		It("Should make a new channel for an entry that is added again", func(
			ctx SpecContext,
		) {
			t := readTask(dev, analog("a", "AIN0"))
			Expect(create(ctx, &t)).To(Succeed())
			old := keyAt(t, "a", "channel")
			after := MustSucceed(apply(
				ctx, t.Key, setAt([]entry{analog("b", "AIN0")}, "channels"),
			))
			added := retrieveChannel(ctx, keyAt(after, "b", "channel"))
			Expect(added.Key()).ToNot(Equal(old))
			Expect(added.Handle).To(Equal(id + "_ain0_2"))
		})

		It("Should change the data type when a digital input becomes analog", func(
			ctx SpecContext,
		) {
			t := readTask(dev, digital("a", "DIO4"))
			Expect(create(ctx, &t)).To(Succeed())
			key := keyAt(t, "a", "channel")
			after := MustSucceed(apply(ctx, t.Key, setAt(
				[]entry{analog("a", "AIN0", entry{"channel": key})}, "channels",
			)))
			Expect(keyAt(after, "a", "channel")).To(Equal(key))
			Expect(retrieveChannel(ctx, key).DataType).To(Equal(telem.Float32T))
			Expect(after.ConfigHash).To(Equal(hashOf(ctx, t.Key)))
		})

		It("Should keep the data type of the channel of a digital input", func(
			ctx SpecContext,
		) {
			key := createChannel(ctx, channel.Channel{DataType: telem.Int16T}).Key()
			t := readTask(dev, digital("a", "DIO4", entry{"channel": key}))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(keyAt(t, "a", "channel")).To(Equal(key))
			Expect(retrieveChannel(ctx, key).DataType).To(Equal(telem.Int16T))
		})

		It("Should not change the data type of a channel for a disabled entry", func(
			ctx SpecContext,
		) {
			key := createChannel(ctx, channel.Channel{DataType: telem.Uint8T}).Key()
			t := readTask(
				dev,
				digital("a", "DIO4", entry{"channel": key}),
				analog("b", "AIN0", entry{"channel": key, "disabled": true}),
			)
			Expect(create(ctx, &t)).To(Succeed())
			Expect(retrieveChannel(ctx, key).DataType).To(Equal(telem.Uint8T))
		})

		It("Should keep the data type of a channel that holds numbers", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, channel.Channel{DataType: telem.Float64T})
			t := readTask(dev, analog("a", "AIN0", entry{"channel": ch.Key()}))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(retrieveChannel(ctx, ch.Key())).To(Equal(inUnit(ch, "V")))
		})

		It("Should number a name that another channel has, and leave that one", func(
			ctx SpecContext,
		) {
			taken := createChannel(ctx, channel.Channel{Handle: id + "_ain0"})
			t := readTask(
				dev,
				analog("a", "AIN0"),
				analog("b", "AIN2", entry{"name": id + "_AIN0"}),
			)
			Expect(create(ctx, &t)).To(Succeed())
			Expect(retrieveChannel(ctx, keyAt(t, "a", "channel")).Handle).
				To(Equal(id + "_ain0_2"))
			Expect(retrieveChannel(ctx, keyAt(t, "b", "channel")).Handle).
				To(Equal(id + "_ain0_3"))
			Expect(retrieveChannel(ctx, taken.Key())).To(Equal(taken))
		})

		It("Should make no channel for a disabled entry until it is enabled", func(
			ctx SpecContext,
		) {
			t := readTask(dev, analog("a", "AIN0", entry{"disabled": true}))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(keyAt(t, "a", "channel")).To(BeZero())
			after := MustSucceed(
				apply(ctx, t.Key, setAt(false, "channels", "a", "disabled")),
			)
			Expect(retrieveChannel(ctx, keyAt(after, "a", "channel")).Handle).
				To(Equal(id + "_ain0"))
		})

		It("Should store the edits of a task that needs no channel", func(
			ctx SpecContext,
		) {
			t := readTask(dev, analog("a", "AIN0"))
			Expect(create(ctx, &t)).To(Succeed())
			after := MustSucceed(apply(ctx, t.Key, setAt(25, "sample_rate")))
			Expect(after.Config).
				To(HaveKeyWithValue("sample_rate", BeNumerically("==", 25)))
			Expect(keyAt(after, "a", "channel")).To(Equal(keyAt(t, "a", "channel")))
		})

		It("Should make the channels of a large task in one commit", func(
			ctx SpecContext,
		) {
			const count = 1000
			entries := make([]entry, count)
			for i := range entries {
				entries[i] = analog(
					"k"+strconv.Itoa(
						i,
					),
					"AIN0",
					entry{"name": id + "_" + strconv.Itoa(i)},
				)
			}
			t := readTask(dev)
			Expect(create(ctx, &t)).To(Succeed())
			tasksHeard := &Recorder[task.Key, task.Action]{}
			DeferCleanup(tasks.OnAction(tasksHeard.Record))
			commits := make(set.Set[uint64])
			DeferCleanup(db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
				commits.Add(c.Seq)
			}))
			after := MustSucceed(apply(ctx, t.Key, setAt(entries, "channels")))
			Expect(commits).To(HaveLen(1))
			// The edit of the caller, then the keys of the channels.
			heard := tasksHeard.Snapshot()
			Expect(heard).To(HaveLen(2))
			Expect(heard[1].DispatchKey).To(BeEmpty())
			for _, i := range []int{0, count / 2, count - 1} {
				key := keyAt(after, "k"+strconv.Itoa(i), "channel")
				Expect(retrieveChannel(ctx, key).Handle).
					To(Equal(id + "_" + strconv.Itoa(i)))
			}
		})

		Describe("A channel that changes after the deploy", func() {
			DescribeTable(
				"Should give the task another config hash for another data type",
				func(ctx SpecContext, makeTask func(SpecContext, channel.Key) task.Task) {
					ch := createChannel(ctx, channel.Channel{})
					t := makeTask(ctx, ch.Key())
					Expect(create(ctx, &t)).To(Succeed())
					deployed := t.ConfigHash
					Expect(deployed).To(Equal(hashOf(ctx, t.Key)))
					setDataType(ctx, ch.Key(), telem.Float64T)
					Expect(hashOf(ctx, t.Key)).ToNot(Equal(deployed))
					setDataType(ctx, ch.Key(), telem.Float32T)
					Expect(hashOf(ctx, t.Key)).To(Equal(deployed))
				},
				Entry("of an input", func(ctx SpecContext, key channel.Key) task.Task {
					return readTask(
						createDevice(ctx, newIdentifier()),
						analog("a", "AIN0", entry{"channel": key}),
					)
				}),
				Entry("of an output", func(ctx SpecContext, key channel.Key) task.Task {
					return writeTask(
						createDevice(ctx, newIdentifier()),
						analog("a", "DAC0", entry{"cmd_channel": key}),
					)
				}),
			)

			It("Should give another config hash for a unit after the first", func(
				ctx SpecContext,
			) {
				ch := createChannel(ctx, channel.Channel{})
				t := readTask(
					createDevice(ctx, newIdentifier()),
					digital("a", "DIO4", entry{"channel": ch.Key()}),
				)
				Expect(create(ctx, &t)).To(Succeed())
				setUnit(ctx, ch.Key(), "psi")
				Expect(hashOf(ctx, t.Key)).To(Equal(t.ConfigHash))
				setUnit(ctx, ch.Key(), "bar")
				Expect(hashOf(ctx, t.Key)).ToNot(Equal(t.ConfigHash))
				setUnit(ctx, ch.Key(), "psi")
				Expect(hashOf(ctx, t.Key)).To(Equal(t.ConfigHash))
			})

			It("Should keep the config hash for a label of older samples", func(
				ctx SpecContext,
			) {
				ch := createChannel(ctx, channel.Channel{})
				t := readTask(
					createDevice(ctx, newIdentifier()),
					digital("a", "DIO4", entry{"channel": ch.Key()}),
				)
				Expect(create(ctx, &t)).To(Succeed())
				setUnit(ctx, ch.Key(), "psi")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := channels.NewWriter(tx).Apply(
						ctx, ch.Key(), channel.NewLabelUnitAction(
							channel.LabelUnitPayload{Unit: "psi"},
						),
					)
					return err
				})).To(Succeed())
				Expect(hashOf(ctx, t.Key)).To(Equal(t.ConfigHash))
			})

			It("Should keep the config hash when only the name changes", func(
				ctx SpecContext,
			) {
				ch := createChannel(ctx, channel.Channel{})
				t := readTask(
					createDevice(ctx, newIdentifier()),
					analog("a", "AIN0", entry{"channel": ch.Key()}),
				)
				Expect(create(ctx, &t)).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := channels.NewWriter(tx).Apply(
						ctx,
						ch.Key(),
						channel.NewSetAction(channel.SetPayload{
							Path: []string{"name"}, Value: ch.Handle + "_new",
						}),
					)
					return err
				})).To(Succeed())
				Expect(hashOf(ctx, t.Key)).To(Equal(t.ConfigHash))
			})
		})

		Describe("One channel in two entries", func() {
			It("Should allow an enabled and a disabled entry", func(ctx SpecContext) {
				key := createChannel(ctx, channel.Channel{}).Key()
				t := readTask(
					dev,
					analog("a", "AIN0", entry{"channel": key}),
					analog("b", "AIN0", entry{"channel": key, "disabled": true}),
				)
				Expect(create(ctx, &t)).To(Succeed())
				Expect(keyAt(t, "b", "channel")).To(Equal(key))
			})

			It("Should refuse two enabled entries, with both paths and names", func(
				ctx SpecContext,
			) {
				ch := createChannel(ctx, channel.Channel{})
				key := ch.Key()
				t := readTask(
					dev,
					analog("a", "AIN0", entry{"channel": key}),
					analog("b", "AIN2", entry{"channel": key}),
				)
				Expect(create(ctx, &t)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("config.channels.0.channel")),
					MatchError(ContainSubstring("config.channels.1.channel")),
					MatchError(ContainSubstring(
						"AIN0 and AIN2 both use channel "+ch.Handle+
							". Give each its own channel, or switch one off, then deploy the task.",
					)),
				))
			})

			It("Should refuse a task that is stored so only at its deploy", func(
				ctx SpecContext,
			) {
				key := createChannel(ctx, channel.Channel{}).Key()
				t := readTask(
					dev,
					analog("a", "AIN0", entry{"channel": key}),
					analog("b", "AIN2", entry{"channel": key}),
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return tasks.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				Expect(keyAt(t, "a", "channel")).To(Equal(key))
				Expect(keyAt(t, "b", "channel")).To(Equal(key))
				Expect(apply(ctx, t.Key)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("config.channels.0.channel")),
					MatchError(ContainSubstring("config.channels.1.channel")),
				))
			})

			It("Should refuse two enabled outputs on one state channel", func(
				ctx SpecContext,
			) {
				key := createChannel(ctx, channel.Channel{DataType: telem.Uint8T}).Key()
				t := writeTask(
					dev,
					digital("a", "DIO4", entry{"state_channel": key}),
					digital("b", "DIO5", entry{"state_channel": key}),
				)
				Expect(create(ctx, &t)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("config.channels.0.state_channel")),
					MatchError(ContainSubstring("config.channels.1.state_channel")),
				))
			})

			It("Should refuse two enabled outputs on one command channel", func(
				ctx SpecContext,
			) {
				ch := createChannel(ctx, channel.Channel{DataType: telem.Uint8T})
				on := entry{"cmd_channel": ch.Key()}
				t := writeTask(dev, digital("a", "DIO4", on), digital("b", "DIO5", on))
				Expect(create(ctx, &t)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("config.channels.0.cmd_channel")),
					MatchError(ContainSubstring("config.channels.1.cmd_channel")),
					MatchError(ContainSubstring(
						"DIO4 and DIO5 both use channel "+ch.Handle,
					)),
				))
			})

			It("Should allow one channel as a command and as a state", func(
				ctx SpecContext,
			) {
				key := createChannel(ctx, channel.Channel{DataType: telem.Uint8T}).Key()
				t := writeTask(
					dev,
					digital("a", "DIO4", entry{"cmd_channel": key}),
					digital("b", "DIO5", entry{"state_channel": key}),
				)
				Expect(create(ctx, &t)).To(Succeed())
				Expect(keyAt(t, "a", "cmd_channel")).To(Equal(key))
				Expect(keyAt(t, "b", "state_channel")).To(Equal(key))
			})
		})

		Describe("Two entries with one key", func() {
			sameKey := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("config.channels.0.channel")),
				MatchError(ContainSubstring("config.channels.1.channel")),
			)

			It("Should refuse a new channel for each", func(ctx SpecContext) {
				id := newIdentifier()
				rig := createDevice(ctx, id)
				t := readTask(rig, analog("a", "AIN0"), analog("a", "AIN2"))
				text := "AIN0 (" + id + "_ain0) and AIN2 (" + id + "_ain2) have the same key"
				Expect(create(ctx, &t)).
					To(SatisfyAll(sameKey, MatchError(ContainSubstring(text))))
				Expect(countNamed(ctx, id+"_ain0", id+"_ain2")).To(BeZero())
			})

			It("Should refuse a stored task, and leave it", func(ctx SpecContext) {
				ch := createChannel(ctx, channel.Channel{})
				t := readTask(
					dev,
					analog("a", "AIN0", entry{"channel": ch.Key()}),
					analog("a", "AIN2"),
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return tasks.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				Expect(apply(ctx, t.Key)).Error().To(SatisfyAll(
					sameKey,
					MatchError(ContainSubstring("AIN0 ("+ch.Handle+") and AIN2 (")),
					MatchError(ContainSubstring(
						"Remove both, add them again with the channels they had, then deploy "+
							"the task.",
					)),
				))
				var after task.Task
				Expect(tasks.NewRetrieve().
					Where(task.MatchKeys(t.Key)).
					Entry(&after).
					Exec(ctx, db)).To(Succeed())
				Expect(after.Config).To(Equal(t.Config))
			})

			It("Should refuse a new raw channel for the second alone", func(
				ctx SpecContext,
			) {
				t := readTask(
					dev,
					analog("a", "AIN0", entry{
						"channel": createChannel(ctx, channel.Channel{}).Key(),
					}),
					analog("a", "AIN2", entry{
						"channel": createChannel(ctx, channel.Channel{}).Key(),
						"raw":     entry{"channel": 0},
					}),
				)
				Expect(create(ctx, &t)).To(sameKey)
			})

			It("Should refuse a new state channel for the second output", func(
				ctx SpecContext,
			) {
				held := func() channel.Key {
					return createChannel(
						ctx,
						channel.Channel{DataType: telem.Uint8T},
					).Key()
				}
				t := writeTask(
					dev,
					digital("a", "DIO4", entry{
						"cmd_channel": held(), "state_channel": held(),
					}),
					digital("a", "DIO5", entry{"cmd_channel": held()}),
				)
				Expect(create(ctx, &t)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("config.channels.0.cmd_channel")),
					MatchError(ContainSubstring("config.channels.1.cmd_channel")),
				))
			})

			It("Should deploy a disabled entry with no channel", func(ctx SpecContext) {
				held := createChannel(ctx, channel.Channel{}).Key()
				t := readTask(
					dev,
					analog("a", "AIN0", entry{"channel": held}),
					analog("a", "AIN2", entry{"channel": 0, "disabled": true}),
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return tasks.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				Expect(MustSucceed(apply(ctx, t.Key)).Config).To(Equal(t.Config))
			})

			It("Should deploy a task that has all its channels", func(ctx SpecContext) {
				first := createChannel(ctx, channel.Channel{}).Key()
				second := createChannel(ctx, channel.Channel{}).Key()
				t := readTask(
					dev,
					analog("a", "AIN0", entry{"channel": first}),
					analog("a", "AIN2", entry{"channel": second}),
				)
				Expect(create(ctx, &t)).To(Succeed())
				slots := MustSucceed(plan(ctx, t))
				Expect(slots).To(HaveLen(2))
				Expect(slots).To(HaveEach(HaveField("Name", BeEmpty())))
			})
		})

		DescribeTable("Should make the channel of decimals a float", func(
			ctx SpecContext,
			dataType telem.DataType,
			virtual bool,
			expected telem.DataType,
		) {
			held := createChannel(
				ctx,
				channel.Channel{DataType: dataType, Virtual: virtual},
			)
			t := readTask(dev, analog("a", "AIN0", entry{"channel": held.Key()}))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(keyAt(t, "a", "channel")).To(Equal(held.Key()))
			held = inUnit(held, "V")
			held.DataType = expected
			Expect(retrieveChannel(ctx, held.Key())).To(Equal(held))
			Expect(MustSucceed(apply(ctx, t.Key)).Config).To(Equal(t.Config))
			Expect(retrieveChannel(ctx, held.Key())).To(Equal(held))
		},
			Entry("int16", telem.Int16T, false, telem.Float32T),
			Entry("uint8", telem.Uint8T, false, telem.Float32T),
			Entry("virtual int16", telem.Int16T, true, telem.Float32T),
			Entry("virtual uint8", telem.Uint8T, true, telem.Float32T),
			Entry("float64", telem.Float64T, false, telem.Float64T),
			Entry("virtual float32", telem.Float32T, true, telem.Float32T),
		)

		DescribeTable("Should keep the virtual channel of a slot", func(
			ctx SpecContext,
			dataType telem.DataType,
			build func(dev device.Key, held, other channel.Key) task.Task,
			unit string,
			path ...string,
		) {
			held := createChannel(
				ctx,
				channel.Channel{DataType: dataType, Virtual: true},
			)
			other := createChannel(ctx, channel.Channel{DataType: dataType})
			before := MustSucceed(channels.NewRetrieve().Count(ctx, db))
			t := build(dev, held.Key(), other.Key())
			Expect(create(ctx, &t)).To(Succeed())
			Expect(keyAt(t, "a", path...)).To(Equal(held.Key()))
			if unit != "" {
				held = inUnit(held, unit)
			}
			Expect(retrieveChannel(ctx, held.Key())).To(Equal(held))
			Expect(channels.NewRetrieve().Count(ctx, db)).To(Equal(before))
		},
			Entry(
				"command",
				telem.Uint8T,
				func(dev device.Key, held, other channel.Key) task.Task {
					return writeTask(dev, digital(
						"a", "DIO4", entry{"cmd_channel": held, "state_channel": other},
					))
				},
				"",
				"cmd_channel",
			),
			Entry(
				"state",
				telem.Uint8T,
				func(dev device.Key, held, other channel.Key) task.Task {
					return writeTask(dev, digital(
						"a", "DIO4", entry{"cmd_channel": other, "state_channel": held},
					))
				},
				"",
				"state_channel",
			),
			Entry(
				"read",
				telem.Float32T,
				func(dev device.Key, held, _ channel.Key) task.Task {
					return readTask(dev, analog("a", "AIN0", entry{"channel": held}))
				},
				"V",
				"channel",
			),
			Entry(
				"analog command of digital values",
				telem.Uint8T,
				func(dev device.Key, held, other channel.Key) task.Task {
					return writeTask(dev, analog(
						"a", "DAC0", entry{"cmd_channel": held, "state_channel": other},
					))
				},
				"V",
				"cmd_channel",
			),
			Entry(
				"raw",
				telem.Float32T,
				func(dev device.Key, held, other channel.Key) task.Task {
					return readTask(dev, analog("a", "AIN0", entry{
						"channel": other, "raw": entry{"channel": held},
					}))
				},
				"V",
				"raw", "channel",
			),
		)

		It("Should change the type of a virtual channel of raw readings", func(
			ctx SpecContext,
		) {
			raw := createChannel(
				ctx,
				channel.Channel{DataType: telem.Uint8T, Virtual: true},
			)
			t := readTask(dev, analog("a", "AIN0", entry{
				"raw": entry{"channel": raw.Key()},
			}))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(keyAt(t, "a", "raw", "channel")).To(Equal(raw.Key()))
			raw = inUnit(raw, "V")
			raw.DataType = telem.Float32T
			Expect(retrieveChannel(ctx, raw.Key())).To(Equal(raw))
		})

		DescribeTable("Should keep the channels of an output, of any kind", func(
			ctx SpecContext,
			dataType telem.DataType,
			output entry,
		) {
			command := createChannel(ctx, channel.Channel{DataType: dataType})
			state := createChannel(ctx, channel.Channel{DataType: dataType})
			t := writeTask(dev, merge(entry{
				"cmd_channel": command.Key(), "state_channel": state.Key(),
			}, output))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(retrieveChannel(ctx, command.Key())).To(Equal(command))
			Expect(retrieveChannel(ctx, state.Key())).To(Equal(state))
		},
			Entry("boolean, digital output", telem.BooleanT, digital("a", "DIO4")),
			Entry("string, digital output", telem.StringT, digital("a", "DIO4")),
			Entry("JSON, digital output", telem.JSONT, digital("a", "DIO4")),
			Entry("bytes, digital output", telem.BytesT, digital("a", "DIO4")),
			Entry("UUID, digital output", telem.UUIDT, digital("a", "DIO4")),
			Entry("time, digital output", telem.TimestampT, digital("a", "DIO4")),
			Entry("video, digital output", telem.VideoT, digital("a", "DIO4")),
			Entry("boolean, analog output", telem.BooleanT, analog("a", "DAC0")),
			Entry("string, analog output", telem.StringT, analog("a", "DAC0")),
			Entry("JSON, analog output", telem.JSONT, analog("a", "DAC0")),
			Entry("bytes, analog output", telem.BytesT, analog("a", "DAC0")),
			Entry("UUID, analog output", telem.UUIDT, analog("a", "DAC0")),
			Entry("time, analog output", telem.TimestampT, analog("a", "DAC0")),
			Entry("video, analog output", telem.VideoT, analog("a", "DAC0")),
		)

		DescribeTable("Should keep the number channels of an output that gets a scale",
			func(
				ctx SpecContext,
				dataType telem.DataType,
				build func(ctx SpecContext, held entry) task.Task,
			) {
				command := createChannel(ctx, channel.Channel{DataType: dataType})
				state := createChannel(ctx, channel.Channel{DataType: dataType})
				t := build(ctx, entry{
					"cmd_channel": command.Key(), "state_channel": state.Key(),
				})
				Expect(create(ctx, &t)).To(Succeed())
				volts := MustSucceed(scaletestutil.Create(ctx, db, scales, "V"))
				MustSucceed(apply(ctx, t.Key, setAt(volts, "channels", "a", "scale")))
				Expect(retrieveChannel(ctx, command.Key())).
					To(Equal(inUnit(command, "V")))
				Expect(retrieveChannel(ctx, state.Key())).To(Equal(inUnit(state, "V")))
			},
			Entry("LabJack, int16", telem.Int16T, labjackOutput),
			Entry("LabJack, uint8", telem.Uint8T, labjackOutput),
			Entry("NI, int16", telem.Int16T, niOutput),
			Entry("NI, uint8", telem.Uint8T, niOutput),
		)

		It("Should offer boolean channels for a digital output only", func(
			ctx SpecContext,
		) {
			t := writeTask(dev, digital("a", "DIO4"), analog("b", "DAC0"))
			Expect(create(ctx, &t)).To(Succeed())
			offers := HaveField("Accepts", ContainElement(telem.BooleanT))
			Expect(
				plan(ctx, t),
			).To(HaveExactElements(offers, offers, Not(offers), Not(offers)))
		})

		It("Should not offer a channel that holds no numbers", func(ctx SpecContext) {
			t := writeTask(dev, digital("a", "DIO4"), analog("b", "DAC0"))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(plan(ctx, t)).To(HaveEach(HaveField("Accepts", Not(ContainElement(
				BeElementOf(telem.StringT, telem.JSONT, telem.VideoT, telem.TimestampT),
			)))))
		})

		Describe("A channel that an entry cannot use", func() {
			input := func(held channel.Key) task.Task {
				return readTask(dev, analog("a", "AIN0", entry{"channel": held}))
			}
			DescribeTable("Should be refused, and stay as it is", func(
				ctx SpecContext,
				ch channel.Channel,
				build func(held channel.Key) task.Task,
				path, reason string,
			) {
				ch = createChannel(ctx, ch)
				before := MustSucceed(channels.NewRetrieve().Count(ctx, db))
				t := build(ch.Key())
				Expect(create(ctx, &t)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("config.channels.0."+path)),
					MatchError(ContainSubstring(
						"channel "+ch.Handle+" holds "+string(ch.DataType)+", but "+
							reason+". Pick another channel or Create channel, then "+
							"deploy the task.",
					)),
				))
				Expect(retrieveChannel(ctx, ch.Key())).To(Equal(ch))
				Expect(channels.NewRetrieve().Count(ctx, db)).To(Equal(before))
			},
				Entry(
					"video", channel.Channel{DataType: telem.VideoT},
					input, "channel", "AIN0 needs float32",
				),
				Entry(
					"string", channel.Channel{DataType: telem.StringT},
					input, "channel", "AIN0 needs float32",
				),
				Entry(
					"virtual string",
					channel.Channel{DataType: telem.StringT, Virtual: true},
					input, "channel", "AIN0 needs float32",
				),
				Entry(
					"JSON", channel.Channel{DataType: telem.JSONT},
					input, "channel", "AIN0 needs float32",
				),
				Entry(
					"bytes", channel.Channel{DataType: telem.BytesT},
					input, "channel", "AIN0 needs float32",
				),
				Entry(
					"UUID", channel.Channel{DataType: telem.UUIDT},
					input, "channel", "AIN0 needs float32",
				),
				Entry(
					"time", channel.Channel{DataType: telem.TimestampT},
					input, "channel", "AIN0 needs float32",
				),
				Entry(
					"boolean", channel.Channel{DataType: telem.BooleanT},
					input, "channel", "AIN0 needs float32",
				),
				Entry(
					"boolean of a digital input",
					channel.Channel{DataType: telem.BooleanT},
					func(held channel.Key) task.Task {
						return readTask(dev, digital(
							"a", "DIO4", entry{"channel": held},
						))
					},
					"channel", "DIO4 needs uint8",
				),
				Entry(
					"video of raw readings", channel.Channel{DataType: telem.VideoT},
					func(held channel.Key) task.Task {
						return readTask(dev, analog(
							"a", "AIN0", entry{"raw": entry{"channel": held}},
						))
					},
					"raw.channel", "the raw reading of AIN0 needs float32",
				),
			)

			It("Should leave the task and its other channels as they are", func(
				ctx SpecContext,
			) {
				t := readTask(dev, digital("a", "DIO4"))
				Expect(create(ctx, &t)).To(Succeed())
				key := keyAt(t, "a", "channel")
				text := createChannel(ctx, channel.Channel{DataType: telem.StringT})
				var before, after task.Task
				Expect(tasks.NewRetrieve().
					Where(task.MatchKeys(t.Key)).
					Entry(&before).
					Exec(ctx, db)).To(Succeed())
				count := MustSucceed(channels.NewRetrieve().Count(ctx, db))
				Expect(apply(ctx, t.Key, setAt([]entry{
					analog("a", "AIN0", entry{"channel": key}),
					analog("b", "AIN2"),
					analog("c", "AIN4", entry{"channel": text.Key()}),
				}, "channels"))).Error().To(MatchError(
					ContainSubstring("config.channels.2.channel"),
				))
				Expect(tasks.NewRetrieve().
					Where(task.MatchKeys(t.Key)).
					Entry(&after).
					Exec(ctx, db)).To(Succeed())
				Expect(after).To(Equal(before))
				Expect(retrieveChannel(ctx, key).DataType).To(Equal(telem.Uint8T))
				Expect(channels.NewRetrieve().Count(ctx, db)).To(Equal(count))
			})

			It("Should stay in a disabled entry", func(ctx SpecContext) {
				ch := createChannel(ctx, channel.Channel{DataType: telem.StringT})
				t := readTask(dev, analog(
					"a", "AIN0", entry{"channel": ch.Key(), "disabled": true},
				))
				Expect(create(ctx, &t)).To(Succeed())
				Expect(retrieveChannel(ctx, ch.Key())).To(Equal(ch))
			})
		})
	})

	Describe("Units", func() {
		var dev device.Key
		BeforeEach(func(ctx SpecContext) {
			dev = createDevice(ctx, newIdentifier())
		})
		// pressure creates a scale from volts to unit.
		pressure := func(ctx SpecContext, unit string) scale.Key {
			GinkgoHelper()
			key := MustSucceed(scaletestutil.Create(ctx, db, scales, "V"))
			Expect(scaletestutil.Set(ctx, db, scales, key, unit, "scaled_unit")).
				To(Succeed())
			return key
		}
		unitAt := func(ctx SpecContext, t task.Task, path ...string) string {
			GinkgoHelper()
			return retrieveChannel(ctx, keyAt(t, "a", path...)).UnitText()
		}
		in := func(ctx SpecContext, unit string) channel.Channel {
			GinkgoHelper()
			return createChannel(ctx, inUnit(channel.Channel{}, unit))
		}
		// stated returns the unit that t gives the samples of the channel with key.
		stated := func(ctx SpecContext, t task.Task, key channel.Key) string {
			GinkgoHelper()
			return MustBeOK(
				lo.Find(MustSucceed(plan(ctx, t)), func(s task.ChannelSlot) bool {
					return lo.FromPtr(s.Channel) == key
				}),
			).Unit
		}

		It("Should make the channels in the units of the port and the scale", func(
			ctx SpecContext,
		) {
			t := readTask(dev, analog("a", "AIN0", entry{
				"scale": pressure(ctx, "bar"), "raw": entry{"channel": 0},
			}), analog("b", "AIN1"))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(unitAt(ctx, t, "channel")).To(Equal("bar"))
			Expect(unitAt(ctx, t, "raw", "channel")).To(Equal("V"))
			Expect(retrieveChannel(ctx, keyAt(t, "b", "channel")).UnitText()).
				To(Equal("V"))
		})

		It("Should make a channel whose first samples are in its unit", func(
			ctx SpecContext,
		) {
			t := readTask(dev, analog("a", "AIN0"))
			Expect(create(ctx, &t)).To(Succeed())
			made := retrieveChannel(ctx, keyAt(t, "a", "channel"))
			Expect(made.Unit).To(Equal(channel.UnlabeledUnit))
			Expect(made.Units).
				To(Equal(map[channel.UnitKey]string{channel.UnlabeledUnit: "V"}))
		})

		It("Should state the unit of the port for raw readings", func(ctx SpecContext) {
			sc := pressure(ctx, "bar")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return scales.NewWriter(tx).Apply(ctx, sc, scale.NewSetAction(
					scale.SetPayload{Path: []string{"raw_unit"}, Value: "signal"},
				))
			})).To(Succeed())
			t := readTask(dev, analog("a", "AIN0", entry{
				"scale": sc, "raw": entry{"channel": 0},
			}))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(unitAt(ctx, t, "raw", "channel")).To(Equal("V"))
		})

		It("Should move a channel, and keep the unit of its old samples", func(
			ctx SpecContext,
		) {
			held := in(ctx, "psi")
			t := readTask(dev, analog("a", "AIN0", entry{
				"channel": held.Key(), "scale": pressure(ctx, "bar"),
			}))
			Expect(create(ctx, &t)).To(Succeed())
			moved := retrieveChannel(ctx, held.Key())
			Expect(moved.UnitText()).To(Equal("bar"))
			Expect(moved.Units).To(HaveLen(2))
			Expect(moved.Units).To(HaveKeyWithValue(held.Unit, "psi"))
			By("Deploying again")
			MustSucceed(apply(ctx, t.Key))
			Expect(retrieveChannel(ctx, held.Key())).To(Equal(moved))
		})

		It("Should follow the scale at the next deploy only", func(ctx SpecContext) {
			sc := pressure(ctx, "bar")
			t := readTask(dev, analog("a", "AIN0", entry{"scale": sc}))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(scaletestutil.Set(ctx, db, scales, sc, "kPa", "scaled_unit")).
				To(Succeed())
			Expect(unitAt(ctx, t, "channel")).To(Equal("bar"))
			MustSucceed(apply(ctx, t.Key))
			Expect(unitAt(ctx, t, "channel")).To(Equal("kPa"))
		})

		It("Should correct the unit of the old samples when asked to", func(
			ctx SpecContext,
		) {
			sc := pressure(ctx, "psi")
			t := readTask(dev, analog("a", "AIN0", entry{"scale": sc}))
			Expect(create(ctx, &t)).To(Succeed())
			held := retrieveChannel(ctx, keyAt(t, "a", "channel"))
			Expect(scaletestutil.Set(ctx, db, scales, sc, "bar", "scaled_unit")).
				To(Succeed())
			changes := func(correct bool) channel.Changes {
				GinkgoHelper()
				var changes channel.Changes
				Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
					changes, err = svc.Changes(ctx, snap, []task.Key{t.Key}, correct)
					return err
				})).To(Succeed())
				Expect(changes).To(HaveLen(1))
				return changes
			}
			Expect(changes(false)[0].Moves()).To(BeTrue())
			Expect(changes(true)[0].Moves()).To(BeFalse())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).CorrectUnits().Apply(ctx, t.Key)
				return err
			})).To(Succeed())
			corrected := retrieveChannel(ctx, held.Key())
			Expect(corrected.Unit).To(Equal(held.Unit))
			Expect(corrected.Units).To(Equal(map[channel.UnitKey]string{
				held.Unit: "bar",
			}))
		})

		DescribeTable("Should keep the unit of a channel", func(
			ctx SpecContext,
			build func(ctx SpecContext, held channel.Key) task.Task,
		) {
			held := in(ctx, "psi")
			t := build(ctx, held.Key())
			Expect(create(ctx, &t)).To(Succeed())
			Expect(retrieveChannel(ctx, held.Key())).To(Equal(held))
			Expect(stated(ctx, t, held.Key())).To(BeEmpty())
		},
			Entry("of an input with no unit", func(
				ctx SpecContext, held channel.Key,
			) task.Task {
				return newTask(
					"modbus_read",
					createServer(ctx, uuid.New().String()),
					[]entry{{
						"key": "a", "type": "holding_register", "data_type": "float32",
						"channel": held,
					}},
				)
			}),
			Entry("of a scale with no unit", func(
				ctx SpecContext, held channel.Key,
			) task.Task {
				return readTask(createDevice(ctx, newIdentifier()), analog(
					"a", "AIN0", entry{"channel": held, "scale": pressure(ctx, "")},
				))
			}),
			Entry("that two outputs use in two units", func(
				ctx SpecContext, held channel.Key,
			) task.Task {
				return writeTask(
					createDevice(ctx, newIdentifier()),
					analog("a", "DAC0", entry{
						"cmd_channel": held, "scale": pressure(ctx, "bar"),
					}),
					analog("b", "DAC1", entry{"state_channel": held}),
				)
			}),
		)

		It("Should keep the unit of a channel that the task skips", func(
			ctx SpecContext,
		) {
			held := in(ctx, "psi")
			t := readTask(dev, analog("a", "AIN0", entry{
				"channel": held.Key(), "disabled": true,
			}))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(retrieveChannel(ctx, held.Key())).To(Equal(held))
		})

		It("Should convert the commands of an output, and move its state", func(
			ctx SpecContext,
		) {
			command, state := in(ctx, "psi"), in(ctx, "psi")
			t := writeTask(dev, analog("a", "DAC0", entry{
				"cmd_channel": command.Key(), "state_channel": state.Key(),
				"scale": pressure(ctx, "bar"),
			}))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(retrieveChannel(ctx, command.Key())).To(Equal(command))
			Expect(retrieveChannel(ctx, state.Key()).UnitText()).To(Equal("bar"))
			Expect(stated(ctx, t, command.Key())).To(Equal("bar"))
		})

		It("Should give a command channel its first unit", func(ctx SpecContext) {
			command := createChannel(ctx, channel.Channel{})
			t := writeTask(dev, analog(
				"a", "DAC0", entry{"cmd_channel": command.Key()},
			))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(unitAt(ctx, t, "cmd_channel")).To(Equal("V"))
		})

		It("Should refuse commands that do not convert to the output", func(
			ctx SpecContext,
		) {
			command := in(ctx, "psi")
			t := writeTask(dev, analog(
				"a", "DAC0", entry{"cmd_channel": command.Key()},
			))
			err := create(ctx, &t)
			Expect(err).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"channel "+command.Handle+" is in psi, but DAC0 takes V",
				)),
			))
			Expect(MustBeOK(errors.AsType[validate.PathError](err)).Path).
				To(Equal([]string{"config", "channels", "0", "cmd_channel"}))
		})

		It("Should give the unit of each slot in a plan", func(ctx SpecContext) {
			held, known, own := in(ctx, "psi"), in(ctx, "bar"), in(ctx, "kPa")
			t := readTask(dev, analog("a", "AIN0", entry{
				"channel": held.Key(), "scale": pressure(ctx, "bar"),
				"raw": entry{"channel": 0},
			}), analog("b", "AIN1", entry{
				"channel": known.Key(), "scale": pressure(ctx, "bar"),
			}), analog("c", "AIN2", entry{
				"channel": own.Key(), "scale": pressure(ctx, ""),
			}))
			store(ctx, &t)
			slots := MustSucceed(plan(ctx, t))
			Expect(slots).To(HaveLen(4))
			Expect(slots[0].Unit).To(Equal("bar"))
			// The channel never had the unit, so it has no key for it.
			Expect(slots[0].UnitKey).To(BeNil())
			Expect(slots[0].Channel).To(HaveValue(Equal(held.Key())))
			Expect(slots[1].Unit).To(Equal("V"))
			Expect(slots[1].Channel).To(BeNil())
			Expect(slots[2].Unit).To(Equal("bar"))
			Expect(slots[2].UnitKey).To(HaveValue(Equal(known.Unit)))
			// The task states no unit, so it writes in the one that the channel has.
			Expect(slots[3].Unit).To(BeEmpty())
			Expect(slots[3].UnitKey).To(HaveValue(Equal(own.Unit)))
			Expect(retrieveChannel(ctx, held.Key())).To(Equal(held))
		})

		It("Should state no unit when a channel cannot take its text", func(
			ctx SpecContext,
		) {
			ch := in(ctx, "psi")
			t := readTask(dev, analog("a", "AIN0", entry{
				"channel": ch.Key(), "scale": pressure(ctx, "bar\nabsolute"),
			}))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(stated(ctx, t, ch.Key())).To(BeEmpty())
			Expect(unitAt(ctx, t, "channel")).To(Equal("psi"))
		})

		It("Should give one key to a new unit of a command and state channel", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, channel.Channel{})
			t := writeTask(dev, analog("a", "DAC0", entry{
				"cmd_channel": ch.Key(), "state_channel": ch.Key(),
			}))
			store(ctx, &t)
			for _, slot := range MustSucceed(plan(ctx, t)) {
				Expect(slot.Unit).To(Equal("V"))
				Expect(slot.UnitKey).To(BeNil())
			}
		})

		Describe("AffectedBy", func() {
			// output returns a task that takes commands of ch in bar.
			output := func(ctx SpecContext, ch channel.Channel) task.Task {
				t := writeTask(dev, analog("a", "DAC0", entry{
					"cmd_channel": ch.Key(), "scale": pressure(ctx, "bar"),
				}))
				store(ctx, &t)
				return t
			}
			by := func(
				ctx SpecContext, deploy bool, changes ...channel.Change,
			) (programs []channel.AffectedProgram) {
				GinkgoHelper()
				Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
					programs, err = svc.AffectedBy(ctx, snap, changes, deploy)
					return err
				})).To(Succeed())
				return programs
			}
			affected := func(
				ctx SpecContext, changes ...channel.Change,
			) []channel.AffectedProgram {
				GinkgoHelper()
				return by(ctx, false, changes...)
			}
			correct := func(ch channel.Channel, unit string) channel.Channel {
				GinkgoHelper()
				return MustSucceed(channel.Reduce(ch, channel.NewLabelUnitAction(
					channel.LabelUnitPayload{Key: ch.Unit, Unit: unit},
				)))
			}

			const needsBar = "takes commands in bar, so its channel needs a unit that " +
				"converts to bar"

			DescribeTable("Should return an output whose commands change", func(
				ctx SpecContext, was, is, message string,
			) {
				ch := createChannel(ctx, channel.Channel{})
				if was != "" {
					ch = in(ctx, was)
				}
				next := inUnit(ch, is)
				if was != "" {
					next = correct(ch, is)
				}
				t := output(ctx, ch)
				Expect(
					affected(ctx, channel.Change{Prev: ch, Next: next}),
				).To(Equal([]channel.AffectedProgram{{
					Record:  task.ResourceID(t.Key),
					Name:    t.Name,
					Changes: []channel.ProgramChange{{Message: message}},
				}}))
			},
				Entry("with the first unit", "", "psi",
					"converts each command from psi to bar"),
				Entry("with a corrected unit", "psi", "kPa",
					"converts each command from kPa to bar"),
				Entry("with the unit of the output", "psi", "bar",
					"converts each command from psi to bar until this change"),
				Entry("with a corrected unit that did not convert", "°C", "bar",
					"skips each command, since °C does not convert to bar until this "+
						"change"),
			)

			DescribeTable("Should return an output that makes the Core refuse a unit",
				func(
					ctx SpecContext,
					was string,
					edit func(channel.Channel) channel.Channel,
					states bool,
					message string,
				) {
					ch := createChannel(ctx, channel.Channel{})
					if was != "" {
						ch = in(ctx, was)
					}
					t := writeTask(
						dev, digital("a", "DIO4", entry{"cmd_channel": ch.Key()}),
					)
					if states {
						t = output(ctx, ch)
					} else {
						store(ctx, &t)
					}
					Expect(
						affected(ctx, channel.Change{Prev: ch, Next: edit(ch)}),
					).To(Equal([]channel.AffectedProgram{{
						Record: task.ResourceID(t.Key),
						Name:   t.Name,
						Changes: []channel.ProgramChange{{
							Message: message, Blocking: true,
						}},
					}}))
				},
				Entry(
					"with a first unit",
					"",
					func(ch channel.Channel) channel.Channel { return inUnit(ch, "°C") },
					true,
					needsBar,
				),
				Entry(
					"with a corrected unit",
					"psi",
					func(ch channel.Channel) channel.Channel { return correct(ch, "°C") },
					true,
					needsBar,
				),
				Entry(
					"with a later unit",
					"psi",
					func(ch channel.Channel) channel.Channel { return inUnit(ch, "°C") },
					true,
					needsBar,
				),
				Entry(
					"with a later unit that it cannot convert to",
					"psi",
					func(ch channel.Channel) channel.Channel { return inUnit(ch, "bar") },
					false,
					"sends the numbers as they are, so the unit of its channel must not "+
						"change",
				),
			)

			It("Should return an output with several channels once", func(
				ctx SpecContext,
			) {
				a, b, c := in(ctx, "psi"), in(ctx, "psi"), in(ctx, "psi")
				scale := pressure(ctx, "bar")
				t := writeTask(
					dev,
					analog("a", "DAC0", entry{"cmd_channel": a.Key(), "scale": scale}),
					analog("b", "DAC1", entry{"cmd_channel": b.Key(), "scale": scale}),
					analog("c", "DAC2", entry{"cmd_channel": c.Key(), "scale": scale}),
				)
				store(ctx, &t)
				Expect(affected(ctx,
					channel.Change{Prev: a, Next: correct(a, "kPa")},
					channel.Change{Prev: b, Next: correct(b, "kPa")},
					channel.Change{Prev: c, Next: correct(c, "°C")},
				)).To(Equal([]channel.AffectedProgram{{
					Record: task.ResourceID(t.Key),
					Name:   t.Name,
					Changes: []channel.ProgramChange{
						{Message: "converts each command from kPa to bar"},
						{Message: needsBar, Blocking: true},
					},
				}}))
			})

			It("Should not return an output whose commands convert", func(
				ctx SpecContext,
			) {
				ch := in(ctx, "psi")
				output(ctx, ch)
				Expect(
					affected(ctx, channel.Change{Prev: ch, Next: inUnit(ch, "kPa")}),
				).
					To(BeEmpty())
			})

			It("Should not return an output that states no unit", func(
				ctx SpecContext,
			) {
				ch := in(ctx, "psi")
				t := writeTask(
					dev,
					digital("a", "DIO4", entry{"cmd_channel": ch.Key()}),
				)
				store(ctx, &t)
				Expect(
					affected(ctx, channel.Change{Prev: ch, Next: correct(ch, "bar")}),
				).
					To(BeEmpty())
			})

			It("Should return an input that states another unit, but not for a deploy",
				func(ctx SpecContext) {
					ch := in(ctx, "psi")
					t := readTask(dev, analog("a", "AIN0", entry{
						"channel": ch.Key(), "scale": pressure(ctx, "bar"),
					}))
					store(ctx, &t)
					c := channel.Change{Prev: ch, Next: inUnit(ch, "kPa")}
					Expect(by(ctx, false, c)).To(Equal([]channel.AffectedProgram{{
						Record: task.ResourceID(t.Key), Name: t.Name,
						Changes: []channel.ProgramChange{{
							Message: "sets the unit of its channel to bar, in its " +
								"scale or input",
							Blocking: true,
						}},
					}}))
					Expect(by(ctx, true, c)).To(BeEmpty())
					typed := ch
					typed.DataType = telem.Float64T
					Expect(
						affected(ctx, channel.Change{Prev: ch, Next: typed}),
					).To(BeEmpty())
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						Expect(svc.CheckUnit(ctx, tx, c, true)).To(Succeed())
						return svc.CheckUnit(ctx, tx, c, false)
					})).To(MatchError(provision.UnitTasksError{
						Sources: []resource.ID{task.ResourceID(t.Key)},
					}))
				},
			)

			It("Should return a task that writes the channel only while it runs", func(
				ctx SpecContext,
			) {
				ch := in(ctx, "psi")
				t := readTask(dev, digital("a", "DIO4", entry{"channel": ch.Key()}))
				store(ctx, &t)
				stopped := readTask(
					dev,
					digital("a", "DIO5", entry{"channel": ch.Key()}),
				)
				store(ctx, &stopped)
				c := channel.Change{Prev: ch, Next: inUnit(ch, "bar")}
				Expect(affected(ctx, c)).To(BeEmpty())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statuses.NewWriter(tx).Set(ctx, &task.Status{
						Owner:   new(task.ResourceID(t.Key)),
						Variant: status.VariantSuccess,
						Message: "Started task",
						Time:    telem.Now(),
						Details: task.StatusDetails{Running: true},
					})
				})).To(Succeed())
				Expect(affected(ctx, c)).To(Equal([]channel.AffectedProgram{{
					Record: task.ResourceID(t.Key), Name: t.Name,
					Changes: []channel.ProgramChange{{
						Message: "writes its channel now, so it must stop before the " +
							"unit changes",
						Blocking: true,
					}},
				}}))
			})

			It("Should not return an input that is off or cannot deploy yet", func(
				ctx SpecContext,
			) {
				ch, scale := in(ctx, "psi"), pressure(ctx, "bar")
				off := readTask(dev, analog("a", "AIN0", entry{
					"channel": ch.Key(), "scale": scale, "disabled": true,
				}))
				store(ctx, &off)
				unfinished := readTask(dev, analog("a", "AIN0", entry{
					"channel": ch.Key(), "scale": scale,
				}))
				delete(unfinished.Config, "device")
				store(ctx, &unfinished)
				Expect(
					affected(ctx, channel.Change{Prev: ch, Next: inUnit(ch, "kPa")}),
				).To(BeEmpty())
			})

			DescribeTable("Should treat an output that is off as one that is on", func(
				ctx SpecContext,
				entries func(ctx SpecContext, ch channel.Key) []entry,
				blocks bool,
			) {
				ch := in(ctx, "psi")
				t := writeTask(dev, entries(ctx, ch.Key())...)
				store(ctx, &t)
				programs := affected(
					ctx,
					channel.Change{Prev: ch, Next: inUnit(ch, "kPa")},
				)
				Expect(programs).To(HaveLen(lo.Ternary(blocks, 1, 0)))
			},
				Entry("that states a unit", func(
					ctx SpecContext, ch channel.Key,
				) []entry {
					return []entry{analog("a", "DAC0", entry{
						"cmd_channel": ch, "scale": pressure(ctx, "bar"),
						"disabled": true,
					})}
				}, false),
				Entry("beside one that is on, in another unit", func(
					ctx SpecContext, ch channel.Key,
				) []entry {
					return []entry{
						analog("a", "DAC0", entry{"cmd_channel": ch, "disabled": true}),
						analog("b", "DAC1", entry{
							"cmd_channel": ch, "scale": pressure(ctx, "bar"),
						}),
					}
				}, false),
				Entry("that states no unit", func(
					_ SpecContext, ch channel.Key,
				) []entry {
					return []entry{
						digital(
							"a",
							"DIO4",
							entry{"cmd_channel": ch, "disabled": true},
						),
					}
				}, true),
			)
		})
	})

	Describe("UnitTasksError", func() {
		a, b := task.ResourceID(uuid.New()), task.ResourceID(uuid.New())
		names := map[resource.ID]string{a: "PT Read", b: "Valve Write"}
		name := func(id resource.ID) string { return names[id] }

		DescribeTable("Describe",
			func(err provision.UnitTasksError, expected string) {
				Expect(err.Describe(name)).To(Equal(expected))
			},
			Entry("Should tell a person to stop the tasks that write the channel",
				provision.UnitTasksError{Running: []resource.ID{a, b}},
				"Stop each running task that writes the channel, change the unit, and "+
					"start it again: PT Read, Valve Write."),
			Entry("Should tell a person to take the channel out of output tasks",
				provision.UnitTasksError{Outputs: []resource.ID{b}},
				"Remove the channel from each task that sends it out, since the task "+
					"cannot use the new unit: Valve Write."),
			Entry(
				"Should tell a person where a task takes the unit from",
				provision.UnitTasksError{Sources: []resource.ID{a}},
				"Change the unit in the scale or the input of each task that sets it, then "+
					"deploy the task: PT Read.",
			),
			Entry("Should tell both",
				provision.UnitTasksError{
					Running: []resource.ID{a}, Outputs: []resource.ID{b},
				},
				"Stop each running task that writes the channel, change the unit, and "+
					"start it again: PT Read. Remove the channel from each task that sends "+
					"it out, since the task cannot use the new unit: "+
					"Valve Write."),
		)

		It("Should be a validation error that names the key of each task", func() {
			Expect(provision.UnitTasksError{Running: []resource.ID{a}}).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(a.String())),
			))
		})
	})

	Describe("Raw readings", func() {
		var (
			id  string
			dev device.Key
		)
		BeforeEach(func(ctx SpecContext) {
			id = newIdentifier()
			dev = createDevice(ctx, id)
		})
		// on is an entry whose raw readings are saved to a channel still to make.
		on := entry{"raw": entry{"channel": 0}}
		deploy := func(ctx SpecContext, ch channel.Channel) task.Task {
			GinkgoHelper()
			t := readTask(dev, analog("a", "AIN0", on, entry{"channel": ch.Key()}))
			Expect(create(ctx, &t)).To(Succeed())
			return t
		}

		It("Should make a raw channel beside the channel of the values", func(
			ctx SpecContext,
		) {
			p := createProject(ctx)
			ch := createChannel(ctx, channel.Channel{Group: createFolder(ctx, p)})
			t := readTask(dev, analog("a", "AIN0", on, entry{"channel": ch.Key()}))
			t.Project = p
			Expect(create(ctx, &t)).To(Succeed())
			raw := retrieveChannel(ctx, keyAt(t, "a", "raw", "channel"))
			Expect(raw.Handle).To(Equal(ch.Handle + "_raw"))
			Expect(raw.DataType).To(Equal(telem.Float32T))
			Expect(raw.Virtual).To(BeFalse())
			Expect(raw.Group).To(Equal(ch.Group))
			Expect(raw.Project).To(Equal(p))
		})

		It("Should make it beside a channel that the same deploy makes", func(
			ctx SpecContext,
		) {
			t := readTask(
				dev, analog("a", "AIN0", on, entry{"name": id + "_tank_scaled"}),
			)
			Expect(create(ctx, &t)).To(Succeed())
			Expect(retrieveChannel(ctx, keyAt(t, "a", "raw", "channel")).Handle).
				To(Equal(id + "_tank_raw"))
		})

		It("Should make a virtual raw channel for a virtual channel", func(
			ctx SpecContext,
		) {
			t := deploy(ctx, createChannel(ctx, channel.Channel{Virtual: true}))
			Expect(retrieveChannel(ctx, keyAt(t, "a", "raw", "channel")).Virtual).
				To(BeTrue())
		})

		// register returns a task that reads whole numbers from a register.
		register := func(ctx SpecContext, input, raw channel.Key) task.Task {
			GinkgoHelper()
			return newTask(
				"modbus_read",
				createServer(ctx, uuid.New().String()),
				[]entry{{
					"key": "a", "type": "holding_register", "data_type": "int16",
					"channel": input, "raw": entry{"channel": raw},
				}},
			)
		}

		It("Should save the readings of an integer channel with their fraction", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, channel.Channel{DataType: telem.Int16T})
			t := register(ctx, input.Key(), 0)
			Expect(create(ctx, &t)).To(Succeed())
			Expect(retrieveChannel(ctx, input.Key())).To(Equal(input))
			Expect(retrieveChannel(ctx, keyAt(t, "a", "raw", "channel")).DataType).
				To(Equal(telem.Float64T))
		})

		It("Should make the raw channel of decimals a float", func(ctx SpecContext) {
			integer := channel.Channel{DataType: telem.Int16T}
			input, raw := createChannel(ctx, integer), createChannel(ctx, integer)
			t := readTask(dev, analog("a", "AIN0", entry{
				"channel": input.Key(), "raw": entry{"channel": raw.Key()},
			}))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(keyAt(t, "a", "raw", "channel")).To(Equal(raw.Key()))
			raw = inUnit(raw, "V")
			raw.DataType = telem.Float32T
			Expect(retrieveChannel(ctx, raw.Key())).To(Equal(raw))
		})

		DescribeTable("Should keep a raw channel of the type of its input", func(
			ctx SpecContext,
			virtual bool,
		) {
			integer := channel.Channel{DataType: telem.Int16T, Virtual: virtual}
			input, raw := createChannel(ctx, integer), createChannel(ctx, integer)
			t := register(ctx, input.Key(), raw.Key())
			Expect(create(ctx, &t)).To(Succeed())
			Expect(keyAt(t, "a", "raw", "channel")).To(Equal(raw.Key()))
			Expect(retrieveChannel(ctx, raw.Key())).To(Equal(raw))
		},
			Entry("stored", false),
			Entry("virtual", true),
		)

		It("Should number the name when another channel has it", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, channel.Channel{})
			createChannel(ctx, channel.Channel{Handle: ch.Handle + "_raw"})
			t := deploy(ctx, ch)
			Expect(retrieveChannel(ctx, keyAt(t, "a", "raw", "channel")).Handle).
				To(Equal(ch.Handle + "_raw_2"))
		})

		It("Should make none for an input that does not save its readings", func(
			ctx SpecContext,
		) {
			t := readTask(dev, analog("a", "AIN0"))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(countNamed(ctx, id+"_ain0_raw")).To(BeZero())
		})
	})

	Describe("The folder in a name", func() {
		var (
			id   string
			dev  device.Key
			unit *project.Key
		)
		BeforeEach(func(ctx SpecContext) {
			id = newIdentifier()
			dev, unit = createDevice(ctx, id), createProject(ctx)
		})
		inProject := func(t task.Task) task.Task {
			t.Project = unit
			return t
		}
		path := func(ctx SpecContext, key channel.Key) string {
			GinkgoHelper()
			return channel.PathTexts(MustSucceed(channel.Paths(
				ctx, db, []channel.Channel{retrieveChannel(ctx, key)},
			)))[0]
		}

		It("Should put a new channel in a folder that exists", func(ctx SpecContext) {
			folder := createFolder(ctx, unit)
			at := retrieveFolder(ctx, folder).Handle
			t := inProject(readTask(
				dev,
				analog("a", "AIN0", entry{"name": at + ".level"}),
				analog("b", "AIN2", entry{"name": at + "."}),
			))
			Expect(create(ctx, &t)).To(Succeed())
			a := retrieveChannel(ctx, keyAt(t, "a", "channel"))
			b := retrieveChannel(ctx, keyAt(t, "b", "channel"))
			Expect(
				[]string{a.Handle, b.Handle},
			).To(Equal([]string{"level", id + "_ain2"}))
			Expect([]*group.Key{a.Group, b.Group}).
				To(Equal([]*group.Key{folder, folder}))
			Expect(a.Project).To(Equal(unit))
		})

		It("Should make each folder that is missing once, in the project", func(
			ctx SpecContext,
		) {
			t := inProject(readTask(
				dev,
				analog("a", "AIN0", entry{"name": "engine.fuel.level"}),
				analog("b", "AIN2", entry{"name": "engine.fuel.level"}),
				analog("c", "AIN4", entry{"name": "engine.ox.level"}),
			))
			Expect(create(ctx, &t)).To(Succeed())
			a := retrieveChannel(ctx, keyAt(t, "a", "channel"))
			b := retrieveChannel(ctx, keyAt(t, "b", "channel"))
			c := retrieveChannel(ctx, keyAt(t, "c", "channel"))
			Expect([]string{a.Handle, b.Handle, c.Handle}).
				To(Equal([]string{"level", "level_2", "level"}))
			Expect(a.Group).To(Equal(b.Group))
			fuel, ox := retrieveFolder(ctx, a.Group), retrieveFolder(ctx, c.Group)
			Expect([]string{fuel.Name, ox.Name}).To(Equal([]string{"fuel", "ox"}))
			Expect(fuel.Parent).To(Equal(ox.Parent))
			engine := retrieveFolder(
				ctx,
				new(MustSucceed(group.KeyFromResourceID(*fuel.Parent))),
			)
			Expect(engine.Name).To(Equal("engine"))
			Expect(engine.Parent).To(Equal(new(project.ResourceID(*unit))))
		})

		It(
			"Should give the last name as handle and name, in a folder by its handle",
			func(
				ctx SpecContext,
			) {
				folder := createFolder(ctx, unit)
				at := retrieveFolder(ctx, folder).Handle
				t := inProject(readTask(
					dev,
					analog("a", "AIN0", entry{"name": at + ".Pressure (bar)"}),
					analog("b", "AIN2", entry{"name": strings.ToUpper(at) + ".level"}),
				))
				Expect(create(ctx, &t)).To(Succeed())
				a := retrieveChannel(ctx, keyAt(t, "a", "channel"))
				Expect(a.Handle).To(Equal("pressure_bar"))
				Expect(a.Name).To(Equal("Pressure (bar)"))
				b := retrieveChannel(ctx, keyAt(t, "b", "channel"))
				Expect([]*group.Key{a.Group, b.Group}).
					To(Equal([]*group.Key{folder, folder}))
			},
		)

		It(
			"Should make one folder for two texts of one handle, and find it again",
			func(
				ctx SpecContext,
			) {
				t := inProject(readTask(
					dev,
					analog("a", "AIN0", entry{"name": "Fuel tank.level"}),
					analog("b", "AIN2", entry{"name": "fuel_tank.level"}),
				))
				store(ctx, &t)
				names := lo.Map(
					MustSucceed(plan(ctx, t)),
					func(s task.ChannelSlot, _ int) string { return s.Name },
				)
				Expect(
					names,
				).To(Equal([]string{"fuel_tank.level", "fuel_tank.level_2"}))
				after := MustSucceed(apply(ctx, t.Key))
				a := retrieveChannel(ctx, keyAt(after, "a", "channel"))
				b := retrieveChannel(ctx, keyAt(after, "b", "channel"))
				Expect(a.Group).To(Equal(b.Group))
				folder := retrieveFolder(ctx, a.Group)
				Expect(folder.Handle).To(Equal("fuel_tank"))
				Expect(folder.Name).To(Equal("Fuel tank"))
				next := inProject(readTask(
					dev, analog("c", "AIN4", entry{"name": "Fuel tank.temp"}),
				))
				Expect(create(ctx, &next)).To(Succeed())
				Expect(retrieveChannel(ctx, keyAt(next, "c", "channel")).Group).
					To(Equal(a.Group))
			},
		)

		It("Should not split the default name of an integration", func(
			ctx SpecContext,
		) {
			t := newTask("modbus_read", createServer(ctx, id+".Rig"), []entry{{
				"key": "a", "type": "holding_register", "data_type": "int16",
			}})
			Expect(create(ctx, &t)).To(Succeed())
			made := retrieveChannel(ctx, keyAt(t, "a", "channel"))
			Expect(made.Handle).To(HavePrefix(id + "_rig_"))
			Expect(made.Name).To(HavePrefix(id + "_Rig_"))
			Expect(made.Group).To(BeNil())
		})

		It("Should make a missing folder in a folder that exists", func(
			ctx SpecContext,
		) {
			folder := createFolder(ctx, unit)
			t := inProject(readTask(dev, analog("a", "AIN0", entry{
				"name": retrieveFolder(ctx, folder).Handle + ".fuel.level",
			})))
			Expect(create(ctx, &t)).To(Succeed())
			made := retrieveFolder(
				ctx, retrieveChannel(ctx, keyAt(t, "a", "channel")).Group,
			)
			Expect(made.Name).To(Equal("fuel"))
			Expect(made.Parent).To(Equal(new(group.ResourceID(*folder))))
		})

		It("Should use a global folder for a task in a project", func(
			ctx SpecContext,
		) {
			folder := createFolder(ctx, nil)
			t := inProject(readTask(dev, analog("a", "AIN0", entry{
				"name": retrieveFolder(ctx, folder).Handle + ".level",
			})))
			Expect(create(ctx, &t)).To(Succeed())
			made := retrieveChannel(ctx, keyAt(t, "a", "channel"))
			Expect(made.Group).To(Equal(folder))
			Expect(made.Project).To(BeNil())
		})

		It("Should put the folder of a task with no project at the top", func(
			ctx SpecContext,
		) {
			top := "f" + uuid.New().String()[:8]
			t := readTask(dev, analog("a", "AIN0", entry{"name": top + ".level"}))
			Expect(create(ctx, &t)).To(Succeed())
			made := retrieveChannel(ctx, keyAt(t, "a", "channel"))
			Expect(made.Project).To(BeNil())
			folder := retrieveFolder(ctx, made.Group)
			Expect(folder.Name).To(Equal(top))
			Expect(folder.Parent).To(BeNil())
		})

		It("Should make a folder in each of two projects", func(ctx SpecContext) {
			made := func(p *project.Key) channel.Channel {
				GinkgoHelper()
				t := readTask(dev, analog("a", "AIN0", entry{"name": "engine.level"}))
				t.Project = p
				Expect(create(ctx, &t)).To(Succeed())
				return retrieveChannel(ctx, keyAt(t, "a", "channel"))
			}
			other := createProject(ctx)
			a, b := made(unit), made(other)
			Expect([]string{a.Handle, b.Handle}).To(Equal([]string{"level", "level"}))
			Expect([]*project.Key{a.Project, b.Project}).
				To(Equal([]*project.Key{unit, other}))
			Expect(a.Group).ToNot(Equal(b.Group))
		})

		It("Should refuse a global folder with the name of one in a project", func(
			ctx SpecContext,
		) {
			t := readTask(dev, analog("a", "AIN0", entry{
				"name": retrieveFolder(ctx, createFolder(ctx, unit)).Handle + ".level",
			}))
			Expect(create(ctx, &t)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("config.channels.0.name")),
			))
		})

		It("Should put a name with no folder at the Core-wide top level", func(
			ctx SpecContext,
		) {
			t := inProject(readTask(
				dev,
				analog("a", "AIN0", entry{"name": id + "_level"}),
				analog("b", "AIN2"),
			))
			Expect(create(ctx, &t)).To(Succeed())
			a := retrieveChannel(ctx, keyAt(t, "a", "channel"))
			b := retrieveChannel(ctx, keyAt(t, "b", "channel"))
			Expect([]string{a.Handle, b.Handle}).
				To(Equal([]string{id + "_level", id + "_ain2"}))
			Expect([]*group.Key{a.Group, b.Group}).To(Equal([]*group.Key{nil, nil}))
			Expect([]*project.Key{a.Project, b.Project}).
				To(Equal([]*project.Key{nil, nil}))
		})

		It("Should number only a name that its own folder holds", func(
			ctx SpecContext,
		) {
			other := createProject(ctx)
			nameIn := func(p *project.Key) string {
				GinkgoHelper()
				t := readTask(dev, analog("a", "AIN0", entry{"name": "engine."}))
				t.Project = p
				Expect(create(ctx, &t)).To(Succeed())
				return path(ctx, keyAt(t, "a", "channel"))
			}
			Expect(nameIn(unit)).To(Equal("engine." + id + "_ain0"))
			Expect(nameIn(other)).To(Equal("engine." + id + "_ain0"))
			Expect(nameIn(unit)).To(Equal("engine." + id + "_ain0_2"))
		})

		It(
			"Should number raw readings past a name that a path takes in their folder",
			func(
				ctx SpecContext,
			) {
				t := inProject(readTask(dev))
				folder := createFolder(ctx, unit)
				at := retrieveFolder(ctx, folder).Handle
				held := createChannel(
					ctx,
					channel.Channel{Handle: "level", Group: folder},
				)
				t.Config["channels"] = []entry{
					analog("a", "AIN0", entry{"name": at + ".level_raw"}),
					analog("b", "AIN2", entry{
						"channel": held.Key(), "raw": entry{"channel": 0},
					}),
				}
				Expect(create(ctx, &t)).To(Succeed())
				made := lo.Map([]channel.Key{
					keyAt(t, "a", "channel"), keyAt(t, "b", "raw", "channel"),
				}, func(k channel.Key, _ int) string { return path(ctx, k) })
				Expect(made).To(Equal([]string{at + ".level_raw", at + ".level_raw_2"}))
			},
		)

		It("Should put raw readings and both channels of an output there", func(
			ctx SpecContext,
		) {
			read := inProject(readTask(dev, analog("a", "AIN0", entry{
				"name": "engine.level", "raw": entry{"channel": 0},
			})))
			Expect(create(ctx, &read)).To(Succeed())
			level := retrieveChannel(ctx, keyAt(read, "a", "channel"))
			raw := retrieveChannel(ctx, keyAt(read, "a", "raw", "channel"))
			Expect(raw.Handle).To(Equal("level_raw"))
			Expect(raw.Group).To(Equal(level.Group))
			write := inProject(writeTask(dev, digital("a", "DIO4", entry{
				"cmd_channel_name":   "engine.vent_cmd",
				"state_channel_name": "vent.open",
			})))
			Expect(create(ctx, &write)).To(Succeed())
			cmd := retrieveChannel(ctx, keyAt(write, "a", "cmd_channel"))
			state := retrieveChannel(ctx, keyAt(write, "a", "state_channel"))
			Expect(cmd.Group).To(Equal(level.Group))
			Expect(retrieveFolder(ctx, state.Group).Name).To(Equal("vent"))
		})

		It("Should make no folder for a disabled entry or a held channel", func(
			ctx SpecContext,
		) {
			held := createChannel(ctx, channel.Channel{})
			t := inProject(readTask(
				dev,
				analog("a", "AIN0", entry{"name": "engine.level", "disabled": true}),
				analog("b", "AIN2", entry{
					"name": "engine.level", "channel": held.Key(),
				}),
			))
			Expect(create(ctx, &t)).To(Succeed())
			Expect(keyAt(t, "b", "channel")).To(Equal(held.Key()))
			Expect(retrieveChannel(ctx, held.Key()).Group).To(BeNil())
			Expect(groups.NewRetrieve().
				Where(group.MatchParents(project.ResourceID(*unit))).
				Exists(ctx, db)).To(BeFalse())
		})

		DescribeTable("Should make nothing for a path that no folder can have",
			func(ctx SpecContext, second, field, message string) {
				t := inProject(readTask(
					dev,
					analog("a", "AIN0", entry{"name": "engine.level"}),
					analog("b", "AIN2", entry{"name": second}),
				))
				Expect(create(ctx, &t)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field)),
					MatchError(ContainSubstring(message)),
				))
				Expect(groups.NewRetrieve().
					Where(group.MatchParents(project.ResourceID(*unit))).
					Exists(ctx, db)).To(BeFalse())
			},
			Entry("an empty folder", "engine..level",
				"config.channels.1.name", "a folder in 'engine..' has no name"),
			Entry("no folder before the '.'", ".level",
				"config.channels.1.name", "a folder in '.' has no name"),
			Entry("a folder with no letter or digit", "engine.!!!.level",
				"config.channels.1.name", "has no letter or digit"),
			Entry("the path of a new channel", "engine.level.top",
				"config.channels.0.name", "handle level already exists"),
		)

		It("Should refuse a folder with the path of a channel", func(ctx SpecContext) {
			taken := createChannel(ctx, channel.Channel{Project: unit})
			t := inProject(readTask(
				dev, analog("a", "AIN0", entry{"name": taken.Handle + ".level"}),
			))
			Expect(create(ctx, &t)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("config.channels.0.name")),
			))
		})

		It("Should plan the path that the next deploy makes, and write nothing", func(
			ctx SpecContext,
		) {
			t := inProject(readTask(
				dev,
				analog("a", "AIN0", entry{
					"name": "engine.fuel.", "raw": entry{"channel": 0},
				}),
				analog("b", "AIN2", entry{"name": "engine.fuel." + id + "_AIN0"}),
				analog("c", "AIN4", entry{"name": id + "_AIN0"}),
			))
			store(ctx, &t)
			names := lo.Map(
				MustSucceed(plan(ctx, t)),
				func(s task.ChannelSlot, _ int) string { return s.Name },
			)
			Expect(names).To(Equal([]string{
				"engine.fuel." + id + "_ain0",
				"engine.fuel." + id + "_ain0_raw",
				"engine.fuel." + id + "_ain0_2",
				id + "_ain0",
			}))
			Expect(groups.NewRetrieve().
				Where(group.MatchParents(project.ResourceID(*unit))).
				Exists(ctx, db)).To(BeFalse())
			after := MustSucceed(apply(ctx, t.Key))
			Expect([]string{
				path(ctx, keyAt(after, "a", "channel")),
				path(ctx, keyAt(after, "a", "raw", "channel")),
				path(ctx, keyAt(after, "b", "channel")),
				path(ctx, keyAt(after, "c", "channel")),
			}).To(Equal(names))
		})
	})

	Describe("Changes", func() {
		changes := func(
			ctx SpecContext, keys ...task.Key,
		) (changes channel.Changes, err error) {
			err = db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
				changes, err = svc.Changes(ctx, snap, keys, false)
				return err
			})
			return changes, err
		}
		whole := func(ctx SpecContext) channel.Channel {
			GinkgoHelper()
			return createChannel(ctx, channel.Channel{DataType: telem.Int16T})
		}
		// input stores a task that reads decimals into ch.
		input := func(ctx SpecContext, ch channel.Channel, more ...entry) task.Task {
			GinkgoHelper()
			t := readTask(createDevice(ctx, newIdentifier()), append(
				[]entry{analog("a", "AIN0", entry{"channel": ch.Key()})}, more...,
			)...)
			store(ctx, &t)
			return t
		}

		It("Should give the channels of each task whose type changes", func(
			ctx SpecContext,
		) {
			first, second := whole(ctx), whole(ctx)
			kept := createChannel(ctx, inUnit(channel.Channel{}, "V"))
			got := MustSucceed(changes(ctx,
				input(ctx, first, analog("b", "AIN1", entry{"channel": kept.Key()}),
					analog("c", "AIN2")).Key,
				input(ctx, second).Key,
			))
			Expect(got.Keys()).To(ConsistOf(first.Key(), second.Key()))
			for _, c := range got {
				Expect(c.Prev.DataType).To(Equal(telem.Int16T))
				Expect(c.Next.DataType).To(Equal(telem.Float32T))
			}
			Expect(retrieveChannel(ctx, first.Key())).To(Equal(first))
		})

		It("Should give none for a task that a deploy refuses", func(ctx SpecContext) {
			ch := whole(ctx)
			t := input(ctx, ch, analog("b", "AIN1", entry{"channel": ch.Key()}))
			Expect(apply(ctx, t.Key)).Error().To(MatchError(validate.ErrValidation))
			Expect(changes(ctx, t.Key)).To(BeEmpty())
		})

		It("Should fail for a task that does not exist", func(ctx SpecContext) {
			Expect(changes(ctx, uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Slots", func() {
		It(
			"Should return none for a task that cannot deploy yet",
			func(ctx SpecContext) {
				t := readTask(createDevice(ctx, newIdentifier()), analog("a", "AIN0"))
				delete(t.Config, "device")
				store(ctx, &t)
				Expect(plan(ctx, t)).To(BeEmpty())
			},
		)

		It("Should give the names that the next deploy takes, and write nothing", func(
			ctx SpecContext,
		) {
			id := newIdentifier()
			createChannel(ctx, channel.Channel{Handle: id + "_ain0"})
			t := readTask(
				createDevice(ctx, id),
				analog("a", "AIN0", entry{"raw": entry{"channel": 0}}),
				digital("b", "DIO4"),
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return tasks.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			slots := MustSucceed(plan(ctx, t))
			Expect(slots).To(HaveLen(3))
			Expect(
				slots[0].Path,
			).To(Equal([]string{"config", "channels", "a", "channel"}))
			Expect(slots[1].Path).
				To(Equal([]string{"config", "channels", "a", "raw", "channel"}))
			Expect(slots[0].Accepts).ToNot(ContainElement(telem.Uint8T))
			Expect(slots[2].Accepts).To(ContainElements(telem.Uint8T, telem.Float32T))
			names := []string{slots[0].Name, slots[1].Name, slots[2].Name}
			Expect(names).
				To(Equal([]string{id + "_ain0_2", id + "_ain0_2_raw", id + "_dio4"}))
			Expect(countNamed(ctx, names...)).To(BeZero())

			after := MustSucceed(apply(ctx, t.Key))
			Expect(retrieveChannel(ctx, keyAt(after, "a", "channel")).Handle).
				To(Equal(names[0]))
			Expect(retrieveChannel(ctx, keyAt(after, "a", "raw", "channel")).Handle).
				To(Equal(names[1]))
			for _, s := range MustSucceed(plan(ctx, after)) {
				Expect(s.Name).To(BeEmpty())
			}
		})

		It("Should give the slots of a task that its deploy refuses", func(
			ctx SpecContext,
		) {
			id := newIdentifier()
			key := createChannel(ctx, channel.Channel{}).Key()
			t := readTask(
				createDevice(ctx, id),
				analog("a", "AIN0", entry{"channel": key}),
				analog("b", "AIN2", entry{"channel": key}),
				analog("c", "AIN4"),
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return tasks.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			slots := MustSucceed(plan(ctx, t))
			Expect(slots).To(HaveLen(3))
			Expect(slots[0].Accepts).To(ContainElement(telem.Float32T))
			Expect(slots[1].Accepts).To(ContainElement(telem.Float32T))
			Expect(slots[2].Name).To(Equal(id + "_ain4"))
			Expect(apply(ctx, t.Key)).Error().To(MatchError(validate.ErrValidation))
		})

		// answer is what a slot says of its channel.
		type answer struct {
			name     string
			dataType telem.DataType
		}
		answers := func(ctx SpecContext, t task.Task) []answer {
			GinkgoHelper()
			return lo.Map(
				MustSucceed(plan(ctx, t)),
				func(s task.ChannelSlot, _ int) answer {
					return answer{s.Name, lo.FromPtr(s.DataType)}
				},
			)
		}

		It("Should say what each slot has after the deploy", func(ctx SpecContext) {
			id := newIdentifier()
			hold := func(dataType telem.DataType) entry {
				return entry{
					"channel": createChannel(
						ctx,
						channel.Channel{DataType: dataType},
					).Key(),
				}
			}
			off := entry{"disabled": true}
			t := readTask(
				createDevice(ctx, id),
				analog("new", "AIN0"),
				analog("kept", "AIN1", hold(telem.Float64T)),
				analog("changed", "AIN2", hold(telem.Int16T)),
				analog("refused", "AIN3", hold(telem.StringT)),
				analog("off, held", "AIN4", hold(telem.Int16T), off),
				analog("off", "AIN5", off),
			)
			store(ctx, &t)
			Expect(answers(ctx, t)).To(Equal([]answer{
				{id + "_ain0", telem.Float32T},
				{"", telem.Float64T},
				{"", telem.Float32T},
				{"", telem.StringT},
				{"", telem.Int16T},
				{id + "_ain5", ""},
			}))
		})

		It("Should say what is known of an entry that is not ready", func(
			ctx SpecContext,
		) {
			held := createChannel(ctx, channel.Channel{DataType: telem.Float64T})
			typed := "c" + uuid.New().String()[:8]
			t := task.Task{
				Name: uuid.New().String(),
				Type: "ni_analog_read",
				Config: msgpack.EncodedJSON{"channels": []entry{
					{"key": "a", "type": "ai_voltage", "raw": entry{"channel": 0}},
					{
						"key": "b", "type": "ai_voltage", "name": typed,
						"raw": entry{"channel": 0},
					},
					{"key": "c", "type": "ai_voltage", "channel": held.Key()},
				}},
			}
			store(ctx, &t)
			Expect(answers(ctx, t)).To(Equal([]answer{
				{}, {}, {name: typed}, {name: typed + "_raw"}, {"", telem.Float64T},
			}))
			Expect(apply(ctx, t.Key)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("config.channels.0.device: choose a device"),
				),
			))
		})

		It("Should number the names of disabled entries after the others", func(
			ctx SpecContext,
		) {
			id := newIdentifier()
			off := entry{"disabled": true, "raw": entry{"channel": 0}}
			t := readTask(
				createDevice(ctx, id),
				analog("a", "AIN0", off),
				analog("b", "AIN0"),
				analog("c", "AIN0", off),
			)
			store(ctx, &t)
			Expect(answers(ctx, t)).To(Equal([]answer{
				{name: id + "_ain0_2"},
				{name: id + "_ain0_2_raw"},
				{id + "_ain0", telem.Float32T},
				{name: id + "_ain0_2"},
				{name: id + "_ain0_2_raw"},
			}))
			after := MustSucceed(apply(ctx, t.Key))
			Expect(retrieveChannel(ctx, keyAt(after, "b", "channel")).Handle).
				To(Equal(id + "_ain0"))
		})

		It("Should give each slot of one channel the type that the last one sets", func(
			ctx SpecContext,
		) {
			held := createChannel(ctx, channel.Channel{DataType: telem.Int16T}).Key()
			t := readTask(
				createDevice(ctx, newIdentifier()),
				digital("a", "DIO4", entry{"channel": held}),
				analog("b", "AIN0", entry{"channel": held}),
			)
			store(ctx, &t)
			Expect(answers(ctx, t)).To(Equal([]answer{
				{"", telem.Float32T}, {"", telem.Float32T},
			}))
		})

		It("Should give no names to slots whose path is not valid", func(
			ctx SpecContext,
		) {
			t := readTask(
				createDevice(ctx, newIdentifier()),
				analog("a", "AIN0", entry{"name": "bad..temp"}),
				analog("b", "AIN1", entry{"name": "bad..level", "disabled": true}),
			)
			store(ctx, &t)
			Expect(answers(ctx, t)).To(Equal([]answer{{}, {}}))
		})

		It("Should plan the edit of a transaction, with the key of each channel", func(
			ctx SpecContext,
		) {
			id := newIdentifier()
			held := createChannel(ctx, channel.Channel{}).Key()
			t := readTask(createDevice(ctx, id), analog("a", "AIN0"))
			store(ctx, &t)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				MustSucceed(tasks.NewWriter(tx).Apply(ctx, t.Key, setAt([]entry{
					analog("a", "AIN0", entry{"channel": held}), analog("b", "AIN1"),
				}, "channels")))
				var edited task.Task
				Expect(tasks.NewRetrieve().Where(task.MatchKeys(t.Key)).Entry(&edited).
					Exec(ctx, tx)).To(Succeed())
				planned := MustSucceed(svc.Slots(ctx, tx, edited))
				Expect(planned).To(HaveLen(2))
				Expect(planned[0].Channel).To(HaveValue(Equal(held)))
				Expect(planned[0].Name).To(BeEmpty())
				Expect(planned[1].Channel).To(BeNil())
				Expect(planned[1].Name).To(Equal(id + "_ain1"))
				return nil
			})).To(Succeed())
		})
	})
})
