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
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	labjack "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	logix "github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	ni "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	opcua "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// matchRecord matches a record with the JSON of want. JSON writes a list that is nil as
// an empty one, as every client reads it.
func matchRecord(want any) OmegaMatcher {
	GinkgoHelper()
	toJSON := func(record any) string {
		GinkgoHelper()
		return string(MustSucceed(json.Marshal(record)))
	}
	return WithTransform(toJSON, MatchJSON(toJSON(want)))
}

var _ = Describe("Device files", func() {
	var (
		c    core
		proj project.Project
		// skid is a group below the rack.
		skid        group.Group
		speed, flow channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		proj = c.createProject(ctx, "Fridge")
		skid = c.createGroup(ctx, group.Group{
			Name:   "Skid",
			Scope:  resource.TypeDevice,
			Parent: new(coreRack.ResourceID()),
		})
		createChannel := func(name string) channel.Key {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Float32T,
				Virtual:  true,
				Project:  &proj.Key,
			}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Channel.NewWriter(tx).Create(ctx, &ch)
			})
			return ch.Key()
		}
		speed, flow = createChannel("pump_speed"), createChannel("pump_flow")
	})

	// text returns the text of the one file of the records of t in the project.
	text := func(ctx SpecContext, t resource.Type) string {
		GinkgoHelper()
		files := texts(c.files(ctx, proj.ResourceID(), nil, t))
		Expect(files).To(HaveLen(1))
		return lo.Values(files)[0]
	}
	apply := func(ctx SpecContext, text string, opts imex.ImportOptions) error {
		if opts.Parent.IsZero() {
			opts.Parent = proj.ResourceID()
		}
		opts.Rack = coreRack.ResourceID()
		return c.db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := session.ApplyImport(
				ctx, c.ImEx, c.Channel, c.Resource, tx,
				session.File{Text: text, Tree: true, Options: opts},
				impact.ApplyOptions{},
			)
			return err
		})
	}
	// replace returns text with one part replaced.
	replace := func(text, old, next string) string {
		GinkgoHelper()
		Expect(strings.Count(text, old)).To(Equal(1), text)
		return strings.Replace(text, old, next, 1)
	}

	read := func(key string, address uint16, ch channel.Key) modbus.Read {
		return modbus.Read{
			Key: key,
			Location: modbus.Location{
				Variant: modbus.CoilLocation{Address: address},
			},
			Channel: ch,
		}
	}
	createModbus := func(
		ctx SpecContext, name string, in *group.Key, reads ...modbus.Read,
	) modbus.Server {
		GinkgoHelper()
		s := modbustestutil.NewServer(coreRack)
		s.Name, s.Project, s.Group, s.Reads = name, &proj.Key, in, reads
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Modbus.Servers.NewWriter(tx).Create(ctx, &s)
		})
		return s
	}
	storedModbus := func(ctx SpecContext, key modbus.Key) (s modbus.Server) {
		GinkgoHelper()
		Expect(c.Modbus.Servers.NewRetrieve().
			Where(modbus.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, c.db)).To(Succeed())
		return s
	}
	createLabJack := func(ctx SpecContext, ports labjack.T7Ports) labjack.Device {
		GinkgoHelper()
		d := defaults.Fill(labjack.Device{
			Rack:       coreRack,
			Name:       "T7",
			Project:    &proj.Key,
			Serial:     470010001,
			Connection: labjack.ConnectionUSB,
			Model:      labjack.ModelT7,
			Ports:      labjack.Ports{Variant: ports},
		})
		c.write(ctx, func(tx gorp.Tx) error {
			return c.LabJack.Devices.NewWriter(tx).Create(ctx, &d)
		})
		return d
	}
	storedLabJack := func(ctx SpecContext, key labjack.Key) (d labjack.Device) {
		GinkgoHelper()
		Expect(c.LabJack.Devices.NewRetrieve().
			Where(labjack.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, c.db)).To(Succeed())
		return d
	}

	Describe("Places", func() {
		It("Should put the devices of every type in one folder", func(
			ctx SpecContext,
		) {
			createModbus(ctx, "PLC", &skid.Key)
			createLabJack(ctx, labjack.T7Ports{})
			Expect(paths(c.files(ctx, proj.ResourceID(), nil,
				resource.TypeModbusServer, resource.TypeLabjackDevice,
			))).To(Equal([]string{
				"projects/fridge/devices/skid/folder.json",
				"projects/fridge/devices/skid/plc.json",
				"projects/fridge/devices/t7.json",
			}))
		})

		It("Should give a device one path whatever types the caller asks for", func(
			ctx SpecContext,
		) {
			createLabJack(ctx, labjack.T7Ports{})
			createModbus(ctx, "t7", nil)
			createModbus(ctx, "PLC", &skid.Key)
			Expect(paths(c.files(
				ctx, proj.ResourceID(), nil, resource.TypeModbusServer,
			))).To(Equal([]string{
				"projects/fridge/devices/skid/folder.json",
				"projects/fridge/devices/skid/plc.json",
				"projects/fridge/devices/t7 (1).json",
			}))
			Expect(paths(c.files(
				ctx, proj.ResourceID(), nil, resource.TypeLabjackDevice,
			))).To(Equal([]string{"projects/fridge/devices/t7.json"}))
		})

		It("Should name a device by its name alone in a file that links to it", func(
			ctx SpecContext,
		) {
			s := createModbus(ctx, "PLC", &skid.Key)
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Task.NewWriter(tx).Create(ctx, &task.Task{
					Name:    "Read",
					Type:    "modbus_read",
					Project: &proj.Key,
					Rack:    new(coreRack),
					Config: msgpack.EncodedJSON{
						"device": s.Key.String(), "channels": []any{},
					},
				})
			})
			file := text(ctx, resource.TypeTask)
			Expect(file).To(ContainSubstring(`"device":"PLC"`))
			Expect(apply(ctx, file, imex.ImportOptions{})).To(Succeed())
			Expect(text(ctx, resource.TypeTask)).To(Equal(file))
		})

		It("Should move the device of a file to the folder of the file", func(
			ctx SpecContext,
		) {
			s := createModbus(ctx, "PLC", nil, read("speed", 1, speed))
			file := text(ctx, resource.TypeModbusServer)
			Expect(apply(ctx, file, imex.ImportOptions{Group: &skid.Key})).To(Succeed())
			moved := s
			moved.Group = &skid.Key
			Expect(storedModbus(ctx, s.Key)).To(matchRecord(moved))
			Expect(apply(ctx, file, imex.ImportOptions{})).To(Succeed())
			Expect(storedModbus(ctx, s.Key)).To(matchRecord(s))
		})

		It("Should refuse a folder that does not exist", func(ctx SpecContext) {
			s := createModbus(ctx, "PLC", nil)
			file := text(ctx, resource.TypeModbusServer)
			Expect(apply(ctx, file, imex.ImportOptions{Group: new(uuid.New())})).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(MatchRegexp("group .+ does not exist")),
				))
			Expect(storedModbus(ctx, s.Key)).To(matchRecord(s))
		})

		It("Should keep a module in its chassis", func(ctx SpecContext) {
			ch := chassis.Chassis{
				Rack:         coreRack,
				Name:         "Chassis",
				Project:      &proj.Key,
				Serial:       "01A2B3C4",
				ResourceName: "PXI1",
				Model:        "PXIe-1071",
			}
			d := defaults.Fill(ni.Device{
				Rack:         coreRack,
				Name:         "Module",
				Serial:       new("01A2B3C5"),
				ResourceName: "PXI1Slot2",
				Model:        "PXI-6255",
			})
			c.write(ctx, func(tx gorp.Tx) error {
				if err := c.NI.Chassis.NewWriter(tx).Create(ctx, &ch); err != nil {
					return err
				}
				d.Chassis = &ch.Key
				return c.NI.Devices.NewWriter(tx).Create(ctx, &d)
			})
			file := text(ctx, resource.TypeNIDevice)
			Expect(file).ToNot(ContainSubstring("chassis"))
			Expect(apply(ctx, file, imex.ImportOptions{})).To(Succeed())
			var stored ni.Device
			Expect(c.NI.Devices.NewRetrieve().
				Where(ni.MatchKeys(d.Key)).
				Entry(&stored).
				Exec(ctx, c.db)).To(Succeed())
			Expect(stored).To(matchRecord(d))
			Expect(apply(ctx, file, imex.ImportOptions{Group: &skid.Key})).
				To(MatchError(ContainSubstring("cannot sit in a group")))
		})
	})

	Describe("Wiring", func() {
		It("Should write the channel of each port of a device by its path", func(
			ctx SpecContext,
		) {
			d := createLabJack(ctx, labjack.T7Ports{
				AnalogInput: map[labjack.T7AnalogInputPort]channel.Key{"AIN0": speed},
			})
			file := text(ctx, resource.TypeLabjackDevice)
			Expect(file).To(ContainSubstring(`"AIN0":"pump_speed"`))
			for _, found := range []string{"serial", "connection", "rack", "470010001"} {
				Expect(file).ToNot(ContainSubstring(found))
			}

			By("Taking the wiring of the file")
			Expect(apply(
				ctx,
				replace(file, `"AIN0":"pump_speed"`, `"AIN1":"pump_flow"`),
				imex.ImportOptions{},
			)).To(Succeed())
			wired := d
			wired.Ports.Variant = defaults.Fill(labjack.T7Ports{
				AnalogInput: map[labjack.T7AnalogInputPort]channel.Key{"AIN1": flow},
			})
			Expect(storedLabJack(ctx, d.Key)).To(matchRecord(wired))
		})

		It("Should refuse a path that names no channel, and name the path", func(
			ctx SpecContext,
		) {
			d := createLabJack(ctx, labjack.T7Ports{
				AnalogInput: map[labjack.T7AnalogInputPort]channel.Key{"AIN0": speed},
			})
			file := replace(
				text(ctx, resource.TypeLabjackDevice), "pump_speed", "pump_pressure",
			)
			Expect(apply(ctx, file, imex.ImportOptions{})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`no channel is at "pump_pressure"`)),
			))
			Expect(storedLabJack(ctx, d.Key)).To(matchRecord(d))
		})

		It("Should leave out the binding of a channel key that does not exist", func(
			ctx SpecContext,
		) {
			s := createModbus(ctx, "PLC", nil,
				read("speed", 1, speed), read("flow", 2, flow))
			file := replace(
				text(ctx, resource.TypeModbusServer), `"pump_flow"`, "4294967290",
			)
			Expect(apply(ctx, file, imex.ImportOptions{})).To(Succeed())
			s.Reads = s.Reads[:1]
			Expect(storedModbus(ctx, s.Key)).To(matchRecord(s))
		})

		It("Should refuse the ports of another model, and name both", func(
			ctx SpecContext,
		) {
			d := createLabJack(ctx, labjack.T7Ports{})
			file := replace(
				text(ctx, resource.TypeLabjackDevice), `"model":"t7"`, `"model":"t4"`,
			)
			Expect(apply(ctx, file, imex.ImportOptions{})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(MatchRegexp("(?i)ports.*t4.*t7")),
			))
			Expect(storedLabJack(ctx, d.Key)).To(matchRecord(d))
		})
	})

	Describe("Binding keys", func() {
		It("Should give a Modbus binding with no key the key it had", func(
			ctx SpecContext,
		) {
			s := createModbus(ctx, "PLC", nil, read("speed", 1, speed))
			file := replace(
				text(ctx, resource.TypeModbusServer), `"key":"speed",`, "",
			)
			Expect(apply(ctx, file, imex.ImportOptions{})).To(Succeed())
			Expect(storedModbus(ctx, s.Key)).To(matchRecord(s))

			By("Making a key for a new binding")
			Expect(apply(
				ctx, replace(file, "pump_speed", "pump_flow"), imex.ImportOptions{},
			)).To(Succeed())
			reads := storedModbus(ctx, s.Key).Reads
			Expect(reads).To(HaveLen(1))
			Expect(reads[0].Channel).To(Equal(flow))
			Expect(uuid.Parse(reads[0].Key)).ToNot(Equal(uuid.Nil()))
		})

		It("Should keep the channel key out of the file of a Logix controller", func(
			ctx SpecContext,
		) {
			s := defaults.Fill(logix.Controller{
				Rack:    coreRack,
				Name:    "Skid PLC",
				Project: &proj.Key,
				Address: net.Address{Host: "fridge.example.com"},
				Reads: []logix.Read{
					{Key: speed.String(), Tag: "Speed", Channel: speed},
				},
				Writes: []logix.Write{
					{Key: flow.String(), Tag: "Flow", Channel: flow},
				},
			})
			c.write(ctx, func(tx gorp.Tx) error {
				if err := c.Rack.NewWriter(tx).Apply(ctx, coreRack,
					rack.NewSetAction(rack.SetPayload{
						Path:  []string{"integrations"},
						Value: []rack.Integration{rack.IntegrationLogix},
					}),
				); err != nil {
					return err
				}
				return c.Logix.Controllers.NewWriter(tx).Create(ctx, &s)
			})
			file := text(ctx, resource.TypeLogixController)
			Expect(file).ToNot(ContainSubstring(`"key"`))
			Expect(apply(ctx, file, imex.ImportOptions{})).To(Succeed())
			var stored logix.Controller
			Expect(c.Logix.Controllers.NewRetrieve().
				Where(logix.MatchKeys(s.Key)).
				Entry(&stored).
				Exec(ctx, c.db)).To(Succeed())
			Expect(stored).To(matchRecord(s))
		})
	})

	Describe("OPC UA servers", func() {
		create := func(ctx SpecContext, s opcua.Server) opcua.Server {
			GinkgoHelper()
			s.Rack, s.Name, s.Project = coreRack, "PLC", &proj.Key
			s.Connection.Endpoint = "opc.tcp://fridge:4840"
			s = defaults.Fill(s)
			c.write(ctx, func(tx gorp.Tx) error {
				return c.OPCUA.Servers.NewWriter(tx).Create(ctx, &s)
			})
			return s
		}
		stored := func(ctx SpecContext, p project.Key) opcua.Server {
			GinkgoHelper()
			var s opcua.Server
			Expect(c.OPCUA.Servers.NewRetrieve().
				Where(opcua.MatchProjects(p)).
				Entry(&s).
				Exec(ctx, c.db)).To(Succeed())
			return s
		}

		It("Should keep the trusted certificate, and trust a new server at first use",
			func(ctx SpecContext) {
				pem, key := certtestutil.NewPair()
				cert := certificate.Certificate{Variant: certificate.StoredCertificate{
					Base: certificate.Base{Name: "PLC"}, Pem: pem,
				}}
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Certificate.NewWriter(tx).Create(ctx, &cert, []byte(key))
				})
				channel := defaults.Fill(opcua.SecuredChannel{
					Policy: opcua.SecurityPolicyBasic256Sha256,
				})
				channel.ServerTrust.Variant = opcua.PinnedTrust{
					Certificate: cert.Base().Key,
				}
				s := create(ctx, opcua.Server{Connection: opcua.Connection{
					Security: opcua.Security{
						Variant: opcua.SignSecurity{SecuredChannel: channel},
					},
				}})
				file := text(ctx, resource.TypeOPCUAServer)
				Expect(file).ToNot(ContainSubstring("server_trust"))
				Expect(apply(ctx, file, imex.ImportOptions{})).To(Succeed())
				Expect(stored(ctx, proj.Key)).To(matchRecord(s))

				other := c.createProject(ctx, "Stand 3")
				Expect(apply(ctx, file, imex.ImportOptions{
					Parent: other.ResourceID(),
				})).To(Succeed())
				channel.ServerTrust.Variant = opcua.FirstUseTrust{}
				Expect(stored(ctx, other.Key).Connection.Security.Variant).
					To(Equal(opcua.SignSecurity{SecuredChannel: channel}))
			})

		It("Should keep what the Driver resolved for an unresolved binding", func(
			ctx SpecContext,
		) {
			read := opcua.Read{
				Key:     speed.String(),
				Node:    "ns=2;s=Speed",
				Channel: speed,
			}
			write := opcua.Write{Key: flow.String(), Node: "ns=2;s=Flow", Channel: flow}
			s := create(ctx, opcua.Server{Unresolved: []opcua.Unresolved{
				{Variant: opcua.ReadUnresolved{Read: read}},
				{Variant: opcua.WriteUnresolved{Write: write}},
			}})
			file := text(ctx, resource.TypeOPCUAServer)
			Expect(file).To(SatisfyAll(
				ContainSubstring(`"node":"ns=2;s=Speed"`),
				Not(ContainSubstring(`"key"`)),
			))
			Expect(apply(ctx, file, imex.ImportOptions{})).To(Succeed())
			Expect(stored(ctx, proj.Key)).To(matchRecord(s))

			c.write(ctx, func(tx gorp.Tx) error {
				acts := make([]opcua.Action, 0, len(s.Unresolved))
				for _, u := range s.Unresolved {
					node := lo.Ternary(u.PatchKey() == read.Key, read.Node, write.Node)
					acts = append(acts, opcua.NewResolveAction(opcua.ResolvePayload{
						Key:      u.PatchKey(),
						From:     node,
						Node:     strings.Replace(node, "ns=2", "nsu=urn:plc", 1),
						Endpoint: s.Connection.Endpoint,
					}))
				}
				_, err := c.OPCUA.Servers.NewWriter(tx).Apply(ctx, s.Key, acts...)
				return err
			})
			resolved := stored(ctx, proj.Key)
			Expect(resolved.Unresolved).To(BeEmpty())
			Expect(apply(ctx, file, imex.ImportOptions{})).To(Succeed())
			Expect(stored(ctx, proj.Key)).To(matchRecord(resolved))

			By("Taking the node that the file changes")
			Expect(apply(
				ctx,
				replace(file, "ns=2;s=Speed", "ns=2;s=Pressure"),
				imex.ImportOptions{},
			)).To(Succeed())
			got := stored(ctx, proj.Key)
			read.Node = "ns=2;s=Pressure"
			Expect(got.Reads).To(BeEmpty())
			Expect(got.Writes).To(Equal(resolved.Writes))
			Expect(got.Unresolved).To(Equal([]opcua.Unresolved{
				{Variant: opcua.ReadUnresolved{Read: read}},
			}))
		})
	})

	It("Should name the password of a device by its path and hold no value", func(
		ctx SpecContext,
	) {
		password := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "PLC password"},
		}}
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Secret.NewWriter(tx).Create(ctx, &password, []byte("hunter2"))
		})
		s := defaults.Fill(httpserver.Server{
			Rack:    coreRack,
			Name:    "PLC",
			Project: &proj.Key,
			Address: net.Address{Host: "fridge.example.com"},
			Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			}}},
			Auth: auth.Auth{Variant: auth.BasicAuth{
				Username: "operator", Password: new(password.Base().Key),
			}},
		})
		c.write(ctx, func(tx gorp.Tx) error {
			return c.HTTP.Servers.NewWriter(tx).Create(ctx, &s)
		})
		file := text(ctx, resource.TypeHTTPServer)
		Expect(file).To(SatisfyAll(
			ContainSubstring(`"password":"PLC password"`),
			Not(ContainSubstring("hunter2")),
		))
		Expect(apply(ctx, file, imex.ImportOptions{})).To(Succeed())
		var stored httpserver.Server
		Expect(c.HTTP.Servers.NewRetrieve().
			Where(httpserver.MatchKeys(s.Key)).
			Entry(&stored).
			Exec(ctx, c.db)).To(Succeed())
		Expect(stored).To(matchRecord(s))
	})
})
