// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/batch"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	apiopcuaserver "github.com/synnaxlabs/synnax/pkg/api/opcua/server"
	apisecret "github.com/synnaxlabs/synnax/pkg/api/secret"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	labjackdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	modbusserver "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	nichassis "github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	nidevice "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	opcuaserver "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/msgpack"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// newUser creates a user that may take every action on resources of types.
func newUser(ctx context.Context, types ...resource.Type) user.User {
	GinkgoHelper()
	u := MustSucceed(rbactestutil.CreateUser(ctx, db, svc.RBAC, svc.User, user.User{
		Name: "user-" + uuid.New().String(),
	}))
	objects := make([]resource.ID, len(types))
	for i, t := range types {
		objects[i] = resource.ID{Type: t}
	}
	MustSucceed(rbactestutil.Grant(
		ctx,
		db,
		svc.RBAC,
		svc.User,
		u.Key,
		access.AllActions,
		objects...,
	))
	return u
}

// execBatch decodes body as a batch and runs it as u.
func execBatch(
	ctx context.Context,
	u user.User,
	body string,
) (batch.ExecResponse, error) {
	GinkgoHelper()
	var req batch.ExecRequest
	Expect(json.Codec.Decode([]byte(body), &req)).To(Succeed())
	return exec(AuthedCtx(ctx, u), req)
}

