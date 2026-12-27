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
	"cmp"
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	lineplotversions "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// applyTree applies the tree in the folder dir, whose project and values of the secrets
// a person makes first. It returns the units of the tree.
func (c core) applyTree(ctx SpecContext, dir string) []session.Unit {
	GinkgoHelper()
	c.createSecret(ctx, "PLC password", "hunter2")
	stand := c.createProject(ctx, "Stand 3")
	units := []session.Unit{
		{Files: map[string]string{}, Commit: firstCommit},
		{
			Path: standFolder, Project: &stand.Key,
			Files: map[string]string{}, Commit: firstCommit,
		},
	}
	racks := make([][]impact.UnitPick, len(units))
	for at, content := range LoadBundle(dir) {
		i, rest := 0, at
		if in, ok := strings.CutPrefix(at, standFolder+"/"); ok {
			i, rest = 1, in
		}
		units[i].Files[at] = string(content)
		top, _, _ := strings.Cut(rest, "/")
		if path.Ext(at) == ".json" && slices.Contains(
			[]string{"arc", "certificates", "secrets", "tasks"}, top,
		) {
			racks[i] = append(racks[i], impact.UnitPick{
				Path: rest, Rack: new(embeddedRack),
			})
		}
	}
	applier := c.applier()
	for i, unit := range units {
		read := MustSucceed(applier.Read(ctx, unit))
		c.write(ctx, func(tx gorp.Tx) error {
			res, err := applier.Apply(
				ctx, tx, read, session.UnitOptions{Picks: racks[i]},
			)
			Expect(res.Lines).ToNot(BeEmpty())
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
	createChannel := func(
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
	plan := func(
		ctx SpecContext, unit session.Unit, opts session.UnitOptions,
	) (session.UnitResult, error) {
		read, err := applier.Read(ctx, unit)
		if err != nil {
			return session.UnitResult{}, err
		}
		tx := c.db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		return applier.Plan(ctx, tx, read, opts)
	}
	apply := func(
		ctx SpecContext, unit session.Unit, picks ...impact.UnitPick,
	) session.UnitResult {
		GinkgoHelper()
		read := MustSucceed(applier.Read(ctx, unit))
		var res session.UnitResult
		c.write(ctx, func(tx gorp.Tx) (err error) {
			res, err = applier.Apply(ctx, tx, read, session.UnitOptions{Picks: picks})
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

	Context("in a release with one more format of a line plot", func() {
		const red = `{"type":"fixed","value":"#ff0000"}`
		BeforeEach(func() {
			registry := imex.NewService()
			for _, ie := range []imex.ImportExporter{
				c.Label, c.Color, c.Enumeration, c.ICD, c.RBAC.Role, c.RBAC.Policy,
				c.Secret, c.Certificate, c.Schematic, c.Schematic.Symbol, c.Log,
				c.Table, c.Video, c.Panel, c.Arc, c.Channel, c.Calculation,
				nextPlots{c.LinePlot},
			} {
				Expect(registry.RegisterImportExporter(ie)).To(Succeed())
			}
			Expect(registry.RegisterExporter(c.Task)).To(Succeed())
			c.ImEx = registry
			applier = c.applier()
		})

		It("Should give a record the newest form of its file", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			unit := unitOf(ctx, p, map[string]string{
				"lineplots/pressure.json": `{"version":11,"type":"lineplot",` +
					`"name":"Pressure","rules":[{"key":"limit","label":"Limit",` +
					`"axis":"y1","position":4,"color":` + red + `}]}`,
			})
			apply(ctx, unit)
			var l lineplot.LinePlot
			Expect(c.LinePlot.NewRetrieve().Entry(&l).Exec(ctx, c.db)).To(Succeed())
			Expect(l.Rules).To(HaveExactElements(SatisfyAll(
				HaveField("Key", "limit"),
				HaveField("Label", "Limit"),
				HaveField("Units", "psi"),
			)))
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
		})

		It("Should not take a key that the lift makes for a change", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			unit := unitOf(ctx, p, map[string]string{
				"lineplots/pressure.json": `{"version":11,"type":"lineplot",` +
					`"name":"Pressure","rules":[{"axis":"y1","position":4,"color":` +
					red + `}]}`,
			})
			apply(ctx, unit)
			var l lineplot.LinePlot
			Expect(c.LinePlot.NewRetrieve().Entry(&l).Exec(ctx, c.db)).To(Succeed())
			Expect(l.Rules).To(HaveExactElements(HaveField("Key", Not(BeEmpty()))))
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
		})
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
			Channel:  createChannel(ctx, "pressure", &p.Key),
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
		Entry("a misspelled field", "logs/events.json",
			`{"version":6,"type":"log","name":"Events","chanels":["pressure"]}`,
			"chanels: a file of type log has no such field"),
		Entry("a misspelled field in a list", "lineplots/pressure.json",
			`{"version":11,"type":"lineplot","name":"Pressure","rules":[`+
				`{"axis":"y1","position":4},{"axis":"y1","postion":4}]}`,
			"rules.1.postion: a file of type lineplot has no such field"),
		Entry("a field of another kind of the same entry", "schematics/overview.json",
			`{"version":14,"type":"schematic","name":"Overview","nodes":[`+
				`{"key":"box","config":{"variant":"box","channel":"pressure"}}]}`,
			"nodes.0.config.channel: a file of type schematic has no such field"),
		Entry("a newer version", "logs/events.json",
			`{"version":99,"type":"log","name":"Events"}`,
			"version: log version 99 is newer than this Core supports"),
		Entry("a field of another type", "logs/events.json",
			`{"version":6,"type":"log","name":"Events","channels":"pressure"}`,
			`decode envelope body: failed to decode v6.Log: field "channels"`),
		Entry("a project file from before trees", "project.json",
			`{"version":3,"type":"project","name":"Stand 3"}`,
			"version: project version 3 is too old for a tree (oldest: 4)"),
		Entry("a newer project file", "project.json",
			`{"version":99,"type":"project","name":"Stand 3"}`,
			"version: project version 99 is newer than this Core supports"),
	)

	// The lift of a file from before trees can lose what only its import by itself
	// reads, so each file here is of the first version that a tree held.
	DescribeTable("Should refuse a file from before trees", func(
		ctx SpecContext, at string,
	) {
		text := string(LoadBundle("testdata/format_1")[at])
		header := regexp.MustCompile(`"version": (\d+)`)
		first := MustSucceed(strconv.Atoi(header.FindStringSubmatch(text)[1]))
		text = strings.Replace(
			text, header.FindString(text), fmt.Sprintf(`"version": %d`, first-1), 1,
		)
		unit := session.Unit{Files: map[string]string{at: text}, Commit: firstCommit}
		if rest, ok := strings.CutPrefix(at, standFolder+"/"); ok {
			unit = unitOf(
				ctx, c.createProject(ctx, "Stand 3"), map[string]string{rest: text},
			)
		}
		Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(MatchRegexp(
				`%s: (colors\.0\.)?version: \S+ version %d is too old for a tree `+
					`\(oldest: %d\)`,
				regexp.QuoteMeta(at), first-1, first,
			)),
		))
	},
		Entry("a certificate", "certificates/plant.json"),
		Entry("a color", "colors/alarms/colors.json"),
		Entry("an enumeration", "enumerations/valve state.json"),
		Entry("an ICD", "icds/flow meter.json"),
		Entry("a label", "labels/critical.json"),
		Entry("a policy", "policies/read states.json"),
		Entry("a secret", "secrets/plc password.json"),
		Entry("a symbol", "symbols/valves/ball valve.json"),
		Entry("an Arc with a text", standFolder+"/arc/interlock.json"),
		Entry("an Arc with a graph", standFolder+"/arc/drawn.json"),
		Entry("a line plot", standFolder+"/lineplots/feed a_b/pressure.json"),
		Entry("a log", standFolder+"/logs/events.json"),
		Entry("a panel", standFolder+"/panels/operations.json"),
		Entry("a schematic", standFolder+"/schematics/feed a_b/overview.json"),
		Entry("a table", standFolder+"/tables/readings.json"),
		Entry("an EtherCAT read task", "tasks/ethercat read.json"),
		Entry("an EtherCAT write task", "tasks/ethercat write.json"),
		Entry("an HTTP read task", "tasks/http read.json"),
		Entry("an HTTP write task", "tasks/http write.json"),
		Entry("a Kafka read task", "tasks/kafka read.json"),
		Entry("a Kafka write task", "tasks/kafka write.json"),
		Entry("a LabJack read task", "tasks/labjack read.json"),
		Entry("a LabJack write task", "tasks/labjack write.json"),
		Entry("a Modbus read task", "tasks/modbus read.json"),
		Entry("a Modbus write task", "tasks/modbus write.json"),
		Entry("an MQTT read task", "tasks/mqtt read.json"),
		Entry("a Sparkplug edge node", "tasks/mqtt sparkplug edge.json"),
		Entry("an MQTT write task", "tasks/mqtt write.json"),
		Entry("an NI analog read task", "tasks/ni analog read.json"),
		Entry("an NI analog write task", "tasks/ni analog write.json"),
		Entry("an NI counter read task", "tasks/ni counter read.json"),
		Entry("an NI digital read task", "tasks/ni digital read.json"),
		Entry("an NI digital write task", "tasks/ni digital write.json"),
		Entry("an OPC UA read task", "tasks/opc read.json"),
		Entry("an OPC UA write task", "tasks/opc write.json"),
		Entry("a PagerDuty alert task", "tasks/pagerduty alert.json"),
		Entry("a Sift stream task", "tasks/sift stream.json"),
	)
})

// nextPlots stands for the line plots of a release whose files have one more version.
// There a rule must have a key, and a rule with no units gets some.
type nextPlots struct{ *lineplot.Service }

func (nextPlots) version() imex.Version { return lineplotversions.Latest + 1 }

func (p nextPlots) Format(typ string) imex.Format {
	format := p.Service.Format(typ)
	format.Version = p.version()
	return format
}

func (p nextPlots) Lift(
	ctx context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	old := env.Version < p.version()
	env.Version = lineplotversions.Latest
	l, err := lineplotversions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	for i := range l.Rules {
		if r := &l.Rules[i]; old {
			r.Key = cmp.Or(r.Key, uuid.New().String())
			r.Units = cmp.Or(r.Units, "psi")
		}
	}
	return p.envelopeOf(l)
}

func (p nextPlots) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	env.Version = lineplotversions.Latest
	return p.Service.Decode(ctx, env)
}

func (p nextPlots) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return imex.Envelope{}, err
	}
	var l lineplot.LinePlot
	if err = p.NewRetrieve().
		Where(lineplot.MatchKeys(key)).
		Entry(&l).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	return p.envelopeOf(l)
}

func (p nextPlots) envelopeOf(l lineplot.LinePlot) (imex.Envelope, error) {
	env := imex.Envelope{
		Version: p.version(), Type: string(resource.TypeLineplot), Name: l.Name,
	}
	if err := env.Encode(l, "group", "project", "ranges", "lines.*.key"); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}
