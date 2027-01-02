// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
	"context"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// pump stands in for a record with a handle that is unique at the place of a view.
type pump struct {
	view
	Handle handle.Handle `json:"handle" msgpack:"handle"`
}

func (p pump) EncodeOrc(w *orc.Writer) error {
	if err := p.view.EncodeOrc(w); err != nil {
		return err
	}
	w.String(p.Handle)
	return nil
}

func (p *pump) DecodeOrc(r *orc.Reader) error {
	if err := p.view.DecodeOrc(r); err != nil {
		return err
	}
	text, err := r.String()
	p.Handle = text
	return err
}

func placeOfPump(p *pump) (group.Sibling, bool) {
	s, ok := placeOfView(&p.view)
	s.Name = p.Handle
	return s, ok
}

// fromStand is a source that differs from the name of p.
func fromStand(
	_ context.Context,
	_ gorp.Snapshot,
	p *pump,
) (group.HandleSource, error) {
	return group.HandleSource{Text: "Stand " + p.Name, IfTaken: "Bench B"}, nil
}

var _ = Describe("HandledTable", func() {
	var (
		db    *gorp.DB
		pumps group.HandledTable[string, *pump]
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		index := group.NewHandleIndex("pump", placeOfPump)
		pumps = group.HandledTable[string, *pump]{
			Type: resource.TypeSchematic,
			Table: MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *pump]{
				DB:      db,
				Name:    "schematic",
				Indexes: []gorp.Index[string, *pump]{index},
			})),
			Index:     index,
			SiblingOf: placeOfPump,
			NameOf:    func(p *pump) string { return p.Name },
			SetHandle: func(p *pump, h handle.Handle) { p.Handle = h },
		}
	})
	named := func(key, name string) pump {
		return pump{Key: key, Name: name}
	}
	// create takes a handle for p, creates it, and returns the handle.
	create := func(ctx context.Context, p pump) (handle.Handle, error) {
		if err := db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := pumps.Take(ctx, tx, &p, false); err != nil {
				return err
			}
			return group.SiblingError(
				pumps.Table.NewCreate().Entry(&p).Exec(ctx, tx),
			)
		}); err != nil {
			return "", err
		}
		return p.Handle, nil
	}

	Describe("Take", func() {
		It("Should make the handle from the name", func(ctx SpecContext) {
			Expect(create(ctx, named("1", "DAQ Read"))).
				To(Equal(handle.Handle("daq_read")))
		})

		It("Should number a handle that another entry holds", func(ctx SpecContext) {
			Expect(create(ctx, named("1", "DAQ Read"))).
				To(Equal(handle.Handle("daq_read")))
			Expect(create(ctx, named("2", "DAQ-Read"))).
				To(Equal(handle.Handle("daq_read_2")))
			Expect(create(ctx, named("3", "daq read"))).
				To(Equal(handle.Handle("daq_read_3")))
		})

		It("Should number the entries that one transaction creates", func(
			ctx SpecContext,
		) {
			first, second := named("1", "DAQ Read"), named("2", "DAQ Read")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				for _, p := range []*pump{&first, &second} {
					if err := pumps.Take(ctx, tx, p, false); err != nil {
						return err
					}
					if err := pumps.Table.NewCreate().
						Entry(p).
						Exec(ctx, tx); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
			Expect(second.Handle).To(Equal(handle.Handle("daq_read_2")))
		})

		It("Should use the type for a name with no letter or digit", func(
			ctx SpecContext,
		) {
			Expect(create(ctx, named("1", "-"))).To(Equal(handle.Handle("schematic")))
		})

		It("Should keep the handle that an entry has", func(ctx SpecContext) {
			p := named("1", "DAQ Read")
			p.Handle = "daq"
			Expect(create(ctx, p)).To(Equal(handle.Handle("daq")))
		})

		It("Should refuse a handle that cannot name a file", func(ctx SpecContext) {
			p := named("1", "DAQ Read")
			p.Handle = "com1"
			Expect(create(ctx, p)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("handle: \"com1\" is a reserved word")),
			))
		})

		It("Should leave the refusal of a taken handle to the create", func(
			ctx SpecContext,
		) {
			first, second := named("1", "A"), named("2", "B")
			first.Handle, second.Handle = "daq", "daq"
			Expect(create(ctx, first)).To(Equal(handle.Handle("daq")))
			Expect(create(ctx, second)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"handle: a schematic with the handle daq already exists",
				)),
			))
		})

		Describe("With numberIfTaken", func() {
			// takeBack takes a handle for a new entry that asks for h.
			takeBack := func(ctx context.Context, h handle.Handle) (handle.Handle, error) {
				p := named("9", "Restored")
				p.Handle = h
				err := pumps.Take(ctx, db, &p, true)
				return p.Handle, err
			}

			It("Should keep a handle that is free", func(ctx SpecContext) {
				Expect(takeBack(ctx, "daq")).To(Equal(handle.Handle("daq")))
			})

			It("Should number a handle that another entry holds", func(
				ctx SpecContext,
			) {
				for i, h := range []handle.Handle{"daq", "daq_2"} {
					p := named(strconv.Itoa(i), "Pump")
					p.Handle = h
					Expect(create(ctx, p)).To(Equal(h))
				}
				Expect(takeBack(ctx, "daq")).To(Equal(handle.Handle("daq_3")))
			})

			It("Should refuse a handle that cannot name a file", func(ctx SpecContext) {
				Expect(pumps.Take(
					ctx, db, &pump{Key: "9", Handle: "com1"}, true,
				)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(`handle: "com1" is a reserved word`)),
				))
			})
		})

		It("Should leave the handle empty for a fill that comes later", func(
			ctx SpecContext,
		) {
			pumps.FillLater = true
			Expect(create(ctx, named("1", "DAQ Read"))).To(BeEmpty())
		})

		It(
			"Should make the handle from the source of the entry",
			func(ctx SpecContext) {
				pumps.SourceOf = fromStand
				Expect(create(ctx, named("1", "DAQ Read"))).
					To(Equal(handle.Handle("stand_daq_read")))
				Expect(create(ctx, named("2", "DAQ Read"))).
					To(Equal(handle.Handle("stand_daq_read_bench_b")))
				Expect(create(ctx, named("3", "DAQ Read"))).
					To(Equal(handle.Handle("stand_daq_read_bench_b_2")))
			},
		)

		It("Should give an exempt entry no handle", func(ctx SpecContext) {
			p := named("1", "DAQ Read")
			p.Draft = true
			Expect(create(ctx, p)).To(BeEmpty())
		})
	})

	Describe("Follow", func() {
		// follow gives an entry with the handle h and the name name a new form with
		// change, and returns the handle of the new form and the one that Follow gave.
		follow := func(
			ctx context.Context,
			h handle.Handle,
			name string,
			change func(p *pump),
		) (got, followed handle.Handle, err error) {
			prev := named("1", name)
			prev.Handle = h
			next := prev
			change(&next)
			followed, err = pumps.Follow(ctx, db, &prev, &next)
			if err != nil {
				return "", followed, err
			}
			return next.Handle, followed, nil
		}
		rename := func(to string) func(*pump) { return func(p *pump) { p.Name = to } }

		DescribeTable(
			"Should give an entry the handle of its new name",
			func(ctx SpecContext, h handle.Handle, from, to string, want handle.Handle) {
				got, followed := MustSucceed2(follow(ctx, h, from, rename(to)))
				Expect(got).To(Equal(want))
				Expect(followed).To(Equal(want))
			},
			Entry(
				"when the old name gave the handle",
				handle.Handle("thrust_lbf"), "Thrust (lbf)", "Main thrust",
				handle.Handle("main_thrust"),
			),
			Entry(
				"when the handle has another case than the name gives",
				handle.Handle("Ox_Tank"), "Ox tank", "Fuel tank",
				handle.Handle("fuel_tank"),
			),
			Entry(
				"when the entry had no name",
				handle.Handle("Ox_Tank"), "", "Fuel tank", handle.Handle("fuel_tank"),
			),
			Entry(
				"when the entry had no name, and no name gives its handle",
				handle.Handle("Tank__PT_"), "", "Fuel", handle.Handle("fuel"),
			),
			Entry(
				"when the create numbered the handle",
				handle.Handle("daq_read_2"), "DAQ Read", "Slow read",
				handle.Handle("slow_read"),
			),
			Entry(
				"when the type gave the handle",
				handle.Handle("schematic"), "-", "Stand 3", handle.Handle("stand_3"),
			),
		)

		DescribeTable(
			"Should leave the handle as it is",
			func(ctx SpecContext, h handle.Handle, from, to string) {
				got, followed := MustSucceed2(follow(ctx, h, from, rename(to)))
				Expect(got).To(Equal(h))
				Expect(followed).To(BeEmpty())
			},
			Entry("when the name stays", handle.Handle("daq"), "DAQ", "DAQ"),
			Entry(
				"when a person set it",
				handle.Handle("daq"),
				"DAQ Read",
				"Slow read",
			),
			Entry(
				"when it starts like one that the name gives",
				handle.Handle("ni_9205_bench"),
				"NI 9205",
				"Pressures",
			),
			Entry(
				"when the new name gives it in another case",
				handle.Handle("Ox_Tank"), "Ox tank", "OX TANK",
			),
			Entry("when the new name is empty", handle.Handle("daq"), "DAQ", ""),
			Entry("when the new name gives none", handle.Handle("daq"), "DAQ", "-"),
			Entry(
				"when it ends in a number that no create gives",
				handle.Handle("daq_1"), "DAQ", "Slow read",
			),
			Entry(
				"when it ends in a word", handle.Handle("daq_old"), "DAQ", "Slow read",
			),
		)

		DescribeTable(
			"Should compare the handle with the source of the entry",
			func(ctx SpecContext, h, want handle.Handle) {
				pumps.SourceOf = fromStand
				got, _ := MustSucceed2(follow(ctx, h, "DAQ", rename("Slow read")))
				Expect(got).To(Equal(want))
			},
			Entry("when the source gave it",
				handle.Handle("stand_daq"), handle.Handle("stand_slow_read")),
			Entry("when it has a number",
				handle.Handle("stand_daq_2"), handle.Handle("stand_slow_read")),
			Entry("when it has the text for a clash",
				handle.Handle("stand_daq_bench_b"), handle.Handle("stand_slow_read")),
			Entry("when it has the text for a clash and a number",
				handle.Handle("stand_daq_bench_b_2"),
				handle.Handle("stand_slow_read")),
			Entry("when only the name gives it",
				handle.Handle("daq"), handle.Handle("daq")),
		)

		It("Should use the text for a clash when another entry has the handle", func(
			ctx SpecContext,
		) {
			pumps.SourceOf = fromStand
			Expect(create(ctx, named("2", "Slow read"))).
				To(Equal(handle.Handle("stand_slow_read")))
			got, _ := MustSucceed2(follow(ctx, "stand_daq", "DAQ", rename("Slow read")))
			Expect(got).To(Equal(handle.Handle("stand_slow_read_bench_b")))
		})

		It("Should use the text for a clash when the source says so", func(
			ctx SpecContext,
		) {
			pumps.SourceOf = func(
				ctx context.Context,
				snap gorp.Snapshot,
				p *pump,
			) (group.HandleSource, error) {
				source, err := fromStand(ctx, snap, p)
				source.AlwaysSuffixed = true
				return source, err
			}
			got, _ := MustSucceed2(follow(ctx, "stand_daq", "DAQ", rename("Slow read")))
			Expect(got).To(Equal(handle.Handle("stand_slow_read_bench_b")))
		})

		It("Should return the error of the source", func(ctx SpecContext) {
			broken := errors.New("no stand")
			pumps.SourceOf = func(
				context.Context,
				gorp.Snapshot,
				*pump,
			) (group.HandleSource, error) {
				return group.HandleSource{}, broken
			}
			Expect(follow(ctx, "daq", "DAQ", rename("Slow read"))).Error().
				To(MatchError(broken))
		})

		It("Should keep a handle that the change sets", func(ctx SpecContext) {
			got, followed := MustSucceed2(follow(ctx, "daq", "DAQ", func(p *pump) {
				p.Name, p.Handle = "Slow read", "reader"
			}))
			Expect(got).To(Equal(handle.Handle("reader")))
			Expect(followed).To(BeEmpty())
		})

		It("Should leave an exempt entry as it is", func(ctx SpecContext) {
			got, followed := MustSucceed2(follow(ctx, "daq", "DAQ", func(p *pump) {
				p.Name, p.Draft = "Slow read", true
			}))
			Expect(got).To(Equal(handle.Handle("daq")))
			Expect(followed).To(BeEmpty())
		})

		It("Should number the new handle when another entry has it, in any case", func(
			ctx SpecContext,
		) {
			holder := named("2", "Something else")
			holder.Handle = "Slow_Read"
			Expect(create(ctx, holder)).To(Equal(handle.Handle("Slow_Read")))
			got, followed := MustSucceed2(
				follow(ctx, "daq", "DAQ", rename("Slow read")),
			)
			Expect(got).To(Equal(handle.Handle("slow_read_2")))
			Expect(followed).To(Equal(got))
		})

		DescribeTable(
			"Should refuse a change",
			func(ctx SpecContext, to handle.Handle, message string) {
				_, followed, err := follow(ctx, "pump", "Pump", func(p *pump) {
					p.Handle = to
				})
				Expect(followed).To(BeEmpty())
				Expect(err).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("handle: "+message)),
				))
			},
			Entry(
				"to an empty handle",
				handle.Handle(""), "a handle can change, but it cannot be empty",
			),
			Entry(
				"to a reserved word",
				handle.Handle("com1"), `"com1" is a reserved word`,
			),
		)
	})

	Describe("HandleSource", func() {
		DescribeTable("Clashed", func(text, ifTaken string, expected handle.Handle) {
			s := group.HandleSource{Text: text, IfTaken: ifTaken}
			Expect(s.Clashed(resource.TypeSchematic)).To(Equal(expected))
		},
			Entry(
				"Should put the second text after the first",
				"cDAQ1", "Stand B PC", handle.Handle("cdaq1_stand_b_pc"),
			),
			Entry(
				"Should use the type for text with no letter or digit",
				"-", "Stand B", handle.Handle("schematic_stand_b"),
			),
		)
	})

	Describe("Fill", func() {
		// fill stores the pumps as an older release did, with no check, fills their
		// handles, and returns the handle of each key.
		fill := func(
			ctx context.Context,
			isBuiltin func(*pump) bool,
			stored ...pump,
		) map[string]handle.Handle {
			GinkgoHelper()
			w := gorp.WrapWriter[string, *pump](db)
			for i := range stored {
				Expect(w.Set(ctx, &stored[i])).To(Succeed())
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return pumps.Fill(ctx, tx, isBuiltin)
			})).To(Succeed())
			var all []*pump
			Expect(pumps.Table.NewRetrieve().Entries(&all).Exec(ctx, db)).To(Succeed())
			handles := make(map[string]handle.Handle, len(all))
			for _, p := range all {
				handles[p.Key] = p.Handle
			}
			return handles
		}

		It("Should number equal handles in key order", func(ctx SpecContext) {
			Expect(fill(
				ctx,
				nil,
				named("2", "daq read"),
				named("1", "DAQ Read"),
				named("3", "PLC"),
			)).To(Equal(map[string]handle.Handle{
				"1": "daq_read", "2": "daq_read_2", "3": "plc",
			}))
		})

		It("Should number equal handles in the order of the table", func(
			ctx SpecContext,
		) {
			pumps.OrderOf = func(p *pump) string {
				return map[string]string{"1": "b", "2": "a", "3": "a"}[p.Key]
			}
			Expect(fill(
				ctx,
				nil,
				named("1", "Pump"), named("2", "Pump"), named("3", "Pump"),
			)).To(Equal(map[string]handle.Handle{
				"2": "pump", "3": "pump_2", "1": "pump_3",
			}))
		})

		It("Should make a handle from the source of the entry", func(ctx SpecContext) {
			pumps.SourceOf = fromStand
			Expect(fill(ctx, nil, named("1", "Pump"), named("2", "Pump"))).
				To(Equal(map[string]handle.Handle{
					"1": "stand_pump", "2": "stand_pump_bench_b",
				}))
		})

		It("Should let a built-in choose first, and then a global entry", func(
			ctx SpecContext,
		) {
			owned := named("1", "Pump")
			owned.Project = uuid.New()
			Expect(fill(
				ctx,
				func(p *pump) bool { return p.Key == "3" },
				owned, named("2", "Pump"), named("3", "Pump"),
			)).To(Equal(map[string]handle.Handle{
				"3": "pump", "2": "pump_2", "1": "pump_3",
			}))
		})

		It("Should give one handle to entries of two projects", func(ctx SpecContext) {
			first, second := named("1", "Pump"), named("2", "Pump")
			first.Project, second.Project = uuid.New(), uuid.New()
			Expect(fill(ctx, nil, first, second)).To(Equal(map[string]handle.Handle{
				"1": "pump", "2": "pump",
			}))
		})

		It("Should keep each handle that an entry has", func(ctx SpecContext) {
			kept := named("2", "Other")
			kept.Handle = "pump"
			Expect(fill(ctx, nil, named("1", "Pump"), kept)).
				To(Equal(map[string]handle.Handle{"1": "pump_2", "2": "pump"}))
		})

		It("Should change nothing the second time", func(ctx SpecContext) {
			first := fill(ctx, nil, named("1", "Pump"), named("2", "Pump"))
			Expect(fill(ctx, nil)).To(Equal(first))
		})

		It("Should leave an exempt entry with no handle", func(ctx SpecContext) {
			draft := named("1", "Pump")
			draft.Draft = true
			Expect(fill(ctx, nil, draft, named("2", "Pump"))).
				To(Equal(map[string]handle.Handle{"1": "", "2": "pump"}))
		})
	})

	Describe("NewHandleIndex", func() {
		It("Should take any number of entries with no handle", func(ctx SpecContext) {
			first, second := named("1", "A"), named("2", "B")
			Expect(pumps.Table.NewCreate().Entry(&first).Exec(ctx, db)).To(Succeed())
			Expect(pumps.Table.NewCreate().Entry(&second).Exec(ctx, db)).To(Succeed())
		})
	})
})
