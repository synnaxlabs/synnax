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
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	labjack "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	logversions "github.com/synnaxlabs/synnax/pkg/service/log/versions"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	chassisversions "github.com/synnaxlabs/synnax/pkg/service/ni/chassis/versions"
	ni "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	panelversions "github.com/synnaxlabs/synnax/pkg/service/panel/versions"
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

var _ = Describe("Applier with device files", func() {
	const (
		plcFile  = "devices/skid/plc.json"
		taskFile = "tasks/read.json"
	)
	var (
		c       core
		applier *session.Applier
		proj    project.Project
		// skid is a group below the rack.
		skid group.Group
	)
	// runs sets the integrations that the Driver of the rack r runs.
	runs := func(ctx SpecContext, all ...rack.Integration) {
		GinkgoHelper()
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Rack.NewWriter(tx).Apply(ctx, embeddedRack, rack.NewSetAction(
				rack.SetPayload{Path: []string{"integrations"}, Value: all},
			))
		})
	}
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		applier = c.applier()
		runs(ctx, rack.IntegrationHTTP, rack.IntegrationModbus)
		proj = c.createProject(ctx, "Stand 3")
		skid = c.createGroup(ctx, group.Group{
			Name:   "Skid",
			Scope:  resource.TypeDevice,
			Parent: new(embeddedRack.ResourceID()),
		})
	})

	export := func(ctx SpecContext, p project.Project) map[string]string {
		GinkgoHelper()
		files := MustSucceed(applier.Export(
			ctx, c.db, session.Units{Projects: []project.Key{p.Key}}, nil,
		))
		out := contents(files)
		delete(out, "synnax.json")
		return out
	}
	plan := func(
		ctx SpecContext, unit session.Unit, picks ...impact.UnitPick,
	) (session.UnitResult, error) {
		GinkgoHelper()
		read := MustSucceed(applier.Read(ctx, unit))
		tx := c.db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		return applier.Plan(ctx, tx, read, session.UnitOptions{Picks: picks})
	}
	apply := func(
		ctx SpecContext, unit session.Unit, opts session.UnitOptions,
	) (res session.UnitResult, err error) {
		GinkgoHelper()
		read := MustSucceed(applier.Read(ctx, unit))
		err = c.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			res, err = applier.Apply(ctx, tx, read, opts)
			return err
		})
		return res, err
	}
	// applied applies the files that the Core holds of the project, so they are the
	// base of the unit that it returns.
	applied := func(ctx SpecContext) session.Unit {
		GinkgoHelper()
		files := export(ctx, proj)
		MustSucceed(apply(ctx, session.Unit{
			Path: standFolder, Project: &proj.Key, Files: files, Commit: firstCommit,
		}, session.UnitOptions{}))
		return session.Unit{
			Path:      standFolder,
			Project:   &proj.Key,
			Files:     maps.Clone(files),
			Commit:    secondCommit,
			Base:      new(firstCommit),
			BaseFiles: files,
		}
	}
	// appliedGlobal does the same with the files of the Global tier.
	appliedGlobal := func(ctx SpecContext) session.Unit {
		GinkgoHelper()
		files := MustSucceed(applier.Export(
			ctx, c.db, session.Units{Global: true}, nil,
		))
		base := contents(files)
		MustSucceed(apply(ctx, session.Unit{
			Files: base, Commit: firstCommit,
		}, session.UnitOptions{}))
		return session.Unit{
			Files: maps.Clone(base), Commit: secondCommit,
			Base: new(firstCommit), BaseFiles: base,
		}
	}
	// copied returns files, those of the project, as a unit that makes the project
	// Stand 4.
	copied := func(files map[string]string) session.Unit {
		out := lo.MapKeys(files, func(_, at string) string {
			return strings.Replace(at, standFolder, "projects/stand 4", 1)
		})
		out["projects/stand 4/project.json"] = strings.Replace(
			out["projects/stand 4/project.json"], "Stand 3", "Stand 4", 1,
		)
		return session.Unit{
			Path: "projects/stand 4", Files: out, Commit: firstCommit,
		}
	}
	// stand4 returns the project that the apply of copied made. The result of an apply
	// does not name it.
	stand4 := func(ctx SpecContext) (p project.Project) {
		GinkgoHelper()
		Expect(c.Project.NewRetrieve().
			Where(project.MatchNames("Stand 4")).
			Entry(&p).
			Exec(ctx, c.db)).To(Succeed())
		return p
	}
	only := func(res session.UnitResult) impact.UnitLine {
		GinkgoHelper()
		Expect(res.Lines).To(HaveLen(1))
		return res.Lines[0]
	}
	createModbus := func(ctx SpecContext) modbus.Server {
		GinkgoHelper()
		s := modbustestutil.NewServer(embeddedRack)
		s.Name, s.Project, s.Group = "PLC", &proj.Key, &skid.Key
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Modbus.Servers.NewWriter(tx).Create(ctx, &s)
		})
		return s
	}
	modbusOf := func(ctx SpecContext, p project.Key) (s modbus.Server) {
		GinkgoHelper()
		Expect(c.Modbus.Servers.NewRetrieve().
			Where(modbus.MatchProjects(p)).
			Entry(&s).
			Exec(ctx, c.db)).To(Succeed())
		return s
	}
	createTask := func(ctx SpecContext, device modbus.Key) task.Task {
		GinkgoHelper()
		t := task.Task{
			Name:    "Read",
			Type:    "modbus_read",
			Project: &proj.Key,
			Rack:    new(embeddedRack),
			Config: msgpack.EncodedJSON{
				"device": device.String(), "channels": []any{},
			},
		}
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Task.NewWriter(tx).Create(ctx, &t)
		})
		return t
	}

	It("Should make a device and link the task of the same files to it", func(
		ctx SpecContext,
	) {
		createTask(ctx, createModbus(ctx).Key)
		files := export(ctx, proj)
		Expect(files).To(HaveKey(standFolder + "/" + plcFile))
		unit := copied(files)
		MustSucceed(apply(ctx, unit, session.UnitOptions{}))

		stored := modbusOf(ctx, stand4(ctx).Key)
		Expect(stored.Rack).To(Equal(embeddedRack))
		Expect(stored.Group).To(HaveValue(Equal(skid.Key)))
		var made task.Task
		Expect(c.Task.NewRetrieve().
			Where(task.MatchProjects(stand4(ctx).Key)).
			Entry(&made).
			Exec(ctx, c.db)).To(Succeed())
		Expect(made.Config).To(HaveKeyWithValue("device", stored.Key.String()))

		Expect(export(ctx, stand4(ctx))).To(Equal(unit.Files))
	})

	It("Should have no line for a device that the Core holds", func(ctx SpecContext) {
		createTask(ctx, createModbus(ctx).Key)
		Expect(MustSucceed(plan(ctx, applied(ctx))).Lines).To(BeEmpty())
	})

	It("Should change the address of a device and keep its key", func(ctx SpecContext) {
		s := createModbus(ctx)
		unit := applied(ctx)
		at := standFolder + "/" + plcFile
		Expect(unit.Files[at]).To(ContainSubstring("127.0.0.1"))
		unit.Files[at] = strings.Replace(unit.Files[at], "127.0.0.1", "10.0.0.7", 1)
		l := only(MustSucceed(apply(ctx, unit, session.UnitOptions{})))
		Expect(l.Path).To(Equal(plcFile))
		Expect(l.Change).To(Equal(impact.UnitChangeUpdate))
		Expect(l.Unmatched).To(BeEmpty())

		stored := modbusOf(ctx, proj.Key)
		Expect(stored.Key).To(Equal(s.Key))
		Expect(stored.Connection.Variant).
			To(HaveField("Address.Host", BeEquivalentTo("10.0.0.7")))
	})

	It("Should move a device out of its folders", func(ctx SpecContext) {
		s := createModbus(ctx)
		unit := applied(ctx)
		was, is := standFolder+"/"+plcFile, standFolder+"/devices/plc.json"
		unit.Files[is] = unit.Files[was]
		delete(unit.Files, was)
		l := only(MustSucceed(apply(ctx, unit, session.UnitOptions{})))
		Expect(l.Change).To(Equal(impact.UnitChangeRename))

		stored := modbusOf(ctx, proj.Key)
		Expect(stored.Key).To(Equal(s.Key))
		Expect(stored.Group).To(BeNil())
		Expect(export(ctx, proj)).To(HaveKey(is))
	})

	It("Should update a device that a scan found from its file", func(
		ctx SpecContext,
	) {
		d := defaults.Fill(ni.Device{
			Rack: embeddedRack, Name: "Mod 1", Project: &proj.Key,
			Serial: new("01A2B3C4"), ResourceName: "PXI1Slot2", Model: "PXI-6255",
			Hardware: new(ni.Hardware{}), Identifier: new("M1"),
		})
		c.write(ctx, func(tx gorp.Tx) error {
			return c.NI.Devices.NewWriter(tx).Create(ctx, &d)
		})
		unit := applied(ctx)
		at := standFolder + "/devices/mod 1.json"
		Expect(unit.Files[at]).To(ContainSubstring(`"M1"`))
		unit.Files[at] = strings.Replace(unit.Files[at], `"M1"`, `"S3M1"`, 1)
		l := only(MustSucceed(apply(ctx, unit, session.UnitOptions{})))
		Expect(l.Change).To(Equal(impact.UnitChangeUpdate))

		var stored ni.Device
		Expect(c.NI.Devices.NewRetrieve().
			Where(ni.MatchKeys(d.Key)).
			Entry(&stored).
			Exec(ctx, c.db)).To(Succeed())
		Expect(stored.Identifier).To(HaveValue(Equal("S3M1")))
		Expect(stored.Serial).To(Equal(d.Serial))
		Expect(stored.ResourceName).To(Equal(d.ResourceName))
	})

	It("Should move a device to another folder and keep the shared one", func(
		ctx SpecContext,
	) {
		s := createModbus(ctx)
		unit := applied(ctx)
		was, is := standFolder+"/"+plcFile, standFolder+"/devices/pump/bay/plc.json"
		unit.Files[is] = unit.Files[was]
		delete(unit.Files, was)
		delete(unit.Files, standFolder+"/devices/skid/folder.json")
		l := only(MustSucceed(apply(ctx, unit, session.UnitOptions{})))
		Expect(l.Change).To(Equal(impact.UnitChangeRename))
		Expect(l.From).To(HaveValue(Equal(plcFile)))

		stored := modbusOf(ctx, proj.Key)
		Expect(stored.Key).To(Equal(s.Key))
		var bay, pump group.Group
		Expect(c.Group.NewRetrieve().
			Where(group.MatchKeys(*stored.Group)).
			Entry(&bay).
			Exec(ctx, c.db)).To(Succeed())
		Expect(c.Group.NewRetrieve().
			Where(group.MatchNames("pump")).
			Entry(&pump).
			Exec(ctx, c.db)).To(Succeed())
		Expect(bay.Name).To(Equal("bay"))
		Expect(bay.Parent).To(HaveValue(Equal(pump.ResourceID())))
		Expect(pump.Parent).To(HaveValue(Equal(embeddedRack.ResourceID())))
		Expect(c.Group.NewRetrieve().
			Where(group.MatchKeys(skid.Key)).
			Exists(ctx, c.db)).To(BeTrue())
	})

	It("Should refuse a task whose device has no file anymore", func(
		ctx SpecContext,
	) {
		createTask(ctx, createModbus(ctx).Key)
		unit := applied(ctx)
		delete(unit.Files, standFolder+"/"+plcFile)
		Expect(plan(ctx, unit)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(taskFile)),
			MatchError(ContainSubstring(
				`the file of the modbus_server at "PLC" is gone`,
			)),
		))
	})

	It("Should plan the delete of a global device and show the task that uses it", func(
		ctx SpecContext,
	) {
		s := modbustestutil.NewServer(embeddedRack)
		s.Name = "PLC"
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Modbus.Servers.NewWriter(tx).Create(ctx, &s)
		})
		t := createTask(ctx, s.Key)
		unit := appliedGlobal(ctx)
		delete(unit.Files, "devices/plc.json")
		res := MustSucceed(plan(ctx, unit))
		Expect(only(res).Change).To(Equal(impact.UnitChangeDelete))
		Expect(res.Holders.Entries).To(ContainElement(SatisfyAll(
			HaveField("Record", t.ResourceID()),
			HaveField("Effect", impact.EffectRestrict),
			HaveField("Choices", ConsistOf(impact.EffectCancel, impact.EffectDelete)),
		)))
		MustSucceed(apply(ctx, unit, session.UnitOptions{
			HolderPicks: map[resource.ID]impact.Effect{
				t.ResourceID(): impact.EffectDelete,
			},
		}))
		Expect(c.Modbus.Servers.NewRetrieve().
			Where(modbus.MatchKeys(s.Key)).
			Exists(ctx, c.db)).To(BeFalse())
	})

	It("Should refuse a new device when no rack runs its integration", func(
		ctx SpecContext,
	) {
		createModbus(ctx)
		unit := copied(export(ctx, proj))
		runs(ctx, rack.IntegrationHTTP)
		Expect(plan(ctx, unit)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(plcFile)),
			MatchError(ContainSubstring("no rack runs the modbus integration")),
		))
	})

	It("Should ask for the rack of a new device when more than one fits", func(
		ctx SpecContext,
	) {
		createModbus(ctx)
		unit := copied(export(ctx, proj))
		second := rack.Rack{
			Name: "Bench", Integrations: []rack.Integration{rack.IntegrationModbus},
		}
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Rack.NewWriter(tx).Create(ctx, &second)
		})
		l := MustBeOK(lo.Find(
			MustSucceed(plan(ctx, unit)).Lines,
			func(l impact.UnitLine) bool { return l.Path == plcFile },
		))
		Expect(l.Choice).To(BeNil())
		Expect(l.Racks).To(ConsistOf(embeddedRack, second.Key))
		Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(plcFile)),
			MatchError(ContainSubstring("needs a rack")),
		))
		MustSucceed(apply(ctx, unit, session.UnitOptions{
			Picks: []impact.UnitPick{{Path: plcFile, Rack: &second.Key}},
		}))
		stored := modbusOf(ctx, stand4(ctx).Key)
		Expect(stored.Rack).To(Equal(second.Key))
		var in group.Group
		Expect(c.Group.NewRetrieve().
			Where(group.MatchKeys(*stored.Group)).
			Entry(&in).
			Exec(ctx, c.db)).To(Succeed())
		Expect(in.Name).To(Equal("Skid"))
		Expect(in.Parent).To(HaveValue(Equal(second.Key.ResourceID())))
	})

	Describe("Files of found devices", func() {
		const (
			modFile   = "devices/mod 1.json"
			mod2File  = "devices/mod 2.json"
			readFile  = "tasks/digital read.json"
			panelFile = "panels/operations.json"
			logFile   = "logs/events.json"
		)
		// unit holds a module, a task that reads it, a panel that shows the task, and a
		// log, as the files of the new project Stand 4.
		var unit session.Unit
		createModule := func(
			ctx SpecContext, name, serial string, in *project.Key, of *chassis.Key,
		) ni.Device {
			GinkgoHelper()
			d := defaults.Fill(ni.Device{
				Rack: embeddedRack, Name: name, Project: in, Chassis: of,
				Serial: new(serial), ResourceName: "PXI1Slot" + serial,
				Model: "PXI-6255", Hardware: new(ni.Hardware{}),
				Identifier: new("M1"),
			})
			c.write(ctx, func(tx gorp.Tx) error {
				return c.NI.Devices.NewWriter(tx).Create(ctx, &d)
			})
			return d
		}
		createChassis := func(ctx SpecContext, name string) chassis.Chassis {
			GinkgoHelper()
			ch := defaults.Fill(chassis.Chassis{
				Rack: embeddedRack, Name: name, Serial: "9A",
				ResourceName: "PXI1", Model: "PXIe-1071",
			})
			c.write(ctx, func(tx gorp.Tx) error {
				return c.NI.Chassis.NewWriter(tx).Create(ctx, &ch)
			})
			return ch
		}
		module := func(ctx SpecContext, key ni.Key) (d ni.Device) {
			GinkgoHelper()
			Expect(c.NI.Devices.NewRetrieve().
				Where(ni.MatchKeys(key)).
				Entry(&d).
				Exec(ctx, c.db)).To(Succeed())
			return d
		}
		tasksOf := func(ctx SpecContext, p project.Key) (all []task.Task) {
			GinkgoHelper()
			Expect(c.Task.NewRetrieve().
				Where(task.MatchProjects(p)).
				Entries(&all).
				Exec(ctx, c.db)).To(Succeed())
			return all
		}
		reads := func(d ni.Device) OmegaMatcher {
			return HaveField("Config", HaveKeyWithValue("channels", ConsistOf(
				HaveKeyWithValue("device", d.Key.String()),
			)))
		}
		lineAt := func(res session.UnitResult, path string) impact.UnitLine {
			GinkgoHelper()
			return MustBeOK(lo.Find(res.Lines, func(l impact.UnitLine) bool {
				return l.Path == path
			}))
		}
		pickDevice := func(path string, id resource.ID) session.UnitOptions {
			return session.UnitOptions{
				Picks: []impact.UnitPick{{Path: path, Device: &id}},
			}
		}
		leaveOut := func(path string) session.UnitOptions {
			return session.UnitOptions{Picks: []impact.UnitPick{{
				Path: path, Choice: new(impact.UnitChoiceKeep),
			}}}
		}
		// again returns the files of unit as the next commit of Stand 4.
		again := func(ctx SpecContext) session.Unit {
			GinkgoHelper()
			return session.Unit{
				Path: unit.Path, Project: new(stand4(ctx).Key), Files: unit.Files,
				Commit: secondCommit, Base: &unit.Commit, BaseFiles: unit.Files,
			}
		}
		// onMod2 returns the next commit of Stand 4, which adds the file of a second
		// module and moves the task to it.
		onMod2 := func(ctx SpecContext) session.Unit {
			GinkgoHelper()
			next := again(ctx)
			next.Files = maps.Clone(unit.Files)
			for from, to := range map[string]string{
				modFile: mod2File, readFile: readFile,
			} {
				next.Files[unit.Path+"/"+to] = strings.Replace(
					unit.Files[unit.Path+"/"+from], "Mod 1", "Mod 2", 1,
				)
			}
			return next
		}
		BeforeEach(func(ctx SpecContext) {
			runs(ctx, rack.IntegrationModbus, rack.IntegrationNI)
			d := createModule(ctx, "Mod 1", "1", &proj.Key, nil)
			t := task.Task{
				Name: "Digital read", Type: "ni_digital_read", Project: &proj.Key,
				Rack: new(embeddedRack),
				Config: msgpack.EncodedJSON{
					"channels": []any{msgpack.EncodedJSON{
						"key": "di", "port": 0, "disabled": true,
						"device": d.Key.String(),
					}},
				},
			}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Task.NewWriter(tx).Create(ctx, &t)
			})
			unit = copied(export(ctx, proj))
			Expect(unit.Files).To(HaveKey(unit.Path + "/" + modFile))
			unit.Files[unit.Path+"/"+panelFile] = fmt.Sprintf(
				`{"type":"panel","version":%d,"name":"Operations","root":{`+
					`"variant":"leaf","tabs":[{"key":%q,"variant":"resource",`+
					`"resource":{"type":"task","key":"Digital read"}}]}}`,
				panelversions.Latest, uuid.New(),
			)
			unit.Files[unit.Path+"/"+logFile] = fmt.Sprintf(
				`{"type":"log","version":%d,"name":"Events","channels":[]}`,
				logversions.Latest,
			)
		})

		It("Should list the global devices of its type and refuse to choose", func(
			ctx SpecContext,
		) {
			ch := createChassis(ctx, "Chassis")
			b := createModule(ctx, "Slot B", "3", nil, nil)
			a := createModule(ctx, "Slot A", "2", nil, &ch.Key)
			res := MustSucceed(plan(ctx, unit))
			l := lineAt(res, modFile)
			Expect(l.Change).To(Equal(impact.UnitChangeCreate))
			Expect(l.Choice).To(BeNil())
			Expect(l.Record).To(BeNil())
			Expect(l.Devices).To(Equal([]resource.ID{a.ResourceID(), b.ResourceID()}))
			read := lineAt(res, readFile)
			Expect(read.WaitsFor).To(Equal([]string{modFile}))
			Expect(read.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			Expect(lineAt(res, logFile).WaitsFor).To(BeEmpty())
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(modFile)),
				MatchError(ContainSubstring(
					"a person must pick the device that it is, or leave the file out",
				)),
			))
		})

		It("Should list a file that no device can be yet", func(ctx SpecContext) {
			l := lineAt(MustSucceed(plan(ctx, unit)), modFile)
			Expect(l.Choice).To(BeNil())
			Expect(l.Devices).To(BeEmpty())
		})

		It("Should list no device that the subject cannot read", func(ctx SpecContext) {
			hidden := createModule(ctx, "Slot A", "2", nil, nil).ResourceID()
			seen := createModule(ctx, "Slot B", "3", nil, nil).ResourceID()
			read := MustSucceed(applier.Read(ctx, unit))
			tx := c.db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			res := MustSucceed(applier.Plan(ctx, tx, read, session.UnitOptions{
				Retrievable: func(id resource.ID) bool { return id != hidden },
			}))
			Expect(lineAt(res, modFile).Devices).To(Equal([]resource.ID{seen}))
		})

		It("Should write the file to the device and move it into the project", func(
			ctx SpecContext,
		) {
			d := createModule(ctx, "Slot A", "2", nil, nil)
			unit.Files[unit.Path+"/"+modFile] = strings.Replace(
				unit.Files[unit.Path+"/"+modFile], `"M1"`, `"S4M1"`, 1,
			)
			res := MustSucceed(apply(ctx, unit, pickDevice(modFile, d.ResourceID())))
			l := lineAt(res, modFile)
			Expect(l.Change).To(Equal(impact.UnitChangeRename))
			Expect(l.Side).To(Equal(impact.UnitSideFiles))
			Expect(l.Record).To(HaveValue(Equal(d.ResourceID())))
			Expect(l.From).To(HaveValue(Equal("devices/slot a.json")))
			Expect(l.Before).To(HaveValue(ContainSubstring(`"Slot A"`)))
			Expect(l.After).To(HaveValue(ContainSubstring(`"S4M1"`)))
			Expect(l.Devices).To(BeEmpty())

			stored := module(ctx, d.Key)
			Expect(stored.Project).To(HaveValue(Equal(stand4(ctx).Key)))
			Expect(stored.Name).To(Equal("Mod 1"))
			Expect(stored.Identifier).To(HaveValue(Equal("S4M1")))
			Expect(stored.Serial).To(Equal(d.Serial))
			Expect(stored.ResourceName).To(Equal(d.ResourceName))
			Expect(tasksOf(ctx, stand4(ctx).Key)).To(ConsistOf(reads(d)))
			Expect(MustSucceed(plan(ctx, again(ctx))).Lines).To(BeEmpty())
		})

		It("Should move a device that holds what the file says", func(ctx SpecContext) {
			d := createModule(ctx, "Slot A", "2", nil, nil)
			for at, text := range unit.Files {
				unit.Files[at] = strings.ReplaceAll(text, "Mod 1", "Slot A")
			}
			const slotFile = "devices/slot a.json"
			unit.Files[unit.Path+"/"+slotFile] = unit.Files[unit.Path+"/"+modFile]
			delete(unit.Files, unit.Path+"/"+modFile)
			MustSucceed(apply(ctx, unit, pickDevice(slotFile, d.ResourceID())))
			Expect(module(ctx, d.Key).Project).To(HaveValue(Equal(stand4(ctx).Key)))
		})

		It("Should take a pick of the device that the file has already", func(
			ctx SpecContext,
		) {
			d := createModule(ctx, "Slot A", "2", nil, nil)
			opts := pickDevice(modFile, d.ResourceID())
			MustSucceed(apply(ctx, unit, opts))
			Expect(MustSucceed(apply(ctx, again(ctx), opts)).Lines).To(BeEmpty())
		})

		It("Should leave out the device and its tasks until a person matches it", func(
			ctx SpecContext,
		) {
			res := MustSucceed(apply(ctx, unit, leaveOut(modFile)))
			Expect(lineAt(res, readFile).WaitsFor).To(Equal([]string{modFile}))
			p := stand4(ctx).Key
			Expect(tasksOf(ctx, p)).To(BeEmpty())
			Expect(export(ctx, stand4(ctx))).To(HaveKey(unit.Path + "/" + logFile))

			d := createModule(ctx, "Slot A", "2", nil, nil)
			next := again(ctx)
			res = MustSucceed(plan(ctx, next))
			l := lineAt(res, modFile)
			Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			Expect(l.Devices).To(Equal([]resource.ID{d.ResourceID()}))
			read := lineAt(res, readFile)
			Expect(read.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			Expect(read.WaitsFor).To(Equal([]string{modFile}))

			res = MustSucceed(apply(ctx, next, pickDevice(modFile, d.ResourceID())))
			Expect(lineAt(res, readFile).Side).To(Equal(impact.UnitSideBoth))
			Expect(tasksOf(ctx, p)).To(ConsistOf(reads(d)))
		})

		It("Should list the tab of a task that it leaves out, and take it later", func(
			ctx SpecContext,
		) {
			unmatched := ConsistOf(impact.UnmatchedLink{
				Field: "root.tabs.0.resource", Type: resource.TypeTask,
				Name: "Digital read",
			})
			res := MustSucceed(apply(ctx, unit, leaveOut(modFile)))
			Expect(lineAt(res, panelFile).Unmatched).To(unmatched)
			at := unit.Path + "/" + panelFile
			Expect(
				export(ctx, stand4(ctx))[at],
			).ToNot(ContainSubstring(`"Digital read"`))

			next := again(ctx)
			l := lineAt(MustSucceed(plan(ctx, next)), panelFile)
			Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			Expect(l.Unmatched).To(unmatched)

			d := createModule(ctx, "Slot A", "2", nil, nil)
			opts := pickDevice(modFile, d.ResourceID())
			opts.Picks = append(opts.Picks, impact.UnitPick{
				Path: panelFile, Choice: new(impact.UnitChoiceApply),
			})
			Expect(lineAt(MustSucceed(apply(ctx, next, opts)), panelFile).Unmatched).
				To(BeEmpty())
			Expect(export(ctx, stand4(ctx))[at]).To(ContainSubstring(`"Digital read"`))
		})

		It("Should not list the tab of a task of a project with the same name", func(
			ctx SpecContext,
		) {
			files := map[string]string{"synnax.json": `{"format":1}`}
			for _, at := range []string{modFile, readFile, panelFile} {
				files[at] = unit.Files[unit.Path+"/"+at]
			}
			files[panelFile] = strings.Replace(
				files[panelFile], `"key":"Digital read"`,
				`"key":"Digital read","project":"Stand 3"`, 1,
			)
			res := MustSucceed(plan(
				ctx, session.Unit{Commit: firstCommit, Files: files},
				impact.UnitPick{Path: modFile, Choice: new(impact.UnitChoiceKeep)},
				impact.UnitPick{Path: panelFile, Choice: new(impact.UnitChoiceKeep)},
			))
			Expect(lineAt(res, readFile).WaitsFor).To(Equal([]string{modFile}))
			Expect(lineAt(res, panelFile).Unmatched).To(BeEmpty())
		})

		It("Should leave a stored task as it is when it waits for a device", func(
			ctx SpecContext,
		) {
			d := createModule(ctx, "Slot A", "2", nil, nil)
			MustSucceed(apply(ctx, unit, pickDevice(modFile, d.ResourceID())))
			next := onMod2(ctx)
			res := MustSucceed(apply(ctx, next, leaveOut(mod2File)))
			Expect(lineAt(res, readFile).WaitsFor).To(Equal([]string{mod2File}))
			p := stand4(ctx).Key
			Expect(tasksOf(ctx, p)).To(ConsistOf(reads(d)))

			// The same files again, once a scan finds the module.
			next.Commit, next.Base = firstCommit, new(secondCommit)
			next.BaseFiles = next.Files
			l := lineAt(MustSucceed(plan(ctx, next)), readFile)
			Expect(l.WaitsFor).To(Equal([]string{mod2File}))
			Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			d2 := createModule(ctx, "Slot B", "3", nil, nil)
			res = MustSucceed(apply(ctx, next, pickDevice(mod2File, d2.ResourceID())))
			l = lineAt(res, readFile)
			Expect(l.Side).To(Equal(impact.UnitSideBoth))
			Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceApply)))
			Expect(tasksOf(ctx, p)).To(ConsistOf(reads(d2)))
		})

		It("Should not bring back a deleted task with a device of a new file", func(
			ctx SpecContext,
		) {
			d := createModule(ctx, "Slot A", "2", nil, nil)
			MustSucceed(apply(ctx, unit, pickDevice(modFile, d.ResourceID())))
			p := stand4(ctx).Key
			gone := tasksOf(ctx, p)[0].Key
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Task.NewWriter(tx).Delete(ctx, gone, false)
			})
			d2 := createModule(ctx, "Slot B", "3", nil, nil)
			res := MustSucceed(apply(
				ctx, onMod2(ctx), pickDevice(mod2File, d2.ResourceID()),
			))
			l := lineAt(res, readFile)
			Expect(l.Side).To(Equal(impact.UnitSideBoth))
			Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			Expect(tasksOf(ctx, p)).To(BeEmpty())
		})

		It("Should leave out the tasks of a device that a person sets up", func(
			ctx SpecContext,
		) {
			createTask(ctx, createModbus(ctx).Key)
			files := export(ctx, proj)
			delete(files, standFolder+"/"+modFile)
			for at, text := range files {
				if strings.Contains(text, "ni_digital_read") {
					delete(files, at)
				}
			}
			unit = copied(files)
			res := MustSucceed(apply(ctx, unit, leaveOut(plcFile)))
			waiting := lo.Filter(res.Lines, func(l impact.UnitLine, _ int) bool {
				return len(l.WaitsFor) > 0
			})
			Expect(waiting).To(HaveLen(1))
			Expect(waiting[0].WaitsFor).To(Equal([]string{plcFile}))
			p := stand4(ctx).Key
			Expect(tasksOf(ctx, p)).To(BeEmpty())

			MustSucceed(apply(ctx, again(ctx), session.UnitOptions{
				Picks: []impact.UnitPick{{
					Path: plcFile, Choice: new(impact.UnitChoiceApply),
				}},
			}))
			Expect(tasksOf(ctx, p)).To(ConsistOf(HaveField(
				"Config", HaveKeyWithValue("device", modbusOf(ctx, p).Key.String()),
			)))
		})

		It(
			"Should bring the modules of a chassis and offer them in the next plan",
			func(
				ctx SpecContext,
			) {
				const chassisFile = "devices/chassis.json"
				ch := createChassis(ctx, "PXI1")
				d := createModule(ctx, "Slot A", "2", nil, &ch.Key)
				unit.Files[unit.Path+"/"+chassisFile] = fmt.Sprintf(
					`{"type":"ni_chassis","version":%d,"name":"Chassis"}`,
					chassisversions.Latest,
				)
				opts := pickDevice(chassisFile, ch.ResourceID())
				opts.Picks = append(opts.Picks, leaveOut(modFile).Picks...)
				MustSucceed(apply(ctx, unit, opts))
				p := stand4(ctx).Key
				Expect(module(ctx, d.Key).Project).To(HaveValue(Equal(p)))

				next := again(ctx)
				Expect(lineAt(MustSucceed(plan(ctx, next)), modFile).Devices).
					To(Equal([]resource.ID{d.ResourceID()}))
				l := lineAt(MustSucceed(
					apply(ctx, next, pickDevice(modFile, d.ResourceID())),
				), modFile)
				Expect(l.From).To(HaveValue(Equal("devices/slot a.json")))
				stored := module(ctx, d.Key)
				Expect(stored.Name).To(Equal("Mod 1"))
				Expect(stored.Project).To(HaveValue(Equal(p)))
				Expect(stored.Chassis).To(HaveValue(Equal(ch.Key)))
			},
		)

		It("Should match a chassis and its module in one apply", func(ctx SpecContext) {
			const chassisFile = "devices/chassis.json"
			ch := createChassis(ctx, "PXI1")
			d := createModule(ctx, "Slot A", "2", nil, &ch.Key)
			unit.Files[unit.Path+"/"+chassisFile] = fmt.Sprintf(
				`{"type":"ni_chassis","version":%d,"name":"Chassis"}`,
				chassisversions.Latest,
			)
			opts := pickDevice(chassisFile, ch.ResourceID())
			opts.Picks = append(
				opts.Picks, pickDevice(modFile, d.ResourceID()).Picks...,
			)
			MustSucceed(apply(ctx, unit, opts))
			stored := module(ctx, d.Key)
			Expect(stored.Name).To(Equal("Mod 1"))
			Expect(stored.Project).To(HaveValue(Equal(stand4(ctx).Key)))
			Expect(MustSucceed(plan(ctx, again(ctx))).Lines).To(BeEmpty())
		})

		It("Should give a global file a global device and leave it global", func(
			ctx SpecContext,
		) {
			const benchFile = "devices/bench.json"
			d := createModule(ctx, "Slot A", "2", nil, nil)
			global := session.Unit{Commit: firstCommit, Files: map[string]string{
				"synnax.json": `{"format":1}`,
				benchFile: strings.Replace(
					unit.Files[unit.Path+"/"+modFile], "Mod 1", "Bench", 1,
				),
			}}
			Expect(lineAt(MustSucceed(plan(ctx, global)), benchFile).Devices).
				To(Equal([]resource.ID{d.ResourceID()}))
			MustSucceed(apply(ctx, global, pickDevice(benchFile, d.ResourceID())))
			stored := module(ctx, d.Key)
			Expect(stored.Name).To(Equal("Bench"))
			Expect(stored.Project).To(BeNil())
		})

		DescribeTable("Should move each type of found device into the project", func(
			ctx SpecContext,
			typ resource.Type,
			create func(ctx SpecContext, tx gorp.Tx) (resource.ID, error),
		) {
			runs(
				ctx,
				rack.IntegrationNI, rack.IntegrationLabjack, rack.IntegrationEtherCAT,
			)
			var id resource.ID
			c.write(ctx, func(tx gorp.Tx) (err error) {
				id, err = create(ctx, tx)
				return err
			})
			exported := MustSucceed(applier.Export(
				ctx, c.db, session.Units{Global: true}, nil,
			))
			f := MustBeOK(lo.Find(exported, func(f session.TreeFile) bool {
				return slices.Contains(f.Records, id)
			}))
			Expect(f.Envelope.Type).To(Equal(string(typ)))
			unit.Files = map[string]string{
				unit.Path + "/project.json": unit.Files[unit.Path+"/project.json"],
				unit.Path + "/" + f.Path:    MustSucceed(f.Content()),
			}
			res := MustSucceed(apply(ctx, unit, pickDevice(f.Path, id)))
			Expect(lineAt(res, f.Path).Record).To(HaveValue(Equal(id)))
			moved := MustSucceed(applier.Export(ctx, c.db, session.Units{
				Projects: []project.Key{stand4(ctx).Key},
			}, nil))
			Expect(moved).To(ContainElement(HaveField("Records", ContainElement(id))))
		},
			Entry("NI chassis", resource.TypeNIChassis, func(
				ctx SpecContext, tx gorp.Tx,
			) (resource.ID, error) {
				d := defaults.Fill(chassis.Chassis{
					Rack: embeddedRack, Name: "Fridge chassis", Serial: "9A",
					ResourceName: "PXI1", Model: "PXIe-1071",
				})
				err := c.NI.Chassis.NewWriter(tx).Create(ctx, &d)
				return d.ResourceID(), err
			}),
			Entry("NI device", resource.TypeNIDevice, func(
				ctx SpecContext, tx gorp.Tx,
			) (resource.ID, error) {
				d := defaults.Fill(ni.Device{
					Rack: embeddedRack, Name: "Fridge module", Serial: new("2"),
					ResourceName: "PXI1Slot2", Model: "PXI-6255",
					Hardware: new(ni.Hardware{}),
				})
				err := c.NI.Devices.NewWriter(tx).Create(ctx, &d)
				return d.ResourceID(), err
			}),
			Entry("LabJack device", resource.TypeLabjackDevice, func(
				ctx SpecContext, tx gorp.Tx,
			) (resource.ID, error) {
				d := defaults.Fill(labjack.Device{
					Rack: embeddedRack, Name: "Fridge T7", Serial: 470010001,
					Connection: labjack.ConnectionUSB, Model: labjack.ModelT7,
				})
				err := c.LabJack.Devices.NewWriter(tx).Create(ctx, &d)
				return d.ResourceID(), err
			}),
			Entry("EtherCAT master", resource.TypeEtherCATMaster, func(
				ctx SpecContext, tx gorp.Tx,
			) (resource.ID, error) {
				d := defaults.Fill(master.Master{
					Rack: embeddedRack, Name: "Fridge bus", Interface: "eth0",
				})
				err := c.EtherCAT.Masters.NewWriter(tx).Create(ctx, &d)
				return d.ResourceID(), err
			}),
			Entry("EtherCAT slave", resource.TypeEtherCATSlave, func(
				ctx SpecContext, tx gorp.Tx,
			) (resource.ID, error) {
				m := defaults.Fill(master.Master{
					Rack: embeddedRack, Name: "Fridge bus", Interface: "eth0",
				})
				if err := c.EtherCAT.Masters.NewWriter(tx).Create(ctx, &m); err != nil {
					return resource.ID{}, err
				}
				d := defaults.Fill(slave.Slave{
					Rack: embeddedRack, Name: "Fridge slave", Serial: 7, VendorID: 2,
					ProductCode: 0x0C1E3052, Master: m.Key,
				})
				err := c.EtherCAT.Slaves.NewWriter(tx).Create(ctx, &d)
				return d.ResourceID(), err
			}),
		)

		DescribeTable("Should refuse a pick that does not fit", func(
			ctx SpecContext,
			picks func(free, taken, other resource.ID) []impact.UnitPick,
			path, message string,
		) {
			free := createModule(ctx, "Slot A", "2", nil, nil).ResourceID()
			taken := createModule(ctx, "Slot B", "3", &proj.Key, nil).ResourceID()
			other := createChassis(ctx, "Chassis").ResourceID()
			unit.Files[unit.Path+"/devices/mod 2.json"] = strings.Replace(
				unit.Files[unit.Path+"/"+modFile], "Mod 1", "Mod 2", 1,
			)
			Expect(plan(ctx, unit, picks(free, taken, other)...)).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path)),
					MatchError(ContainSubstring(message)),
				))
		},
			Entry("one device for two files", func(
				free, _, _ resource.ID,
			) []impact.UnitPick {
				return []impact.UnitPick{
					{Path: modFile, Device: &free},
					{Path: "devices/mod 2.json", Device: &free},
				}
			}, "devices/mod 2.json", "no ni_device with no file has this key"),
			Entry("a device of another project", func(
				_, taken, _ resource.ID,
			) []impact.UnitPick {
				return []impact.UnitPick{{Path: modFile, Device: &taken}}
			}, modFile, "no ni_device with no file has this key"),
			Entry("a device of another type", func(
				_, _, other resource.ID,
			) []impact.UnitPick {
				return []impact.UnitPick{{Path: modFile, Device: &other}}
			}, modFile, "no ni_device with no file has this key"),
			Entry("a device for a file that it also leaves out", func(
				free, _, _ resource.ID,
			) []impact.UnitPick {
				return []impact.UnitPick{{
					Path: modFile, Device: &free, Choice: new(impact.UnitChoiceKeep),
				}}
			}, modFile, "pick its device or leave it out, not both"),
			Entry("a device for a file of another record", func(
				free, _, _ resource.ID,
			) []impact.UnitPick {
				return []impact.UnitPick{{Path: logFile, Device: &free}}
			}, logFile, "needs no device"),
			Entry("the apply of a task whose device it leaves out", func(
				_, _, _ resource.ID,
			) []impact.UnitPick {
				return []impact.UnitPick{
					{Path: modFile, Choice: new(impact.UnitChoiceKeep)},
					{Path: readFile, Choice: new(impact.UnitChoiceApply)},
				}
			}, readFile, "uses the device of "+modFile),
		)
	})

	It("Should name the folder of devices for a file of another type", func(
		ctx SpecContext,
	) {
		Expect(applier.Read(ctx, session.Unit{
			Path: standFolder,
			Files: map[string]string{
				standFolder + "/project.json": `{"version":4,"type":"project",` +
					`"name":"Stand 3"}`,
				standFolder + "/devices/a.json": `{"version":6,"type":"log",` +
					`"name":"A"}`,
			},
		})).Error().To(MatchError(ContainSubstring(
			"folder devices holds files of devices, and this file is a log",
		)))
	})

	Describe("Secrets", func() {
		const apiFile = "devices/api.json"
		passwordOf := func(ctx SpecContext, p project.Key) *secret.Key {
			GinkgoHelper()
			var s httpserver.Server
			Expect(c.HTTP.Servers.NewRetrieve().
				Where(httpserver.MatchProjects(p)).
				Entry(&s).
				Exec(ctx, c.db)).To(Succeed())
			basic, ok := s.Auth.Variant.(auth.BasicAuth)
			return MustBeOK(basic, ok).Password
		}
		var password secret.Secret
		BeforeEach(func(ctx SpecContext) {
			password = secret.Secret{Variant: secret.StoredSecret{
				Base: secret.Base{Name: "API password"},
			}}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Secret.NewWriter(tx).Create(ctx, &password, []byte("hunter2"))
			})
			s := defaults.Fill(httpserver.Server{
				Rack:    embeddedRack,
				Name:    "API",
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
		})
		unmatched := ConsistOf(impact.UnmatchedLink{
			Field: "auth.password", Type: resource.TypeSecret, Name: "Other password",
		})
		rename := func(unit session.Unit) {
			GinkgoHelper()
			at := unit.Path + "/" + apiFile
			Expect(unit.Files[at]).To(ContainSubstring("API password"))
			unit.Files[at] = strings.Replace(
				unit.Files[at], "API password", "Other password", 1,
			)
		}

		It("Should leave the link of a new device empty and list it", func(
			ctx SpecContext,
		) {
			unit := copied(export(ctx, proj))
			rename(unit)
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			l := MustBeOK(lo.Find(res.Lines, func(l impact.UnitLine) bool {
				return l.Path == apiFile
			}))
			Expect(l.Unmatched).To(unmatched)
			Expect(passwordOf(ctx, stand4(ctx).Key)).To(BeNil())
		})

		It(
			"Should list the missing secret until the Core has it, and link it on a pick",
			func(
				ctx SpecContext,
			) {
				unit := copied(export(ctx, proj))
				rename(unit)
				MustSucceed(apply(ctx, unit, session.UnitOptions{}))
				next := session.Unit{
					Path: unit.Path, Project: new(stand4(ctx).Key), Files: unit.Files,
					Commit: secondCommit, Base: &unit.Commit, BaseFiles: unit.Files,
				}
				l := only(MustSucceed(plan(ctx, next)))
				Expect(l.Path).To(Equal(apiFile))
				Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
				Expect(l.Unmatched).To(unmatched)

				other := secret.Secret{Variant: secret.StoredSecret{
					Base: secret.Base{Name: "Other password"},
				}}
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Secret.NewWriter(tx).Create(ctx, &other, []byte("hunter3"))
				})
				l = only(MustSucceed(plan(ctx, next)))
				Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
				Expect(l.Unmatched).To(BeEmpty())
				MustSucceed(apply(ctx, next, session.UnitOptions{
					Picks: []impact.UnitPick{{
						Path: apiFile, Choice: new(impact.UnitChoiceApply),
					}},
				}))
				Expect(passwordOf(ctx, stand4(ctx).Key)).
					To(HaveValue(Equal(other.Base().Key)))
			},
		)

		It("Should keep a link that a person cleared in the Core", func(
			ctx SpecContext,
		) {
			unit := applied(ctx)
			c.write(ctx, func(tx gorp.Tx) error {
				return c.HTTP.Servers.NewWriter(tx).Apply(ctx,
					httpKey(ctx, c, proj.Key),
					httpserver.NewSetAction(httpserver.SetPayload{
						Path: []string{"auth", "password"}, Value: nil,
					}),
				)
			})
			l := only(MustSucceed(apply(ctx, unit, session.UnitOptions{})))
			Expect(l.Side).To(Equal(impact.UnitSideCore))
			Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			Expect(l.Unmatched).To(BeEmpty())
			Expect(passwordOf(ctx, proj.Key)).To(BeNil())
		})

		It("Should refuse a device file that names a secret by its old name", func(
			ctx SpecContext,
		) {
			c.write(ctx, func(tx gorp.Tx) error {
				return c.HTTP.Servers.NewWriter(tx).Apply(ctx,
					httpKey(ctx, c, proj.Key),
					httpserver.NewSetAction(httpserver.SetPayload{
						Path: []string{"project"}, Value: nil,
					}),
				)
			})
			unit := appliedGlobal(ctx)
			const was, is = "secrets/api password.json", "secrets/api key.json"
			unit.Files[is] = strings.Replace(
				unit.Files[was], "API password", "API key", 1,
			)
			delete(unit.Files, was)
			Expect(plan(ctx, unit, impact.UnitPick{
				Path: is, From: new(was),
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(apiFile)),
				MatchError(ContainSubstring("API password")),
			))
		})

		It("Should keep the stored link when the Core does not have the new one", func(
			ctx SpecContext,
		) {
			unit := applied(ctx)
			rename(unit)
			l := only(MustSucceed(apply(ctx, unit, session.UnitOptions{})))
			Expect(l.Unmatched).To(unmatched)
			Expect(passwordOf(ctx, proj.Key)).
				To(HaveValue(Equal(password.Base().Key)))
		})

		It("Should mark a file with a secret that the subject cannot read", func(
			ctx SpecContext,
		) {
			files := MustSucceed(applier.Export(ctx, c.db, session.Units{
				Projects: []project.Key{proj.Key},
			}, func(id resource.ID) bool { return id != password.ResourceID() }))
			marked := lo.Filter(files, func(f session.TreeFile, _ int) bool {
				return f.HiddenLink
			})
			Expect(marked).To(ConsistOf(
				HaveField("Path", standFolder+"/"+apiFile),
			))
		})

		It("Should keep a secret that the subject cannot read and the file leaves out",
			func(ctx SpecContext) {
				unit := applied(ctx)
				at := standFolder + "/" + apiFile
				unit.Files[at] = regexp.MustCompile(`,\s*"password":\s*"API password"`).
					ReplaceAllString(unit.Files[at], "")
				Expect(unit.Files[at]).ToNot(ContainSubstring("password"))
				unit.Files[at] = strings.Replace(
					unit.Files[at], "fridge.example.com", "stand.example.com", 1,
				)
				MustSucceed(apply(ctx, unit, session.UnitOptions{
					Retrievable: func(id resource.ID) bool {
						return id != password.ResourceID()
					},
				}))
				Expect(export(ctx, proj)[at]).To(SatisfyAll(
					ContainSubstring("stand.example.com"),
					ContainSubstring("API password"),
				))
			},
		)

		It("Should refuse a device that names a secret whose file is gone", func(
			ctx SpecContext,
		) {
			c.write(ctx, func(tx gorp.Tx) error {
				return c.HTTP.Servers.NewWriter(tx).Apply(ctx,
					httpKey(ctx, c, proj.Key),
					httpserver.NewSetAction(httpserver.SetPayload{
						Path: []string{"project"}, Value: nil,
					}),
				)
			})
			unit := appliedGlobal(ctx)
			delete(unit.Files, "secrets/api password.json")
			Expect(plan(ctx, unit)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(apiFile)),
				MatchError(ContainSubstring(
					`the file of the secret at "API password" is gone`,
				)),
			))
		})
	})
})

// httpKey returns the key of the one HTTP server of the project p.
func httpKey(ctx SpecContext, c core, p project.Key) httpserver.Key {
	GinkgoHelper()
	var s httpserver.Server
	Expect(c.HTTP.Servers.NewRetrieve().
		Where(httpserver.MatchProjects(p)).
		Entry(&s).
		Exec(ctx, c.db)).To(Succeed())
	return s.Key
}
