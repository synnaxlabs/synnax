// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bundle_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/zip"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Plan", func() {
	const plcFile = "projects/stand 3/devices/plc.json"
	var (
		l    *service.Layer
		core *gorp.DB
		// files is the export of the project Stand 3, which holds the device PLC.
		files zip.Files
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		l, core = MustOpenContext(layer.Open(ctx, node)), node.DB
		skid := rack.Rack{
			Name: "Skid", Integrations: []rack.Integration{rack.IntegrationModbus},
		}
		p := project.Project{Name: "Stand 3"}
		Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.Rack.NewWriter(tx).Create(ctx, &skid); err != nil {
				return err
			}
			return l.Project.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		plc := modbustestutil.NewServer(skid.Key)
		plc.Name, plc.Project = "PLC", &p.Key
		Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Modbus.Servers.NewWriter(tx).Create(ctx, &plc)
		})).To(Succeed())
		files = Contents(MustSucceed(l.Bundle.Export(ctx, core, p.Key, readAll)))
		// A device has a unique name, so the copy can hold PLC only once the first one
		// is gone.
		Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Modbus.Servers.NewWriter(tx).Delete(ctx, plc.Key)
		})).To(Succeed())
	})
	confirmed := []impact.CopyPick{{UnitPick: impact.UnitPick{
		Path: plcFile, Choice: new(impact.UnitChoiceApply),
	}}}
	decode := func(ctx SpecContext, picks ...impact.CopyPick) bundle.Bundle {
		GinkgoHelper()
		b := MustSucceed(l.Bundle.DecodePicked(
			ctx,
			files,
			"Stand.zip",
			picks,
			readAll,
			func(access.Action, resource.ID) bool { return true },
		))
		b.RenameIfTaken = true
		return b
	}
	plan := func(ctx SpecContext, b bundle.Bundle) (impact.CopyPlan, error) {
		GinkgoHelper()
		tx := core.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		return l.Bundle.Plan(ctx, tx, b)
	}
	load := func(ctx SpecContext, b bundle.Bundle) (p project.Project, err error) {
		err = core.WithTx(ctx, func(tx gorp.Tx) error {
			p, err = l.Bundle.Import(ctx, tx, b)
			return err
		})
		return p, err
	}
	servers := func(ctx SpecContext) (all []modbus.Server) {
		GinkgoHelper()
		Expect(l.Modbus.Servers.NewRetrieve().
			Entries(&all).
			Exec(ctx, core)).To(Succeed())
		return all
	}

	It("Should list the devices and write nothing", func(ctx SpecContext) {
		p := MustSucceed(plan(ctx, decode(ctx, confirmed...)))
		Expect(p.Token).ToNot(BeEmpty())
		Expect(p.Lines).To(HaveLen(1))
		Expect(p.Lines[0].Path).To(Equal(plcFile))
		Expect(p.Lines[0].Choice).To(HaveValue(Equal(impact.UnitChoiceApply)))
		Expect(servers(ctx)).To(BeEmpty())
	})

	It("Should import what the plan of a token says", func(ctx SpecContext) {
		b := decode(ctx, confirmed...)
		b.Token = MustSucceed(plan(ctx, b)).Token
		made := MustSucceed(load(ctx, b))
		Expect(servers(ctx)).To(ConsistOf(
			HaveField("Project", HaveValue(Equal(made.Key))),
		))
	})

	DescribeTable("Should refuse the token of a plan", func(
		ctx SpecContext, change func(SpecContext) bundle.Bundle,
	) {
		token := MustSucceed(plan(ctx, decode(ctx, confirmed...))).Token
		b := change(ctx)
		b.Token = token
		Expect(load(ctx, b)).Error().To(MatchError(impact.PlanChangedError{}))
		Expect(servers(ctx)).To(BeEmpty())
	},
		Entry("with other picks", func(ctx SpecContext) bundle.Bundle {
			return decode(ctx)
		}),
		Entry("with another name rule", func(ctx SpecContext) bundle.Bundle {
			b := decode(ctx, confirmed...)
			b.RenameIfTaken = false
			Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
				var p project.Project
				if err := l.Project.NewRetrieve().
					Where(project.MatchNames("Stand 3")).
					Entry(&p).
					Exec(ctx, tx); err != nil {
					return err
				}
				return l.Project.NewWriter(tx).Delete(ctx, p.Key)
			})).To(Succeed())
			return b
		}),
		Entry("with a changed file", func(ctx SpecContext) bundle.Bundle {
			files["projects/stand 3/project.json"] = []byte(strings.Replace(
				string(files["projects/stand 3/project.json"]),
				"Stand 3",
				"Stand 4",
				1,
			))
			return decode(ctx, confirmed...)
		}),
	)

	It("Should store a status that lists each device left out", func(ctx SpecContext) {
		made := MustSucceed(load(ctx, decode(ctx)))
		Expect(servers(ctx)).To(BeEmpty())
		var all []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, core)).To(Succeed())
		Expect(all).To(ContainElement(SatisfyAll(
			HaveField("Name", made.Name),
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Imported without some devices"),
			HaveField("Description", HaveSuffix("\n- `"+plcFile+"`")),
		)))
	})

	Describe("an older bundle", func() {
		BeforeEach(func() {
			files = zip.Files{"manifest.json": bundleManifest("Old")}
		})

		It("Should have a plan with no lines whose token the import takes", func(
			ctx SpecContext,
		) {
			b := decode(ctx)
			p := MustSucceed(plan(ctx, b))
			Expect(p.Lines).To(BeEmpty())
			b.Token = p.Token
			Expect(MustSucceed(load(ctx, b)).Name).To(Equal("Old"))
			b.Token = "stale"
			Expect(load(ctx, b)).Error().To(MatchError(impact.PlanChangedError{}))
		})

		It("Should refuse a pick", func(ctx SpecContext) {
			Expect(l.Bundle.DecodePicked(
				ctx, files, "Old.zip", confirmed, readAll, nil,
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the archive holds no device to pick for")),
			))
		})
	})
})
