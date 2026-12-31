// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer", func() {
	var (
		db  *gorp.DB
		svc *text.Service
		tx  gorp.Tx
		w   text.Writer
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
		w = svc.NewWriter(tx)
	})
	retrieve := func(ctx SpecContext, snap gorp.Snapshot, key text.Key) text.Style {
		GinkgoHelper()
		var s text.Style
		Expect(svc.NewRetrieve().
			Where(text.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, snap)).To(Succeed())
		return s
	}
	banner := func() text.Style {
		return text.Style{Name: "Banner", Size: 33, Weight: 600}
	}
	set := func(field string, value any) text.Action {
		return text.NewSetAction(text.SetPayload{Path: []string{field}, Value: value})
	}

	Describe("CreateMany", func() {
		It("Should create each text style with a new key", func(ctx SpecContext) {
			styles := []text.Style{banner(), {Name: "Caption", Size: 9, Weight: 300}}
			Expect(w.CreateMany(ctx, styles)).To(Succeed())
			for _, s := range styles {
				Expect(s.Key).ToNot(Equal(uuid.Nil()))
				Expect(retrieve(ctx, tx, s.Key)).To(Equal(s))
			}
		})

		DescribeTable("Should store the smallest and largest values",
			func(ctx SpecContext, size, weight int) {
				s := text.Style{
					Name:   "Banner",
					Size:   uint8(size),
					Weight: uint16(weight),
				}
				Expect(createOne(ctx, w, &s)).To(Succeed())
				Expect(retrieve(ctx, tx, s.Key)).To(Equal(s))
			},
			Entry("smallest", 8, 1),
			Entry("largest", 120, 1000),
		)

		DescribeTable("Should refuse a text style that is not valid",
			func(ctx SpecContext, change func(*text.Style), msg string) {
				s := banner()
				change(&s)
				Expect(createOne(ctx, w, &s)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry("no name", func(s *text.Style) { s.Name = "" }, "name: required"),
			Entry("a small size", func(s *text.Style) { s.Size = 7 }, "size: "),
			Entry("a large size", func(s *text.Style) { s.Size = 121 }, "size: "),
			Entry("no weight", func(s *text.Style) { s.Weight = 0 }, "weight: "),
			Entry(
				"a large weight",
				func(s *text.Style) { s.Weight = 1001 },
				"weight: ",
			),
		)

		It("Should refuse a text style whose key exists", func(ctx SpecContext) {
			s := banner()
			Expect(createOne(ctx, w, &s)).To(Succeed())
			again := text.Style{Key: s.Key, Name: "Caption", Size: 9, Weight: 300}
			Expect(createOne(ctx, w, &again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("%s already exists", s.Key)),
			))
		})
	})

	Describe("Apply", func() {
		var s text.Style
		BeforeEach(func(ctx SpecContext) {
			s = banner()
			Expect(createOne(ctx, w, &s)).To(Succeed())
		})

		It("Should store the result of the actions", func(ctx SpecContext) {
			Expect(w.Apply(ctx, s.Key, set("size", 40), set("weight", 500))).
				To(Succeed())
			s.Size, s.Weight = 40, 500
			Expect(retrieve(ctx, tx, s.Key)).To(Equal(s))
		})

		It("Should refuse a result that is not valid", func(ctx SpecContext) {
			Expect(w.Apply(ctx, s.Key, set("size", 121))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("size: ")),
			))
			Expect(retrieve(ctx, tx, s.Key)).To(Equal(s))
		})

		It("Should return an error for a key with no text style", func(
			ctx SpecContext,
		) {
			Expect(w.Apply(ctx, uuid.New(), set("size", 40))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Delete", func() {
		It("Should delete the text styles", func(ctx SpecContext) {
			s := banner()
			Expect(createOne(ctx, w, &s)).To(Succeed())
			Expect(w.Delete(ctx, s.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(text.MatchKeys(s.Key)).
				Exists(ctx, tx)).To(BeFalse())
		})

		It("Should not return an error for a key with no text style", func(
			ctx SpecContext,
		) {
			Expect(w.Delete(ctx, uuid.New())).To(Succeed())
		})
	})
})

var _ = Describe("Writer with named colors", func() {
	var (
		db      *gorp.DB
		svc     *text.Service
		colors  *color.Service
		coolant color.Named
		s       text.Style
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
		colors = MustOpen(color.OpenService(ctx, color.ServiceConfig{
			DB:    db,
			Group: channeltestutil.OpenGroups(ctx, db),
		}))
		coolant = color.Named{
			Name:  "Coolant",
			Light: MustSucceed(xcolor.Parse("#099BE9")),
		}
		s = text.Style{Name: "Banner", Size: 33, Weight: 600}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := colors.NewWriter(tx).Create(ctx, &coolant); err != nil {
				return err
			}
			s.Color = &color.Ref{Variant: color.NamedRef{Key: coolant.Key}}
			return createOne(ctx, svc.NewWriter(tx), &s)
		})).To(Succeed())
	})

	It("Should refuse a named color that does not exist", func(ctx SpecContext) {
		bad := text.Style{
			Name:   "Caption",
			Size:   9,
			Weight: 300,
			Color:  &color.Ref{Variant: color.NamedRef{Key: uuid.New()}},
		}
		Expect(createOne(ctx, svc.NewWriter(db), &bad)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("does not exist")),
		))
	})

	It("Should keep the look and broadcast it when the named color goes", func(
		ctx SpecContext,
	) {
		rec := &Recorder[text.Key, text.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return colors.NewWriter(tx).Delete(ctx, coolant.Key)
		})).To(Succeed())
		s.Color = &color.Ref{Variant: coolant.Inline()}
		var stored text.Style
		Expect(svc.NewRetrieve().
			Where(text.MatchKeys(s.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored).To(Equal(s))
		frames := rec.Snapshot()
		Expect(frames).To(ConsistOf(actions.Scoped[text.Key, text.Action]{
			Key: s.Key,
			Seq: frames[0].Seq,
			ID:  frames[0].ID,
			Actions: []text.Action{
				text.NewCreateAction(text.CreatePayload{Style: s}),
			},
		}))
	})
})
