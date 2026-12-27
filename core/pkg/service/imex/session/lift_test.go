// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func (c core) createChannel(
	ctx SpecContext, name string, owner *project.Key,
) channel.Key {
	GinkgoHelper()
	ch := channel.Channel{
		Name: name, DataType: telem.Uint8T, Virtual: true, Project: owner,
	}
	c.write(ctx, func(tx gorp.Tx) error {
		return c.Channel.NewWriter(tx).Create(ctx, &ch)
	})
	return ch.Key()
}

// applyTree applies the tree in the folder dir, with the channels and the values of the
// secrets that a person makes first. It returns the units of the tree.
func (c core) applyTree(ctx SpecContext, dir string) []session.Unit {
	GinkgoHelper()
	c.createSecret(ctx, "PLC password", "hunter2")
	stand := c.createProject(ctx, "Stand 3")
	c.createChannel(ctx, "pressure", &stand.Key)
	c.createChannel(ctx, "valve", &stand.Key)
	c.createChannel(ctx, "site_power", nil)
	global := session.Unit{Files: map[string]string{}, Commit: firstCommit}
	inStand := session.Unit{
		Path: standFolder, Project: &stand.Key,
		Files: map[string]string{}, Commit: firstCommit,
	}
	for at, content := range LoadBundle(dir) {
		if strings.HasPrefix(at, standFolder+"/") {
			inStand.Files[at] = string(content)
		} else {
			global.Files[at] = string(content)
		}
	}
	var racks []impact.UnitPick
	for _, at := range []string{
		"certificates/plant.json", "secrets/client key.json", "tasks/read flow.json",
		"tasks/daq read.json", "arc/interlock.json",
	} {
		racks = append(racks, impact.UnitPick{Path: at, Rack: new(embeddedRack)})
	}
	units := []session.Unit{global, inStand}
	applier := c.applier()
	for _, unit := range units {
		c.write(ctx, func(tx gorp.Tx) error {
			_, err := applier.Apply(ctx, tx, unit, session.UnitOptions{Picks: racks})
			return err
		})
	}
	return units
}