var _ = Describe("Layer", func() {
	DescribeTable("Should refuse a batch request that writes channel storage",
		func(ctx SpecContext, endpoint string) {
			Expect(apiLayer.Batch.Exec(ctx, db, nil, batch.ExecRequest{
				Requests: []batch.Request{{Endpoint: endpoint}},
			})).Error().To(MatchError(ContainSubstring(fmt.Sprintf(
				"requests.0.endpoint: %q cannot run in a batch",
				endpoint,
			))))
		},
		Entry("channel create", "/channel/create"),
		Entry("channel delete", "/channel/delete"),
	)

	It(
		"Should create a group and move a project into it in one transaction",
		func(ctx SpecContext) {
			u := newUser(ctx, resource.TypeGroup, resource.TypeProject)
			proj := project.Project{Name: "batched"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Project.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())
			key := uuid.New()
			MustSucceed(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
				{
					"endpoint": "/group/create",
					"payload": {"groups": [{"key": %[1]q, "name": "Batched", "scope": "project"}]}
				},
				{
					"endpoint": "/project/dispatch",
					"payload": {"key": %[2]q, "actions": [
						{"type": "set", "set": {"path": ["group"], "value": %[1]q}}
					]}
				}
			]}`, key, proj.Key)))
			var stored project.Project
			Expect(svc.Project.NewRetrieve().
				Where(project.MatchKeys(proj.Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Group).To(Equal(&key))
		},
	)

	It(
		"Should commit nothing when the subject cannot make every change",
		func(ctx SpecContext) {
			u := newUser(ctx, resource.TypeGroup)
			proj := project.Project{Name: "denied"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Project.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())
			key := uuid.New()
			Expect(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
				{
					"endpoint": "/group/create",
					"payload": {"groups": [{"key": %[1]q, "name": "Denied", "scope": "project"}]}
				},
				{
					"endpoint": "/project/dispatch",
					"payload": {"key": %[2]q, "actions": [
						{"type": "set", "set": {"path": ["group"], "value": %[1]q}}
					]}
				}
			]}`, key, proj.Key))).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(
					"%s cannot update %s",
					u.ResourceID(),
					proj.ResourceID(),
				)),
			))
			Expect(svc.Group.NewRetrieve().
				Where(group.MatchKeys(key)).
				Entry(&group.Group{}).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		},
	)

	It(
		"Should create an Arc directory and move an Arc into it in one transaction",
		func(ctx SpecContext) {
			u := newUser(ctx, resource.TypeArc, resource.TypeArcDirectory)
			var root directory.Directory
			Expect(svc.Arc.NewDirectoryRetrieve().
				Where(directory.MatchNested(false)).
				Entry(&root).
				Exec(ctx, db)).To(Succeed())
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:   "batched",
				Source: arc.Source{Variant: arc.GraphSource{}},
			}}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Arc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			key := uuid.New()
			MustSucceed(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
				{
					"endpoint": "/arc/directory/create",
					"payload": {"directories": [
						{"key": %[2]q, "name": "Batched", "parent": %[1]q}
					]}
				},
				{
					"endpoint": "/arc/dispatch",
					"payload": {"key": %[3]q, "actions": [
						{"type": "set_directory", "set_directory": {"directory": %[2]q}}
					]}
				}
			]}`, root.Key, key, a.Base().Key)))
			var stored arc.Arc
			Expect(svc.Arc.NewRetrieve().
				Where(arc.MatchDirectories(key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Base().Key).To(Equal(a.Base().Key))
		},
	)

	It("Should commit nothing when a later request fails", func(ctx SpecContext) {
		u := newUser(ctx, resource.TypeGroup, resource.TypeProject)
		proj := project.Project{Name: "unbatched"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		key, missing := uuid.New(), uuid.New()
		Expect(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
			{
				"endpoint": "/group/create",
				"payload": {"groups": [{"key": %[1]q, "name": "Discarded", "scope": "project"}]}
			},
			{
				"endpoint": "/project/dispatch",
				"payload": {"key": %[2]q, "actions": [
					{"type": "set", "set": {"path": ["group"], "value": %[3]q}}
				]}
			}
		]}`, key, proj.Key, missing))).Error().To(MatchError(
			"requests.1.group: group " + missing.String() + " does not exist: " +
				"validation error",
		))
		Expect(svc.Group.NewRetrieve().
			Where(group.MatchKeys(key)).
			Entry(&group.Group{}).
			Exec(ctx, db)).To(MatchError(query.ErrNotFound))
	})

	It("Should rename several channels in one batch", func(ctx SpecContext) {
		u := newUser(ctx, resource.TypeChannel)
		keys := MustSucceed(CreateVirtual(ctx, db, svc.Channel, 2))
		names := []string{UniqueChannelName(), UniqueChannelName()}
		MustSucceed(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
			{"endpoint": "/channel/dispatch", "payload": {"key": %d, "actions": [
				{"type": "rename", "rename": {"name": %q}}
			]}},
			{"endpoint": "/channel/dispatch", "payload": {"key": %d, "actions": [
				{"type": "rename", "rename": {"name": %q}}
			]}}
		]}`, keys[0], names[0], keys[1], names[1])))
		var renamed []channel.Channel
		Expect(svc.Channel.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Entries(&renamed).
			Exec(ctx, db)).To(Succeed())
		Expect(renamed).To(ConsistOf(
			HaveField("Name", names[0]),
			HaveField("Name", names[1]),
		))
	})

	It("Should rename a LabJack device in a batch", func(ctx SpecContext) {
		u := newUser(ctx, resource.TypeLabjackDevice, resource.TypeStatus)
		d := labjackdevice.Device{
			Rack:       svc.Rack.EmbeddedKey,
			Name:       "T7-0001",
			Serial:     470019999,
			Connection: labjackdevice.ConnectionUSB,
			Model:      labjackdevice.ModelT7,
			Ports:      labjackdevice.Ports{Variant: labjackdevice.T7Ports{}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.LabJack.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		MustSucceed(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
			{"endpoint": "/labjack/device/dispatch", "payload": {"key": %q, "actions": [
				{"type": "set", "set": {"path": ["name"], "value": "Batched"}}
			]}}
		]}`, d.Key)))
		var stored labjackdevice.Device
		Expect(svc.LabJack.Devices.NewRetrieve().
			Where(labjackdevice.MatchKeys(d.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Name).To(Equal("Batched"))
	})

	It("Should rename an NI chassis in a batch", func(ctx SpecContext) {
		u := newUser(ctx, resource.TypeNIChassis, resource.TypeStatus)
		c := nichassis.Chassis{
			Rack:         svc.Rack.EmbeddedKey,
			Name:         "PXIe-1071",
			Serial:       uuid.New().String(),
			ResourceName: uuid.New().String(),
			Model:        "PXIe-1071",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NI.Chassis.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		MustSucceed(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
			{"endpoint": "/ni/chassis/dispatch", "payload": {"key": %q, "actions": [
				{"type": "set", "set": {"path": ["name"], "value": "Batched"}}
			]}}
		]}`, c.Key)))
		var stored nichassis.Chassis
		Expect(svc.NI.Chassis.NewRetrieve().
			Where(nichassis.MatchKeys(c.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Name).To(Equal("Batched"))
	})

	It("Should rename an OPC UA server in a batch", func(ctx SpecContext) {
		u := newUser(ctx, resource.TypeOPCUAServer, resource.TypeStatus)
		var conn opcuaserver.Connection
		conn.SetDefaults()
		conn.Endpoint = "opc.tcp://boiler:4840"
		s := opcuaserver.Server{
			Rack:       svc.Rack.EmbeddedKey,
			Name:       "Boiler PLC",
			Connection: conn,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.OPCUA.Servers.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		res := MustSucceed(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
			{"endpoint": "/opcua/server/dispatch", "payload": {"key": %q, "actions": [
				{"type": "set", "set": {"path": ["name"], "value": "Batched"}}
			]}}
		]}`, s.Key)))
		Expect(res.Responses).To(HaveLen(1))
		Expect(
			res.Responses[0],
		).To(BeAssignableToTypeOf(apiopcuaserver.DispatchResponse{}))
		var stored opcuaserver.Server
		Expect(svc.OPCUA.Servers.NewRetrieve().
			Where(opcuaserver.MatchKeys(s.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Name).To(Equal("Batched"))
	})

	It("Should rename a Modbus server in a batch", func(ctx SpecContext) {
		u := newUser(ctx, resource.TypeModbusServer, resource.TypeStatus)
		s := modbusserver.Server{
			Rack: svc.Rack.EmbeddedKey,
			Name: "Pump PLC",
			Connection: modbusserver.Connection{Variant: modbusserver.TCPConnection{
				Timeout: telem.Second,
				Retries: 1,
				Address: net.Address{Host: "pump"},
				UnitID:  255,
			}},
			RequestPolicy: modbusserver.RequestPolicy{
				MaxReadRegisters:  125,
				MaxWriteRegisters: 123,
				MaxReadBits:       2000,
				MaxWriteBits:      1968,
				MaxGap:            125,
				WriteFunction:     modbusserver.WriteFunctionMultiple,
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Modbus.Servers.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		MustSucceed(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
			{"endpoint": "/modbus/server/dispatch", "payload": {"key": %q, "actions": [
				{"type": "set", "set": {"path": ["name"], "value": "Batched"}}
			]}}
		]}`, s.Key)))
		var stored modbusserver.Server
		Expect(svc.Modbus.Servers.NewRetrieve().
			Where(modbusserver.MatchKeys(s.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Name).To(Equal("Batched"))
	})

	It("Should rename an NI device in a batch", func(ctx SpecContext) {
		u := newUser(ctx, resource.TypeNIDevice, resource.TypeStatus)
		d := nidevice.Device{
			Rack:         svc.Rack.EmbeddedKey,
			Name:         "Module",
			ResourceName: uuid.New().String(),
			Model:        "PXI-6255",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NI.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		MustSucceed(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
			{"endpoint": "/ni/device/dispatch", "payload": {"key": %q, "actions": [
				{"type": "set", "set": {"path": ["name"], "value": "Batched"}}
			]}}
		]}`, d.Key)))
		var stored nidevice.Device
		Expect(svc.NI.Devices.NewRetrieve().
			Where(nidevice.MatchKeys(d.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Name).To(Equal("Batched"))
	})

	Describe("Dispatch entries", func() {
		var (
			proj                           project.Project
			sym                            symbol.Symbol
			rck                            rack.Rack
			projGroup, symGroup, rackGroup group.Group
		)
		BeforeEach(func(ctx SpecContext) {
			proj = project.Project{Name: "moved"}
			sym = defaults.Fill(symbol.Symbol{
				Name: "moved",
				Data: symbol.Spec{
					Drawing: symbol.Drawing{
						Variant: symbol.SVGDrawing{Markup: "<svg></svg>"},
					},
				},
			})
			rck = rack.Rack{Name: "moved"}
			projGroup = group.Group{Name: "Projects", Scope: resource.TypeProject}
			symGroup = group.Group{Name: "Symbols", Scope: resource.TypeSchematicSymbol}
			rackGroup = group.Group{Name: "Racks", Scope: resource.TypeDevice}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				gw := svc.Group.NewWriter(tx)
				for _, g := range []*group.Group{&projGroup, &symGroup, &rackGroup} {
					if err := gw.Create(ctx, g); err != nil {
						return err
					}
				}
				if err := svc.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
					return err
				}
				if err := svc.Schematic.Symbol.NewWriter(tx).
					Create(ctx, &sym); err != nil {
					return err
				}
				return svc.Rack.NewWriter(tx).Create(ctx, &rck)
			})).To(Succeed())
		})
		// moveBody returns a batch that moves the project, symbol, and rack into their
		// groups with a set of the group on each.
		moveBody := func() string {
			return fmt.Sprintf(`{"requests": [
				{"endpoint": "/project/dispatch", "payload": {"key": %[1]q, "actions": [
					{"type": "set", "set": {"path": ["group"], "value": %[2]q}}
				]}},
				{"endpoint": "/schematic/symbol/dispatch", "payload": {
					"key": %[3]q,
					"actions": [
						{"type": "set", "set": {"path": ["group"], "value": %[4]q}}
					]
				}},
				{"endpoint": "/rack/dispatch", "payload": {"key": %[5]d, "actions": [
					{"type": "set", "set": {"path": ["group"], "value": %[6]q}}
				]}}
			]}`, proj.Key, projGroup.Key, sym.Key, symGroup.Key, rck.Key, rackGroup.Key)
		}

		It("Should move records of several types in one transaction", func(
			ctx SpecContext,
		) {
			u := newUser(
				ctx,
				resource.TypeGroup,
				resource.TypeProject,
				resource.TypeSchematicSymbol,
				resource.TypeRack,
			)
			MustSucceed(execBatch(ctx, u, moveBody()))
			var (
				storedProj project.Project
				storedSym  symbol.Symbol
				storedRack rack.Rack
			)
			Expect(svc.Project.NewRetrieve().
				Where(project.MatchKeys(proj.Key)).
				Entry(&storedProj).
				Exec(ctx, db)).To(Succeed())
			Expect(storedProj.Group).To(Equal(&projGroup.Key))
			Expect(svc.Schematic.Symbol.NewRetrieve().
				Where(symbol.MatchKeys(sym.Key)).
				Entry(&storedSym).
				Exec(ctx, db)).To(Succeed())
			Expect(storedSym.Group).To(Equal(&symGroup.Key))
			Expect(svc.Rack.NewRetrieve().
				Where(rack.MatchKeys(rck.Key)).
				Entry(&storedRack).
				Exec(ctx, db)).To(Succeed())
			Expect(storedRack.Group).To(Equal(&rackGroup.Key))
		})

		It("Should commit nothing when the subject cannot update one record", func(
			ctx SpecContext,
		) {
			u := newUser(
				ctx,
				resource.TypeGroup,
				resource.TypeProject,
				resource.TypeSchematicSymbol,
			)
			Expect(execBatch(ctx, u, moveBody())).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(
					"%s cannot update %s",
					u.ResourceID(),
					rck.ResourceID(),
				)),
			))
			var storedProj project.Project
			Expect(svc.Project.NewRetrieve().
				Where(project.MatchKeys(proj.Key)).
				Entry(&storedProj).
				Exec(ctx, db)).To(Succeed())
			Expect(storedProj.Group).To(BeNil())
		})
	})

	It(
		"Should set a status and its labels in one transaction",
		func(ctx SpecContext) {
			u := newUser(ctx, resource.TypeStatus, resource.TypeLabel)
			l := label.Label{Name: "batched", Color: labelColor}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Label.NewWriter(tx).Create(ctx, &l)
			})).To(Succeed())
			key := uuid.New().String()
			MustSucceed(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
				{
					"endpoint": "/status/set",
					"payload": {"statuses": [{
						"key": %[1]q,
						"name": "Batched",
						"variant": "info",
						"message": "Batched status",
						"time": 1
					}]}
				},
				{
					"endpoint": "/status/dispatch",
					"payload": {
						"key": %[1]q,
						"actions": [{
							"type": "set",
							"set": {"path": ["labels"], "value": [%[2]q]}
						}]
					}
				}
			]}`, key, l.Key)))
			var stored status.Status[any]
			Expect(svc.Status.NewRetrieve[any]().
				Where(status.MatchKeys[any](key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Labels).To(Equal([]label.Key{l.Key}))
		},
	)

	Describe("ICD entries", func() {
		var held icd.ICD
		BeforeEach(func(ctx SpecContext) {
			held = icd.ICD{Name: "Held"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ICD.NewWriter(tx).Create(ctx, &held)
			})).To(Succeed())
		})
		// retrieveICD returns the ICD with key, or the error of its retrieve.
		retrieveICD := func(ctx context.Context, key icd.Key) (icd.ICD, error) {
			var ic icd.ICD
			err := svc.ICD.NewRetrieve().
				Where(icd.MatchKeys(key)).
				Entry(&ic).
				Exec(ctx, db)
			return ic, err
		}

		It("Should create an ICD and change another in one batch", func(
			ctx SpecContext,
		) {
			u := newUser(ctx, resource.TypeICD)
			key := uuid.New()
			MustSucceed(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
				{
					"endpoint": "/icd/create",
					"payload": {"icds": [{"key": %[1]q, "name": "Added"}]}
				},
				{"endpoint": "/icd/dispatch", "payload": {"key": %[2]q, "actions": [
					{"type": "set", "set": {"path": ["name"], "value": "Renamed"}}
				]}}
			]}`, key, held.Key)))
			Expect(MustSucceed(retrieveICD(ctx, key)).Name).To(Equal("Added"))
			Expect(MustSucceed(retrieveICD(ctx, held.Key)).Name).To(Equal("Renamed"))
		})

		It("Should commit no ICD change when a later dispatch fails", func(
			ctx SpecContext,
		) {
			u := newUser(ctx, resource.TypeICD)
			key, missing := uuid.New(), uuid.New()
			Expect(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
				{
					"endpoint": "/icd/create",
					"payload": {"icds": [{"key": %[1]q, "name": "Discarded"}]}
				},
				{"endpoint": "/icd/dispatch", "payload": {"key": %[2]q, "actions": [
					{"type": "set", "set": {"path": ["name"], "value": "Renamed"}}
				]}},
				{"endpoint": "/icd/dispatch", "payload": {"key": %[3]q, "actions": [
					{"type": "set", "set": {"path": ["name"], "value": "Missing"}}
				]}}
			]}`, key, held.Key, missing))).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(fmt.Sprintf(
					"requests.2: ICDS with keys [%s] not found: not found: query",
					missing,
				)),
			))
			Expect(retrieveICD(ctx, key)).Error().To(MatchError(query.ErrNotFound))
			Expect(MustSucceed(retrieveICD(ctx, held.Key)).Name).To(Equal("Held"))
		})
	})

	Describe("Enumeration entries", func() {
		// retrieveEnumeration returns the enumeration with key, or the error of its
		// retrieve.
		retrieveEnumeration := func(
			ctx context.Context,
			key enumeration.Key,
		) (enumeration.Enumeration, error) {
			var e enumeration.Enumeration
			err := svc.Enumeration.NewRetrieve().
				Where(enumeration.MatchKeys(key)).
				Entry(&e).
				Exec(ctx, db)
			return e, err
		}
		// createBody returns a batch that creates the enumeration with key and the ICD
		// with icdKey, then runs the requests of rest.
		createBody := func(key, icdKey uuid.UUID, rest string) string {
			return fmt.Sprintf(`{"requests": [
				{"endpoint": "/enumeration/create", "payload": {"enumerations": [
					{"key": %[1]q, "name": "Valve states"}
				]}},
				{
					"endpoint": "/icd/create",
					"payload": {"icds": [{"key": %[2]q, "name": "Valves"}]}
				}%[3]s
			]}`, key, icdKey, rest)
		}

		It("Should create an enumeration and an ICD in one batch", func(
			ctx SpecContext,
		) {
			u := newUser(ctx, resource.TypeEnumeration, resource.TypeICD)
			key, icdKey := uuid.New(), uuid.New()
			MustSucceed(execBatch(ctx, u, createBody(key, icdKey, "")))
			Expect(MustSucceed(retrieveEnumeration(ctx, key)).Name).
				To(Equal("Valve states"))
			Expect(MustSucceed(svc.ICD.NewRetrieve().
				Where(icd.MatchKeys(icdKey)).
				Count(ctx, db))).To(Equal(1))
		})

		It("Should create an enumeration and an ICD that links its entries in one "+
			"batch", func(ctx SpecContext) {
			u := newUser(ctx, resource.TypeEnumeration, resource.TypeICD)
			key := uuid.New()
			field := icd.JSONField{Variant: icd.FloatJSONField{
				JSONBaseField: icd.JSONBaseField{
					Key:     uuid.New(),
					Name:    "valve",
					Scale:   1,
					Pointer: "/valve",
				},
				States: &icd.States{
					Enumeration: key,
					Words:       []icd.Word{{Text: "OPEN", Entry: "open"}},
				},
			}}
			ic := icd.ICD{
				Key:  uuid.New(),
				Name: "Valves",
				Messages: []icd.Message{{
					Key:  uuid.New(),
					Name: "Status",
					Payload: icd.Payload{
						Variant: icd.JSONPayload{Fields: []icd.JSONField{field}},
					},
				}},
			}
			icdJSON := string(MustSucceed(json.Codec.Encode(ic)))
			MustSucceed(execBatch(ctx, u, fmt.Sprintf(`{"requests": [
				{"endpoint": "/enumeration/create", "payload": {"enumerations": [{
					"key": %q,
					"name": "Valve states",
					"entries": [{"key": "open", "value": 1, "name": "Open"}]
				}]}},
				{"endpoint": "/icd/create", "payload": {"icds": [%s]}}
			]}`, key, icdJSON)))
			Expect(MustSucceed(svc.ICD.NewRetrieve().
				Where(icd.MatchKeys(ic.Key)).
				Count(ctx, db))).To(Equal(1))
		})

		It("Should commit no enumeration when a later request fails", func(
			ctx SpecContext,
		) {
			u := newUser(ctx, resource.TypeEnumeration, resource.TypeICD)
			key, icdKey, missing := uuid.New(), uuid.New(), uuid.New()
			Expect(execBatch(ctx, u, createBody(key, icdKey, fmt.Sprintf(`,
				{"endpoint": "/icd/dispatch", "payload": {"key": %q, "actions": [
					{"type": "set", "set": {"path": ["name"], "value": "Missing"}}
				]}}`, missing)))).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(fmt.Sprintf(
					"requests.2: ICDS with keys [%s] not found: not found: query",
					missing,
				)),
			))
			Expect(retrieveEnumeration(ctx, key)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should refuse an enumeration create from a subject that cannot create "+
			"enumerations", func(ctx SpecContext) {
			u := newUser(ctx, resource.TypeICD)
			key, icdKey := uuid.New(), uuid.New()
			Expect(execBatch(ctx, u, createBody(key, icdKey, ""))).Error().
				To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						"%s cannot create %s",
						u.ResourceID(),
						enumeration.ResourceID(key),
					)),
				))
			Expect(retrieveEnumeration(ctx, key)).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
})

var _ = Describe("NewLayer", func() {
	It("Should reject a config without an error codec", func() {
		Expect(api.NewLayer(api.LayerConfig{
			Service:      svc,
			Distribution: node.Layer,
		})).Error().To(MatchError(ContainSubstring("errors: must be non-nil")))
	})

	It("Should return the configured error codec", func() {
		codec := api.NewErrorCodec()
		l := MustSucceed(api.NewLayer(api.LayerConfig{
			Service:      svc,
			Distribution: node.Layer,
			Errors:       codec,
		}))
		Expect(l.Errors()).To(BeIdenticalTo(codec))
	})
})

var labelColor = servicecolor.Ref{Variant: servicecolor.FixedRef{}}

var _ = Describe("BindTo", func() {
	It("Should delete the data of channels through the frame delete route", func(
		ctx SpecContext,
	) {
		index := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &index)
		})).To(Succeed())
		data := channel.Channel{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		keys := channel.Keys{index.Key(), data.Key()}
		w := MustSucceed(svc.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:          telem.SecondTS,
			Keys:           keys,
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
		}))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		hasData := func() bool {
			GinkgoHelper()
			iter := MustSucceed(svc.Framer.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   keys,
				Bounds: telem.TimeRangeMax,
			}))
			found := iter.SeekFirst()
			Expect(iter.Close()).To(Succeed())
			return found
		}
		Expect(hasData()).To(BeTrue())
		Expect(post(rootToken, "/api/v1/frame/delete", apiframer.DeleteRequest{
			Names:  []string{index.Name, data.Name},
			Bounds: telem.TimeRangeMax,
		}, nil)).To(Succeed())
		Expect(hasData()).To(BeFalse())
	})

	It("Should delete a time range of a virtual channel as a no-op", func(
		ctx SpecContext,
	) {
		virtual := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &virtual)
		})).To(Succeed())
		Expect(post(rootToken, "/api/v1/frame/delete", apiframer.DeleteRequest{
			Keys:   channel.Keys{virtual.Key()},
			Bounds: telem.TimeRangeMax,
		}, nil)).To(Succeed())
	})

	It("Should name the channels of a Cesium error that a gated route returns", func(
		ctx SpecContext,
	) {
		index := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &index)
		})).To(Succeed())
		data := channel.Channel{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		keys := channel.Keys{index.Key(), data.Key()}
		w := MustSucceed(svc.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: testSubject,
			Start:          telem.SecondTS,
			Keys:           keys,
		}))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
		}))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		bounds := telem.SecondTS.Range(3 * telem.SecondTS)
		Expect(post(rootToken, "/api/v1/frame/delete", apiframer.DeleteRequest{
			Keys:   channel.Keys{index.Key()},
			Bounds: bounds,
		}, nil)).To(MatchError(fmt.Sprintf(
			"channel %q: cannot delete the index on the time range %s: channel %q: "+
				"depends on the index",
			index.Name,
			bounds,
			data.Name,
		)))
	})

	It("Should name the channel of a create whose index is not an index", func(
		ctx SpecContext,
	) {
		index := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &index)
		})).To(Succeed())
		data := channel.Channel{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		Expect(post(rootToken, "/api/v1/channel/create", apichannel.CreateRequest{
			Channels: []apichannel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Index:    data.Key(),
			}},
		}, nil)).To(MatchError(fmt.Sprintf(
			"index: channel %q: not an index",
			data.Name,
		)))
	})

	It("Should delete a channel whose storage the Core holds", func(ctx SpecContext) {
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		Expect(post(rootToken, "/api/v1/channel/delete", apichannel.DeleteRequest{
			Keys: channel.Keys{ch.Key()},
		}, nil)).To(Succeed())
		Expect(svc.Channel.NewRetrieve().
			Where(channel.MatchKeys(ch.Key())).
			Exists(ctx, db)).To(BeFalse())
	})

	It("Should name the key of a create whose index does not exist", func() {
		missing := distchannel.NewKey(node.Identity.HostKey, 1<<19)
		Expect(post(rootToken, "/api/v1/channel/create", apichannel.CreateRequest{
			Channels: []apichannel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Index:    missing,
			}},
		}, nil)).To(MatchError(fmt.Sprintf(
			"index: channel %d does not exist",
			missing,
		)))
	})

	It("Should name the channel of an error that a frame read returns", func(
		ctx SpecContext,
	) {
		source := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &source)
		})).To(Succeed())
		var calc channel.Channel
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			c := calculation.Calculation{Expression: "return " + source.Name + " * 2"}
			created, err := svc.Calculation.NewWriter(tx).
				CreateOutput(ctx, &c, channel.Channel{Name: UniqueChannelName()})
			if err == nil {
				calc = created[0]
			}
			return err
		})).To(Succeed())
		status, body := readFrames(calc.Key())
		Expect(status).To(Equal(http.StatusBadRequest))
		Expect(decodeError(body)).To(MatchError(fmt.Sprintf(
			"channel %q: cannot open iterator on virtual channel: unsupported: query",
			source.Name,
		)))
	})

	It("Should name the channel of a storage error that stops a frame read", func(
		ctx SpecContext,
	) {
		index := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &index)
		})).To(Succeed())
		w := MustSucceed(svc.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:          telem.SecondTS,
			Keys:           channel.Keys{index.Key()},
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewUnary(
			index.Key(),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		faultyFS.SetOptions(fstestutil.WithFailReadAt())
		DeferCleanup(func() { faultyFS.SetOptions() })
		status, body := readFrames(index.Key())
		Expect(status).To(Equal(http.StatusOK))
		// The read fails before its first frame, so the body is only the terminator: a
		// kind byte and a length, then the error payload.
		Expect(len(body)).To(BeNumerically(">", 5))
		Expect(decodeError(body[5:])).To(MatchError(SatisfyAll(
			ContainSubstring(fmt.Sprintf("channel %q", index.Name)),
			ContainSubstring(fstestutil.ErrFault.Error()),
		)))
	})

	It("Should create a grant through the secret grant route", func(ctx SpecContext) {
		s := secret.Secret{Variant: secret.StoredSecret{Base: secret.Base{Name: "A"}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Secret.NewWriter(tx).Create(ctx, &s, []byte("value"))
		})).To(Succeed())
		rk := svc.Rack.EmbeddedKey
		t := task.Task{
			Type:   sift.ScanTaskType,
			Rack:   rk,
			Name:   "Scanner",
			Config: msgpack.EncodedJSON{"rate": 1},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		cmd := task.Command{
			Task: t.Key,
			Type: "test_connection",
			Key:  "cmd",
			Args: msgpack.EncodedJSON{"host": "plc"},
		}
		var res apisecret.GrantCreateResponse
		Expect(
			post(rootToken, "/api/v1/secret/grant/create", apisecret.GrantCreateRequest{
				Subject: rk.ResourceID(),
				Secrets: []secret.Key{s.Base().Key},
				Command: cmd,
			}, &res),
		).To(Succeed())
		spent, values := MustSucceed2(
			svc.Secret.Resolve(ctx, rk.ResourceID(), t.Key, res.Grant),
		)
		Expect(spent.Command).To(Equal(cmd))
		Expect(values).To(Equal(map[secret.Key][]byte{s.Base().Key: []byte("value")}))
	})
})

var _ = Describe("Auth reads", func() {
	DescribeTable(
		"Should serve each auth read to the root user over HTTP",
		func(path string, req any, field string) {
			var res map[string]any
			Expect(post(rootToken, path, req, &res)).To(Succeed())
			Expect(res).To(HaveKey(field))
		},
		Entry("sessions", "/api/v1/auth/session/retrieve", struct{}{}, "sessions"),
		Entry("API keys", "/api/v1/auth/api-key/retrieve", struct{}{}, "keys"),
		Entry("provider links", "/api/v1/auth/oidc/retrieve", struct{}{}, "links"),
		Entry("invites", "/api/v1/auth/oidc/invite/retrieve", struct{}{}, "invites"),
		Entry(
			"passwords",
			"/api/v1/auth/password/retrieve",
			map[string][]string{"usernames": {"root"}},
			"passwords",
		),
	)
})
