// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apiarc "github.com/synnaxlabs/synnax/pkg/api/arc"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("UnitChanges", func() {
	// newName returns the name of a channel that no other spec uses.
	newName := func() string {
		return "uc_" + strings.ReplaceAll(uuid.New().String(), "-", "_")
	}
	var (
		pressure, limit channel.Channel
		reader          user.User
	)
	BeforeEach(func(ctx SpecContext) {
		chs := []channel.Channel{
			{
				Name:     newName(),
				DataType: telem.Float64T,
				Units:    map[channel.UnitKey]string{0: "psi"},
			},
			{Name: newName(), DataType: telem.BooleanT},
		}
		for i := range chs {
			chs[i].Virtual = true
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).CreateMany(ctx, &chs)
		})).To(Succeed())
		pressure, limit = chs[0], chs[1]
		reader = CreateUser(ctx, db, svc)
	})
	// program creates an automation that compares pressure with 50 psi, and waits until
	// the Core has stored the channels that it uses.
	program := func(ctx SpecContext, name string) arc.Arc {
		GinkgoHelper()
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: name,
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
				Raw: pressure.Name + " > 50psi -> " + limit.Name,
			}}},
		}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return arcSvc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		Eventually(func(g Gomega) {
			var stored arc.Arc
			g.Expect(arcSvc.NewRetrieve().
				Where(arc.MatchKeys(a.Base().Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			g.Expect(stored.Base().Reads).To(ConsistOf(pressure.Key()))
		}).Should(Succeed())
		return a
	}
	unitsOf := func(ctx SpecContext, a arc.Arc) []channel.UnitUse {
		GinkgoHelper()
		var stored arc.Arc
		Expect(arcSvc.NewRetrieve().
			Where(arc.MatchKeys(a.Base().Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		return stored.Base().Units
	}
	label := func(text string) apiarc.UnitChangesRequest {
		return apiarc.UnitChangesRequest{
			Channel: pressure.Key(),
			Labels:  []channel.LabelUnitPayload{{Unit: text}},
		}
	}

	It("Should return the Arcs and the calculations that a label changes", func(
		ctx SpecContext,
	) {
		a := program(ctx, "unit_changes_label")
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       newName(),
			Expression: "return " + pressure.Name + " + 50psi",
		}))
		grantOn(ctx, reader.ResourceID(), access.ActionRetrieve,
			pressure.ResourceID(), a.ResourceID(), out.ResourceID(),
			resource.ID{Type: resource.TypeCalculation})
		Expect(apiSvc.UnitChanges(AuthedCtx(ctx, reader), label("bar"))).
			To(Equal(apiarc.UnitChangesResponse{Effects: []channel.AffectedProgram{
				{
					Record: a.ResourceID(),
					Name:   "unit_changes_label",
					Changes: []channel.ProgramChange{
						{Line: 1, Message: "50psi is 3.44738 bar"},
					},
				},
				{
					Record: out.ResourceID(),
					Name:   out.Name,
					Changes: []channel.ProgramChange{
						{Message: "the calculation gives other numbers"},
					},
				},
			}}))
	})

	It("Should return the Arcs and the calculations that a new unit changes", func(
		ctx SpecContext,
	) {
		a := program(ctx, "unit_changes_move")
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       newName(),
			Expression: "return " + pressure.Name + " + 50psi",
		}))
		grantOn(ctx, reader.ResourceID(), access.ActionRetrieve,
			pressure.ResourceID(), a.ResourceID(), out.ResourceID(),
			resource.ID{Type: resource.TypeCalculation})
		to := func(text string) (apiarc.UnitChangesResponse, error) {
			return apiSvc.UnitChanges(AuthedCtx(ctx, reader), apiarc.UnitChangesRequest{
				Channel: pressure.Key(), Unit: &text,
			})
		}
		skips := []channel.ProgramChange{
			{Message: "skips each new sample, since V does not convert to psi"},
		}
		Expect(to("V")).
			To(Equal(apiarc.UnitChangesResponse{Effects: []channel.AffectedProgram{
				{
					Record: a.ResourceID(), Name: "unit_changes_move", Changes: skips,
				},
				{Record: out.ResourceID(), Name: out.Name, Changes: skips},
			}}))
		Expect(to("bar")).
			To(Equal(apiarc.UnitChangesResponse{Effects: []channel.AffectedProgram{}}))
		Expect(to("p\nsi")).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should only count the records that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		program(ctx, "unit_changes_hidden")
		grantOn(ctx, reader.ResourceID(), access.ActionRetrieve, pressure.ResourceID())
		Expect(apiSvc.UnitChanges(AuthedCtx(ctx, reader), label("bar"))).
			To(Equal(apiarc.UnitChangesResponse{
				Effects: []channel.AffectedProgram{}, Hidden: 1,
			}))
	})

	DescribeTable("Should only count a calculation that the subject cannot retrieve",
		func(ctx SpecContext, granted func(out channel.Channel) resource.ID) {
			out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       newName(),
				Expression: "return " + pressure.Name + " + 50psi",
			}))
			grantOn(ctx, reader.ResourceID(), access.ActionRetrieve,
				pressure.ResourceID(), granted(out))
			Expect(apiSvc.UnitChanges(AuthedCtx(ctx, reader), label("bar"))).
				To(Equal(apiarc.UnitChangesResponse{
					Effects: []channel.AffectedProgram{}, Hidden: 1,
				}))
		},
		Entry("with its output", channel.Channel.ResourceID),
		Entry("without its output", func(channel.Channel) resource.ID {
			return resource.ID{Type: resource.TypeCalculation}
		}),
	)

	It("Should give the unit of each channel with the program", func(ctx SpecContext) {
		a := program(ctx, "program_units")
		grantOn(ctx, reader.ResourceID(), access.ActionRetrieve, a.ResourceID())
		res := MustSucceed(retrieve(
			AuthedCtx(ctx, reader),
			apiarc.RetrieveRequest{
				Where: &arc.Where{
					Key: &filter.Set[arc.Key]{In: []arc.Key{a.Base().Key}},
				},
				IncludeProgram: true,
			},
		))
		Expect(res.Arcs).To(HaveLen(1))
		automation, ok := res.Arcs[0].Variant.(arc.AutomationArc)
		Expect(ok).To(BeTrue())
		Expect(automation.ProgramUnits).To(ConsistOf(
			channel.UnitUse{Channel: pressure.Key(), Unit: 0},
			channel.UnitUse{Channel: limit.Key(), Unit: 0},
		))
	})

	It("Should return nothing for an Arc that ignores no unit", func(ctx SpecContext) {
		a := program(ctx, "unit_changes_follows")
		grantOn(ctx, reader.ResourceID(), access.ActionRetrieve, a.ResourceID())
		Expect(apiSvc.UnitChanges(
			AuthedCtx(ctx, reader), apiarc.UnitChangesRequest{Arc: a.Base().Key},
		)).To(Equal(apiarc.UnitChangesResponse{Effects: []channel.AffectedProgram{}}))
	})

	It("Should refuse a subject that cannot retrieve the channel", func(
		ctx SpecContext,
	) {
		Expect(apiSvc.UnitChanges(AuthedCtx(ctx, reader), label("bar"))).Error().
			To(MatchError(access.ErrDenied))
	})

	It("Should refuse a subject that cannot retrieve the Arc", func(ctx SpecContext) {
		a := program(ctx, "unit_changes_denied")
		Expect(apiSvc.UnitChanges(
			AuthedCtx(ctx, reader), apiarc.UnitChangesRequest{Arc: a.Base().Key},
		)).Error().To(MatchError(access.ErrDenied))
	})

	It("Should fail for a channel that does not exist", func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, pressure.Key(), false)
		})).To(Succeed())
		grantOn(ctx, reader.ResourceID(), access.ActionRetrieve, pressure.ResourceID())
		Expect(apiSvc.UnitChanges(AuthedCtx(ctx, reader), label("bar"))).Error().
			To(MatchError(query.ErrNotFound))
	})

	DescribeTable("Should refuse a request that is not valid",
		func(ctx SpecContext, request func() apiarc.UnitChangesRequest, path string) {
			grantOn(
				ctx, reader.ResourceID(), access.ActionRetrieve, pressure.ResourceID(),
			)
			Expect(apiSvc.UnitChanges(AuthedCtx(ctx, reader), request())).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path)),
				))
		},
		Entry("no record", func() apiarc.UnitChangesRequest {
			return apiarc.UnitChangesRequest{}
		}, "must name an Arc or a channel"),
		Entry("an Arc and a channel", func() apiarc.UnitChangesRequest {
			return apiarc.UnitChangesRequest{Arc: uuid.New(), Channel: pressure.Key()}
		}, "must name an Arc or a channel"),
		Entry("an Arc with labels", func() apiarc.UnitChangesRequest {
			return apiarc.UnitChangesRequest{
				Arc: uuid.New(), Labels: []channel.LabelUnitPayload{{Unit: "bar"}},
			}
		}, "must be empty for an Arc"),
		Entry("an Arc with a unit", func() apiarc.UnitChangesRequest {
			return apiarc.UnitChangesRequest{Arc: uuid.New(), Unit: new("bar")}
		}, "must be empty for an Arc"),
		Entry("labels and a unit", func() apiarc.UnitChangesRequest {
			req := label("bar")
			req.Unit = new("bar")
			return req
		}, "must be empty with labels"),
		Entry("a label of two lines", func() apiarc.UnitChangesRequest {
			return label("p\nsi")
		}, "must be one line of text"),
	)

	Describe("Redeploy", func() {
		// ignoring creates an automation that compares a channel with 50 psi, and gives
		// the channel its first unit after that.
		ignoring := func(ctx SpecContext, name string) arc.Arc {
			GinkgoHelper()
			ch := channel.Channel{
				Name: newName(), DataType: telem.Float64T, Virtual: true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			pressure = ch
			a := program(ctx, name)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := channelSvc.NewWriter(tx).Apply(ctx, ch.Key(),
					channel.NewLabelUnitAction(channel.LabelUnitPayload{Unit: "bar"}))
				return err
			})).To(Succeed())
			Expect(unitsOf(ctx, a)).To(HaveLen(1))
			return a
		}
		request := func(a arc.Arc) apiarc.UpdateTaskRequest {
			return apiarc.UpdateTaskRequest{
				Key: a.Base().Key, Rack: new(testRack.Key), UseUnits: true,
			}
		}

		It("Should make the Arc read its channels in their units", func(
			ctx SpecContext,
		) {
			a := ignoring(ctx, "redeploy_units")
			grantOn(ctx, reader.ResourceID(), access.ActionRetrieve, a.ResourceID())
			grantOn(ctx, reader.ResourceID(), access.ActionCreate,
				resource.ID{Type: resource.TypeTask},
				resource.ID{Type: resource.TypeStatus})
			grantUpdateOn(
				ctx, reader.ResourceID(), testRack.ResourceID(), a.ResourceID(),
			)
			MustSucceed(updateTask(AuthedCtx(ctx, reader), request(a)))
			Expect(unitsOf(ctx, a)).To(BeEmpty())
		})

		It("Should refuse a subject that cannot update the Arc", func(
			ctx SpecContext,
		) {
			a := ignoring(ctx, "redeploy_units_denied")
			grantOn(ctx, reader.ResourceID(), access.ActionRetrieve, a.ResourceID())
			grantOn(ctx, reader.ResourceID(), access.ActionCreate,
				resource.ID{Type: resource.TypeTask},
				resource.ID{Type: resource.TypeStatus})
			grantUpdateOn(ctx, reader.ResourceID(), testRack.ResourceID())
			Expect(updateTask(AuthedCtx(ctx, reader), request(a))).Error().
				To(MatchError(access.ErrDenied))
			Expect(unitsOf(ctx, a)).To(HaveLen(1))
		})
	})
})
