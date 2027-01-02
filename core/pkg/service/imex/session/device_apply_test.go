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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	ni "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	niversions "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions"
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
	runs := func(ctx SpecContext, r rack.Key, all ...rack.Integration) {
		GinkgoHelper()
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Rack.NewWriter(tx).Apply(ctx, r, rack.NewSetAction(
				rack.SetPayload{Path: []string{"integrations"}, Value: all},
			))
		})
	}
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		applier = c.applier()
		runs(ctx, embeddedRack, rack.IntegrationHTTP, rack.IntegrationModbus)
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
		runs(ctx, embeddedRack, rack.IntegrationHTTP)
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

	It("Should refuse a device that no scan found, and leave it out when picked", func(
		ctx SpecContext,
	) {
		const at = "devices/mod1.json"
		unit := applied(ctx)
		unit.Files[standFolder+"/"+at] = fmt.Sprintf(
			`{"version":%d,"type":"ni_device","name":"Mod 1"}`, niversions.Latest,
		)
		Expect(plan(ctx, unit)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(at)),
			MatchError(ContainSubstring("a scan must find the device first")),
		))
		l := only(MustSucceed(apply(ctx, unit, session.UnitOptions{
			Picks: []impact.UnitPick{{
				Path: at, Choice: new(impact.UnitChoiceKeep),
			}},
		})))
		Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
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
