// Copyright 2027 Synnax Labs, Inc.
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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	labjack "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	ni "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	opcua "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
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
		skid group.Group
	)
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		proj = c.createProject(ctx, "Fridge")
		skid = c.createGroup(ctx, group.Group{
			Name:   "Skid",
			Scope:  resource.TypeDevice,
			Parent: new(embeddedRack.ResourceID()),
		})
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
		opts.Rack = embeddedRack.ResourceID()
		return c.db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := session.ApplyImport(
				ctx,
				c.ImEx,
				c.Channel,
				c.Resource,
				c.Status,
				alamos.Instrumentation{},
				tx,
				session.File{Text: text, Tree: true, Options: opts},
				impact.ApplyOptions{},
			)
			return err
		})
	}
	createModbus := func(ctx SpecContext, name string, in *group.Key) modbus.Server {
		GinkgoHelper()
		s := modbustestutil.NewServer(embeddedRack)
		s.Name, s.Project, s.Group = name, &proj.Key, in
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
	createLabJack := func(ctx SpecContext) {
		GinkgoHelper()
		d := defaults.Fill(labjack.Device{
			Rack:       embeddedRack,
			Name:       "T7",
			Project:    &proj.Key,
			Serial:     470010001,
			Connection: labjack.ConnectionUSB,
			Model:      labjack.ModelT7,
		})
		c.write(ctx, func(tx gorp.Tx) error {
			return c.LabJack.Devices.NewWriter(tx).Create(ctx, &d)
		})
	}

	Describe("Places", func() {
		It("Should put the devices of every type in one folder", func(
			ctx SpecContext,
		) {
			createModbus(ctx, "PLC", &skid.Key)
			createLabJack(ctx)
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
			createLabJack(ctx)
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
					Rack:    new(embeddedRack),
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
			s := createModbus(ctx, "PLC", nil)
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
				Rack:         embeddedRack,
				Name:         "Chassis",
				Project:      &proj.Key,
				Serial:       "01A2B3C4",
				ResourceName: "PXI1",
				Model:        "PXIe-1071",
			}
			d := defaults.Fill(ni.Device{
				Rack:         embeddedRack,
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

	Describe("OPC UA servers", func() {
		create := func(ctx SpecContext, s opcua.Server) opcua.Server {
			GinkgoHelper()
			s.Rack, s.Name, s.Project = embeddedRack, "PLC", &proj.Key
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
			Rack:    embeddedRack,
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
