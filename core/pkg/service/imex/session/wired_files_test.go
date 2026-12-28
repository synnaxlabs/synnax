// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"encoding/json/v2"
	"fmt"
	"regexp"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	labjack "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	logix "github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	ni "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	opcua "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// bench is a Core with a project that holds two channels.
type bench struct {
	core
	proj project.Key
	// speed and flow are the channels "pump_speed" and "pump_flow".
	speed, flow channel.Key
}

func openBench(ctx SpecContext) bench {
	GinkgoHelper()
	b := bench{core: openCore(ctx)}
	b.proj = b.createProject(ctx, "Fridge").Key
	create := func(name string) channel.Key {
		ch := channel.Channel{
			Name: name, DataType: telem.Float32T, Virtual: true, Project: &b.proj,
		}
		b.write(ctx, func(tx gorp.Tx) error {
			return b.Channel.NewWriter(tx).Create(ctx, &ch)
		})
		return ch.Key()
	}
	b.speed, b.flow = create("pump_speed"), create("pump_flow")
	return b
}

// text returns the text of the one file of the records of t in the project.
func (b bench) text(ctx SpecContext, t resource.Type) string {
	GinkgoHelper()
	files := texts(b.files(ctx, project.ResourceID(b.proj), nil, t))
	Expect(files).To(HaveLen(1))
	return lo.Values(files)[0]
}

func (b bench) apply(ctx SpecContext, text string) {
	GinkgoHelper()
	b.write(ctx, func(tx gorp.Tx) error {
		_, err := session.ApplyImport(
			ctx, b.ImEx, b.Channel, b.Resource, tx,
			session.File{Text: text, Tree: true, Options: imex.ImportOptions{
				Parent: project.ResourceID(b.proj),
				Rack:   coreRack.ResourceID(),
				Allows: func(access.Action, resource.ID) bool { return true },
			}},
			impact.ApplyOptions{},
		)
		return err
	})
}

func (b bench) createTask(ctx SpecContext, typ string, config msgpack.EncodedJSON) {
	GinkgoHelper()
	b.write(ctx, func(tx gorp.Tx) error {
		return b.Task.NewWriter(tx).Create(ctx, &task.Task{
			Name:    "DAQ",
			Type:    typ,
			Project: &b.proj,
			Rack:    new(coreRack),
			Config:  config,
		})
	})
}

// task returns the one task of the project.
func (b bench) task(ctx SpecContext) (t task.Task) {
	GinkgoHelper()
	Expect(b.Task.NewRetrieve().
		Where(task.MatchProjects(b.proj)).
		Entry(&t).
		Exec(ctx, b.db)).To(Succeed())
	return t
}

// whole returns the text of the file that holds only the task, with each channel.
func (b bench) whole(ctx SpecContext) string {
	GinkgoHelper()
	env := MustSucceed(session.NewExport(ctx, b.ImEx, b.Channel, b.db, nil).
		Export(task.ResourceID(b.task(ctx).Key)))
	return string(MustSucceed(json.Marshal(env)))
}

func (b bench) warnings(ctx SpecContext) []status.Status[any] {
	GinkgoHelper()
	var all []status.Status[any]
	Expect(b.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, b.db)).To(Succeed())
	return lo.Filter(all, func(s status.Status[any], _ int) bool {
		return s.Message == "Imported a task without some of its channels"
	})
}

// entries returns the config of a task that uses the device with key.
func entries(key uuid.UUID, channels ...map[string]any) msgpack.EncodedJSON {
	return msgpack.EncodedJSON{
		"device": key.String(), "channels": lo.ToAnySlice(channels),
	}
}

func (b bench) labJack(ctx SpecContext, ports labjack.T7Ports) labjack.Device {
	GinkgoHelper()
	d := defaults.Fill(labjack.Device{
		Rack:       coreRack,
		Name:       "T7",
		Project:    &b.proj,
		Serial:     470010001,
		Connection: labjack.ConnectionUSB,
		Model:      labjack.ModelT7,
		Ports:      labjack.Ports{Variant: ports},
	})
	b.write(ctx, func(tx gorp.Tx) error {
		return b.LabJack.Devices.NewWriter(tx).Create(ctx, &d)
	})
	return d
}

