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
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/telem"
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
	// commit makes the tree hold the records of files. Each one of files has the last
	// word on its own path.
	commit := func(files map[string]session.Compared) {
		others := func(f session.Compared, p string) bool {
			_, ok := files[p]
			return ok && p != f.Path
		}
		for _, f := range files {
			for _, p := range f.Remove {
				if !others(f, p) {
					delete(tree, p)
				}
			}
		}
		for _, f := range files {
			for p, text := range f.Write {
				if !others(f, p) {
					tree[p] = text
				}
			}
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
			Edited: []resource.ID{record.ResourceID()},
			Write:  map[string]string{events: texts(ctx)[events]},
		}))
	})

	Describe("A file with a list", func() {
		const (
			list = root + "channels/daq/channels.json"
			// entry is the path of a record of the list, without its name.
			entry = "channels/daq/channels.json#"
		)
		var (
			average, pt, tc, lt channel.Channel
			calc                calculation.Calculation
		)
		rename := func(ctx SpecContext, ch channel.Channel, name string) {
			GinkgoHelper()
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Channel.NewWriter(tx).Rename(ctx, ch.Key(), name, false)
			})
		}
		remove := func(ctx SpecContext, ch channel.Channel) {
			GinkgoHelper()
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})
		}
		BeforeEach(func(ctx SpecContext) {
			daq := c.createGroup(ctx, group.Group{
				Name:   "daq",
				Scope:  resource.TypeChannel,
				Parent: new(stand.ResourceID()),
			})
			create := func(
				name string, calc *calculation.Calculation,
			) channel.Channel {
				GinkgoHelper()
				return c.createChannel(
					ctx, name, telem.Float32T, daq, &stand.Key, calc,
				)
			}
			pt, tc, lt = create("feed_pt", nil), create("feed_tc", nil),
				create("feed_lt", nil)
			// The file holds two records of this channel, before those of the others.
			calc = calculation.Calculation{Expression: "return daq.feed_lt * 2"}
			average = create("average", &calc)
			tree = texts(ctx)
			Expect(tree).To(HaveKey(list))
		})

		It("Should name only the records that differ", func(ctx SpecContext) {
			rename(ctx, pt, "purge_pt")
			remove(ctx, tc)
			files := changed(ctx)
			Expect(files).To(HaveLen(1))
			Expect(files[list]).To(SatisfyAll(
				HaveField("Edited", HaveExactElements(pt.ResourceID())),
				HaveField("Deleted", HaveExactElements(
					entry+"feed_pt", entry+"feed_tc",
				)),
			))
		})

		It("Should name the channel of an edited calculation once", func(
			ctx SpecContext,
		) {
			c.write(ctx, func(tx gorp.Tx) error {
				_, err := c.Calculation.NewWriter(tx).Apply(
					ctx, calc.Key, calculation.NewSetExpressionAction(
						calculation.SetExpressionPayload{
							Expression: "return daq.feed_lt * 3",
						},
					),
				)
				return err
			})
			Expect(changed(ctx)[list]).To(SatisfyAll(
				HaveField("Edited", HaveExactElements(average.ResourceID())),
				HaveField("Deleted", BeEmpty()),
			))
		})

		It("Should name a record when no record of the file is the same", func(
			ctx SpecContext,
		) {
			for _, ch := range []channel.Channel{average, tc, lt} {
				remove(ctx, ch)
			}
			tree = texts(ctx)
			rename(ctx, pt, "purge_pt")
			Expect(changed(ctx)[list]).To(SatisfyAll(
				HaveField("Exists", BeTrue()),
				HaveField("Edited", HaveExactElements(pt.ResourceID())),
				HaveField("Deleted", HaveExactElements(entry+"feed_pt")),
			))
		})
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
			Path:    events,
			Exists:  true,
			Deleted: []string{"logs/feed/events.json"},
			Remove:  []string{events},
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
			Path:    root + "logs/feed/copy.json",
			Exists:  true,
			Deleted: []string{"logs/feed/copy.json"},
			Remove:  []string{root + "logs/feed/copy.json"},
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

	Describe("Retention rules", func() {
		const (
			dir      = root + "channels/lines/"
			channels = dir + "channels.json"
			ofFolder = dir + "folder.json"
		)
		var (
			lines group.Group
			feed  channel.Channel
		)
		createRule := func(ctx SpecContext, target *resource.ID) retention.Rule {
			GinkgoHelper()
			r := retention.Rule{Target: target, Keep: new(30 * telem.Day)}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Retention.NewWriter(tx).Create(ctx, &r)
			})
			return r
		}
		keepLonger := func(ctx SpecContext, r retention.Rule) {
			GinkgoHelper()
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Retention.NewWriter(tx).Apply(
					ctx, r.Key, retention.NewSetAction(retention.SetPayload{
						Path: []string{"keep"}, Value: 60 * telem.Day,
					}),
				)
			})
		}
		deleteRule := func(ctx SpecContext, r retention.Rule) {
			GinkgoHelper()
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Retention.NewWriter(tx).Delete(ctx, r.Key)
			})
		}
		rename := func(ctx SpecContext, name string) {
			GinkgoHelper()
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Group.NewWriter(tx).Rename(ctx, lines.Key, name)
			})
		}
		BeforeEach(func(ctx SpecContext) {
			lines = c.createGroup(ctx, group.Group{
				Name:   "Lines",
				Scope:  resource.TypeChannel,
				Parent: new(stand.ResourceID()),
			})
			feed = c.createChannel(
				ctx, "feed_pt", telem.Float32T, lines, &stand.Key, nil,
			)
			tree = texts(ctx)
			Expect(tree).To(SatisfyAll(HaveKey(channels), HaveKey(ofFolder)))
		})

		DescribeTable("Should find only the file of the target of a rule", func(
			ctx SpecContext,
			target func() resource.ID,
			at, line string,
		) {
			expectChange := func(edited []resource.ID, deleted ...string) {
				GinkgoHelper()
				files := changed(ctx)
				Expect(slices.Collect(maps.Values(files))).To(HaveExactElements(
					SatisfyAll(
						HaveField("Path", at),
						HaveField("Exists", BeTrue()),
						HaveField("Edited", Equal(edited)),
						HaveField("Deleted", Equal(deleted)),
					),
				))
				commit(files)
				Expect(tree).To(Equal(texts(ctx)))
				Expect(changed(ctx)).To(BeEmpty())
			}
			rule := createRule(ctx, new(target()))
			expectChange([]resource.ID{rule.ResourceID()})
			keepLonger(ctx, rule)
			expectChange([]resource.ID{rule.ResourceID()})
			deleteRule(ctx, rule)
			expectChange(nil, line)
		},
			Entry(
				"of a project",
				func() resource.ID { return stand.ResourceID() },
				root+"project.json",
				"project.json:retention",
			),
			Entry(
				"of a folder",
				func() resource.ID { return lines.ResourceID() },
				ofFolder,
				"channels/lines/folder.json:retention",
			),
			Entry(
				"of a channel",
				func() resource.ID { return feed.ResourceID() },
				channels,
				"channels/lines/channels.json:retention#feed_pt",
			),
		)

		It("Should name the rule of a channel with a new name", func(ctx SpecContext) {
			rule := createRule(ctx, new(feed.ResourceID()))
			tree = texts(ctx)
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Channel.NewWriter(tx).
					Rename(ctx, feed.Key(), "purge_pt", false)
			})
			Expect(changed(ctx)[channels]).To(SatisfyAll(
				HaveField("Edited", HaveExactElements(
					feed.ResourceID(), rule.ResourceID(),
				)),
				HaveField("Deleted", HaveExactElements(
					"channels/lines/channels.json#feed_pt",
					"channels/lines/channels.json:retention#feed_pt",
				)),
			))
		})

		It("Should find the rule of the whole Core", func(ctx SpecContext) {
			units, folder = session.Units{Global: true}, ""
			tree = texts(ctx)
			rule := createRule(ctx, nil)
			files := changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).
				To(HaveExactElements("retention.json"))
			Expect(files["retention.json"].Exists).To(BeFalse())
			commit(files)
			Expect(changed(ctx)).To(BeEmpty())
			keepLonger(ctx, rule)
			files = changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).
				To(HaveExactElements("retention.json"))
			commit(files)
			Expect(changed(ctx)).To(BeEmpty())
			deleteRule(ctx, rule)
			Expect(slices.Collect(maps.Values(changed(ctx)))).
				To(HaveExactElements(session.Compared{
					Path:    "retention.json",
					Exists:  true,
					Deleted: []string{"retention.json"},
					Remove:  []string{"retention.json"},
				}))
		})

		It("Should find a rule with another layout equal", func(ctx SpecContext) {
			createRule(ctx, new(lines.ResourceID()))
			tree = texts(ctx)
			content := jsontext.Value(tree[ofFolder])
			Expect(content.Canonicalize()).To(Succeed())
			tree[ofFolder] = string(content)
			Expect(changed(ctx)).To(BeEmpty())
		})

		It("Should keep the rule in the tree with a new name of its folder", func(
			ctx SpecContext,
		) {
			rule := createRule(ctx, new(lines.ResourceID()))
			tree = texts(ctx)
			rename(ctx, "LINES")
			keepLonger(ctx, rule)
			files := changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).
				To(ConsistOf(channels, ofFolder))
			commit(map[string]session.Compared{channels: files[channels]})
			Expect(tree[ofFolder]).To(SatisfyAll(
				ContainSubstring(`"LINES"`), ContainSubstring(`"30d"`),
			))
			files = changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).To(HaveExactElements(ofFolder))
			commit(files)
			Expect(tree).To(Equal(texts(ctx)))
		})

		It("Should keep the rule in the tree when its directory has the name", func(
			ctx SpecContext,
		) {
			createRule(ctx, new(lines.ResourceID()))
			tree = texts(ctx)
			rename(ctx, "lines")
			files := changed(ctx)
			commit(map[string]session.Compared{channels: files[channels]})
			Expect(changed(ctx)).To(BeEmpty())
			Expect(tree).To(Equal(texts(ctx)))
		})

		It("Should move the rule with a folder to another directory", func(
			ctx SpecContext,
		) {
			createRule(ctx, new(lines.ResourceID()))
			tree = texts(ctx)
			rename(ctx, "Spare")
			files := changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).To(ConsistOf(
				channels, ofFolder,
				root+"channels/spare/channels.json", root+"channels/spare/folder.json",
			))
			commit(files)
			Expect(tree).To(Equal(texts(ctx)))
		})

		DescribeTable("Should stay with its folder when a new one wants its directory",
			func(ctx SpecContext, dir, name, at string) {
				createRule(ctx, new(lines.ResourceID()))
				tree = texts(ctx)
				if dir != "lines" {
					move(channels, root+"channels/"+dir+"/channels.json")
					move(ofFolder, root+"channels/"+dir+"/folder.json")
				}
				Expect(changed(ctx)).To(BeEmpty())
				before := maps.Clone(tree)
				other := c.createGroup(ctx, group.Group{
					Name:   name,
					Scope:  resource.TypeChannel,
					Parent: new(stand.ResourceID()),
				})
				c.createChannel(
					ctx, "spare_pt", telem.Float32T, other, &stand.Key, nil,
				)
				createRule(ctx, new(other.ResourceID()))
				files := changed(ctx)
				Expect(slices.Collect(maps.Keys(files))).To(ConsistOf(
					root+"channels/"+at+"/channels.json",
					root+"channels/"+at+"/folder.json",
				))
				commit(files)
				Expect(changed(ctx)).To(BeEmpty())
				for p, text := range before {
					Expect(tree).To(HaveKeyWithValue(p, text))
				}
			},
			Entry("that a person gave it", "spare", "Spare", "spare (1)"),
			Entry("that both names give", "lines", "LINES", "lines (1)"),
		)

		It("Should stay in the directory that a person named", func(ctx SpecContext) {
			rule := createRule(ctx, new(lines.ResourceID()))
			tree = texts(ctx)
			mine := root + "channels/my_lines/"
			move(channels, mine+"channels.json")
			move(ofFolder, mine+"folder.json")
			Expect(changed(ctx)).To(BeEmpty())
			keepLonger(ctx, rule)
			files := changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).
				To(HaveExactElements(mine + "folder.json"))
			commit(files)
			Expect(changed(ctx)).To(BeEmpty())
		})

		It("Should remove the file of a rule when the directory has the name", func(
			ctx SpecContext,
		) {
			rename(ctx, "lines")
			rule := createRule(ctx, new(lines.ResourceID()))
			tree = texts(ctx)
			deleteRule(ctx, rule)
			Expect(slices.Collect(maps.Values(changed(ctx)))).
				To(HaveExactElements(session.Compared{
					Path:    ofFolder,
					Exists:  true,
					Deleted: []string{"channels/lines/folder.json:retention"},
					Remove:  []string{ofFolder},
				}))
		})

		It("Should remove the rule of a folder with its last channel", func(
			ctx SpecContext,
		) {
			createRule(ctx, new(lines.ResourceID()))
			tree = texts(ctx)
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Channel.NewWriter(tx).Delete(ctx, feed.Key(), false)
			})
			files := changed(ctx)
			Expect(slices.Collect(maps.Keys(files))).
				To(ConsistOf(channels, ofFolder))
			commit(files)
			Expect(tree).To(Equal(texts(ctx)))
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

	Describe("A device", func() {
		const plc = root + "devices/plc.json"
		var server modbus.Server
		BeforeEach(func(ctx SpecContext) {
			server = modbustestutil.NewServer(embeddedRack)
			server.Name, server.Project = "PLC", &stand.Key
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Modbus.Servers.NewWriter(tx).Create(ctx, &server)
			})
			commit(changed(ctx))
			Expect(changed(ctx)).To(BeEmpty())
		})

		It("Should return the text of a changed address", func(ctx SpecContext) {
			stored := tree[plc]
			Expect(stored).To(ContainSubstring("127.0.0.1"))
			tree[plc] = strings.Replace(stored, "127.0.0.1", "10.0.0.7", 1)
			Expect(
				slices.Collect(maps.Values(changed(ctx))),
			).To(HaveExactElements(session.Compared{
				Path:   plc,
				File:   file(ctx, modbus.ResourceID(server.Key)),
				Exists: true,
				Edited: []resource.ID{modbus.ResourceID(server.Key)},
				Write:  map[string]string{plc: stored},
			}))
		})

		It("Should remove the file of a deleted one", func(ctx SpecContext) {
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Modbus.Servers.NewWriter(tx).Delete(ctx, server.Key)
			})
			files := changed(ctx)
			Expect(files).To(HaveLen(1))
			Expect(files[plc].Remove).To(HaveExactElements(plc))
		})
	})
})
