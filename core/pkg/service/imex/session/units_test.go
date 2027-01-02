// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"maps"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Applier.Export", func() {
	var (
		c             core
		applier       *session.Applier
		first, second project.Project
		alarms, feed  group.Group
	)
	createLog := func(ctx SpecContext, owner project.Project, in *group.Key) log.Log {
		GinkgoHelper()
		l := defaults.Fill(log.Log{Name: "Events", Project: &owner.Key, Group: in})
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Log.NewWriter(tx).Create(ctx, &l)
		})
		return l
	}
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		applier = c.applier()
		first = c.createProject(ctx, "Stand 3")
		second = c.createProject(ctx, "Stand 4")
		alarms = c.createGroup(ctx, group.Group{
			Name: "Alarms", Scope: resource.TypeColor,
		})
		feed = c.createGroup(ctx, group.Group{
			Name: "Feed", Parent: new(first.ResourceID()),
		})
		c.createColor(ctx, "Alarm red", &alarms.Key, nil)
		createLog(ctx, first, &feed.Key)
		createLog(ctx, second, nil)
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Scale.NewWriter(tx).CreateMany(ctx, []scale.Scale{
				{
					Name:  "TC-12",
					Curve: curve.Curve{Variant: curve.LinearCurve{Slope: 1}},
				},
				{
					Name:    "PT-104",
					Curve:   curve.Curve{Variant: curve.LinearCurve{Slope: 125}},
					Due:     new(telem.TimeStamp(20760 * telem.Day)),
					Project: &first.Key,
				},
			})
		})
	})
	paths := func(ctx SpecContext, units session.Units) []string {
		GinkgoHelper()
		files := MustSucceed(applier.Export(ctx, c.db, units, nil))
		return slices.Sorted(maps.Keys(contents(files)))
	}

	It("Should write every unit when none is named", func(ctx SpecContext) {
		Expect(paths(ctx, session.Units{})).To(ContainElements(
			"synnax.json",
			"colors/alarms/colors.json",
			"scales/tc-12.json",
			"projects/stand 3/project.json",
			"projects/stand 3/logs/feed/events.json",
			"projects/stand 4/project.json",
			"projects/stand 4/logs/events.json",
		))
	})

	It("Should write only the named projects, each one time", func(ctx SpecContext) {
		Expect(paths(ctx, session.Units{
			Projects: []project.Key{first.Key, first.Key},
		})).To(HaveExactElements(
			"projects/stand 3/logs/feed/events.json",
			"projects/stand 3/logs/feed/folder.json",
			"projects/stand 3/project.json",
			"projects/stand 3/scales/pt-104.json",
			"synnax.json",
		))
	})

	It("Should write only the global records", func(ctx SpecContext) {
		Expect(paths(ctx, session.Units{Global: true})).To(SatisfyAll(
			ContainElement("colors/alarms/colors.json"),
			Not(ContainElement(HavePrefix("projects/"))),
		))
	})

	It("Should write the calculations of each unit", func(ctx SpecContext) {
		calculate := func(owner *project.Key, folder string, in *resource.ID) {
			GinkgoHelper()
			g := c.createGroup(ctx, group.Group{
				Name: folder, Scope: resource.TypeChannel, Parent: in,
			})
			c.createChannel(ctx, "pt_1", telem.Float32T, g, owner, nil)
			c.createChannel(ctx, "pt_1_double", telem.Float32T, g, owner,
				&calculation.Calculation{Expression: "return " + folder + ".pt_1 * 2"})
		}
		calculate(nil, "site", nil)
		calculate(&first.Key, "sensors", new(first.ResourceID()))
		calculate(&second.Key, "sensors", new(second.ResourceID()))
		files := MustSucceed(applier.Export(ctx, c.db, session.Units{}, nil))
		written := contents(files)
		for _, file := range []string{
			"channels/site/channels.json",
			"projects/stand 3/channels/sensors/channels.json",
			"projects/stand 4/channels/sensors/channels.json",
		} {
			Expect(written).To(HaveKeyWithValue(file, ContainSubstring("pt_1 * 2")))
		}
	})

	It("Should write what an apply of the unit takes with no change", func(
		ctx SpecContext,
	) {
		files := MustSucceed(applier.Export(ctx, c.db, session.Units{
			Projects: []project.Key{first.Key},
		}, nil))
		unit := contents(files)
		delete(unit, "synnax.json")
		read := MustSucceed(applier.Read(ctx, session.Unit{
			Path:    "projects/stand 3",
			Project: &first.Key,
			Files:   unit,
			Commit:  firstCommit,
		}))
		tx := c.db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		Expect(MustSucceed(applier.Plan(
			ctx, tx, read, session.UnitOptions{},
		)).Lines).To(BeEmpty())
	})

	It("Should name the records and the folders of each file, also a refused one", func(
		ctx SpecContext,
	) {
		l := createLog(ctx, first, nil)
		files := MustSucceed(applier.Export(ctx, c.db, session.Units{
			Projects: []project.Key{first.Key},
		}, func(id resource.ID) bool { return id != l.ResourceID() }))
		Expect(files).To(HaveEach(HaveField("HiddenLink", false)))
		var shown []resource.ID
		folders := make(map[string][]resource.ID)
		for _, f := range files {
			folders[f.Path] = f.Folders
			shown = append(append(shown, f.Records...), f.Folders...)
		}
		Expect(folders).To(SatisfyAll(
			HaveKeyWithValue(
				"projects/stand 3/logs/feed/events.json",
				[]resource.ID{feed.ResourceID()},
			),
			HaveKeyWithValue("projects/stand 3/logs/events.json", BeEmpty()),
		))
		Expect(shown).To(ContainElements(
			first.ResourceID(), feed.ResourceID(), l.ResourceID(),
		))
		Expect(shown).ToNot(ContainElement(second.ResourceID()))
	})

	It("Should refuse a project that does not exist", func(ctx SpecContext) {
		Expect(applier.Export(ctx, c.db, session.Units{
			Projects: []project.Key{uuid.New()},
		}, nil)).Error().To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("The links of Applier.Export", func() {
	const (
		events = "projects/stand 3/logs/events.json"
		states = "projects/stand 3/enumerations/chiller.json"
	)
	var (
		c       core
		applier *session.Applier
		units   session.Units
		feed    group.Group
		sensor  channel.Channel
		open    color.Named
	)
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		applier = c.applier()
		stand := c.createProject(ctx, "Stand 3")
		units = session.Units{Projects: []project.Key{stand.Key}}
		feed = c.createGroup(ctx, group.Group{
			Name: "Feed", Scope: resource.TypeChannel,
		})
		sensor = c.createChannel(ctx, "pt_1", telem.Float32T, feed, nil, nil)
		open = c.createColor(ctx, "Open", nil, nil)
		c.write(ctx, func(tx gorp.Tx) error {
			l := defaults.Fill(log.Log{
				Name: "Events", Project: &stand.Key,
				Channels: []log.ChannelEntry{{Channel: sensor.Key()}},
			})
			if err := c.Log.NewWriter(tx).Create(ctx, &l); err != nil {
				return err
			}
			return c.Enumeration.NewWriter(tx).
				CreateMany(ctx, []enumeration.Enumeration{{
					Name: "Chiller", Project: &stand.Key, Entries: []enumeration.Entry{{
						Key: "vented", Value: 1, Name: "Vented",
						Color: &color.Ref{Variant: color.NamedRef{Key: open.Key}},
					}},
				}})
		})
	})

	DescribeTable(
		"Should write each link and mark the file with a hidden one",
		func(ctx SpecContext, hide func() resource.ID, hidden string) {
			files := MustSucceed(applier.Export(ctx, c.db, units, func(
				id resource.ID,
			) bool {
				return id != hide()
			}))
			all := MustSucceed(applier.Export(ctx, c.db, units, nil))
			for i, f := range all {
				all[i].HiddenLink = f.Path == hidden
			}
			Expect(files).To(Equal(all))
			Expect(contents(files)).To(SatisfyAll(
				HaveKeyWithValue(events, ContainSubstring("Feed.pt_1")),
				HaveKeyWithValue(states, ContainSubstring(`"Open"`)),
			))
		},
		Entry(
			"to a channel",
			func() resource.ID { return sensor.ResourceID() },
			events,
		),
		Entry("to a channel in a folder",
			func() resource.ID { return feed.ResourceID() }, events),
		Entry("to a record of another type",
			func() resource.ID { return open.ResourceID() }, states),
	)

	It("Should mark no file when the subject can read each record", func(
		ctx SpecContext,
	) {
		Expect(MustSucceed(applier.Export(ctx, c.db, units, nil))).
			To(HaveEach(HaveField("HiddenLink", false)))
	})

	It("Should not name the hidden record of a link that it leaves out", func(
		ctx SpecContext,
	) {
		pol := policy.Policy{
			Name:    "Use the rack",
			Objects: []resource.ID{embeddedRack.ResourceID()},
			Actions: []access.Action{access.ActionRetrieve},
		}
		c.write(ctx, func(tx gorp.Tx) error {
			lead := role.Role{Name: "Shift lead"}
			if err := c.RBAC.Role.NewWriter(tx, false).Create(ctx, &lead); err != nil {
				return err
			}
			pol.Role = lead.Key
			return c.RBAC.Policy.NewWriter(tx, false).Create(ctx, &pol)
		})
		files := MustSucceed(applier.Export(
			ctx,
			c.db,
			session.Units{Global: true},
			func(id resource.ID) bool { return id != embeddedRack.ResourceID() },
		))
		Expect(files).To(ContainElement(SatisfyAll(
			HaveField("Path", "policies/use the rack.json"),
			HaveField("HiddenLink", false),
			HaveField("Unnamed", ConsistOf(SatisfyAll(
				HaveField("Target", embeddedRack.ResourceID()), HaveField("Name", ""),
			))),
		)))
	})
})

var _ = Describe("TreeFile.Content", func() {
	It("Should indent the JSON of a record and end it with a newline", func() {
		env := imex.Envelope{Version: 6, Type: "log", Name: "Events"}
		Expect(env.Encode(map[string]any{"channels": []string{"pressure"}})).
			To(Succeed())
		Expect(session.TreeFile{Envelope: env}.Content()).To(Equal(`{
  "version": 6,
  "type": "log",
  "name": "Events",
  "channels": [
    "pressure"
  ]
}
`))
	})

	It("Should return the text of a file that is not JSON as it is", func() {
		file := session.TreeFile{Text: new("feed.pt_1 -> feed.pt_2")}
		Expect(file.Content()).To(Equal("feed.pt_1 -> feed.pt_2"))
	})

	It("Should refuse an envelope with no body", func() {
		Expect(session.TreeFile{Path: "logs/events.json"}.Content()).Error().
			To(MatchError(ContainSubstring("envelope has no body")))
	})
})
