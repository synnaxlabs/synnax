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
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Applier.Compare", func() {
	const (
		root   = "projects/stand 3/"
		events = root + "logs/feed/events.json"
	)
	var (
		c      core
		stand  project.Project
		feed   group.Group
		record log.Log
		tree   map[string]string
		// units is the unit to compare, and folder its folder in tree.
		units  session.Units
		folder string
	)
	createLog := func(ctx SpecContext, name string, in *group.Key) log.Log {
		GinkgoHelper()
		l := defaults.Fill(log.Log{Name: name, Project: &stand.Key, Group: in})
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Log.NewWriter(tx).Create(ctx, &l)
		})
		return l
	}
	export := func(ctx SpecContext) []session.TreeFile {
		GinkgoHelper()
		files, _ := MustSucceed2(c.applier().Export(ctx, c.db, units, nil))
		return files
	}
	// file returns the file of the record id in the Core.
	file := func(ctx SpecContext, id resource.ID) *session.TreeFile {
		GinkgoHelper()
		for _, f := range export(ctx) {
			if f.Text == nil && slices.Contains(f.Records, id) {
				return &f
			}
		}
		Fail("no file has the record " + id.String())
		return nil
	}
	// texts returns the files of the unit in the Core as Git holds them.
	texts := func(ctx SpecContext) map[string]string {
		GinkgoHelper()
		out := make(map[string]string)
		for _, f := range export(ctx) {
			if f.Path != "synnax.json" {
				out[f.Path] = MustSucceed(f.Content())
			}
		}
		return out
	}
	// changed returns the files that differ, by their paths.
	changed := func(ctx SpecContext) map[string]session.Compared {
		GinkgoHelper()
		out := make(map[string]session.Compared)
		for _, f := range MustSucceed(c.applier().Compare(
			ctx, c.db, export(ctx), folder, tree,
		)) {
			if !f.Equal {
				out[f.Path] = f
			}
		}
		return out
	}
	apply := func(ctx SpecContext, action log.Action) {
		GinkgoHelper()
		c.write(ctx, func(tx gorp.Tx) error {
			_, err := c.Log.NewWriter(tx).Apply(ctx, record.Key, action)
			return err
		})
	}
	hideTimestamps := func(ctx SpecContext) {
		GinkgoHelper()
		apply(ctx, log.NewSetTimestampsHiddenAction(
			log.SetTimestampsHiddenPayload{TimestampsHidden: true},
		))
	}
	// commit makes the tree hold the records of the Core.
	commit := func(files map[string]session.Compared) {
		for _, f := range files {
			for _, p := range f.Remove {
				delete(tree, p)
			}
		}
		for _, f := range files {
			maps.Copy(tree, f.Write)
		}
	}
	move := func(from, to string) {
		GinkgoHelper()
		Expect(tree).To(HaveKey(from))
		tree[to] = tree[from]
		delete(tree, from)
	}
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		stand = c.createProject(ctx, "Stand 3")
		feed = c.createGroup(ctx, group.Group{
			Name: "Feed", Parent: new(stand.ResourceID()),
		})
		record = createLog(ctx, "Events", &feed.Key)
		units = session.Units{Projects: []project.Key{stand.Key}}
		folder = strings.TrimSuffix(root, "/")
		tree = texts(ctx)
	})

	It("Should find each file of an export equal", func(ctx SpecContext) {
		Expect(c.applier().Compare(
			ctx, c.db, export(ctx), folder, tree,
		)).To(HaveExactElements(
			session.Compared{
				Path:   events,
				File:   file(ctx, record.ResourceID()),
				Exists: true,
				Equal:  true,
			},
			session.Compared{
				Path:   root + "project.json",
				File:   file(ctx, stand.ResourceID()),
				Exists: true,
				Equal:  true,
			},
		))
	})

	It("Should find a file with another layout equal", func(ctx SpecContext) {
		content := jsontext.Value(tree[events])
		Expect(content.Canonicalize()).To(Succeed())
		tree[events] = string(content)
		Expect(changed(ctx)).To(BeEmpty())
	})

	It("Should leave out the files that are no records", func(ctx SpecContext) {
		tree[root+"README.md"] = "# Stand 3"
		tree[root+"logs/.hidden/a.json"] = "{"
		tree[root+"logs/broken.json"] = "{"
		tree[root+"unknown/a.json"] = "{}"
		Expect(changed(ctx)).To(BeEmpty())
	})

	It("Should return the text of a changed record", func(ctx SpecContext) {
		hideTimestamps(ctx)
		Expect(
			slices.Collect(maps.Values(changed(ctx))),
		).To(HaveExactElements(session.Compared{
			Path:   events,
			File:   file(ctx, record.ResourceID()),
			Exists: true,
			Write:  map[string]string{events: texts(ctx)[events]},
		}))
	})

	Describe("A name that a person gave", func() {
		const mine = root + "logs/feed_logs/my_events.json"
		BeforeEach(func(ctx SpecContext) {
			move(events, mine)
			move(root+"logs/feed/folder.json", root+"logs/feed_logs/folder.json")
			Expect(changed(ctx)).To(BeEmpty())
		})

		It("Should stay when the record changes", func(ctx SpecContext) {
			hideTimestamps(ctx)
			files := changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).To(HaveExactElements(mine))
			Expect(files[mine].Exists).To(BeTrue())
			Expect(files[mine].Remove).To(BeEmpty())
			Expect(slices.Collect(maps.Keys(files[mine].Write))).
				To(HaveExactElements(mine))
			commit(files)
			Expect(changed(ctx)).To(BeEmpty())
		})

		It("Should give its folder to a new record", func(ctx SpecContext) {
			createLog(ctx, "Alarms", &feed.Key)
			files := changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).
				To(HaveExactElements(root + "logs/feed_logs/alarms.json"))
			commit(files)
			Expect(changed(ctx)).To(BeEmpty())
		})

		It("Should not be taken by a new record", func(ctx SpecContext) {
			createLog(ctx, "my_events", &feed.Key)
			files := changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).
				To(HaveExactElements(root + "logs/feed_logs/my_events (1).json"))
			commit(files)
			Expect(changed(ctx)).To(BeEmpty())
		})
	})

	It("Should remove the file of a record that the Core lacks", func(
		ctx SpecContext,
	) {
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Log.NewWriter(tx).Delete(ctx, record.Key)
		})
		Expect(
			slices.Collect(maps.Values(changed(ctx))),
		).To(HaveExactElements(session.Compared{
			Path: events, Exists: true, Remove: []string{events},
		}))
	})

	It("Should add a renamed record and remove its old file", func(ctx SpecContext) {
		apply(ctx, log.NewSetAction(
			log.SetPayload{Path: []string{"name"}, Value: "Notes"},
		))
		files := changed(ctx)
		Expect(files).To(SatisfyAll(
			HaveLen(2), HaveKey(events), HaveKey(root+"logs/feed/notes.json"),
		))
		Expect(files[events].File).To(BeNil())
		Expect(files[root+"logs/feed/notes.json"].Exists).To(BeFalse())
		commit(files)
		Expect(changed(ctx)).To(BeEmpty())
	})

	It("Should name a folder again when its directory stays", func(ctx SpecContext) {
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Group.NewWriter(tx).Rename(ctx, feed.Key, "FEED")
		})
		files := changed(ctx)
		Expect(files).To(HaveLen(1))
		Expect(files[events].Write).To(HaveKeyWithValue(
			root+"logs/feed/folder.json", ContainSubstring(`"FEED"`),
		))
		commit(files)
		Expect(changed(ctx)).To(BeEmpty())
	})

	It("Should remove the name of a folder that its directory has", func(
		ctx SpecContext,
	) {
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Group.NewWriter(tx).Rename(ctx, feed.Key, "feed")
		})
		files := changed(ctx)
		Expect(files).To(HaveLen(1))
		Expect(
			files[events].Remove,
		).To(HaveExactElements(root + "logs/feed/folder.json"))
		commit(files)
		Expect(changed(ctx)).To(BeEmpty())
	})

	It("Should name a new folder", func(ctx SpecContext) {
		spare := c.createGroup(ctx, group.Group{
			Name: "Spare", Parent: new(stand.ResourceID()),
		})
		createLog(ctx, "Alarms", &spare.Key)
		files := changed(ctx)
		Expect(files).To(HaveLen(1))
		Expect(files[root+"logs/spare/alarms.json"].Write).To(HaveKeyWithValue(
			root+"logs/spare/folder.json", ContainSubstring(`"Spare"`),
		))
		commit(files)
		Expect(changed(ctx)).To(BeEmpty())
	})

	It("Should name the project again in its folder", func(ctx SpecContext) {
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Project.NewWriter(tx).Rename(ctx, stand.Key, "Stand 9")
		})
		files := changed(ctx)
		Expect(slices.Collect(maps.Keys(files))).
			To(HaveExactElements(root + "project.json"))
		commit(files)
		Expect(changed(ctx)).To(BeEmpty())
	})

	It("Should write over a file that no apply reads", func(ctx SpecContext) {
		tree[events] = "<<<<<<< ours"
		files := changed(ctx)
		Expect(files).To(HaveLen(1))
		Expect(files[events].Exists).To(BeTrue())
		commit(files)
		Expect(changed(ctx)).To(BeEmpty())
	})

	It("Should write over a project file that no apply reads", func(ctx SpecContext) {
		tree[root+"project.json"] = "<<<<<<< ours"
		hideTimestamps(ctx)
		files := changed(ctx)
		Expect(slices.Collect(maps.Keys(files))).
			To(ConsistOf(events, root+"project.json"))
		commit(files)
		Expect(changed(ctx)).To(BeEmpty())
	})

	It("Should keep one file of a changed record that two have", func(ctx SpecContext) {
		tree[root+"logs/feed/copy.json"] = tree[events]
		hideTimestamps(ctx)
		files := changed(ctx)
		Expect(slices.Collect(maps.Keys(files))).To(HaveExactElements(events))
		Expect(files[events].Remove).
			To(HaveExactElements(root + "logs/feed/copy.json"))
		commit(files)
		Expect(changed(ctx)).To(BeEmpty())
	})

	It("Should remove a second file with one record", func(ctx SpecContext) {
		tree[root+"logs/feed/copy.json"] = tree[events]
		Expect(
			slices.Collect(maps.Values(changed(ctx))),
		).To(HaveExactElements(session.Compared{
			Path:   root + "logs/feed/copy.json",
			Exists: true,
			Remove: []string{root + "logs/feed/copy.json"},
		}))
	})

	// A built-in color is the same record in any folder, and one file holds each color
	// of a folder.
	Describe("A built-in color", func() {
		const (
			series = "colors/series/colors.json"
			others = "colors/colors.json"
		)
		BeforeEach(func(ctx SpecContext) {
			c.createColor(ctx, "Hot", nil, nil)
			units, folder = session.Units{Global: true}, ""
			tree = texts(ctx)
			Expect(tree).To(SatisfyAll(HaveKey(series), HaveKey(others)))
			Expect(changed(ctx)).To(BeEmpty())
		})

		It("Should go back from the file of other colors and leave that file", func(
			ctx SpecContext,
		) {
			type list struct {
				Version int              `json:"version"`
				Type    string           `json:"type"`
				Colors  []jsontext.Value `json:"colors"`
			}
			var from, to list
			Expect(json.Unmarshal([]byte(tree[series]), &from)).To(Succeed())
			Expect(json.Unmarshal([]byte(tree[others]), &to)).To(Succeed())
			to.Colors = append(to.Colors, from.Colors[0])
			from.Colors = from.Colors[1:]
			tree[series] = string(MustSucceed(json.Marshal(from)))
			tree[others] = string(MustSucceed(json.Marshal(to)))
			files := changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).To(ConsistOf(series, others))
			Expect(files[series].Remove).To(BeEmpty())
			Expect(files[others].Remove).To(BeEmpty())
			commit(files)
			Expect(changed(ctx)).To(BeEmpty())
		})

		It("Should go back from a folder that a person made", func(ctx SpecContext) {
			mine := "colors/mine/colors.json"
			move(series, mine)
			files := changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).To(HaveExactElements(series))
			Expect(files[series].Exists).To(BeFalse())
			Expect(files[series].Remove).To(HaveExactElements(mine))
			commit(files)
			Expect(changed(ctx)).To(BeEmpty())
		})

		It("Should keep its file when its folder has a new name", func(
			ctx SpecContext,
		) {
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Group.NewWriter(tx).Rename(ctx, color.SeriesPalette, "SERIES")
			})
			files := changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).To(HaveExactElements(series))
			Expect(files[series].Remove).To(BeEmpty())
			commit(files)
			Expect(changed(ctx)).To(BeEmpty())
		})
	})

	Describe("An Arc program", func() {
		const main = root + "arc/main"
		var program arc.Arc
		BeforeEach(func(ctx SpecContext) {
			program = arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:    "Main",
				Project: &stand.Key,
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: "a := 1\n"},
				}},
			}}}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Arc.NewWriter(tx).Create(ctx, &program)
			})
			commit(changed(ctx))
			Expect(changed(ctx)).To(BeEmpty())
		})

		It("Should be one file with its text", func(ctx SpecContext) {
			tree[main+".arc"] = "a := 2\n"
			files := changed(ctx)
			Expect(files).To(HaveLen(1))
			Expect(files[main+".json"].Write).
				To(HaveKeyWithValue(main+".arc", "a := 1\n"))
		})

		It("Should be equal with the line breaks of Windows", func(ctx SpecContext) {
			tree[main+".arc"] = "a := 1\r\n"
			Expect(changed(ctx)).To(BeEmpty())
		})

		It("Should be removed with its text", func(ctx SpecContext) {
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Arc.NewWriter(tx).Delete(ctx, program.Base().Key)
			})
			Expect(changed(ctx)[main+".json"].Remove).
				To(HaveExactElements(main+".json", main+".arc"))
		})
	})
})
