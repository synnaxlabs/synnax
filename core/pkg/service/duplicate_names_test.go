// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"fmt"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	ni "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Duplicate names of an older release", func() {
	const (
		migration = "v63_number_duplicate_names"
		message   = "Renamed records with taken names"
	)
	var (
		n     testutil.Node
		stand project.Project
		views group.Group
	)
	// told returns the statuses of the migration.
	told := func(ctx context.Context, l *service.Layer) []status.Status[any] {
		GinkgoHelper()
		var all, found []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, n.DB)).
			To(Succeed())
		for _, s := range all {
			if s.Message == message {
				found = append(found, s)
			}
		}
		return found
	}
	// start starts the services, calls f, and stops them.
	start := func(ctx context.Context, f func(*service.Layer)) {
		GinkgoHelper()
		l := MustSucceed(layer.Open(ctx, n))
		defer func() { Expect(l.Close(ctx)).To(Succeed()) }()
		f(l)
	}
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		stand = project.Project{Name: "stand_3"}
		views = group.Group{Name: "Overview"}
		start(ctx, func(l *service.Layer) {
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := l.Project.NewWriter(tx).Create(ctx, &stand); err != nil {
					return err
				}
				views.Parent = new(stand.ResourceID())
				return l.Group.NewWriter(tx).Create(ctx, &views)
			})).To(Succeed())
		})
		forgetApplied(ctx, n.DB, "Composition", migration)
	})
	schematicOf := func(name string) *schematic.Schematic {
		return &schematic.Schematic{
			Key: uuid.New(), Name: name, Project: &stand.Key, Group: &views.Key,
		}
	}

	It("Should number two schematics of one name in one folder, once", func(
		ctx SpecContext,
	) {
		Expect(gorp.WrapWriter[schematic.Key, *schematic.Schematic](n.DB).Set(
			ctx, schematicOf("Fridge"), schematicOf("Fridge"), schematicOf("Pumps"),
		)).To(Succeed())
		numbered := func(l *service.Layer) {
			GinkgoHelper()
			var stored []schematic.Schematic
			Expect(l.Schematic.NewRetrieve().Entries(&stored).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(stored).To(ConsistOf(
				HaveField("Name", "Fridge"),
				HaveField("Name", "Fridge (1)"),
				HaveField("Name", "Pumps"),
			))
			Expect(told(ctx, l)).To(ConsistOf(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Description", HaveSuffix(
					"\n- schematic `Fridge` is now `Fridge (1)`",
				)),
			)))
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Schematic.NewWriter(tx).Create(ctx, schematicOf("Fridge"))
			})).To(MatchError(validate.ErrValidation))
		}
		start(ctx, numbered)
		start(ctx, numbered)
	})

	It("Should keep the name of the Series palette", func(ctx SpecContext) {
		// A lower key than that of the palette.
		mine := group.Group{
			Key:   uuid.MustParse("00000000-0000-4000-8000-000000000001"),
			Name:  "Series",
			Scope: resource.TypeColor,
		}
		Expect(gorp.WrapWriter[group.Key, *group.Group](n.DB).Set(ctx, &mine)).
			To(Succeed())
		l := MustOpenContext(layer.Open(ctx, n))
		var stored []group.Group
		Expect(l.Group.NewRetrieve().
			Where(group.MatchKeys(mine.Key, color.SeriesPalette)).
			Entries(&stored).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(stored).To(ConsistOf(
			SatisfyAll(HaveField("Key", mine.Key), HaveField("Name", "Series (1)")),
			SatisfyAll(
				HaveField("Key", color.SeriesPalette), HaveField("Name", "Series"),
			),
		))
	})

	It("Should send no status for a store with unique names", func(ctx SpecContext) {
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(told(ctx, l)).To(BeEmpty())
	})

	It("Should list the first 100 renames in the status and count the rest", func(
		ctx SpecContext,
	) {
		copies := make([]*schematic.Schematic, 103)
		for i := range copies {
			copies[i] = schematicOf("Fridge")
		}
		Expect(gorp.WrapWriter[schematic.Key, *schematic.Schematic](n.DB).
			Set(ctx, copies...)).To(Succeed())
		l := MustOpenContext(layer.Open(ctx, n))
		description := told(ctx, l)[0].Description
		Expect(strings.Count(description, "\n- ")).To(Equal(100))
		Expect(description).To(HaveSuffix("The log of the Core lists 2 more."))
	})

	It("Should number NI devices and keep the name of a chassis", func(
		ctx SpecContext,
	) {
		const name = "NI 9205"
		var module ni.Device
		rk := rack.NewKey(n.Identity.HostKey, 1)
		for i := range 2 {
			c := chassis.Chassis{Key: uuid.New(), Rack: rk, Name: name, Model: "PXIe"}
			c.ResourceName = fmt.Sprintf("Chassis%d", i)
			Expect(gorp.WrapWriter[chassis.Key, *chassis.Chassis](n.DB).Set(ctx, &c)).
				To(Succeed())
		}
		for i := range 2 {
			module = ni.Device{Key: uuid.New(), Rack: rk, Name: name, Model: name}
			module.ResourceName = fmt.Sprintf("Dev%d", i)
			Expect(gorp.WrapWriter[ni.Key, *ni.Device](n.DB).Set(ctx, &module)).
				To(Succeed())
		}
		Expect(gorp.WrapWriter[status.Key, *status.Status[any]](n.DB).Set(
			ctx, &status.Status[any]{
				Key:     "module",
				Owner:   new(module.ResourceID()),
				Name:    name,
				Variant: status.VariantSuccess,
				Message: "Device present",
			},
		)).To(Succeed())
		l := MustOpenContext(layer.Open(ctx, n))
		var chassisStored []chassis.Chassis
		Expect(l.NI.Chassis.NewRetrieve().Entries(&chassisStored).Exec(ctx, n.DB)).
			To(Succeed())
		Expect(chassisStored).To(ConsistOf(
			HaveField("Name", name), HaveField("Name", name+" (3)"),
		))
		var modules []ni.Device
		Expect(l.NI.Devices.NewRetrieve().Entries(&modules).Exec(ctx, n.DB)).
			To(Succeed())
		Expect(modules).To(ConsistOf(
			HaveField("Name", name+" (1)"), HaveField("Name", name+" (2)"),
		))
		Expect(told(ctx, l)[0].Description).To(SatisfyAll(
			ContainSubstring("\n- NI device `NI 9205` is now `NI 9205 (1)`"),
			ContainSubstring("\n- NI device `NI 9205` is now `NI 9205 (2)`"),
			ContainSubstring("\n- NI chassis `NI 9205` is now `NI 9205 (3)`"),
		))
		By("renaming the status of a device with it")
		var owned status.Status[any]
		Expect(l.Status.NewRetrieve[any]().
			Where(status.MatchOwners[any](module.ResourceID())).
			Entry(&owned).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(owned.Name).To(Equal(MustSucceed(l.Resource.Names(
			ctx, n.DB, []resource.ID{module.ResourceID()},
		))[0]))
	})

	It("Should number the records of each type with unique names", func(
		ctx SpecContext,
	) {
		const name = "Fridge"
		owner := role.Role{Key: uuid.New(), Name: "Operator"}
		Expect(gorp.WrapWriter[role.Key, *role.Role](n.DB).Set(ctx, &owner)).
			To(Succeed())
		types := []resource.Type{
			storeTwins(ctx, n.DB, func(k project.Key) *project.Project {
				return &project.Project{Key: k, Name: name}
			}),
			storeTwins(ctx, n.DB, func(k group.Key) *group.Group {
				return &group.Group{Key: k, Name: name, Scope: resource.TypeColor}
			}),
			storeTwins(ctx, n.DB, func(k schematic.Key) *schematic.Schematic {
				return &schematic.Schematic{Key: k, Name: name, Project: &stand.Key}
			}),
			storeTwins(ctx, n.DB, func(k symbol.Key) *symbol.Symbol {
				return new(defaults.Fill(symbol.Symbol{
					Key: k, Name: name,
					Data: symbol.Spec{Drawing: symbol.Drawing{
						Variant: symbol.SVGDrawing{Markup: "<svg/>"},
					}},
				}))
			}),
			storeTwins(ctx, n.DB, func(k lineplot.Key) *lineplot.LinePlot {
				return new(defaults.Fill(lineplot.LinePlot{
					Key: k, Name: name, Project: &stand.Key,
				}))
			}),
			storeTwins(ctx, n.DB, func(k log.Key) *log.Log {
				return new(defaults.Fill(log.Log{
					Key: k, Name: name, Project: &stand.Key,
				}))
			}),
			storeTwins(ctx, n.DB, func(k table.Key) *table.Table {
				return new(defaults.Fill(table.Table{
					Key: k, Name: name, Project: &stand.Key,
				}))
			}),
			storeTwins(ctx, n.DB, func(k video.Key) *video.Video {
				return &video.Video{Key: k, Name: name, Project: &stand.Key}
			}),
			storeTwins(ctx, n.DB, func(k panel.Key) *panel.Panel {
				return new(defaults.Fill(panel.Panel{
					Key: k, Name: name, Project: &stand.Key,
				}))
			}),
			storeTwins(ctx, n.DB, func(k enumeration.Key) *enumeration.Enumeration {
				return &enumeration.Enumeration{Key: k, Name: name}
			}),
			storeTwins(ctx, n.DB, func(k icd.Key) *icd.ICD {
				return &icd.ICD{Key: k, Name: name}
			}),
			storeTwins(ctx, n.DB, func(k color.Key) *color.Named {
				return &color.Named{Key: k, Name: name, Light: xcolor.Color{A: 255}}
			}),
			storeTwins(ctx, n.DB, func(k task.Key) *task.Task {
				Expect(gorp.WrapWriter[uuid.UUID, *pagerduty.TaskConfig](n.DB).
					Set(ctx, &pagerduty.TaskConfig{Key: k})).To(Succeed())
				return &task.Task{Key: k, Name: name, Type: pagerduty.AlertTaskType}
			}),
			storeTwins(ctx, n.DB, func(k label.Key) *label.Label {
				return &label.Label{
					Key: k, Name: name,
					Color: color.Ref{Variant: color.FixedRef{
						Value: xcolor.Color{A: 255},
					}},
				}
			}),
			storeTwins(ctx, n.DB, func(k role.Key) *role.Role {
				return &role.Role{Key: k, Name: name}
			}),
			storeTwins(ctx, n.DB, func(k policy.Key) *policy.Policy {
				return &policy.Policy{
					Key: k, Name: name, Role: owner.Key,
					Objects: []resource.ID{{Type: resource.TypeChannel, Key: "1"}},
					Actions: []access.Action{access.ActionRetrieve},
				}
			}),
			storeTwins(ctx, n.DB, func(k secret.Key) *secret.Secret {
				return &secret.Secret{Variant: secret.FileSecret{
					Base: secret.Base{Key: k, Name: name}, Filename: "password",
				}}
			}),
			storeTwins(ctx, n.DB, func(k certificate.Key) *certificate.Certificate {
				return &certificate.Certificate{Variant: certificate.FileCertificate{
					Base: certificate.Base{Key: k, Name: name},
					Path: "/etc/plant/cert.pem",
				}}
			}),
		}
		l := MustOpenContext(layer.Open(ctx, n))
		description := told(ctx, l)[0].Description
		for _, t := range types {
			Expect(description).To(ContainSubstring(fmt.Sprintf(
				"\n- %s `Fridge` is now `Fridge (1)`", resource.Noun(t),
			)))
		}
	})
})

// storeTwins stores two records that build returns, past every check, and returns the
// type of their resource.
func storeTwins[E interface {
	gorp.Entry[uuid.UUID]
	ResourceID() resource.ID
}](ctx context.Context, db *gorp.DB, build func(uuid.UUID) E) resource.Type {
	GinkgoHelper()
	first := build(uuid.New())
	Expect(gorp.WrapWriter[uuid.UUID, E](db).Set(ctx, first, build(uuid.New()))).
		To(Succeed())
	return first.ResourceID().Type
}
