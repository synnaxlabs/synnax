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
	"encoding/json/v2"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units on screens", func() {
	var (
		node testutil.Node
		l    *service.Layer
		key  channel.Key
		name string
		sch  schematic.Schematic
		tbl  table.Table
	)
	// setUnits stores the screens again, each with the unit that a person typed.
	setUnits := func(ctx context.Context, unit string) {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if _, err := l.Schematic.NewWriter(tx).Apply(ctx, sch.Key,
				schematic.NewSetAction(schematic.SetPayload{
					Path: []string{"nodes", "n", "config", "units"}, Value: unit,
				}),
			); err != nil {
				return err
			}
			_, err := l.Table.NewWriter(tx).Apply(ctx, tbl.Key,
				table.NewSetAction(table.SetPayload{
					Path:  []string{"rows", "r", "cells", "c", "config", "units"},
					Value: unit,
				}),
			)
			return err
		})).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		l = MustSucceed(layer.Open(ctx, node))
		DeferCleanup(func(ctx SpecContext) { Expect(l.Close(ctx)).To(Succeed()) })
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float64T}
		Create(ctx, node.DB, l.Channel, &ch)
		key, name = ch.Key(), ch.Name
		proj := project.Project{Name: "Stand"}
		readout := fmt.Sprintf(`{"variant":"readout","channel":%d,"units":"bar"}`, key)
		sch, tbl = schematic.Schematic{}, table.Table{}
		Expect(json.Unmarshal([]byte(fmt.Sprintf(
			`{"name":"stand","nodes":[{"key":"n","config":%s}]}`, readout,
		)), &sch)).To(Succeed())
		Expect(json.Unmarshal([]byte(fmt.Sprintf(
			`{"name":"stand","columns":[{"key":"k","size":80}],
			"rows":[{"key":"r","size":30,"cells":[{"key":"c","config":%s}]}]}`, readout,
		)), &tbl)).To(Succeed())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			sch.Project, tbl.Project = &proj.Key, &proj.Key
			if err := l.Schematic.NewWriter(tx).Create(ctx, &sch); err != nil {
				return err
			}
			return l.Table.NewWriter(tx).Create(ctx, &tbl)
		})).To(Succeed())
	})
	// shown returns the unit of the symbol, then the unit of the cell.
	shown := func(ctx context.Context) []string {
		GinkgoHelper()
		var (
			s schematic.Schematic
			t table.Table
		)
		Expect(l.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(sch.Key)).
			Entry(&s).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(l.Table.NewRetrieve().
			Where(table.MatchKeys(tbl.Key)).
			Entry(&t).
			Exec(ctx, node.DB)).To(Succeed())
		symbol, ok := s.Nodes[0].Config.Variant.(schematic.ReadoutNodeConfig)
		Expect(ok).To(BeTrue())
		cell, ok := t.Rows[0].Cells[0].Config.Variant.(table.ReadoutCellConfig)
		Expect(ok).To(BeTrue())
		return []string{symbol.Units, cell.Units}
	}
	units := func(ctx context.Context) map[channel.Key]string {
		GinkgoHelper()
		return MustSucceed(l.Channel.UnitTexts(ctx, node.DB, key))
	}
	apply := func(ctx context.Context, acts ...channel.Action) error {
		return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := l.Channel.NewWriter(tx).Apply(ctx, key, acts...)
			return err
		})
	}
	label := func(text string) channel.Action {
		return channel.NewLabelUnitAction(
			channel.LabelUnitPayload{Key: channel.UnlabeledUnit, Unit: text},
		)
	}
	set := func(text string) channel.Action {
		return channel.NewSetUnitAction(channel.SetUnitPayload{Unit: text})
	}

	DescribeTable("Should keep each number when its channel gets its first unit",
		func(ctx SpecContext, act channel.Action) {
			Expect(apply(ctx, act)).To(Succeed())
			Expect(shown(ctx)).To(HaveExactElements("psi", "psi"))
		},
		Entry("from a set", set("psi")),
		Entry("from a label", label("psi")),
	)

	It("Should keep each number when a writer names the first unit", func(
		ctx SpecContext,
	) {
		w := MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: testSubject,
			Keys:           channel.Keys{key},
			Units:          map[channel.Key]string{key: "psi"},
			Start:          telem.SecondTS,
		}))
		Expect(w.Close()).To(Succeed())
		Expect(units(ctx)).To(Equal(map[channel.Key]string{key: "psi"}))
		Expect(shown(ctx)).To(HaveExactElements("psi", "psi"))
	})

	It("Should change the screens as derived writes of the change", func(
		ctx SpecContext,
	) {
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if _, err := l.Channel.NewWriter(tx).
				Apply(ctx, key, set("psi")); err != nil {
				return err
			}
			change := func(table string, derived bool) OmegaMatcher {
				return SatisfyAll(
					HaveField("Record.Table", table),
					HaveField("Derived", derived),
				)
			}
			Expect(gorp.ChangesOf(tx)).To(HaveExactElements(
				change("channel", false),
				change("schematic", true),
				change("table", true),
			))
			return nil
		})).To(Succeed())
	})

	It("Should change neither the channel nor the screens when the change fails", func(
		ctx SpecContext,
	) {
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if _, err := l.Channel.NewWriter(tx).
				Apply(ctx, key, set("psi")); err != nil {
				return err
			}
			return errors.New("the commit failed")
		})).To(MatchError("the commit failed"))
		Expect(units(ctx)).To(BeEmpty())
		Expect(shown(ctx)).To(HaveExactElements("bar", "bar"))
	})

	It("Should keep the unit of each screen once the channel had one", func(
		ctx SpecContext,
	) {
		Expect(apply(ctx, label("psi"))).To(Succeed())
		By("Correcting the label")
		Expect(apply(ctx, label("bar"))).To(Succeed())
		Expect(shown(ctx)).To(HaveExactElements("psi", "psi"))
		By("Taking the unit away and giving another one")
		Expect(apply(ctx, label(""))).To(Succeed())
		Expect(apply(ctx, set("kPa"))).To(Succeed())
		Expect(units(ctx)).To(Equal(map[channel.Key]string{key: "kPa"}))
		Expect(shown(ctx)).To(HaveExactElements("psi", "psi"))
	})

	DescribeTable("Should keep each number when a channel with a unit takes the path "+
		"of a deleted one",
		func(ctx SpecContext, before, expected string) {
			if before != "" {
				Expect(apply(ctx, label(before))).To(Succeed())
				setUnits(ctx, "bar")
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Delete(ctx, key, false)
			})).To(Succeed())
			Expect(l.Channel.TombstonesOf(ctx, node.DB, key)).To(HaveLen(1))
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Float64T,
				Units:    map[channel.UnitKey]string{channel.UnlabeledUnit: "psi"},
			}
			Create(ctx, node.DB, l.Channel, &ch)
			Expect(shown(ctx)).To(HaveExactElements(expected, expected))
		},
		Entry("that never had a unit", "", "psi"),
		Entry("whose number a typed unit converted", "kPa", "bar"),
	)

	It("Should keep each number once at the first start with units on screens", func(
		ctx SpecContext,
	) {
		reopen := func() {
			GinkgoHelper()
			Expect(l.Close(ctx)).To(Succeed())
			l = MustSucceed(layer.Open(ctx, node))
		}
		Expect(apply(ctx, set("psi"))).To(Succeed())
		// The unit came while a unit on a screen was only text.
		setUnits(ctx, "bar")
		forgetApplied(ctx, node.DB, "Composition", "v63_adopt_channel_units")
		reopen()
		Expect(shown(ctx)).To(HaveExactElements("psi", "psi"))
		By("Picking another unit, which converts from now on")
		setUnits(ctx, "bar")
		reopen()
		Expect(shown(ctx)).To(HaveExactElements("bar", "bar"))
	})
})
