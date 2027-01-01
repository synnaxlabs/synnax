// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	xcolor "github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Interner", func() {
	var (
		svc *enumeration.Service
		tx  gorp.Tx
		in  *enumeration.Interner
	)
	BeforeEach(func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
		in = svc.NewWriter(tx).NewInterner()
	})
	red := &color.Ref{Variant: color.FixedRef{Value: xcolor.Color{R: 255, A: 255}}}
	retrieve := func(ctx SpecContext, key enumeration.Key) enumeration.Enumeration {
		GinkgoHelper()
		var e enumeration.Enumeration
		Expect(svc.NewRetrieve().
			Where(enumeration.MatchKeys(key)).
			Entry(&e).
			Exec(ctx, tx)).To(Succeed())
		return e
	}
	// added returns how many enumerations the spec added beside the built-ins.
	added := func(ctx SpecContext) int {
		GinkgoHelper()
		var all []enumeration.Enumeration
		Expect(svc.NewRetrieve().Entries(&all).Exec(ctx, tx)).To(Succeed())
		return len(all) - len(enumeration.Builtins())
	}

	It("Should create an enumeration with the name and entries", func(ctx SpecContext) {
		entries := []enumeration.Entry{
			{Key: "off", Value: 0, Name: "Off"},
			{Key: "on", Value: 1, Name: "On", Color: red},
		}
		interned := MustSucceed(in.Intern(ctx, "Vent", entries))
		Expect(retrieve(ctx, interned.Key)).To(Equal(interned))
		Expect(interned.Name).To(Equal("Vent"))
		Expect(interned.Entries).To(Equal(entries))
	})

	DescribeTable("Should clean a name that breaks the rule of names",
		func(ctx SpecContext, name, expected string) {
			interned := MustSucceed(in.Intern(ctx, name, []enumeration.Entry{
				{Key: "off", Value: 0, Name: "Off"},
			}))
			Expect(interned.Name).To(Equal(expected))
		},
		Entry("whitespace at the ends", " Vent: mode\t", "Vent: mode"),
		Entry("only whitespace", "  ", "Enumeration"),
	)

	It("Should share one enumeration between lists in another order with other keys",
		func(ctx SpecContext) {
			first := MustSucceed(in.Intern(ctx, "Vent", []enumeration.Entry{
				{Key: "off", Value: 0, Name: "Off"},
				{Key: "on", Value: 1, Name: "On", Color: red},
			}))
			second := MustSucceed(in.Intern(ctx, "Pump", []enumeration.Entry{
				{Key: "b", Value: 1, Name: "On", Color: red},
				{Key: "a", Value: 0, Name: "Off"},
			}))
			Expect(second).To(Equal(first))
			Expect(second.Entries).To(Equal([]enumeration.Entry{
				{Key: "off", Value: 0, Name: "Off"},
				{Key: "on", Value: 1, Name: "On", Color: red},
			}))
			Expect(added(ctx)).To(Equal(1))
		},
	)

	DescribeTable(
		"Should keep lists apart when they differ",
		func(ctx SpecContext, other enumeration.Entry) {
			first := MustSucceed(in.Intern(ctx, "Vent", []enumeration.Entry{
				{Key: "off", Value: 0, Name: "Off"},
			}))
			second := MustSucceed(in.Intern(ctx, "Vent", []enumeration.Entry{other}))
			Expect(second.Key).ToNot(Equal(first.Key))
			Expect(second.Name).To(Equal("Vent (1)"))
			Expect(added(ctx)).To(Equal(2))
		},
		Entry("in value", enumeration.Entry{Key: "off", Value: 1, Name: "Off"}),
		Entry("in name", enumeration.Entry{Key: "off", Value: 0, Name: "Closed"}),
		Entry(
			"in color",
			enumeration.Entry{Key: "off", Value: 0, Name: "Off", Color: red},
		),
	)

	It("Should keep the first entry of a repeated value", func(ctx SpecContext) {
		interned := MustSucceed(in.Intern(ctx, "Vent", []enumeration.Entry{
			{Key: "off", Value: 0, Name: "Off"},
			{Key: "closed", Value: 0, Name: "Closed"},
		}))
		Expect(retrieve(ctx, interned.Key).Entries).
			To(Equal([]enumeration.Entry{{Key: "off", Value: 0, Name: "Off"}}))
	})

	It(
		"Should keep no pending enumerations when it creates them",
		func(ctx SpecContext) {
			MustSucceed(in.Intern(ctx, "Vent", []enumeration.Entry{
				{Key: "off", Value: 0, Name: "Off"},
			}))
			Expect(in.Pending()).To(BeEmpty())
		},
	)

	Describe("Pending", func() {
		BeforeEach(func() { in = enumeration.NewPendingInterner() })

		It("Should keep each enumeration that it makes and store none",
			func(ctx SpecContext) {
				valve := MustSucceed(in.Intern(ctx, "Vent", []enumeration.Entry{
					{Key: "off", Value: 0, Name: "Off"},
				}))
				pump := MustSucceed(in.Intern(ctx, "Pump", []enumeration.Entry{
					{Key: "on", Value: 1, Name: "On"},
				}))
				Expect(valve.Key).ToNot(Equal(pump.Key))
				Expect(in.Pending()).To(Equal([]enumeration.Enumeration{valve, pump}))
				Expect(valve).To(Equal(enumeration.Enumeration{
					Key:     valve.Key,
					Name:    "Vent",
					Entries: []enumeration.Entry{{Key: "off", Value: 0, Name: "Off"}},
				}))
				Expect(added(ctx)).To(Equal(0))
			},
		)

		It("Should keep one enumeration for equal lists", func(ctx SpecContext) {
			first := MustSucceed(in.Intern(ctx, "Vent", []enumeration.Entry{
				{Key: "off", Value: 0, Name: "Off"},
			}))
			second := MustSucceed(in.Intern(ctx, "Pump", []enumeration.Entry{
				{Key: "a", Value: 0, Name: "Off"},
			}))
			Expect(second).To(Equal(first))
			Expect(in.Pending()).To(HaveLen(1))
		})

		It("Should make enumerations that the writer then creates",
			func(ctx SpecContext) {
				MustSucceed(in.Intern(ctx, "Vent", []enumeration.Entry{
					{Key: "off", Value: 0, Name: "Off"},
				}))
				pending := in.Pending()
				Expect(svc.NewWriter(tx).CreateMany(ctx, pending)).To(Succeed())
				Expect(retrieve(ctx, pending[0].Key)).To(Equal(pending[0]))
			},
		)

		It("Should refuse an enumeration that is not valid", func(ctx SpecContext) {
			Expect(in.Intern(ctx, "Vent", []enumeration.Entry{
				{Key: "off", Value: 0, Name: "Off"},
				{Key: "off", Value: 1, Name: "On"},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`another entry has the key "off"`)),
			))
			Expect(in.Pending()).To(BeEmpty())
		})
	})
})

var _ = DescribeTable("CleanName", func(name, expected string) {
	Expect(enumeration.CleanName(name)).To(Equal(expected))
},
	Entry("Should keep a clean name", "Vent  mode", "Vent  mode"),
	Entry("Should remove a space at the start", " Vent", "Vent"),
	Entry("Should remove a tab at the end", "Vent\t", "Vent"),
	Entry("Should remove a non-breaking space", "\u00A0Vent", "Vent"),
	Entry("Should replace an empty name", "", "Enumeration"),
	Entry("Should replace a name of only spaces", "  ", "Enumeration"),
)
