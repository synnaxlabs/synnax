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
	"maps"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	ni "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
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

var _ = Describe("Copier with devices", func() {
	const (
		root     = "projects/stand 3/"
		plcFile  = root + "devices/skid/plc.json"
		modFile  = root + "devices/mod 1.json"
		apiFile  = root + "devices/api.json"
		plcTask  = root + "tasks/read.json"
		modTask  = root + "tasks/digital read.json"
		password = "hunter2"
		serial   = "01A2B3C4"
	)
	var (
		// from holds the project Stand 3 with the devices PLC, API, and Mod 1, and a
		// task for the first and the last one.
		from core
		// to is the Core that gets the copy.
		to    core
		files map[string]string
	)
	runs := func(ctx SpecContext, on core, all ...rack.Integration) {
		GinkgoHelper()
		on.write(ctx, func(tx gorp.Tx) error {
			return on.Rack.NewWriter(tx).Apply(ctx, embeddedRack, rack.NewSetAction(
				rack.SetPayload{Path: []string{"integrations"}, Value: all},
			))
		})
	}
	createModule := func(
		ctx SpecContext, on core, name, serial string, in *project.Key,
	) ni.Device {
		GinkgoHelper()
		d := defaults.Fill(ni.Device{
			Rack: embeddedRack, Name: name, Project: in, Serial: &serial,
			ResourceName: "PXI1Slot" + serial, Model: "PXI-6255",
			Hardware: new(ni.Hardware{}), Identifier: new("M1"),
		})
		on.write(ctx, func(tx gorp.Tx) error {
			return on.NI.Devices.NewWriter(tx).Create(ctx, &d)
		})
		return d
	}
	createCertificate := func(ctx SpecContext, on core) certificate.Key {
		GinkgoHelper()
		pem, key := certtestutil.NewPair()
		cert := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: "Plant"}, Pem: pem,
		}}
		on.write(ctx, func(tx gorp.Tx) error {
			return on.Certificate.NewWriter(tx).Create(ctx, &cert, []byte(key))
		})
		return cert.Base().Key
	}
	createSecret := func(ctx SpecContext, on core) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "API password"},
		}}
		on.write(ctx, func(tx gorp.Tx) error {
			return on.Secret.NewWriter(tx).Create(ctx, &s, []byte(password))
		})
		return s.Base().Key
	}
	BeforeEach(func(ctx SpecContext) {
		from, to = openCore(ctx), openCore(ctx)
		for _, on := range []core{from, to} {
			runs(
				ctx,
				on,
				rack.IntegrationHTTP,
				rack.IntegrationModbus,
				rack.IntegrationNI,
			)
		}
		p := from.createProject(ctx, "Stand 3")
		skid := from.createGroup(ctx, group.Group{
			Name:   "Skid",
			Scope:  resource.TypeDevice,
			Parent: new(embeddedRack.ResourceID()),
		})
		plc := modbustestutil.NewServer(embeddedRack)
		plc.Name, plc.Project, plc.Group = "PLC", &p.Key, &skid.Key
		mod := createModule(ctx, from, "Mod 1", serial, &p.Key)
		api := defaults.Fill(httpserver.Server{
			Rack:    embeddedRack,
			Name:    "API",
			Project: &p.Key,
			Address: net.Address{Host: "fridge.example.com"},
			Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{
					Variant: tls.SystemRootsServerTrust{},
				},
				ClientCertificate: new(createCertificate(ctx, from)),
			}}},
			Auth: auth.Auth{Variant: auth.BasicAuth{
				Username: "operator", Password: new(createSecret(ctx, from)),
			}},
		})
		from.write(ctx, func(tx gorp.Tx) error {
			if err := from.HTTP.Servers.NewWriter(tx).Create(ctx, &api); err != nil {
				return err
			}
			return from.Modbus.Servers.NewWriter(tx).Create(ctx, &plc)
		})
		for _, t := range []task.Task{
			{Name: "Read", Type: "modbus_read", Config: msgpack.EncodedJSON{
				"device": plc.Key.String(), "channels": []any{},
			}},
			{Name: "Digital read", Type: "ni_digital_read", Config: msgpack.EncodedJSON{
				"channels": []any{msgpack.EncodedJSON{
					"key": "di", "port": 0, "disabled": true, "device": mod.Key.String(),
				}},
			}},
		} {
			t.Project, t.Rack = &p.Key, new(embeddedRack)
			from.write(ctx, func(tx gorp.Tx) error {
				return from.Task.NewWriter(tx).Create(ctx, &t)
			})
		}
		exported, _ := MustSucceed2(
			copierOf(from).Export(ctx, from.db, p.Key, nil),
		)
		files = contents(exported)
	})

	plan := func(ctx SpecContext, picks ...impact.CopyPick) (session.Copy, error) {
		GinkgoHelper()
		copier := copierOf(to)
		read := MustSucceed(copier.ReadProject(ctx, files, picks))
		tx := to.db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		return copier.Plan(ctx, tx, read, session.CopyOptions{})
	}
	create := func(
		ctx SpecContext, picks ...impact.CopyPick,
	) (made session.Copy, err error) {
		GinkgoHelper()
		copier := copierOf(to)
		read := MustSucceed(copier.ReadProject(ctx, files, picks))
		err = to.db.WithTx(ctx, func(tx gorp.Tx) error {
			made, err = copier.CreateProject(ctx, tx, read, session.CopyOptions{})
			return err
		})
		return made, err
	}
	pick := func(path string, p impact.UnitPick) impact.CopyPick {
		p.Path = path
		return impact.CopyPick{UnitPick: p}
	}
	confirm := func(path string) impact.CopyPick {
		return pick(path, impact.UnitPick{Choice: new(impact.UnitChoiceApply)})
	}
	match := func(path string, id resource.ID) impact.CopyPick {
		return pick(path, impact.UnitPick{Device: &id})
	}
	lineAt := func(made session.Copy, path string) impact.UnitLine {
		GinkgoHelper()
		return MustBeOK(lo.Find(made.Lines, func(l impact.UnitLine) bool {
			return l.Path == path
		}))
	}
	serversOf := func(ctx SpecContext) (all []modbus.Server) {
		GinkgoHelper()
		Expect(to.Modbus.Servers.NewRetrieve().
			Entries(&all).
			Exec(ctx, to.db)).To(Succeed())
		return all
	}
	taskOf := func(ctx SpecContext, name string) (t task.Task) {
		GinkgoHelper()
		Expect(to.Task.NewRetrieve().
			Where(task.MatchNames(name)).
			Entry(&t).
			Exec(ctx, to.db)).To(Succeed())
		return t
	}

	It("Should export each device with no secret value and no hardware fact", func() {
		Expect(files).To(HaveKey(plcFile))
		Expect(files).To(HaveKey(modFile))
		Expect(files).To(HaveKeyWithValue(
			apiFile, ContainSubstring("fridge.example.com"),
		))
		all := strings.Join(slices.Collect(maps.Values(files)), "\n")
		for _, fact := range []string{password, serial, "PXI1Slot", "PXI-6255"} {
			Expect(all).ToNot(ContainSubstring(fact))
		}
	})

	It("Should list every device, and leave it out with no pick", func(
		ctx SpecContext,
	) {
		planned := MustSucceed(plan(ctx))
		made := MustSucceed(create(ctx))
		Expect(made.Lines).To(Equal(planned.Lines))
		Expect(lo.Map(made.Lines, func(l impact.UnitLine, _ int) string {
			return l.Path
		})).To(Equal([]string{apiFile, modFile, plcFile, modTask, plcTask}))
		for _, path := range []string{apiFile, modFile, plcFile} {
			l := lineAt(made, path)
			Expect(l.Change).To(Equal(impact.UnitChangeCreate))
			Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			Expect(l.After).ToNot(BeNil())
		}
		Expect(serversOf(ctx)).To(BeEmpty())
		Expect(taskOf(ctx, "Read").Config["device"]).To(BeNil())
		Expect(lineAt(made, plcTask).Unmatched).To(Equal([]impact.UnmatchedLink{{
			Field: "device", Type: resource.TypeModbusServer, Name: "PLC",
		}}))
	})

	It("Should make a device that a person confirmed and link its task", func(
		ctx SpecContext,
	) {
		made := MustSucceed(create(ctx, confirm(plcFile)))
		all := serversOf(ctx)
		Expect(all).To(HaveLen(1))
		Expect(all[0].Name).To(Equal("PLC"))
		Expect(all[0].Project).To(HaveValue(Equal(made.Project.Key)))
		Expect(all[0].Rack).To(Equal(embeddedRack))
		Expect(made.Records).To(ContainElement(all[0].ResourceID()))
		Expect(taskOf(ctx, "Read").Config["device"]).To(Equal(all[0].Key.String()))
		Expect(lineAt(made, plcFile).Choice).
			To(HaveValue(Equal(impact.UnitChoiceApply)))
		Expect(lo.Map(made.Lines, func(l impact.UnitLine, _ int) string {
			return l.Path
		})).ToNot(ContainElement(plcTask))
	})

	It("Should store the connection as the person changed it", func(ctx SpecContext) {
		p := confirm(apiFile)
		p.File = new(strings.Replace(
			files[apiFile], "fridge.example.com", "lab.example.com", 1,
		))
		made := MustSucceed(create(ctx, p))
		var s httpserver.Server
		Expect(to.HTTP.Servers.NewRetrieve().
			Entry(&s).
			Exec(ctx, to.db)).To(Succeed())
		Expect(s.Address.Host).To(BeEquivalentTo("lab.example.com"))
		Expect(lineAt(made, apiFile).After).
			To(HaveValue(ContainSubstring("lab.example.com")))
	})

	It("Should list a secret and a certificate with no match, and link those with "+
		"their names", func(ctx SpecContext) {
		unmatched := ConsistOf(
			impact.UnmatchedLink{
				Field: "auth.password", Type: resource.TypeSecret, Name: "API password",
			},
			SatisfyAll(
				HaveField("Type", resource.TypeCertificate), HaveField("Name", "Plant"),
			),
		)
		Expect(lineAt(MustSucceed(plan(ctx)), apiFile).Unmatched).To(unmatched)
		Expect(lineAt(MustSucceed(plan(ctx, confirm(apiFile))), apiFile).Unmatched).
			To(unmatched)
		key, cert := createSecret(ctx, to), createCertificate(ctx, to)
		Expect(lineAt(MustSucceed(plan(ctx)), apiFile).Unmatched).To(BeEmpty())
		MustSucceed(create(ctx, confirm(apiFile)))
		var s httpserver.Server
		Expect(to.HTTP.Servers.NewRetrieve().
			Entry(&s).
			Exec(ctx, to.db)).To(Succeed())
		basic, ok := s.Auth.Variant.(auth.BasicAuth)
		Expect(MustBeOK(basic, ok).Password).To(HaveValue(Equal(key)))
		secured, ok := s.Transport.Variant.(tls.TLSTransport)
		Expect(MustBeOK(secured, ok).TLS.ClientCertificate).
			To(HaveValue(Equal(cert)))
	})

	Describe("racks", func() {
		var bench rack.Rack
		BeforeEach(func(ctx SpecContext) {
			bench = rack.Rack{
				Name:         "Bench",
				Integrations: []rack.Integration{rack.IntegrationModbus},
			}
			to.write(ctx, func(tx gorp.Tx) error {
				return to.Rack.NewWriter(tx).Create(ctx, &bench)
			})
		})

		It("Should ask for a rack when more than one fits", func(ctx SpecContext) {
			kept := lineAt(MustSucceed(plan(ctx)), plcFile)
			Expect(kept.Racks).To(ConsistOf(embeddedRack, bench.Key))
			Expect(kept.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			asked := lineAt(MustSucceed(plan(ctx, confirm(plcFile))), plcFile)
			Expect(asked.Racks).To(ConsistOf(embeddedRack, bench.Key))
			Expect(asked.Choice).To(BeNil())
			Expect(create(ctx, confirm(plcFile))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(plcFile)),
				MatchError(ContainSubstring("needs a rack, and more than one fits")),
			))
		})

		It("Should make the device on the rack that a person picked", func(
			ctx SpecContext,
		) {
			p := confirm(plcFile)
			p.Rack = &bench.Key
			MustSucceed(create(ctx, p))
			all := serversOf(ctx)
			Expect(all).To(HaveLen(1))
			Expect(all[0].Rack).To(Equal(bench.Key))
		})

		It("Should refuse a rack that does not run the integration", func(
			ctx SpecContext,
		) {
			p := confirm(apiFile)
			p.Rack = &bench.Key
			Expect(plan(ctx, p)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(apiFile)),
				MatchError(ContainSubstring("cannot use rack")),
			))
		})
	})

	It("Should refuse a confirmed device that no rack can run", func(ctx SpecContext) {
		runs(ctx, to, rack.IntegrationHTTP)
		MustSucceed(plan(ctx))
		Expect(plan(ctx, confirm(plcFile))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(plcFile)),
			MatchError(ContainSubstring("no rack runs the modbus integration")),
		))
	})

	Describe("found devices", func() {
		var found ni.Device
		BeforeEach(func(ctx SpecContext) {
			found = createModule(ctx, to, "Module found", "99", nil)
		})
		stored := func(ctx SpecContext) (d ni.Device) {
			GinkgoHelper()
			Expect(to.NI.Devices.NewRetrieve().
				Where(ni.MatchKeys(found.Key)).
				Entry(&d).
				Exec(ctx, to.db)).To(Succeed())
			return d
		}

		It("Should list the global devices of its type", func(ctx SpecContext) {
			Expect(lineAt(MustSucceed(plan(ctx)), modFile).Devices).
				To(ConsistOf(found.ResourceID()))
			MustSucceed(create(ctx))
			Expect(stored(ctx)).To(Equal(found))
		})

		It("Should move the picked device into the project and link its task", func(
			ctx SpecContext,
		) {
			made := MustSucceed(create(ctx, match(modFile, found.ResourceID())))
			got := stored(ctx)
			Expect(got.Name).To(Equal("Mod 1"))
			Expect(got.Project).To(HaveValue(Equal(made.Project.Key)))
			Expect(got.Serial).To(Equal(found.Serial))
			Expect(got.ResourceName).To(Equal(found.ResourceName))
			l := lineAt(made, modFile)
			Expect(l.Change).To(Equal(impact.UnitChangeRename))
			Expect(l.Record).To(HaveValue(Equal(found.ResourceID())))
			Expect(l.From).To(HaveValue(Equal("devices/module found.json")))
			Expect(taskOf(ctx, "Digital read").Config).To(HaveKeyWithValue(
				"channels",
				ConsistOf(HaveKeyWithValue("device", found.Key.String())),
			))
		})

		It("Should not list a device that the subject cannot read", func(
			ctx SpecContext,
		) {
			copier := copierOf(to)
			read := MustSucceed(copier.ReadProject(ctx, files, nil))
			tx := to.db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			made := MustSucceed(copier.Plan(ctx, tx, read, session.CopyOptions{
				Retrievable: func(id resource.ID) bool { return id != found.ResourceID() },
				Allows:      func(access.Action, resource.ID) bool { return true },
			}))
			Expect(lineAt(made, modFile).Devices).To(BeEmpty())
		})

		DescribeTable("Should refuse", func(
			ctx SpecContext, picks func() []impact.CopyPick, at, message string,
		) {
			Expect(plan(ctx, picks()...)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(at)),
				MatchError(ContainSubstring(message)),
			))
		},
			Entry("to make a found device", func() []impact.CopyPick {
				return []impact.CopyPick{confirm(modFile)}
			}, modFile, "a scan finds this device"),
			Entry("a device and a pick that leaves it out", func() []impact.CopyPick {
				p := match(modFile, found.ResourceID())
				p.Choice = new(impact.UnitChoiceKeep)
				return []impact.CopyPick{p}
			}, modFile, "pick its device or leave it out, not both"),
			Entry("a device that the Core does not have", func() []impact.CopyPick {
				return []impact.CopyPick{match(modFile, ni.ResourceID(ni.Key{1}))}
			}, modFile, "with no file has this key"),
			Entry("a device for a file that a person set up", func() []impact.CopyPick {
				return []impact.CopyPick{match(plcFile, found.ResourceID())}
			}, plcFile, "needs no device"),
		)

		It("Should refuse one device for two files", func(ctx SpecContext) {
			second := root + "devices/mod 2.json"
			files[second] = strings.Replace(files[modFile], "Mod 1", "Mod 2", 1)
			Expect(plan(
				ctx,
				match(modFile, found.ResourceID()),
				match(second, found.ResourceID()),
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(second)),
				MatchError(ContainSubstring("with no file has this key")),
			))
		})
	})

	Describe("global devices", func() {
		const globalPLC = "devices/skid/plc.json"
		// makeGlobal moves each file of the project whose path starts with prefix to
		// the
		// global files.
		makeGlobal := func(prefix string) {
			for path, text := range maps.Clone(files) {
				if at := strings.TrimPrefix(path, root); at != path &&
					strings.HasPrefix(at, prefix) {
					delete(files, path)
					files[at] = text
				}
			}
		}

		It("Should link the one with its name in any folder, with no line", func(
			ctx SpecContext,
		) {
			makeGlobal("devices/skid/")
			plc := modbustestutil.NewServer(embeddedRack)
			plc.Name = "PLC"
			to.write(ctx, func(tx gorp.Tx) error {
				return to.Modbus.Servers.NewWriter(tx).Create(ctx, &plc)
			})
			made := MustSucceed(create(ctx))
			Expect(serversOf(ctx)).To(ConsistOf(SatisfyAll(
				HaveField("Key", plc.Key), HaveField("Project", BeNil()),
			)))
			Expect(taskOf(ctx, "Read").Config["device"]).To(Equal(plc.Key.String()))
			Expect(lo.Map(made.Lines, func(l impact.UnitLine, _ int) string {
				return l.Path
			})).ToNot(ContainElement(BeElementOf(globalPLC, plcTask)))
		})

		It("Should refuse a pick for the one that the Core has", func(ctx SpecContext) {
			makeGlobal("devices/skid/")
			plc := modbustestutil.NewServer(embeddedRack)
			plc.Name = "PLC"
			to.write(ctx, func(tx gorp.Tx) error {
				return to.Modbus.Servers.NewWriter(tx).Create(ctx, &plc)
			})
			Expect(plan(ctx, confirm(globalPLC))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(globalPLC)),
				MatchError(
					ContainSubstring("this Core has a global device with this name"),
				),
			))
		})

		It("Should make a confirmed one in the project when the Core lacks it", func(
			ctx SpecContext,
		) {
			makeGlobal("devices/skid/")
			Expect(lineAt(MustSucceed(plan(ctx)), globalPLC).Choice).
				To(HaveValue(Equal(impact.UnitChoiceKeep)))
			made := MustSucceed(create(ctx, confirm(globalPLC)))
			Expect(serversOf(ctx)).To(ConsistOf(
				HaveField("Project", HaveValue(Equal(made.Project.Key))),
			))
		})

		It("Should not offer a device that another file names", func(ctx SpecContext) {
			second := root + "devices/mod 2.json"
			files[second] = strings.Replace(files[modFile], "Mod 1", "Mod 2", 1)
			makeGlobal("devices/mod 1.json")
			named := createModule(ctx, to, "Mod 1", "98", nil)
			free := createModule(ctx, to, "Module found", "99", nil)
			Expect(lineAt(MustSucceed(plan(ctx)), second).Devices).
				To(ConsistOf(free.ResourceID()))
			Expect(plan(ctx, match(second, named.ResourceID()))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("with no file has this key")),
			))
		})
	})

	It("Should refuse a changed file with no choice", func(ctx SpecContext) {
		Expect(copierOf(to).ReadProject(ctx, files, []impact.CopyPick{{
			Path: plcFile, File: new(files[plcFile]),
		}})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				`the pick for "`+plcFile+`" changes the device and leaves it out`,
			)),
		))
	})

	DescribeTable("Should refuse picks with", func(
		ctx SpecContext, picks []impact.CopyPick, message string,
	) {
		Expect(copierOf(to).ReadProject(ctx, files, picks)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(message)),
		))
	},
		Entry("the file of another type", []impact.CopyPick{confirm(plcTask)},
			`no file of a device is at "`+plcTask+`"`),
		Entry("a path with no file", []impact.CopyPick{{
			Path: root + "devices/new.json",
			File: new("{}"),
		}}, `no file of a device is at "`+root+`devices/new.json"`),
		Entry("a rack and no choice", []impact.CopyPick{{
			Path: plcFile, Rack: new(embeddedRack),
		}}, `the pick for "`+plcFile+`" changes the device and leaves it out`),
		Entry("a rack for a device that it leaves out", []impact.CopyPick{{
			Path: plcFile, Rack: new(embeddedRack), Choice: new(impact.UnitChoiceKeep),
		}}, `the pick for "`+plcFile+`" changes the device and leaves it out`),
		Entry("one path twice", []impact.CopyPick{confirm(plcFile), confirm(plcFile)},
			`"`+plcFile+`" has more than one pick`),
	)
})
