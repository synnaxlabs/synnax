// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apicalculation "github.com/synnaxlabs/synnax/pkg/api/calculation"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	anyCalculation = resource.ID{Type: resource.TypeCalculation}
	anyChannel     = resource.ID{Type: resource.TypeChannel}
)

var _ = Describe("Calculation", func() {
	// createCalculation creates a calculation of out that reads no channel, as the Core
	// with no subject.
	createCalculation := func(
		ctx SpecContext,
		out channel.Channel,
	) calculation.Calculation {
		GinkgoHelper()
		c := calculation.Calculation{Output: out.Key(), Expression: "return 2"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Calculation.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		return c
	}
	byKey := func(c calculation.Calculation) apicalculation.RetrieveRequest {
		return apicalculation.RetrieveRequest{
			Where: &calculation.Where{Key: &filter.Set[calculation.Key]{Eq: &c.Key}},
		}
	}

	It("Should create a calculation on a virtual channel", func(ctx SpecContext) {
		u := createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
		out := createVirtual(ctx)
		res := MustSucceed(create(AuthedCtx(ctx, u), apicalculation.CreateRequest{
			Calculations: []apicalculation.Input{
				{
					Calculation: calculation.Calculation{
						Output:     out.Key(),
						Expression: "return 2",
					},
				},
			},
		}))
		Expect(res.Calculations).To(HaveLen(1))
		Expect(res.Calculations[0].Key).ToNot(BeZero())
		got := MustSucceed(retrieve(AuthedCtx(ctx, u), byKey(res.Calculations[0])))
		Expect(got.Calculations).To(Equal(res.Calculations))
	})

	It("Should answer the seq of the commit that the retrieve reads", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
		c := createCalculation(ctx, createVirtual(ctx))
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), byKey(c)))
		Expect(res.Calculations).To(HaveLen(1))
		Expect(res.Seq).To(BeNumerically(">", uint64(0)))
	})

	It("Should stamp the dispatch key onto the create broadcast", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
		rec := &Recorder[calculation.Key, calculation.Action]{}
		DeferCleanup(svc.Calculation.Actions().OnChange(rec.Record))
		res := MustSucceed(create(AuthedCtx(ctx, u), apicalculation.CreateRequest{
			Calculations: []apicalculation.Input{
				{
					Calculation: calculation.Calculation{
						Output:     createVirtual(ctx).Key(),
						Expression: "return 2",
					},
				},
			},
			DispatchKey: "dk-create",
		}))
		Expect(rec.Snapshot()).To(ConsistOf(SatisfyAll(
			HaveField("Key", res.Calculations[0].Key),
			HaveField("DispatchKey", "dk-create"),
		)))
	})

	It("Should retrieve the status of each calculation when the request includes it",
		func(ctx SpecContext) {
			u := createUser(ctx)
			grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
			failed := createCalculation(ctx, createVirtual(ctx))
			healthy := createCalculation(ctx, createVirtual(ctx))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, calculation.StatusFromError(
					failed.Key,
					"failed",
					errors.New("bad expression"),
				))
			})).To(Succeed())
			res := MustSucceed(retrieve(
				AuthedCtx(ctx, u),
				apicalculation.RetrieveRequest{
					Where: &calculation.Where{Key: &filter.Set[calculation.Key]{
						In: []calculation.Key{failed.Key, healthy.Key},
					}},
					IncludeStatus: true,
				},
			))
			Expect(res.Calculations).To(ConsistOf(
				SatisfyAll(
					HaveField("Key", failed.Key),
					HaveField("Status.Description", "bad expression"),
				),
				SatisfyAll(HaveField("Key", healthy.Key), HaveField("Status", BeNil())),
			))
			bare := MustSucceed(retrieve(AuthedCtx(ctx, u), byKey(failed)))
			Expect(bare.Calculations[0].Status).To(BeNil())
		},
	)

	Describe("Made output", func() {
		var u user.User
		BeforeEach(func(ctx SpecContext) {
			u = createUser(ctx)
			grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
		})
		createInput := func(
			ctx SpecContext,
			in apicalculation.Input,
		) (apicalculation.CreateResponse, error) {
			return create(AuthedCtx(ctx, u), apicalculation.CreateRequest{
				Calculations: []apicalculation.Input{in},
			})
		}
		createGroup := func(ctx SpecContext) group.Group {
			GinkgoHelper()
			g := group.Group{
				Name:  "made_" + uuid.New().String()[:8],
				Scope: resource.TypeChannel,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Group.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			return g
		}
		retrieveChannel := func(ctx SpecContext, key channel.Key) channel.Channel {
			GinkgoHelper()
			var ch channel.Channel
			Expect(svc.Channel.NewRetrieve().
				Where(channel.MatchKeys(key)).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			return ch
		}

		It("Should make a virtual output with the name and group of the input", func(
			ctx SpecContext,
		) {
			input := createVirtual(ctx)
			grant(
				ctx,
				[]access.Action{access.ActionRetrieve},
				u.ResourceID(),
				framer.ResourceIDs(channel.Keys{
					input.Key(),
				})...,
			)
			g := createGroup(ctx)
			grant(
				ctx,
				[]access.Action{access.ActionUpdate},
				u.ResourceID(),
				group.ResourceID(g.Key),
			)
			name := "made_" + uuid.New().String()[:8]
			res := MustSucceed(createInput(ctx, apicalculation.Input{
				Calculation: calculation.Calculation{
					Expression: "return " + input.Name,
				},
				Name:  name,
				Group: &g.Key,
			}))
			Expect(res.Calculations).To(HaveLen(1))
			output := retrieveChannel(ctx, res.Calculations[0].Output)
			Expect(output.Name).To(Equal(name))
			Expect(output.Virtual).To(BeTrue())
			Expect(output.DataType).To(Equal(input.DataType))
			Expect(output.Group).To(Equal(&g.Key))
		})

		Describe("Index", func() {
			var output channel.Channel
			BeforeEach(func(ctx SpecContext) {
				res := MustSucceed(createInput(ctx, apicalculation.Input{
					Calculation: calculation.Calculation{Expression: "return 2"},
					Name:        "made_" + uuid.New().String()[:8],
				}))
				output = retrieveChannel(ctx, res.Calculations[0].Output)
				Expect(output.Index()).ToNot(BeZero())
			})

			It("Should delete the index of a made output with the output", func(
				ctx SpecContext,
			) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Channel.NewWriter(tx).Delete(ctx, output.Key(), false)
				})).To(Succeed())
				Expect(svc.Channel.NewRetrieve().
					Where(channel.MatchKeys(output.Index())).
					Exists(ctx, db)).To(BeFalse())
			})

			It("Should move the index of a made output with the output", func(
				ctx SpecContext,
			) {
				g := createGroup(ctx)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Channel.NewWriter(tx).SetGroup(ctx, &g.Key, output.Key())
				})).To(Succeed())
				Expect(retrieveChannel(ctx, output.Index()).Group).To(Equal(&g.Key))
			})
		})

		It("Should give a made output its description", func(ctx SpecContext) {
			res := MustSucceed(createInput(ctx, apicalculation.Input{
				Calculation: calculation.Calculation{Expression: "return 2"},
				Name:        "made_" + uuid.New().String()[:8],
				Description: "Twice one",
			}))
			output := retrieveChannel(ctx, res.Calculations[0].Output)
			Expect(output.Description).To(Equal("Twice one"))
		})

		DescribeTable(
			"Should refuse an input that names its output and sets a field of "+
				"one to make",
			func(ctx SpecContext, field string, in apicalculation.Input) {
				out := createVirtual(ctx)
				in.Calculation = calculation.Calculation{
					Output:     out.Key(),
					Expression: "return 2",
				}
				Expect(createInput(ctx, in)).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("calculations.0."+field)),
				))
			},
			Entry("name", "name", apicalculation.Input{Name: "made"}),
			Entry("group", "group", apicalculation.Input{Group: new(uuid.New())}),
			Entry(
				"description",
				"description",
				apicalculation.Input{Description: "Twice one"},
			),
		)

		It("Should refuse an input that names no output and no name", func(
			ctx SpecContext,
		) {
			Expect(createInput(ctx, apicalculation.Input{
				Calculation: calculation.Calculation{Expression: "return 2"},
			})).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("calculations.0.name")),
			))
		})

		It("Should refuse a made output in a folder that does not exist at its "+
			"position", func(ctx SpecContext) {
			missing := uuid.New()
			made := func(folder *group.Key) apicalculation.Input {
				return apicalculation.Input{
					Calculation: calculation.Calculation{Expression: "return 2"},
					Name:        "made_" + uuid.New().String()[:8],
					Group:       folder,
				}
			}
			Expect(create(AuthedCtx(ctx, u), apicalculation.CreateRequest{
				Calculations: []apicalculation.Input{made(nil), made(&missing)},
			})).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError("calculations.1.group: group "+missing.String()+
					" does not exist: validation error"),
			))
		})
	})

	It("Should refuse a create without create on the calculation", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grant(ctx, []access.Action{access.ActionRetrieve}, u.ResourceID(), anyChannel)
		out := createVirtual(ctx)
		Expect(create(AuthedCtx(ctx, u), apicalculation.CreateRequest{
			Calculations: []apicalculation.Input{
				{
					Calculation: calculation.Calculation{
						Output:     out.Key(),
						Expression: "return 2",
					},
				},
			},
		})).Error().To(MatchError(access.ErrDenied))
	})

	It("Should refuse a create whose output the subject cannot retrieve with a "+
		"denial that hides its name", func(ctx SpecContext) {
		u := createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation)
		out := createVirtual(ctx)
		createCalculation(ctx, out)
		Expect(create(AuthedCtx(ctx, u), apicalculation.CreateRequest{
			Calculations: []apicalculation.Input{{
				Calculation: calculation.Calculation{
					Output:     out.Key(),
					Expression: "return 2",
				},
			}},
		})).Error().To(SatisfyAll(
			MatchError(access.Denied(
				u.ResourceID(),
				access.ActionRetrieve,
				channel.ResourceID(out.Key()),
			)),
			Not(MatchError(ContainSubstring(out.Name))),
		))
	})

	Describe("Cycles", func() {
		// reads creates, as the Core, a calculation of out that reads in.
		reads := func(ctx SpecContext, out, in channel.Channel) {
			GinkgoHelper()
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return " + in.Name + " * 2",
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Calculation.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
		}
		// hidesCycle matches the denial of a cycle through o, x, and y that names none
		// of them.
		hidesCycle := func(o, x, y channel.Channel) OmegaMatcher {
			return SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("lead back to its output")),
				Not(MatchError(ContainSubstring(o.Name))),
				Not(MatchError(ContainSubstring(x.Name))),
				Not(MatchError(ContainSubstring(y.Name))),
				Not(MatchError(ContainSubstring(o.Key().String()))),
				Not(MatchError(ContainSubstring(x.Key().String()))),
				Not(MatchError(ContainSubstring(y.Key().String()))),
			)
		}
		var full user.User
		BeforeEach(func(ctx SpecContext) {
			full = createUser(ctx)
			grant(ctx, access.AllActions, full.ResourceID(), anyCalculation, anyChannel)
		})

		It("Should name no channel of a cycle that a create makes through a channel "+
			"that the subject cannot retrieve", func(ctx SpecContext) {
			o, x, y := createVirtual(ctx), createVirtual(ctx), createVirtual(ctx)
			reads(ctx, y, o)
			reads(ctx, x, y)
			limited := createUser(ctx)
			grant(
				ctx,
				access.AllActions,
				limited.ResourceID(),
				anyCalculation,
				channel.ResourceID(o.Key()),
			)
			req := apicalculation.CreateRequest{
				Calculations: []apicalculation.Input{{
					Calculation: calculation.Calculation{
						Output:     o.Key(),
						Expression: "return 2",
						Operations: []calculation.Operation{{
							Variant: calculation.AvgOperation{
								Window: calculation.Window{Reset: new(x.Key())},
							},
						}},
					},
				}},
			}
			Expect(create(AuthedCtx(ctx, limited), req)).Error().
				To(hidesCycle(o, x, y))
			Expect(create(AuthedCtx(ctx, full), req)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					o.Name+" -> "+x.Name+" -> "+y.Name+" -> "+o.Name,
				)),
			))
		})

		It("Should name no channel of a cycle that a dispatch makes through a "+
			"channel that the subject cannot retrieve", func(ctx SpecContext) {
			o, x, y := createVirtual(ctx), createVirtual(ctx), createVirtual(ctx)
			c := createCalculation(ctx, o)
			reads(ctx, y, o)
			reads(ctx, x, y)
			limited := createUser(ctx)
			grant(
				ctx,
				access.AllActions,
				limited.ResourceID(),
				anyCalculation,
				channel.ResourceID(o.Key()),
				channel.ResourceID(x.Key()),
			)
			req := apicalculation.DispatchRequest{
				Key: c.Key,
				Actions: []calculation.Action{
					calculation.NewSetExpressionAction(
						calculation.SetExpressionPayload{
							Expression: "return " + x.Name + " * 2",
						},
					),
				},
			}
			Expect(dispatch(AuthedCtx(ctx, limited), req)).Error().
				To(hidesCycle(o, x, y))
			Expect(dispatch(AuthedCtx(ctx, full), req)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					o.Name+" -> "+x.Name+" -> "+y.Name+" -> "+o.Name,
				)),
			))
		})
	})

	It("Should leave out a calculation whose output the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		readable, hidden := createVirtual(ctx), createVirtual(ctx)
		shown := createCalculation(ctx, readable)
		createCalculation(ctx, hidden)
		retrieves := []access.Action{access.ActionRetrieve}
		grant(ctx, retrieves, u.ResourceID(), anyCalculation)
		grant(ctx, retrieves, u.ResourceID(), channel.ResourceID(readable.Key()))
		res := MustSucceed(
			retrieve(AuthedCtx(ctx, u), apicalculation.RetrieveRequest{}),
		)
		Expect(res.Calculations).To(Equal([]calculation.Calculation{shown}))
	})

	It("Should refuse a retrieve that names a calculation whose output the subject "+
		"cannot retrieve", func(ctx SpecContext) {
		u := createUser(ctx)
		out := createVirtual(ctx)
		c := createCalculation(ctx, out)
		grant(
			ctx,
			[]access.Action{access.ActionRetrieve},
			u.ResourceID(),
			anyCalculation,
		)
		Expect(retrieve(AuthedCtx(ctx, u), byKey(c))).Error().To(MatchError(
			u.ResourceID().String() +
				" cannot retrieve a record that it cannot retrieve: " +
				access.ErrDenied.Error(),
		))
	})

	It("Should name a calculation that a retrieve names and the subject cannot "+
		"retrieve", func(ctx SpecContext) {
		u := createUser(ctx)
		c := createCalculation(ctx, createVirtual(ctx))
		Expect(retrieve(AuthedCtx(ctx, u), byKey(c))).Error().To(MatchError(
			access.Denied(
				u.ResourceID(),
				access.ActionRetrieve,
				calculation.ResourceID(c.Key),
			),
		))
	})

	It("Should refuse a create whose output does not exist with a not found error",
		func(ctx SpecContext) {
			u := createUser(ctx)
			grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
			Expect(create(AuthedCtx(ctx, u), apicalculation.CreateRequest{
				Calculations: []apicalculation.Input{{
					Calculation: calculation.Calculation{
						Output:     channel.Key(1 << 30),
						Expression: "return 2",
					},
				}},
			})).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring("calculations.0")),
			))
		},
	)

	Describe("Inputs", func() {
		var (
			u              user.User
			secret, middle channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			secret, middle = createVirtual(ctx), createVirtual(ctx)
			reads := calculation.Calculation{
				Output:     middle.Key(),
				Expression: "return " + secret.Name,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Calculation.NewWriter(tx).Create(ctx, &reads)
			})).To(Succeed())
			u = createUser(ctx)
			grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
			grant(
				ctx,
				[]access.Action{access.ActionRetrieve},
				u.ResourceID(),
				framer.ResourceIDs(channel.Keys{middle.Key()})...,
			)
		})
		deniedSecret := func() error {
			return access.Denied(
				u.ResourceID(),
				access.ActionRetrieve,
				framer.ResourceIDs(channel.Keys{secret.Key()})[0],
			)
		}

		It("Should refuse a create that reads, through another calculation, a "+
			"channel whose data the subject cannot retrieve", func(ctx SpecContext) {
			Expect(create(AuthedCtx(ctx, u), apicalculation.CreateRequest{
				Calculations: []apicalculation.Input{{
					Calculation: calculation.Calculation{
						Output:     createVirtual(ctx).Key(),
						Expression: "return " + middle.Name,
					},
				}},
			})).Error().To(MatchError(deniedSecret()))
		})

		It("Should refuse a dispatch whose expression reads, through another "+
			"calculation, a channel whose data the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			c := createCalculation(ctx, createVirtual(ctx))
			Expect(dispatch(AuthedCtx(ctx, u), apicalculation.DispatchRequest{
				Key: c.Key,
				Actions: []calculation.Action{
					calculation.NewSetExpressionAction(
						calculation.SetExpressionPayload{
							Expression: "return " + middle.Name,
						},
					),
				},
			})).Error().To(MatchError(deniedSecret()))
		})
	})

	It("Should return a set of the reads and the primary that a new expression "+
		"changes", func(ctx SpecContext) {
		u := createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
		input := createVirtual(ctx)
		grant(
			ctx,
			[]access.Action{access.ActionRetrieve},
			u.ResourceID(),
			framer.ResourceIDs(channel.Keys{input.Key()})...,
		)
		c := createCalculation(ctx, createVirtual(ctx))
		res := MustSucceed(dispatch(AuthedCtx(ctx, u), apicalculation.DispatchRequest{
			Key: c.Key,
			Actions: []calculation.Action{
				calculation.NewSetExpressionAction(
					calculation.SetExpressionPayload{
						Expression: "return " + input.Name,
					},
				),
			},
		}))
		Expect(res.Actions).To(Equal([]calculation.Action{
			calculation.NewSetAction(calculation.SetPayload{
				Path:  []string{"reads"},
				Value: []channel.Key{input.Key()},
			}),
			calculation.NewSetAction(calculation.SetPayload{
				Path:  []string{"primary"},
				Value: input.Key(),
			}),
		}))
	})

	It("Should set the expression of a calculation", func(ctx SpecContext) {
		u := createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
		c := createCalculation(ctx, createVirtual(ctx))
		Expect(dispatch(AuthedCtx(ctx, u), apicalculation.DispatchRequest{
			Key: c.Key,
			Actions: []calculation.Action{calculation.NewSetExpressionAction(
				calculation.SetExpressionPayload{Expression: "return 4"},
			)},
		})).Error().To(Succeed())
		got := MustSucceed(retrieve(AuthedCtx(ctx, u), byKey(c)))
		Expect(got.Calculations[0].Expression).To(Equal("return 4"))
	})

	It("Should set the expression for a subject that can update the calculation but "+
		"not its output channel", func(ctx SpecContext) {
		input, output := createVirtual(ctx), createVirtual(ctx)
		c := calculation.Calculation{
			Output:     output.Key(),
			Expression: "return " + input.Name + " * 2",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Calculation.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		u := createUser(ctx)
		grant(
			ctx,
			[]access.Action{access.ActionRetrieve},
			u.ResourceID(),
			channel.ResourceID(output.Key()),
			channel.ResourceID(input.Key()),
		)
		grant(
			ctx,
			access.AllActions,
			u.ResourceID(),
			anyCalculation,
			resource.ID{Type: resource.TypeFramer},
		)
		expression := "return " + input.Name + " * 3"
		MustSucceed(dispatch(AuthedCtx(ctx, u), apicalculation.DispatchRequest{
			Key: c.Key,
			Actions: []calculation.Action{calculation.NewSetExpressionAction(
				calculation.SetExpressionPayload{Expression: expression},
			)},
		}))
		got := MustSucceed(retrieve(AuthedCtx(ctx, u), byKey(c)))
		Expect(got.Calculations[0].Expression).To(Equal(expression))
	})

	It("Should refuse a dispatch whose base differs from the expression, with the "+
		"expression", func(ctx SpecContext) {
		u := createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
		c := createCalculation(ctx, createVirtual(ctx))
		Expect(dispatch(AuthedCtx(ctx, u), apicalculation.DispatchRequest{
			Key: c.Key,
			Actions: []calculation.Action{calculation.NewSetExpressionAction(
				calculation.SetExpressionPayload{
					Expression: "return 4",
					Base:       new("return 1"),
				},
			)},
		})).Error().To(MatchError(
			calculation.ExpressionChangedError{Key: c.Key, Expression: "return 2"},
		))
		got := MustSucceed(retrieve(AuthedCtx(ctx, u), byKey(c)))
		Expect(got.Calculations[0].Expression).To(Equal("return 2"))
	})

	Describe("ErrorProvider", func() {
		codec := errors.NewCodec(apicalculation.ErrorProvider())

		It("Should send a changed expression with its key and expression", func() {
			changed := calculation.ExpressionChangedError{
				Key:        uuid.New(),
				Expression: "return 2",
			}
			pld := codec.Encode(changed, false)
			Expect(pld.Type).To(Equal("sy.calculation.expression_changed"))
			Expect(codec.Decode(pld)).To(MatchError(changed))
		})

		It("Should return an error for a changed expression that does not decode",
			func() {
				Expect(codec.Decode(errors.Payload{
					Type: "sy.calculation.expression_changed",
					Data: "{",
				})).To(MatchError(ContainSubstring("decode a changed expression")))
			},
		)
	})

	It("Should delete a calculation", func(ctx SpecContext) {
		u := createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
		c := createCalculation(ctx, createVirtual(ctx))
		Expect(del(AuthedCtx(ctx, u), apicalculation.DeleteRequest{
			Keys: []calculation.Key{c.Key},
		})).Error().To(Succeed())
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), byKey(c)))
		Expect(res.Calculations).To(BeEmpty())
	})
})