func (b bench) labJackRead(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	d := b.labJack(ctx, labjack.T7Ports{
		AnalogInput:  map[labjack.T7AnalogInputPort]channel.Key{"AIN0": b.speed},
		DigitalInput: map[labjack.T7DigitalPort]channel.Key{"DIO4": b.flow},
	})
	return entries(d.Key, map[string]any{
		"key": "a", "type": "thermocouple", "port": "AIN0", "channel": b.speed,
	}, map[string]any{
		"key": "b", "type": "digital", "port": "DIO4", "channel": b.flow,
	})
}

func (b bench) labJackWrite(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	d := b.labJack(ctx, labjack.T7Ports{
		DigitalOutput: map[labjack.T7DigitalPort]channel.CommandStatePair{
			"DIO5": {Command: b.speed, State: &b.flow},
		},
	})
	return entries(d.Key, map[string]any{
		"key": "a", "type": "digital", "port": "DIO5",
		"cmd_channel": b.speed, "state_channel": b.flow,
	})
}

// ni creates an NI device after set changes it, and returns a config with its key in
// each of channels.
func (b bench) ni(
	ctx SpecContext, set func(*ni.Device), channels ...map[string]any,
) msgpack.EncodedJSON {
	GinkgoHelper()
	d := defaults.Fill(ni.Device{
		Rack:         coreRack,
		Name:         "Module",
		Project:      &b.proj,
		Serial:       new("01A2B3C5"),
		ResourceName: "Dev1",
		Model:        "USB-6289",
	})
	set(&d)
	b.write(ctx, func(tx gorp.Tx) error {
		return b.NI.Devices.NewWriter(tx).Create(ctx, &d)
	})
	for i, ch := range channels {
		ch["key"], ch["device"] = string(rune('a'+i)), d.Key.String()
	}
	return msgpack.EncodedJSON{"channels": lo.ToAnySlice(channels)}
}

func (b bench) niAnalogRead(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	return b.ni(ctx, func(d *ni.Device) {
		d.AnalogInput.Channels = map[uint16]channel.Key{3: b.speed}
		d.AnalogInput.Temperature = &b.flow
	},
		map[string]any{"type": "ai_voltage", "port": 3, "channel": b.speed},
		map[string]any{"type": "ai_temp_builtin", "channel": b.flow},
	)
}

func (b bench) niAnalogWrite(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	return b.ni(ctx, func(d *ni.Device) {
		d.AnalogOutput = map[uint16]ni.AnalogOutputChannels{
			1: {Command: &b.speed, State: &b.flow},
		}
	}, map[string]any{
		"type": "ao_voltage", "port": 1,
		"cmd_channel": b.speed, "state_channel": b.flow,
	})
}

func (b bench) niCounterRead(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	return b.ni(ctx, func(d *ni.Device) {
		d.CounterInput = map[uint16]ni.CounterInputChannels{0: {Channel: &b.speed}}
	}, map[string]any{"type": "ci_edge_count", "port": 0, "channel": b.speed})
}

func (b bench) niDigitalRead(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	return b.ni(ctx, func(d *ni.Device) {
		d.DigitalInput = map[uint16]ni.DigitalInputChannels{
			0: {Lines: map[uint8]channel.Key{4: b.speed}},
		}
	}, map[string]any{"port": 0, "line": 4, "channel": b.speed})
}

func (b bench) niDigitalWrite(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	return b.ni(ctx, func(d *ni.Device) {
		d.DigitalOutput = map[uint16]ni.DigitalOutputChannels{
			0: {Lines: map[uint8]channel.CommandStatePair{
				5: {Command: b.speed, State: &b.flow},
			}},
		}
	}, map[string]any{
		"port": 0, "line": 5, "cmd_channel": b.speed, "state_channel": b.flow,
	})
}