var _ = Describe("Files of an older version", func() {
	var (
		c       core
		applier *session.Applier
	)
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		applier = c.applier()
	})
	plan := func(
		ctx SpecContext, unit session.Unit, opts session.UnitOptions,
	) (session.UnitResult, error) {
		tx := c.db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		return applier.Plan(ctx, tx, unit, opts)
	}
	apply := func(
		ctx SpecContext, unit session.Unit, picks ...impact.UnitPick,
	) session.UnitResult {
		GinkgoHelper()
		var res session.UnitResult
		c.write(ctx, func(tx gorp.Tx) (err error) {
			res, err = applier.Apply(ctx, tx, unit, session.UnitOptions{Picks: picks})
			return err
		})
		return res
	}
	// unitOf returns the unit of p with files, by their path in the folder of p.
	unitOf := func(
		ctx SpecContext, p project.Project, files map[string]string,
	) session.Unit {
		GinkgoHelper()
		all := map[string]string{
			standFolder + "/project.json": `{"version":4,"type":"project",` +
				`"name":"Stand 3"}`,
		}
		for at, text := range files {
			all[standFolder+"/"+at] = text
		}
		return session.Unit{
			Path: standFolder, Project: &p.Key, Files: all, Commit: firstCommit,
		}
	}

	// Each folder is a tree that an export wrote. A change of a format must leave it as
	// it is, and a release with a new format adds a folder.
	DescribeTable("Should apply a tree that a release wrote", func(
		ctx SpecContext, dir string,
	) {
		for _, unit := range c.applyTree(ctx, dir) {
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
		}
	},
		Entry("the first format", "testdata/format_1"),
	)

	It("Should give a record the newest form of its file", func(ctx SpecContext) {
		p := c.createProject(ctx, "Stand 3")
		ch := c.createChannel(ctx, "pressure", &p.Key)
		unit := unitOf(ctx, p, map[string]string{
			"logs/events.json": `{"version":5,"type":"log","name":"Events",` +
				`"channels":[{"channel":"pressure","color":"#ff0000","alias":"Tank"}]}`,
		})
		apply(ctx, unit)
		var l log.Log
		Expect(c.Log.NewRetrieve().Entry(&l).Exec(ctx, c.db)).To(Succeed())
		Expect(l.Channels).To(HaveExactElements(SatisfyAll(
			HaveField("Channel", ch),
			HaveField("Alias", "Tank"),
			HaveField("Color", HaveValue(Equal(color.Ref{Variant: color.FixedRef{
				Value: MustSucceed(xcolor.Parse("#ff0000")),
			}}))),
		)))
		Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).To(BeEmpty())
	})

	It("Should not take a key that the lift makes for a change", func(
		ctx SpecContext,
	) {
		p := c.createProject(ctx, "Stand 3")
		box := `{"key":"box","position":{"x":0,"y":0},"z_index":0,` +
			`"config":{"variant":"box","orientation":"left",` +
			`"dimensions":{"width":125,"height":200}}}`
		unit := unitOf(ctx, p, map[string]string{
			// Two nodes of this version could have one key. The lift gives the second
			// one another key.
			"schematics/overview.json": `{"version":13,"type":"schematic",` +
				`"name":"Overview","nodes":[` + box + `,` + box + `],"edges":[]}`,
		})
		apply(ctx, unit)
		var s schematic.Schematic
		Expect(c.Schematic.NewRetrieve().Entry(&s).Exec(ctx, c.db)).To(Succeed())
		Expect(s.Nodes).To(HaveExactElements(
			HaveField("Key", "box"),
			HaveField("Key", Not(BeElementOf("", "box"))),
		))
		Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).To(BeEmpty())
	})

	It("Should not take a default that the file leaves out for a change", func(
		ctx SpecContext,
	) {
		p := c.createProject(ctx, "Stand 3")
		plot := `{"version":11,"type":"lineplot","name":"Pressure"}`
		unit := unitOf(ctx, p, map[string]string{"lineplots/pressure.json": plot})
		apply(ctx, unit)
		files := texts(c.files(ctx, p.ResourceID(), nil, resource.TypeLineplot))
		text := files[standFolder+"/lineplots/pressure.json"]
		Expect(text).To(MatchRegexp(`"tick_spacing":75`))
		text = regexp.MustCompile(`"tick_spacing":75,?`).ReplaceAllString(text, "")
		text = strings.ReplaceAll(text, ",}", "}")
		for _, unit := range []session.Unit{
			unit, unitOf(ctx, p, map[string]string{"lineplots/pressure.json": text}),
		} {
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
		}
	})

	It("Should keep a link that the file leaves out", func(ctx SpecContext) {
		p := c.createProject(ctx, "Stand 3")
		red := c.createColor(ctx, "Alarm red", nil, nil)
		events := defaults.Fill(log.Log{Name: "Events", Project: &p.Key})
		events.Channels = []log.ChannelEntry{defaults.Fill(log.ChannelEntry{
			Channel:  c.createChannel(ctx, "pressure", &p.Key),
			Notation: notation.NotationStandard,
			Color:    &color.Ref{Variant: color.NamedRef{Key: red.Key}},
		})}
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Log.NewWriter(tx).Create(ctx, &events)
		})
		readable := func(id resource.ID) bool { return id.Type != resource.TypeColor }
		text := texts(
			c.files(ctx, p.ResourceID(), readable, resource.TypeLog),
		)[standFolder+"/logs/events.json"]
		Expect(text).To(ContainSubstring("pressure"))
		Expect(text).ToNot(ContainSubstring("Alarm red"))
		unit := unitOf(ctx, p, map[string]string{"logs/events.json": text})
		Expect(MustSucceed(plan(
			ctx, unit, session.UnitOptions{Retrievable: readable},
		)).Lines).To(BeEmpty())
	})

	DescribeTable("Should refuse", func(ctx SpecContext, at, text, message string) {
		p := c.createProject(ctx, "Stand 3")
		Expect(plan(
			ctx, unitOf(ctx, p, map[string]string{at: text}), session.UnitOptions{},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(standFolder+"/"+at+": "+message)),
		))
	},
		Entry("a version that needs records of the Core", "icds/pump.json",
			`{"version":0,"type":"icd","name":"Pump"}`,
			"version: icd version 0 is too old for a tree"),
		Entry("a newer version", "logs/events.json",
			`{"version":99,"type":"log","name":"Events"}`,
			"version: log version 99 is newer than this Core supports"),
		Entry("a field of another type", "logs/events.json",
			`{"version":6,"type":"log","name":"Events","channels":"pressure"}`,
			`decode envelope body: failed to decode v6.Log: field "channels"`),
		Entry("a newer project file", "project.json",
			`{"version":99,"type":"project","name":"Stand 3"}`,
			"version: project version 99 is newer than this Core supports"),
	)
})
