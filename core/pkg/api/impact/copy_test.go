// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	ni "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/zip"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Copies", func() {
	const (
		plcFile = "projects/stand 3/devices/plc.json"
		modFile = "projects/stand 3/devices/mod 1.json"
	)
	var (
		layer  *service.Layer
		db     *gorp.DB
		svc    *apiimpact.Service
		binder *bind.Service
		// archive is the export of Stand 3, a project with the devices PLC and Mod 1.
		archive []byte
		// found is a global device that Mod 1 can be.
		found ni.Device
	)
	createModule := func(
		ctx SpecContext, on rack.Key, name string, in *project.Key,
	) ni.Device {
		GinkgoHelper()
		d := defaults.Fill(ni.Device{
			Rack: on, Name: name, Project: in, Serial: new(name),
			ResourceName: name, Model: "PXI-6255", Hardware: new(ni.Hardware{}),
			Identifier: new("M1"),
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.NI.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		return d
	}
	BeforeEach(func(ctx SpecContext) {
		layer, db = openLayer(ctx)
		svc, binder = openRoutes(db, layer)
		skid := rack.Rack{Name: "Skid", Integrations: []rack.Integration{
			rack.IntegrationModbus, rack.IntegrationNI,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Rack.NewWriter(tx).Create(ctx, &skid)
		})).To(Succeed())
		p := createProject(ctx, db, layer, "Stand 3")
		plc := modbustestutil.NewServer(skid.Key)
		plc.Name, plc.Project = "PLC", &p.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Modbus.Servers.NewWriter(tx).Create(ctx, &plc)
		})).To(Succeed())
		mod := createModule(ctx, skid.Key, "Mod 1", &p.Key)
		archive = MustSucceed(zip.Codec.Encode(Contents(MustSucceed(layer.Bundle.Export(
			ctx, db, p.Key, func(resource.ID) bool { return true },
		)))))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Modbus.Servers.NewWriter(tx).
				Delete(ctx, plc.Key); err != nil {
				return err
			}
			if err := layer.NI.Devices.NewWriter(tx).Delete(ctx, mod.Key); err != nil {
				return err
			}
			return layer.Project.NewWriter(tx).Delete(ctx, p.Key)
		})).To(Succeed())
		found = createModule(ctx, skid.Key, "Module found", nil)
	})
	grant := func(ctx SpecContext, u user.User, a access.Action, objects ...resource.ID) {
		GinkgoHelper()
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			u.Key,
			[]access.Action{a},
			objects...,
		))
	}
	// createUser makes a user who can read the racks, one of which a new device needs.
	createUser := func(ctx SpecContext) user.User {
		GinkgoHelper()
		u := MustSucceed(rbactestutil.CreateUser(
			ctx, db, layer.RBAC, layer.User, user.User{Name: uuid.New().String()},
		))
		grant(ctx, u, access.ActionRetrieve, resource.ID{Type: resource.TypeRack})
		return u
	}
	params := func(picks ...impact.UnitPick) apiimpact.CopyPlanParams {
		p := apiimpact.CopyPlanParams{Filename: "Stand.zip"}
		for _, pick := range picks {
			p.Picks = append(p.Picks, impact.CopyPick{UnitPick: pick})
		}
		return p
	}
	confirmPLC := impact.UnitPick{
		Path: plcFile, Choice: new(impact.UnitChoiceApply),
	}
	matchMod := func() impact.UnitPick {
		return impact.UnitPick{Path: modFile, Device: new(found.ResourceID())}
	}
	plan := func(
		ctx freighter.Context, p apiimpact.CopyPlanParams,
	) (impact.CopyPlan, error) {
		GinkgoHelper()
		return svc.CopyPlanHandler(binder)(ctx, apiimpact.CopyFiles{
			"params.json": MustSucceed(json.Marshal(p)), "import.zip": archive,
		})
	}
	apply := func(
		ctx freighter.Context, p apiimpact.CopyApplyParams,
	) (apiimpact.CopyApplyResponse, error) {
		GinkgoHelper()
		return svc.CopyApplyHandler(binder)(ctx, apiimpact.CopyFiles{
			"params.json": MustSucceed(json.Marshal(p)), "import.zip": archive,
		})
	}
	projects := func(ctx SpecContext) (all []project.Project) {
		GinkgoHelper()
		Expect(layer.Project.NewRetrieve().
			Entries(&all).
			Exec(ctx, db)).To(Succeed())
		return all
	}

	It("Should plan with no right to write, and refuse the apply", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		p := MustSucceed(plan(AuthedCtx(ctx, u), params(confirmPLC)))
		Expect(p.Lines).To(HaveExactElements(
			HaveField("Path", modFile), HaveField("Path", plcFile),
		))
		Expect(p.Lines[0].Devices).To(BeEmpty())
		Expect(apply(AuthedCtx(ctx, u), apiimpact.CopyApplyParams{
			CopyPlanParams: params(confirmPLC), Token: p.Token,
		})).Error().To(MatchError(access.ErrDenied))
		Expect(projects(ctx)).To(BeEmpty())
	})

	It("Should make the project with the devices that a person picked", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grant(ctx, u, access.ActionRetrieve, found.ResourceID())
		grant(
			ctx,
			u,
			access.ActionCreate,
			resource.ID{Type: resource.TypeProject},
			resource.ID{Type: resource.TypeModbusServer},
			resource.ID{Type: resource.TypeStatus},
		)
		// A new device changes its rack, and a rename changes the status of a device.
		grant(
			ctx,
			u,
			access.ActionUpdate,
			resource.ID{Type: resource.TypeRack},
			resource.ID{Type: resource.TypeStatus},
		)
		picked := params(confirmPLC, matchMod())
		p := MustSucceed(plan(AuthedCtx(ctx, u), picked))
		req := apiimpact.CopyApplyParams{CopyPlanParams: picked, Token: p.Token}
		Expect(apply(AuthedCtx(ctx, u), req)).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring("cannot update "+found.ResourceID().String())),
		))
		grant(ctx, u, access.ActionUpdate, found.ResourceID())
		made := MustSucceed(apply(AuthedCtx(ctx, u), req)).Project
		Expect(made.Name).To(Equal("Stand 3"))
		var plc modbus.Server
		Expect(layer.Modbus.Servers.NewRetrieve().
			Entry(&plc).
			Exec(ctx, db)).To(Succeed())
		Expect(plc.Project).To(HaveValue(Equal(made.Key)))
		var mod ni.Device
		Expect(layer.NI.Devices.NewRetrieve().
			Where(ni.MatchKeys(found.Key)).
			Entry(&mod).
			Exec(ctx, db)).To(Succeed())
		Expect(mod.Name).To(Equal("Mod 1"))
		Expect(mod.Project).To(HaveValue(Equal(made.Key)))
	})

	It("Should refuse a hidden device as it refuses one that does not exist", func(
		ctx SpecContext,
	) {
		Expect(plan(AuthedCtx(ctx, createUser(ctx)), params(matchMod()))).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("with no file has this key")),
			))
	})

	It("Should refuse the token of another plan", func(ctx SpecContext) {
		u := createUser(ctx)
		grant(ctx, u, access.ActionCreate, resource.ID{Type: resource.TypeProject})
		Expect(apply(AuthedCtx(ctx, u), apiimpact.CopyApplyParams{
			CopyPlanParams: params(), Token: "stale",
		})).Error().To(MatchError(impact.PlanChangedError{}))
		Expect(projects(ctx)).To(BeEmpty())
	})

	DescribeTable("Should refuse a body", func(
		ctx SpecContext, files func() apiimpact.CopyFiles, message string,
	) {
		authed := AuthedCtx(ctx, createUser(ctx))
		refused := SatisfyAll(
			MatchError(validate.ErrValidation), MatchError(ContainSubstring(message)),
		)
		Expect(svc.CopyPlanHandler(binder)(authed, files())).Error().To(refused)
		Expect(svc.CopyApplyHandler(binder)(authed, files())).Error().To(refused)
	},
		Entry("with no params", func() apiimpact.CopyFiles {
			return apiimpact.CopyFiles{"import.zip": archive}
		}, "params"),
		Entry("with no filename", func() apiimpact.CopyFiles {
			return apiimpact.CopyFiles{
				"params.json": []byte(`{"filename":"","picks":[]}`),
				"import.zip":  archive,
			}
		}, "filename"),
		Entry("with no archive", func() apiimpact.CopyFiles {
			return apiimpact.CopyFiles{
				"params.json": []byte(`{"filename":"Stand.zip","picks":[]}`),
			}
		}, "the body holds no import.zip"),
	)
})