// etherCAT creates a slave after set changes it, and returns a config of channels, each
// with the key of the slave.
func (b bench) etherCAT(
	ctx SpecContext, set func(*slave.Slave), channels ...map[string]any,
) msgpack.EncodedJSON {
	GinkgoHelper()
	m := master.Master{
		Rack: coreRack, Name: "EtherCAT", Interface: "eth0", Project: &b.proj,
	}
	s := slave.Slave{
		Rack:        coreRack,
		Name:        "EL3102",
		Serial:      1,
		VendorID:    2,
		ProductCode: 0x0C1E3052,
		PDOs: slave.PDOs{
			Inputs: []slave.InputEntry{{
				Name: "Value", Index: 0x6000, SubIndex: 0x11,
				BitLength: 16, DataType: telem.Int16T, PDOIndex: 0x1A00,
			}},
			Outputs: []slave.OutputEntry{{
				Name: "Output", Index: 0x7000, SubIndex: 0x11,
				BitLength: 16, DataType: telem.Int16T, PDOIndex: 0x1600,
			}},
		},
	}
	set(&s)
	b.write(ctx, func(tx gorp.Tx) error {
		if err := b.EtherCAT.Masters.NewWriter(tx).Create(ctx, &m); err != nil {
			return err
		}
		s.Master = m.Key
		return b.EtherCAT.Slaves.NewWriter(tx).Create(ctx, &s)
	})
	for i, ch := range channels {
		ch["key"], ch["device"] = string(rune('a'+i)), s.Key.String()
		ch["type"], ch["sub_index"] = "entry", 0x11
	}
	return msgpack.EncodedJSON{"channels": lo.ToAnySlice(channels)}
}

func (b bench) etherCATRead(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	return b.etherCAT(ctx, func(s *slave.Slave) {
		s.ReadBindings = []slave.ReadBinding{
			{
				Index:    0x6000,
				SubIndex: 0x11,
				Samples:  slave.SamplesRaw,
				Channel:  b.speed,
			},
			{
				Index:    0x6000,
				SubIndex: 0x11,
				Samples:  slave.SamplesScaled,
				Channel:  b.flow,
			},
		}
	}, map[string]any{"channel": b.speed, "index": 0x6000}, map[string]any{
		"channel": b.flow,
		"index":   0x6000,
		"scale":   map[string]any{"type": "linear", "slope": 2, "offset": 1},
	})
}

func (b bench) etherCATWrite(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	return b.etherCAT(ctx, func(s *slave.Slave) {
		s.WriteBindings = []slave.WriteBinding{{
			Index: 0x7000, SubIndex: 0x11, Command: b.speed, State: &b.flow,
		}}
	}, map[string]any{
		"cmd_channel": b.speed, "state_channel": b.flow, "index": 0x7000,
	})
}

func (b bench) modbus(ctx SpecContext, set func(*modbus.Server)) modbus.Key {
	GinkgoHelper()
	s := modbustestutil.NewServer(coreRack)
	s.Name, s.Project = "PLC", &b.proj
	set(&s)
	b.write(ctx, func(tx gorp.Tx) error {
		return b.Modbus.Servers.NewWriter(tx).Create(ctx, &s)
	})
	return s.Key
}

func (b bench) modbusRead(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	key := b.modbus(ctx, func(s *modbus.Server) {
		s.Reads = []modbus.Read{{
			Key:      "speed",
			Channel:  b.speed,
			Location: modbus.Location{Variant: modbus.CoilLocation{Address: 1}},
		}, {
			Key:     "flow",
			Channel: b.flow,
			Location: modbus.Location{Variant: modbus.HoldingRegisterLocation{
				Address: 7,
				Value: modbus.Value{Variant: modbus.WholeValue{
					Number: modbus.Number{
						DataType: "float32", WordsSwapped: new(true),
					},
				}},
			}},
		}}
	})
	return entries(key,
		map[string]any{"key": "a", "type": "coil", "address": 1, "channel": b.speed},
		map[string]any{
			"key": "b", "type": "holding_register", "address": 7,
			"data_type": "float32", "channel": b.flow,
		},
	)
}

