// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"math/rand/v2"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apiarc "github.com/synnaxlabs/synnax/pkg/api/arc"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	ljdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("AffectedPrograms", func() {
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
	// textArc creates an automation of source, which reads chs, and waits until the
	// Core has stored the channels that it uses.
	textArc := func(
		ctx SpecContext, name, source string, chs ...channel.Channel,
	) arc.Arc {
		GinkgoHelper()
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: name,
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: source},
			}},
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
			g.Expect(stored.Base().Reads).To(ConsistOf(channel.KeysFromChannels(chs)))
		}).Should(Succeed())
		return a
	}
	// program creates an automation that compares pressure with 50 psi.
	program := func(ctx SpecContext, name string) arc.Arc {
		GinkgoHelper()
		return textArc(
			ctx, name, pressure.Name+" > 50psi -> "+limit.Name, pressure,
		)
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
	label := func(text string) apiarc.AffectedProgramsRequest {
		return apiarc.AffectedProgramsRequest{
			Channel: pressure.Key(),
			Actions: []channel.Action{
				channel.NewLabelUnitAction(channel.LabelUnitPayload{Unit: text}),
			},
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
		Expect(apiSvc.AffectedPrograms(AuthedCtx(ctx, reader), label("bar"))).
			To(Equal(apiarc.AffectedProgramsResponse{
				UnitMoves: []apiarc.UnitMove{},
				Programs: []channel.AffectedProgram{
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
				},
			}))
	})

	It("Should return what a corrected label changes when the unit changes too", func(
		ctx SpecContext,
	) {
		a := program(ctx, "unit_changes_both")
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       newName(),
			Expression: "return " + pressure.Name + " + 50psi",
		}))
		grantOn(ctx, reader.ResourceID(), access.ActionRetrieve,
			pressure.ResourceID(), a.ResourceID(), out.ResourceID(),
			resource.ID{Type: resource.TypeCalculation})
		corrected := MustSucceed(apiSvc.AffectedPrograms(
			AuthedCtx(ctx, reader), label("bar"),
		))
		Expect(corrected.Programs).To(HaveLen(2))
		both := label("bar")
		both.Actions = append(both.Actions, channel.NewSetUnitAction(
			channel.SetUnitPayload{Unit: "kPa"},
		))
		Expect(MustSucceed(
			apiSvc.AffectedPrograms(AuthedCtx(ctx, reader), both),
		).Programs).To(Equal(corrected.Programs))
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
		to := func(text string) (apiarc.AffectedProgramsResponse, error) {
			return apiSvc.AffectedPrograms(
				AuthedCtx(ctx, reader),
				apiarc.AffectedProgramsRequest{
					Channel: pressure.Key(),
					Actions: []channel.Action{
						channel.NewSetUnitAction(channel.SetUnitPayload{Unit: text}),
					},
				},
			)
		}
		skips := []channel.ProgramChange{
			{Message: "skips each new sample, since V does not convert to psi"},
		}
		Expect(to("V")).
			To(Equal(apiarc.AffectedProgramsResponse{UnitMoves: []apiarc.UnitMove{{
				Channel: pressure.Key(), Name: pressure.Name, Old: "psi", New: "V",
			}}, Programs: []channel.AffectedProgram{
				{
					Record: a.ResourceID(), Name: "unit_changes_move", Changes: skips,
				},
				{Record: out.ResourceID(), Name: out.Name, Changes: skips},
			}}))
		Expect(MustSucceed(to("bar")).Programs).To(BeEmpty())
		Expect(to("p\nsi")).Error().To(MatchError(validate.ErrValidation))
	})

	Describe("Another data type", func() {
		var (
			whole, copied channel.Channel
			copier        arc.Arc
		)
		BeforeEach(func(ctx SpecContext) {
			chs := []channel.Channel{{Name: newName()}, {Name: newName()}}
			for i := range chs {
				chs[i].Virtual, chs[i].DataType = true, telem.Int16T
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(Succeed())
			whole, copied = chs[0], chs[1]
			grantOn(ctx, reader.ResourceID(), access.ActionRetrieve, whole.ResourceID())
		})
		// deployed creates an automation of source, which reads ch.
		deployed := func(
			ctx SpecContext, name, source string, ch channel.Channel,
		) arc.Arc {
			GinkgoHelper()
			a := textArc(ctx, name, source, ch)
			grantOn(ctx, reader.ResourceID(), access.ActionRetrieve, a.ResourceID())
			return a
		}
		refuses := func(a arc.Arc) types.GomegaMatcher {
			return ConsistOf(SatisfyAll(
				HaveField("Record", a.ResourceID()),
				HaveField("Changes", ConsistOf(HaveField("Refused", BeTrue()))),
			))
		}
		retype := func(dt telem.DataType) apiarc.AffectedProgramsRequest {
			return apiarc.AffectedProgramsRequest{
				Channel: whole.Key(),
				Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
					Path: []string{"data_type"}, Value: dt,
				})},
			}
		}

		It("Should return an Arc that does not compile with it", func(ctx SpecContext) {
			copier = deployed(
				ctx, newName(), whole.Name+" -> "+copied.Name, whole,
			)
			deployed(ctx, newName(), whole.Name+" > 5 -> "+limit.Name, whole)
			res := MustSucceed(apiSvc.AffectedPrograms(
				AuthedCtx(ctx, reader), retype(telem.Float64T),
			))
			Expect(res.Programs).To(refuses(copier))
			Expect(res.Hidden).To(BeZero())
			Expect(apiSvc.AffectedPrograms(
				AuthedCtx(ctx, reader), retype(telem.Int16T),
			)).To(Equal(apiarc.AffectedProgramsResponse{
				Programs: []channel.AffectedProgram{}, UnitMoves: []apiarc.UnitMove{},
			}))
		})

		It("Should return an Arc after a calculation", func(ctx SpecContext) {
			out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: newName(), Expression: "return " + whole.Name + " * 2",
			}))
			copier = deployed(ctx, newName(), out.Name+" -> "+copied.Name, out)
			Expect(MustSucceed(apiSvc.AffectedPrograms(
				AuthedCtx(ctx, reader), retype(telem.Float64T),
			)).Programs).To(refuses(copier))
		})

		Describe("From a deploy", func() {
			var read task.Task
			BeforeEach(func(ctx SpecContext) {
				dev := ljdevice.Device{
					Rack:       svc.Rack.EmbeddedKey,
					Name:       newName(),
					Serial:     rand.Uint32(),
					Connection: ljdevice.ConnectionUSB,
					Model:      ljdevice.ModelT7,
					Identifier: "p" + uuid.New().String()[:8],
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.LabJack.Devices.NewWriter(tx).Create(ctx, &dev)
				})).To(Succeed())
				read = task.Task{
					Name: newName(),
					Type: "labjack_read",
					Config: msgpack.EncodedJSON{
						"device": dev.Key.String(),
						"channels": []any{map[string]any{
							"key":     "a",
							"type":    "analog",
							"port":    "AIN0",
							"channel": whole.Key(),
						}},
					},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskSvc.NewWriter(tx).Create(ctx, &read)
				})).To(Succeed())
				copier = deployed(
					ctx, newName(), whole.Name+" -> "+copied.Name, whole,
				)
			})
			request := func() apiarc.AffectedProgramsRequest {
				return apiarc.AffectedProgramsRequest{Tasks: []task.Key{read.Key}}
			}

			It(
				"Should return what the task takes from a task that the subject sees",
				func(
					ctx SpecContext,
				) {
					old := read
					old.Key, old.Handle, old.Name = uuid.Nil(), "", newName()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return taskSvc.NewWriter(tx).Create(ctx, &old)
					})).To(Succeed())
					grantOn(ctx, reader.ResourceID(), access.ActionRetrieve,
						task.ResourceID(read.Key), whole.ResourceID())
					Expect(MustSucceed(apiSvc.AffectedPrograms(
						AuthedCtx(ctx, reader), request(),
					)).Takes).To(BeEmpty())
					grantOn(ctx, reader.ResourceID(), access.ActionRetrieve,
						task.ResourceID(old.Key))
					Expect(MustSucceed(apiSvc.AffectedPrograms(
						AuthedCtx(ctx, reader), request(),
					)).Takes).To(Equal([]move.Take{{
						Task: read.Key, From: old.Key, Name: old.Name,
						Channels: []string{whole.Name}, Emptied: true,
					}}))
				},
			)

			It("Should return the Arcs that a deploy of the task stops", func(
				ctx SpecContext,
			) {
				grantOn(ctx, reader.ResourceID(), access.ActionRetrieve,
					task.ResourceID(read.Key))
				Expect(MustSucceed(apiSvc.AffectedPrograms(
					AuthedCtx(ctx, reader), request(),
				)).Programs).To(refuses(copier))
			})

			It(
				"Should return the channels that get another unit",
				func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						_, err := channelSvc.NewWriter(tx).
							ForDeploy().
							Apply(ctx, whole.Key(), channel.NewSetUnitAction(
								channel.SetUnitPayload{Unit: "psi"},
							))
						return err
					})).To(Succeed())
					moves := func(u user.User, correct bool) []apiarc.UnitMove {
						GinkgoHelper()
						req := request()
						req.CorrectUnits = correct
						return MustSucceed(
							apiSvc.AffectedPrograms(AuthedCtx(ctx, u), req),
						).UnitMoves
					}
					other := CreateUser(ctx, db, svc)
					for _, u := range []user.User{reader, other} {
						grantOn(ctx, u.ResourceID(), access.ActionRetrieve,
							task.ResourceID(read.Key))
					}
					Expect(moves(reader, false)).To(Equal([]apiarc.UnitMove{{
						Channel: whole.Key(), Name: whole.Name, Old: "psi", New: "V",
					}}))
					Expect(moves(reader, true)).To(BeEmpty())
					Expect(moves(other, false)).To(BeEmpty())
				},
			)

			It("Should return another task that sets the unit only for an edit", func(
				ctx SpecContext,
			) {
				pressure := MustSucceed(scaletestutil.Create(ctx, db, svc.Scale, "V"))
				Expect(scaletestutil.Set(
					ctx, db, svc.Scale, pressure, "psi", "scaled_unit",
				)).To(Succeed())
				other := task.Task{
					Name: newName(),
					Type: read.Type,
					Config: msgpack.EncodedJSON{
						"device": read.Config["device"],
						"channels": []any{map[string]any{
							"key": "a", "type": "analog", "port": "AIN1",
							"channel": whole.Key(), "scale": pressure,
						}},
					},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.TaskProvision.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				grantOn(ctx, reader.ResourceID(), access.ActionRetrieve,
					task.ResourceID(read.Key), other.ResourceID())
				edit := apiarc.AffectedProgramsRequest{
					Channel: whole.Key(),
					Actions: []channel.Action{
						channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "V"}),
					},
				}
				isListed := ContainElement(HaveField("Record", other.ResourceID()))
				Expect(MustSucceed(
					apiSvc.AffectedPrograms(AuthedCtx(ctx, reader), edit),
				).Programs).To(isListed)
				Expect(MustSucceed(
					apiSvc.AffectedPrograms(AuthedCtx(ctx, reader), request()),
				).Programs).ToNot(isListed)
			})

			It("Should return the Arcs that skip samples in the new unit", func(
				ctx SpecContext,
			) {
				name := newName()
				a := program(ctx, name)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := taskSvc.NewWriter(tx).Apply(ctx, read.Key,
						task.NewSetAction(task.SetPayload{
							Path:  []string{"config", "channels", "a", "channel"},
							Value: pressure.Key(),
						}),
					)
					return err
				})).To(Succeed())
				grantOn(ctx, reader.ResourceID(), access.ActionRetrieve,
					task.ResourceID(read.Key), pressure.ResourceID(), a.ResourceID())
				Expect(MustSucceed(apiSvc.AffectedPrograms(
					AuthedCtx(ctx, reader), request(),
				)).Programs).To(Equal([]channel.AffectedProgram{{
					Record: a.ResourceID(), Name: name,
					Changes: []channel.ProgramChange{
						{
							Message: "skips each new sample, since V does not convert to psi",
						},
					},
				}}))
			})

			It("Should name once what two channels change in a program", func(
				ctx SpecContext,
			) {
				other := channel.Channel{
					Name:     newName(),
					Virtual:  true,
					DataType: telem.Float64T,
					Units:    map[channel.UnitKey]string{0: "psi"},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				sum, name := pressure.Name+" + "+other.Name, newName()
				a := textArc(
					ctx, name, sum+" > 50psi -> "+limit.Name, pressure, other,
				)
				out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: newName(), Expression: "return " + sum,
				}))
				input := func(key, port string, ch channel.Channel) map[string]any {
					return map[string]any{
						"key": key, "type": "analog", "port": port, "channel": ch.Key(),
					}
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := taskSvc.NewWriter(tx).Apply(ctx, read.Key,
						task.NewSetAction(task.SetPayload{
							Path: []string{"config", "channels"},
							Value: []any{
								input("a", "AIN0", pressure), input("b", "AIN1", other),
							},
						}),
					)
					return err
				})).To(Succeed())
				grantOn(ctx, reader.ResourceID(), access.ActionRetrieve,
					task.ResourceID(read.Key), pressure.ResourceID(),
					other.ResourceID(), a.ResourceID(), out.ResourceID(),
					resource.ID{Type: resource.TypeCalculation})
				skips := []channel.ProgramChange{
					{Message: "skips each new sample, since V does not convert to psi"},
				}
				Expect(MustSucceed(apiSvc.AffectedPrograms(
					AuthedCtx(ctx, reader), request(),
				)).Programs).To(Equal([]channel.AffectedProgram{
					{Record: a.ResourceID(), Name: name, Changes: skips},
					{Record: out.ResourceID(), Name: out.Name, Changes: skips},
				}))
			})

			It("Should refuse a subject that cannot retrieve the task", func(
				ctx SpecContext,
			) {
				Expect(apiSvc.AffectedPrograms(
					AuthedCtx(ctx, reader), request(),
				)).Error().To(MatchError(access.ErrDenied))
			})
		})
	})

	It("Should only count the records that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		program(ctx, "unit_changes_hidden")
		grantOn(ctx, reader.ResourceID(), access.ActionRetrieve, pressure.ResourceID())
		Expect(apiSvc.AffectedPrograms(AuthedCtx(ctx, reader), label("bar"))).
			To(Equal(apiarc.AffectedProgramsResponse{
				Programs: []channel.AffectedProgram{}, Hidden: 1,
				UnitMoves: []apiarc.UnitMove{},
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
			Expect(apiSvc.AffectedPrograms(AuthedCtx(ctx, reader), label("bar"))).
				To(Equal(apiarc.AffectedProgramsResponse{
					Programs: []channel.AffectedProgram{}, Hidden: 1,
					UnitMoves: []apiarc.UnitMove{},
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
		Expect(apiSvc.AffectedPrograms(
			AuthedCtx(ctx, reader), apiarc.AffectedProgramsRequest{Arc: a.Base().Key},
		)).To(Equal(apiarc.AffectedProgramsResponse{
			Programs: []channel.AffectedProgram{}, UnitMoves: []apiarc.UnitMove{},
		}))
	})

	It("Should refuse a subject that cannot retrieve the channel", func(
		ctx SpecContext,
	) {
		Expect(apiSvc.AffectedPrograms(AuthedCtx(ctx, reader), label("bar"))).Error().
			To(MatchError(access.ErrDenied))
	})

	It("Should refuse a subject that cannot retrieve the Arc", func(ctx SpecContext) {
		a := program(ctx, "unit_changes_denied")
		Expect(apiSvc.AffectedPrograms(
			AuthedCtx(ctx, reader), apiarc.AffectedProgramsRequest{Arc: a.Base().Key},
		)).Error().To(MatchError(access.ErrDenied))
	})

	It("Should fail for a channel that does not exist", func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, pressure.Key(), false)
		})).To(Succeed())
		grantOn(ctx, reader.ResourceID(), access.ActionRetrieve, pressure.ResourceID())
		Expect(apiSvc.AffectedPrograms(AuthedCtx(ctx, reader), label("bar"))).Error().
			To(MatchError(query.ErrNotFound))
	})

	DescribeTable(
		"Should refuse a request that is not valid",
		func(ctx SpecContext, request func() apiarc.AffectedProgramsRequest, path string) {
			grantOn(
				ctx, reader.ResourceID(), access.ActionRetrieve, pressure.ResourceID(),
			)
			Expect(apiSvc.AffectedPrograms(AuthedCtx(ctx, reader), request())).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path)),
				))
		},
		Entry("no record", func() apiarc.AffectedProgramsRequest {
			return apiarc.AffectedProgramsRequest{}
		}, "must name an Arc, a channel, or tasks"),
		Entry("an Arc and a channel", func() apiarc.AffectedProgramsRequest {
			return apiarc.AffectedProgramsRequest{
				Arc: uuid.New(), Channel: pressure.Key(),
			}
		}, "must name an Arc, a channel, or tasks"),
		Entry("an Arc with actions", func() apiarc.AffectedProgramsRequest {
			req := label("bar")
			req.Arc, req.Channel = uuid.New(), 0
			return req
		}, "must be empty for no channel"),
		Entry("a correction with no tasks", func() apiarc.AffectedProgramsRequest {
			req := label("bar")
			req.CorrectUnits = true
			return req
		}, "must be false for no tasks"),
		Entry("a label of two lines", func() apiarc.AffectedProgramsRequest {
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