func (b bench) modbusWrite(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	key := b.modbus(ctx, func(s *modbus.Server) {
		s.Writes = []modbus.Write{{
			Key:     "speed",
			Channel: b.speed,
			Location: modbus.WriteLocation{
				Variant: modbus.CoilWriteLocation{Address: 1},
			},
		}, {
			Key:     "flow",
			Channel: b.flow,
			Location: modbus.WriteLocation{Variant: modbus.HoldingRegisterWriteLocation{
				Address: 7,
				Value: modbus.WriteValue{
					Variant: modbus.BitWriteValue{
						RegisterBit: modbus.RegisterBit{Bit: 3},
					},
				},
			}},
		}}
	})
	return entries(key,
		map[string]any{"key": "a", "type": "coil", "address": 1, "channel": b.speed},
		map[string]any{
			"key": "b", "type": "holding_register_bit", "address": 7, "bit": 3,
			"channel": b.flow,
		},
	)
}

func (b bench) opcua(ctx SpecContext, set func(*opcua.Server)) opcua.Key {
	GinkgoHelper()
	s := opcua.Server{Rack: coreRack, Name: "PLC", Project: &b.proj}
	s.Connection.Endpoint = "opc.tcp://fridge:4840"
	set(&s)
	s = defaults.Fill(s)
	b.write(ctx, func(tx gorp.Tx) error {
		return b.OPCUA.Servers.NewWriter(tx).Create(ctx, &s)
	})
	return s.Key
}

func (b bench) opcuaRead(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	key := b.opcua(ctx, func(s *opcua.Server) {
		s.Reads = []opcua.Read{
			{Key: b.speed.String(), Node: "nsu=urn:plc;s=Pump", Channel: b.speed},
			{
				Key:     b.flow.String(),
				Node:    "nsu=urn:plc;s=Pump",
				Field:   "Flow",
				Channel: b.flow,
			},
		}
	})
	return entries(key,
		map[string]any{
			"key": "a", "node_id": "NSU=urn:plc;S=Pump", "channel": b.speed,
		},
		map[string]any{
			"key": "b", "node_id": "nsu=urn:plc;s=Pump", "field": "Flow",
			"channel": b.flow,
		},
	)
}

func (b bench) opcuaWrite(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	key := b.opcua(ctx, func(s *opcua.Server) {
		s.Writes = []opcua.Write{
			{Key: b.speed.String(), Node: "nsu=urn:plc;s=Pump", Channel: b.speed},
		}
	})
	return entries(key, map[string]any{
		"key": "a", "node_id": "nsu=urn:plc;s=Pump", "cmd_channel": b.speed,
	})
}

func (b bench) logix(ctx SpecContext, set func(*logix.Controller)) logix.Key {
	GinkgoHelper()
	s := logix.Controller{
		Rack:    coreRack,
		Name:    "Skid PLC",
		Project: &b.proj,
		Address: net.Address{Host: "fridge.example.com"},
	}
	set(&s)
	s = defaults.Fill(s)
	b.write(ctx, func(tx gorp.Tx) error {
		if err := b.Rack.NewWriter(tx).Apply(ctx, coreRack,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: []rack.Integration{rack.IntegrationLogix},
			}),
		); err != nil {
			return err
		}
		return b.Logix.Controllers.NewWriter(tx).Create(ctx, &s)
	})
	return s.Key
}

func (b bench) logixRead(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	key := b.logix(ctx, func(s *logix.Controller) {
		s.Reads = []logix.Read{
			{Key: b.speed.String(), Tag: "Pump.Speed", Channel: b.speed},
		}
	})
	return entries(key, map[string]any{
		"key": "a", "tag": "pump.speed", "data_type": "float32", "channel": b.speed,
	})
}

func (b bench) logixWrite(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	key := b.logix(ctx, func(s *logix.Controller) {
		s.Writes = []logix.Write{
			{Key: b.speed.String(), Tag: "Pump.Speed", Channel: b.speed},
		}
	})
	return entries(key, map[string]any{
		"key": "a", "tag": "Pump.Speed", "data_type": "float32",
		"cmd_channel": b.speed,
	})
}

// http creates a server after set changes it, and an ICD of messages, which hold one
// JSON field.
func (b bench) http(
	ctx SpecContext, set func(*httpserver.Server), messages ...icd.Message,
) (httpserver.Key, icd.Key) {
	GinkgoHelper()
	ic := icd.ICD{Name: "Pump", Project: &b.proj, Messages: messages}
	s := httpserver.Server{
		Rack:    coreRack,
		Name:    "PLC",
		Project: &b.proj,
		Address: net.Address{Host: "fridge.example.com"},
	}
	set(&s)
	s = defaults.Fill(s)
	b.write(ctx, func(tx gorp.Tx) error {
		if err := icdtestutil.Create(ctx, tx, b.ICD, &ic); err != nil {
			return err
		}
		return b.HTTP.Servers.NewWriter(tx).Create(ctx, &s)
	})
	return s.Key, ic.Key
}

// pumpMessage returns a JSON message with one number, and the key of its field.
func pumpMessage() (icd.Message, icd.FieldKey) {
	f := icd.JSONField{Variant: icd.FloatJSONField{}}
	f.SetBase(icd.JSONBaseField{
		Key: uuid.New(), Name: "speed", Scale: 1, Pointer: "/speed",
	})
	return icd.Message{
		Key:     uuid.New(),
		Name:    "Pump",
		Payload: icd.Payload{Variant: icd.JSONPayload{Fields: []icd.JSONField{f}}},
	}, f.Base().Key
}

func (b bench) httpRead(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	reply, field := pumpMessage()
	request := icd.Message{
		Key:     uuid.New(),
		Name:    "Read pump",
		Payload: icd.Payload{Variant: icd.TextPayload{Delimiter: ","}},
		Replies: []icd.MessageKey{reply.Key},
		HTTP:    &icd.HTTPRequest{Method: xhttp.MethodGet, Path: "/pump"},
	}
	server, ic := b.http(ctx, func(s *httpserver.Server) {
		s.Reads = []httpserver.Read{{
			Key:     "speed",
			Request: httpserver.ReadRequest{Method: xhttp.MethodGet, Path: "/pump"},
			Pointer: "/speed",
			Channel: b.speed,
		}}
	}, request, reply)
	return msgpack.EncodedJSON{
		"device": server.String(),
		"endpoints": []any{map[string]any{
			"key":     uuid.New().String(),
			"icd":     ic,
			"request": map[string]any{"message": request.Key},
			"messages": []any{map[string]any{
				"message": reply.Key,
				"bindings": []any{
					map[string]any{"field": field, "channel": b.speed},
				},
			}},
		}},
	}
}

func (b bench) httpWrite(ctx SpecContext) msgpack.EncodedJSON {
	GinkgoHelper()
	message, field := pumpMessage()
	message.HTTP = &icd.HTTPRequest{Method: xhttp.MethodPut, Path: "/pump"}
	server, ic := b.http(ctx, func(s *httpserver.Server) {
		s.Writes = []httpserver.Write{{
			Key:     "speed",
			Request: httpserver.Request{Method: xhttp.MethodPut, Path: "/pump"},
			Channel: b.speed,
			Field:   &field,
		}}
	}, message)
	return msgpack.EncodedJSON{
		"device": server.String(),
		"endpoints": []any{map[string]any{
			"key": uuid.New().String(),
			"icd": ic,
			"message": map[string]any{
				"message": message.Key,
				"bindings": []any{map[string]any{
					"type": "channel", "field": field, "channel": b.speed,
				}},
			},
		}},
	}
}

var _ = Describe("Wired task files", func() {
	var b bench
	BeforeEach(func(ctx SpecContext) { b = openBench(ctx) })

	DescribeTable("Should leave the channels of a task to the file of its device",
		func(
			ctx SpecContext,
			typ string,
			wire func(bench, SpecContext) msgpack.EncodedJSON,
		) {
			b.createTask(ctx, typ, wire(b, ctx))
			before, file := b.whole(ctx), b.text(ctx, resource.TypeTask)
			Expect(before).To(ContainSubstring("pump_speed"))
			Expect(file).ToNot(ContainSubstring("pump_"))

			By("Taking the channels back from the device")
			b.write(ctx, func(tx gorp.Tx) error {
				return b.Task.NewWriter(tx).Delete(ctx, b.task(ctx).Key, false)
			})
			b.apply(ctx, file)
			Expect(b.whole(ctx)).To(Equal(before))
			Expect(b.text(ctx, resource.TypeTask)).To(Equal(file))
			Expect(b.warnings(ctx)).To(BeEmpty())
		},
		Entry("LabJack read", "labjack_read", bench.labJackRead),
		Entry("LabJack write", "labjack_write", bench.labJackWrite),
		Entry("NI analog read", "ni_analog_read", bench.niAnalogRead),
		Entry("NI analog write", "ni_analog_write", bench.niAnalogWrite),
		Entry("NI counter read", "ni_counter_read", bench.niCounterRead),
		Entry("NI digital read", "ni_digital_read", bench.niDigitalRead),
		Entry("NI digital write", "ni_digital_write", bench.niDigitalWrite),
		Entry("EtherCAT read", "ethercat_read", bench.etherCATRead),
		Entry("EtherCAT write", "ethercat_write", bench.etherCATWrite),
		Entry("Modbus read", "modbus_read", bench.modbusRead),
		Entry("Modbus write", "modbus_write", bench.modbusWrite),
		Entry("OPC UA read", "opc_read", bench.opcuaRead),
		Entry("OPC UA write", "opc_write", bench.opcuaWrite),
		Entry("Logix read", "logix_read", bench.logixRead),
		Entry("Logix write", "logix_write", bench.logixWrite),
		Entry("HTTP read", "http_read", bench.httpRead),
		Entry("HTTP write", "http_write", bench.httpWrite),
	)

	It("Should keep the channels of a task whose ICD the caller cannot read", func(
		ctx SpecContext,
	) {
		b.createTask(ctx, "http_read", b.httpRead(ctx))
		readable := func(id resource.ID) bool { return id.Type != resource.TypeICD }
		files := b.files(ctx, project.ResourceID(b.proj), readable, resource.TypeTask)
		Expect(files).To(HaveLen(1))
		Expect(files[0].Unnamed).To(HaveExactElements(
			HaveField("Path", []string{"endpoints", "0", "icd"}),
		))
		Expect(lo.Values(texts(files))).
			To(HaveExactElements(ContainSubstring(`"channel":"pump_speed"`)))
	})

	Describe("One port", func() {
		// wire creates a T7 that holds ports, and a task that reads AIN0 into ch.
		wire := func(ctx SpecContext, ch, held channel.Key) {
			GinkgoHelper()
			ports := labjack.T7Ports{}
			if held != 0 {
				ports.AnalogInput = map[labjack.T7AnalogInputPort]channel.Key{
					"AIN0": held,
				}
			}
			d := b.labJack(ctx, ports)
			b.createTask(ctx, "labjack_read", entries(d.Key, map[string]any{
				"key": "a", "type": "analog", "port": "AIN0", "channel": ch,
			}))
		}
		// read returns the channel of the task.
		read := func(ctx SpecContext) any {
			GinkgoHelper()
			channels, ok := b.task(ctx).Config["channels"].([]any)
			Expect(ok).To(BeTrue())
			Expect(channels).To(HaveLen(1))
			first, ok := channels[0].(map[string]any)
			Expect(ok).To(BeTrue())
			return first["channel"]
		}

		It("Should keep a channel that the device does not hold", func(
			ctx SpecContext,
		) {
			wire(ctx, b.speed, b.flow)
			Expect(b.text(ctx, resource.TypeTask)).
				To(ContainSubstring(`"channel":"pump_speed"`))
		})

		It("Should keep the channel of a device that the caller cannot read", func(
			ctx SpecContext,
		) {
			wire(ctx, b.speed, b.speed)
			readable := func(id resource.ID) bool {
				return id.Type != resource.TypeLabjackDevice
			}
			files := b.files(
				ctx, project.ResourceID(b.proj), readable, resource.TypeTask,
			)
			Expect(files).To(HaveLen(1))
			Expect(files[0].Unnamed).To(HaveExactElements(
				HaveField("Path", []string{"device"}),
			))
			Expect(lo.Values(texts(files))).
				To(HaveExactElements(ContainSubstring(`"channel":"pump_speed"`)))
		})

		It("Should take the channel that the file of the device moves to", func(
			ctx SpecContext,
		) {
			wire(ctx, b.speed, b.speed)
			file := b.text(ctx, resource.TypeTask)
			dev := b.text(ctx, resource.TypeLabjackDevice)
			Expect(dev).To(ContainSubstring("pump_speed"))
			b.apply(ctx, strings.Replace(dev, "pump_speed", "pump_flow", 1))
			b.apply(ctx, file)
			Expect(read(ctx)).To(BeNumerically("==", b.flow))
			Expect(b.warnings(ctx)).To(BeEmpty())
		})

		It("Should warn of a channel that the file of the device drops", func(
			ctx SpecContext,
		) {
			wire(ctx, b.speed, b.speed)
			file := b.text(ctx, resource.TypeTask)
			dev := b.text(ctx, resource.TypeLabjackDevice)
			Expect(dev).To(ContainSubstring(`"AIN0":"pump_speed"`))
			b.apply(ctx, strings.Replace(dev, `"AIN0":"pump_speed"`, "", 1))
			b.apply(ctx, file)
			Expect(read(ctx)).To(BeNumerically("==", 0))
			Expect(b.warnings(ctx)).To(HaveExactElements(SatisfyAll(
				HaveField("Name", "DAQ"),
				HaveField("Variant", status.VariantWarning),
				HaveField("Description", ContainSubstring("ports.analog_input.AIN0")),
			)))
		})

		It("Should warn when a person deletes the device from the file", func(
			ctx SpecContext,
		) {
			wire(ctx, b.speed, b.speed)
			file := b.text(ctx, resource.TypeTask)
			named := regexp.MustCompile(`"device":"[^"]+",`)
			Expect(file).To(MatchRegexp(named.String()))
			b.apply(ctx, named.ReplaceAllString(file, ""))
			Expect(read(ctx)).To(BeNumerically("==", 0))
			Expect(b.warnings(ctx)).To(HaveExactElements(
				HaveField("Description", SatisfyAll(
					ContainSubstring("the task has no device"),
					ContainSubstring("ports.analog_input.AIN0"),
				)),
			))
		})

		It("Should keep an entry that the file holds as empty", func(
			ctx SpecContext,
		) {
			wire(ctx, 0, b.speed)
			file := b.text(ctx, resource.TypeTask)
			Expect(file).To(ContainSubstring(`"channel":0`))
			b.apply(ctx, file)
			Expect(read(ctx)).To(BeNumerically("==", 0))
			Expect(b.warnings(ctx)).To(BeEmpty())
			Expect(b.text(ctx, resource.TypeTask)).To(Equal(file))
		})

		It("Should fill an entry whose channel a person deletes from the file", func(
			ctx SpecContext,
		) {
			wire(ctx, b.flow, b.speed)
			file := b.text(ctx, resource.TypeTask)
			Expect(file).To(ContainSubstring(`"channel":"pump_flow",`))
			b.apply(ctx, strings.Replace(file, `"channel":"pump_flow",`, "", 1))
			Expect(read(ctx)).To(BeNumerically("==", b.speed))
			Expect(b.warnings(ctx)).To(BeEmpty())
		})

		It("Should take no channel for a file that is not of a tree", func(
			ctx SpecContext,
		) {
			wire(ctx, b.speed, b.speed)
			id := task.ResourceID(b.task(ctx).Key)
			file := string(MustSucceed(json.Marshal(MustSucceed(
				b.ImEx.Export(ctx, b.db, id),
			))))
			held := fmt.Sprintf(`"channel":%d,`, b.speed)
			Expect(file).To(ContainSubstring(held))
			var env imex.Envelope
			Expect(json.Unmarshal(
				[]byte(strings.Replace(file, held, "", 1)), &env,
			)).To(Succeed())
			b.write(ctx, func(tx gorp.Tx) error {
				_, err := b.ImEx.Import(ctx, tx, env, imex.ImportOptions{Record: &id})
				return err
			})
			Expect(b.task(ctx).Config["channels"]).To(HaveExactElements(
				HaveKeyWithValue("channel", BeNumerically("==", 0)),
			))
		})
	})
})
