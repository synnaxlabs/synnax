// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit_test

import (
	"context"
	"maps"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func all(resource.ID) bool { return true }

// except allows each record but id.
func except(id resource.ID) func(resource.ID) bool {
	return func(other resource.ID) bool { return other != id }
}

var _ = Describe("The changes of the Core", func() {
	const (
		folder = "projects/rig"
		events = folder + "/logs/events.json"
		alarms = folder + "/logs/alarms.json"
	)
	var (
		e          *env
		svc        *unit.Service
		repository testutil.Repository
		ana        user.User
		rig        project.Project
		record     log.Log
	)
	createProject := func(ctx context.Context, name string) project.Project {
		GinkgoHelper()
		p := project.Project{Name: name}
		e.write(ctx, func(tx gorp.Tx) error {
			return e.Project.NewWriter(tx).Create(ctx, &p)
		})
		return p
	}
	createLog := func(ctx context.Context, name string, in *group.Key) log.Log {
		GinkgoHelper()
		l := defaults.Fill(log.Log{Name: name, Project: &rig.Key, Group: in})
		e.write(ctx, func(tx gorp.Tx) error {
			return e.Log.NewWriter(tx).Create(ctx, &l)
		})
		return l
	}
	// edit changes the record in the Core.
	edit := func(ctx context.Context) {
		GinkgoHelper()
		e.write(ctx, func(tx gorp.Tx) error {
			_, err := e.Log.NewWriter(tx).Apply(
				ctx, record.Key, log.NewSetTimestampsHiddenAction(
					log.SetTimestampsHiddenPayload{TimestampsHidden: true},
				),
			)
			return err
		})
	}
	remove := func(ctx context.Context) {
		GinkgoHelper()
		e.write(ctx, func(tx gorp.Tx) error {
			return e.Log.NewWriter(tx).Delete(ctx, record.Key)
		})
	}
	tryCommit := func(
		ctx context.Context,
		c unit.Commit,
		allowed func(resource.ID) bool,
	) (hash git.Hash, err error) {
		GinkgoHelper()
		followed := MustSucceed(e.GitRemote.Followed(ctx))
		err = e.db.WithTx(ctx, func(tx gorp.Tx) error {
			hash, err = svc.Commit(ctx, tx, followed, c, allowed)
			return err
		})
		return hash, err
	}
	// ofRig is a commit of the project Rig by Ana.
	ofRig := func(paths ...string) unit.Commit {
		return unit.Commit{
			Project: &rig.Key, User: ana.Key, Paths: paths, Message: "Change the rig",
		}
	}
	ofGlobal := func(paths ...string) unit.Commit {
		return unit.Commit{User: ana.Key, Paths: paths, Message: "Change the colors"}
	}
	commit := func(ctx context.Context, paths ...string) git.Hash {
		GinkgoHelper()
		return MustSucceed(tryCommit(ctx, ofRig(paths...), all))
	}
	// push pushes and returns the commit that the branch took.
	push := func(ctx context.Context) git.Hash {
		GinkgoHelper()
		p := MustSucceed(svc.Push(ctx, ana.Key))
		to := repository.Git(nil, "rev-parse", "main")
		Expect(p).To(Equal(remote.Push{Variant: remote.PushedPush{Commit: to}}))
		return to
	}
	// theirs commits what change makes of the files on the host, and lets the Core
	// fetch
	// it. Call it once.
	theirs := func(ctx context.Context, change func(files)) {
		GinkgoHelper()
		r := e.Git.NewReader(e.db)
		on := MustSucceed(r.Files(ctx, MustSucceed(r.RemoteHead(ctx, "main")), ""))
		change(on)
		to := repository.Commit(on)
		stop := StartRun(e.GitRemote.Run)
		Eventually(ctx, func(g Gomega) {
			g.Expect(r.RemoteHead(ctx, "main")).To(Equal(to))
		}).Should(Succeed())
		stop()
	}
	createGroup := func(ctx context.Context, name string) group.Group {
		GinkgoHelper()
		g := group.Group{Name: name, Parent: new(rig.ResourceID())}
		e.write(ctx, func(tx gorp.Tx) error {
			return e.Group.NewWriter(tx).Create(ctx, &g)
		})
		return g
	}
	// changes returns the changed files of the project Rig for a person whom allowed
	// lets see a record.
	changes := func(
		ctx context.Context,
		allowed func(resource.ID) bool,
	) []unit.FileChange {
		GinkgoHelper()
		for _, c := range MustSucceed(svc.Changes(ctx, allowed)) {
			if c.Project != nil && *c.Project == rig.Key {
				return c.Files
			}
		}
		return nil
	}
	changeOf := func(p string, kind unit.ChangeKind, records ...resource.ID) unit.FileChange {
		return unit.FileChange{Path: p, Kind: kind, Records: records}
	}
	virtual := func(name string) channel.Channel {
		return channel.Channel{
			Name: name, DataType: telem.Float64T, Virtual: true, Project: &rig.Key,
		}
	}
	// inGit returns the files at a commit of the Core.
	inGit := func(ctx context.Context, hash git.Hash) files {
		GinkgoHelper()
		return MustSucceed(e.Git.NewReader(e.db).Files(ctx, hash, ""))
	}
	// plan plans an apply of the project Rig at hash.
	plan := func(ctx context.Context, hash git.Hash) session.UnitResult {
		GinkgoHelper()
		read := MustSucceed(e.Applier.Read(ctx, session.Unit{
			Path: folder, Project: &rig.Key, Commit: hash,
			Files: lo.PickBy(inGit(ctx, hash), func(at, _ string) bool {
				return strings.HasPrefix(at, folder+"/")
			}),
		}))
		var res session.UnitResult
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			res, err = e.Applier.Plan(ctx, tx, read, session.UnitOptions{})
			return err
		})).To(Succeed())
		return res
	}
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx)
		svc = e.open()
		repository = testutil.NewRepository()
		ana = e.user(ctx, "Ana Ruiz")
		rig = createProject(ctx, "Rig")
		record = createLog(ctx, "Events", nil)
		e.connect(ctx, repository, "")
	})

	Describe("Changes", func() {
		It("Should list every file for an empty repository", func(ctx SpecContext) {
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{
				changeOf(events, unit.ChangeKindAdded, record.ResourceID()),
				changeOf(
					folder+"/project.json",
					unit.ChangeKindAdded,
					rig.ResourceID(),
				),
			}))
		})

		It("Should list nothing after a commit and after its push", func(
			ctx SpecContext,
		) {
			commit(ctx)
			Expect(changes(ctx, all)).To(BeEmpty())
			push(ctx)
			Expect(changes(ctx, all)).To(BeEmpty())
		})

		It("Should list what the Core changed since", func(ctx SpecContext) {
			commit(ctx)
			push(ctx)
			edit(ctx)
			added := createLog(ctx, "Alarms", nil)
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{
				changeOf(alarms, unit.ChangeKindAdded, added.ResourceID()),
				changeOf(events, unit.ChangeKindChanged, record.ResourceID()),
			}))
			remove(ctx)
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{
				changeOf(alarms, unit.ChangeKindAdded, added.ResourceID()),
				changeOf(events, unit.ChangeKindRemoved),
			}))
		})

		It("Should not list what only Git changed", func(ctx SpecContext) {
			commit(ctx)
			push(ctx)
			theirs(ctx, func(f files) {
				f[events] = strings.Replace(f[events], "false", "true", 1)
			})
			Expect(changes(ctx, all)).To(BeEmpty())
		})

		It("Should mark a file that both changed", func(ctx SpecContext) {
			commit(ctx)
			push(ctx)
			alarm := createLog(ctx, "Alarms", nil)
			commit(ctx)
			push(ctx)
			theirs(ctx, func(f files) {
				f[events] = strings.Replace(f[events], "Events", "Feed", 1)
			})
			edit(ctx)
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Log.NewWriter(tx).Delete(ctx, alarm.Key)
			})
			conflict := changeOf(events, unit.ChangeKindChanged, record.ResourceID())
			conflict.Conflict = true
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{
				changeOf(alarms, unit.ChangeKindRemoved), conflict,
			}))
		})

		It("Should list a change that a commit took and the Core took back", func(
			ctx SpecContext,
		) {
			commit(ctx)
			push(ctx)
			edit(ctx)
			commit(ctx)
			e.write(ctx, func(tx gorp.Tx) error {
				_, err := e.Log.NewWriter(tx).Apply(
					ctx, record.Key, log.NewSetTimestampsHiddenAction(
						log.SetTimestampsHiddenPayload{},
					),
				)
				return err
			})
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{
				changeOf(events, unit.ChangeKindChanged, record.ResourceID()),
			}))
		})

		It("Should list nothing when both have a commit to another file", func(
			ctx SpecContext,
		) {
			createLog(ctx, "Alarms", nil)
			commit(ctx)
			push(ctx)
			edit(ctx)
			commit(ctx)
			theirs(ctx, func(f files) {
				f[alarms] = strings.Replace(f[alarms], "false", "true", 1)
			})
			Expect(changes(ctx, all)).To(BeEmpty())
		})

		It("Should not list a file that a commit before the push removed", func(
			ctx SpecContext,
		) {
			createLog(ctx, "Alarms", nil)
			commit(ctx)
			push(ctx)
			remove(ctx)
			commit(ctx, events)
			theirs(ctx, func(f files) {
				f[alarms] = strings.Replace(f[alarms], "false", "true", 1)
			})
			Expect(changes(ctx, all)).To(BeEmpty())
		})

		// A push then sends the commits of the Core to a branch of their own, and that
		// branch does not have the change to the alarms.
		It("Should compare with the own commits when both changed one file", func(
			ctx SpecContext,
		) {
			alarm := createLog(ctx, "Alarms", nil)
			commit(ctx)
			push(ctx)
			edit(ctx)
			commit(ctx)
			theirs(ctx, func(f files) {
				f[events] = strings.Replace(f[events], "Events", "Feed", 1)
				f[alarms] = strings.Replace(f[alarms], "false", "true", 1)
			})
			Expect(changes(ctx, all)).To(BeEmpty())
			record = alarm
			edit(ctx)
			conflict := changeOf(alarms, unit.ChangeKindChanged, alarm.ResourceID())
			conflict.Conflict = true
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{conflict}))
		})

		It("Should mark a change when the Core lacks the last applied commit", func(
			ctx SpecContext,
		) {
			commit(ctx)
			push(ctx)
			e.apply(ctx, &rig.Key, strings.Repeat("a", 40), folder)
			Expect(changes(ctx, all)).To(BeEmpty())
			edit(ctx)
			conflict := changeOf(events, unit.ChangeKindChanged, record.ResourceID())
			conflict.Conflict = true
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{conflict}))
		})

		It("Should mark a file that differs before the first commit", func(
			ctx SpecContext,
		) {
			theirs := make(files)
			written, _ := MustSucceed2(e.Applier.Export(ctx, e.db, session.Units{
				Projects: []project.Key{rig.Key},
			}, nil))
			for _, f := range written {
				theirs[f.Path] = MustSucceed(f.Content())
			}
			theirs[events] = strings.Replace(theirs[events], "false", "true", 1)
			repository.Commit(theirs)
			conflict := changeOf(events, unit.ChangeKindChanged, record.ResourceID())
			conflict.Conflict = true
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{conflict}))
			Expect(tryCommit(ctx, ofRig(), all)).Error().
				To(MatchError(ContainSubstring("pull first")))
		})

		It("Should refuse a tree of a newer format", func(ctx SpecContext) {
			repository.Commit(files{"synnax.json": `{"format": 1000}`})
			Expect(svc.Changes(ctx, all)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("synnax.json")),
			))
		})

		It("Should list the Global records first", func(ctx SpecContext) {
			g := color.Named{Name: "Hot"}
			commit(ctx)
			MustSucceed(tryCommit(ctx, ofGlobal(), all))
			push(ctx)
			Expect(svc.Changes(ctx, all)).To(BeEmpty())
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Color.NewWriter(tx).Create(ctx, &g)
			})
			edit(ctx)
			Expect(svc.Changes(ctx, all)).To(HaveExactElements(
				MatchFields(IgnoreExtras, Fields{
					"Project": BeNil(),
					"Files": ConsistOf(
						HaveField("Records", ConsistOf(g.ResourceID())),
					),
				}),
				unit.Changes{Project: &rig.Key, Files: []unit.FileChange{
					changeOf(events, unit.ChangeKindChanged, record.ResourceID()),
				}},
			))
		})

		It("Should list the projects by their names", func(ctx SpecContext) {
			want := []project.Key{rig.Key}
			for _, name := range []string{"Pump", "Heater", "Chiller", "Bench"} {
				want = append([]project.Key{createProject(ctx, name).Key}, want...)
			}
			got := MustSucceed(svc.Changes(ctx, all))
			Expect(lo.FilterMap(got, func(c unit.Changes, _ int) (project.Key, bool) {
				return lo.FromPtr(c.Project), c.Project != nil
			})).To(Equal(want))
		})

		It("Should leave out what the person cannot retrieve", func(ctx SpecContext) {
			feed := createGroup(ctx, "Feed")
			commit(ctx)
			push(ctx)
			edit(ctx)
			grouped := createLog(ctx, "Alarms", &feed.Key)
			Expect(changes(ctx, all)).To(HaveLen(2))
			Expect(changes(ctx, except(record.ResourceID()))).
				To(HaveExactElements(HaveField(
					"Records", Equal([]resource.ID{grouped.ResourceID()}),
				)))
			Expect(changes(ctx, except(feed.ResourceID()))).
				To(HaveExactElements(HaveField(
					"Records", Equal([]resource.ID{record.ResourceID()}),
				)))
			Expect(changes(ctx, except(rig.ResourceID()))).To(BeEmpty())
		})

		DescribeTable(
			"Should leave out a file with a link that the person cannot retrieve",
			func(ctx SpecContext, hidden func(channel.Channel, group.Group) resource.ID) {
				sensors := group.Group{
					Name: "Sensors", Parent: new(rig.ResourceID()),
					Scope: resource.TypeChannel,
				}
				feed := virtual("feed_pt")
				e.write(ctx, func(tx gorp.Tx) error {
					if err := e.Group.NewWriter(tx).Create(ctx, &sensors); err != nil {
						return err
					}
					w := e.Channel.NewWriter(tx)
					if err := w.Create(ctx, &feed); err != nil {
						return err
					}
					if err := w.SetGroup(ctx, &sensors.Key, feed.Key()); err != nil {
						return err
					}
					_, err := e.Log.NewWriter(tx).Apply(
						ctx, record.Key, log.NewAddChannelAction(
							log.AddChannelPayload{Channel: feed.Key()},
						),
					)
					return err
				})
				allowed := except(hidden(feed, sensors))
				Expect(inGit(ctx, commit(ctx))).
					To(HaveKeyWithValue(events, ContainSubstring("Sensors.feed_pt")))
				Expect(changes(ctx, allowed)).To(BeEmpty())
				edit(ctx)
				Expect(
					changes(ctx, all),
				).To(HaveExactElements(HaveField("Path", events)))
				Expect(changes(ctx, allowed)).To(BeEmpty())
				Expect(tryCommit(ctx, ofRig(events), allowed)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(events+" links to a record")),
				))
			},
			Entry("to a channel", func(c channel.Channel, _ group.Group) resource.ID {
				return c.ResourceID()
			}),
			Entry("to a channel in a hidden folder", func(
				_ channel.Channel, g group.Group,
			) resource.ID {
				return g.ResourceID()
			}),
		)

		It("Should keep the folder and the file names of a person", func(
			ctx SpecContext,
		) {
			commit(ctx)
			push(ctx)
			theirs(ctx, func(f files) {
				for p, text := range maps.Clone(f) {
					if name, ok := strings.CutPrefix(p, folder); ok {
						f["projects/test stand"+name] = text
						delete(f, p)
					}
				}
			})
			Expect(changes(ctx, all)).To(BeEmpty())
			edit(ctx)
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{changeOf(
				"projects/test stand/logs/events.json",
				unit.ChangeKindChanged,
				record.ResourceID(),
			)}))
		})

		It("Should fetch a branch that no fetch brought yet", func(ctx SpecContext) {
			repository.Commit(files{"synnax.json": `{"format": 1}`})
			Expect(e.Git.NewReader(e.db).RemoteHead(ctx, "main")).
				Error().To(MatchError(query.ErrNotFound))
			Expect(changes(ctx, all)).To(HaveLen(2))
			Expect(e.Git.NewReader(e.db).RemoteHead(ctx, "main")).
				To(Equal(repository.Git(nil, "rev-parse", "main")))
		})

		It("Should return an error when the Core has no remote", func(ctx SpecContext) {
			e.write(ctx, func(tx gorp.Tx) error {
				var r remote.Remote
				if err := e.GitRemote.NewRetrieve().
					Entry(&r).
					Exec(ctx, tx); err != nil {
					return err
				}
				return e.GitRemote.NewWriter(tx).Delete(ctx, r.Key)
			})
			Expect(svc.Changes(ctx, all)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Commit", func() {
		head := func(ctx context.Context) git.Hash {
			GinkgoHelper()
			return MustSucceed(e.Git.NewReader(e.db).Head(ctx, "main"))
		}
		It("Should start a repository with what an apply needs", func(ctx SpecContext) {
			hash := commit(ctx)
			Expect(head(ctx)).To(Equal(hash))
			Expect(inGit(ctx, hash)).To(SatisfyAll(
				HaveLen(3),
				HaveKey("synnax.json"),
				HaveKeyWithValue(
					folder+"/project.json", ContainSubstring(`"name": "Rig"`),
				),
				HaveKeyWithValue(events, ContainSubstring(`"name": "Events"`)),
			))
			c := MustSucceed(e.Git.NewReader(e.db).Retrieve(ctx, hash))
			Expect(c.Author.Name).To(Equal("Ana Ruiz"))
			Expect(c.Message).To(Equal("Change the rig"))
		})

		It("Should commit only the given files", func(ctx SpecContext) {
			first := inGit(ctx, commit(ctx))
			edit(ctx)
			createLog(ctx, "Alarms", nil)
			next := inGit(ctx, commit(ctx, alarms))
			Expect(next).To(HaveKey(alarms))
			delete(next, alarms)
			Expect(next).To(Equal(first))
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{
				changeOf(events, unit.ChangeKindChanged, record.ResourceID()),
			}))
		})

		It("Should remove a file only by its path", func(ctx SpecContext) {
			commit(ctx)
			createLog(ctx, "Alarms", nil)
			remove(ctx)
			hash := commit(ctx)
			Expect(inGit(ctx, hash)).To(SatisfyAll(HaveKey(alarms), HaveKey(events)))
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{
				changeOf(events, unit.ChangeKindRemoved),
			}))
			Expect(inGit(ctx, commit(ctx, events))).
				To(SatisfyAll(HaveKey(alarms), Not(HaveKey(events))))
			Expect(changes(ctx, all)).To(BeEmpty())
		})

		It("Should remove the name of a folder with its last file", func(
			ctx SpecContext,
		) {
			const dir = folder + "/logs/feed line/"
			feed := createGroup(ctx, "Feed line")
			valves := createLog(ctx, "Valves", &feed.Key)
			pumps := createLog(ctx, "Pumps", &feed.Key)
			Expect(inGit(ctx, commit(ctx))).To(HaveKey(dir + "folder.json"))
			for _, key := range []log.Key{valves.Key, pumps.Key} {
				e.write(ctx, func(tx gorp.Tx) error {
					return e.Log.NewWriter(tx).Delete(ctx, key)
				})
			}
			Expect(inGit(ctx, commit(ctx, dir+"valves.json"))).
				To(HaveKey(dir + "folder.json"))
			Expect(inGit(ctx, commit(ctx, dir+"pumps.json"))).
				ToNot(HaveKey(HavePrefix(dir)))
		})

		It("Should keep the change of a colleague to another file", func(
			ctx SpecContext,
		) {
			createLog(ctx, "Alarms", nil)
			commit(ctx)
			push(ctx)
			var changed string
			theirs(ctx, func(f files) {
				changed = strings.Replace(f[alarms], "false", "true", 1)
				Expect(changed).ToNot(Equal(f[alarms]))
				f[alarms] = changed
			})
			edit(ctx)
			Expect(inGit(ctx, commit(ctx))).To(HaveKeyWithValue(alarms, changed))
			to := push(ctx)
			Expect(repository.Git(nil, "show", to+":"+events)).
				To(ContainSubstring("true"))
			Expect(repository.Git(nil, "show", to+":"+alarms)).
				To(Equal(strings.TrimSpace(changed)))
		})

		It("Should name each file in conflict and commit nothing", func(
			ctx SpecContext,
		) {
			alarm := createLog(ctx, "Alarms", nil)
			commit(ctx)
			push(ctx)
			theirs(ctx, func(f files) {
				for _, p := range []string{events, alarms} {
					f[p] = strings.Replace(f[p], `"channels": []`, `"channels": [ ]`, 1)
				}
				Expect(f[events]).To(ContainSubstring("[ ]"))
			})
			edit(ctx)
			e.write(ctx, func(tx gorp.Tx) error {
				_, err := e.Log.NewWriter(tx).Apply(
					ctx, alarm.Key, log.NewSetTimestampsHiddenAction(
						log.SetTimestampsHiddenPayload{TimestampsHidden: true},
					),
				)
				return err
			})
			createLog(ctx, "Spare", nil)
			before := head(ctx)
			Expect(tryCommit(ctx, ofRig(), all)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("pull first")),
				MatchError(ContainSubstring(alarms+", "+events)),
			))
			Expect(head(ctx)).To(Equal(before))
			// The rest of the changes can go without them.
			Expect(inGit(ctx, commit(ctx, folder+"/logs/spare.json"))).
				To(HaveKey(folder + "/logs/spare.json"))
		})

		It(
			"Should commit what an apply finds equal to the Core",
			func(ctx SpecContext) {
				feed := createGroup(ctx, "Feed line")
				createLog(ctx, "Valves / old", &feed.Key)
				c := virtual("feed_pt")
				program := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: "Start", Project: &rig.Key, Source: arc.Source{
						Variant: arc.TextSource{Text: text.Text{Raw: "a := 1\n"}},
					},
				}}}
				e.write(ctx, func(tx gorp.Tx) error {
					return errors.Join(
						e.Channel.NewWriter(tx).Create(ctx, &c),
						e.Arc.NewWriter(tx).Create(ctx, &program),
					)
				})
				hash := commit(ctx)
				Expect(inGit(ctx, hash)).To(HaveLen(8))
				Expect(plan(ctx, hash).Lines).To(BeEmpty())
				Expect(changes(ctx, all)).To(BeEmpty())
			},
		)

		It("Should keep a moved channel in its old file without that path", func(
			ctx SpecContext,
		) {
			sensors := group.Group{
				Name: "Sensors", Parent: new(rig.ResourceID()),
				Scope: resource.TypeChannel,
			}
			moved, stays := virtual("feed_pt"), virtual("feed_tc")
			e.write(ctx, func(tx gorp.Tx) error {
				w := e.Channel.NewWriter(tx)
				return errors.Join(
					e.Group.NewWriter(tx).Create(ctx, &sensors),
					w.Create(ctx, &moved),
					w.Create(ctx, &stays),
				)
			})
			commit(ctx)
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Channel.NewWriter(tx).SetGroup(ctx, &sensors.Key, moved.Key())
			})
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{
				changeOf(
					folder+"/channels/channels.json", unit.ChangeKindChanged,
					stays.ResourceID(),
				),
				changeOf(
					folder+"/channels/sensors/channels.json", unit.ChangeKindAdded,
					moved.ResourceID(),
				),
			}))
			half := plan(ctx, commit(ctx, folder+"/channels/sensors/channels.json"))
			Expect(half.Lines).To(HaveExactElements(SatisfyAll(
				HaveField("Path", "channels/channels.json#feed_pt"),
				HaveField("Change", impact.UnitChangeCreate),
			)))
			Expect(plan(ctx, commit(ctx)).Lines).To(BeEmpty())
		})

		Describe("The retention rule of a folder", func() {
			const (
				channels = folder + "/channels/sensors/channels.json"
				ofFolder = folder + "/channels/sensors/folder.json"
			)
			var (
				sensors group.Group
				feed    channel.Channel
			)
			createRule := func(ctx SpecContext) retention.Rule {
				GinkgoHelper()
				r := retention.Rule{
					Target: new(sensors.ResourceID()), Keep: new(30 * telem.Day),
				}
				e.write(ctx, func(tx gorp.Tx) error {
					return e.Retention.NewWriter(tx).Create(ctx, &r)
				})
				return r
			}
			deleteRule := func(ctx SpecContext, r retention.Rule) {
				GinkgoHelper()
				e.write(ctx, func(tx gorp.Tx) error {
					return e.Retention.NewWriter(tx).Delete(ctx, r.Key)
				})
			}
			deleteFeed := func(ctx SpecContext) {
				GinkgoHelper()
				e.write(ctx, func(tx gorp.Tx) error {
					return e.Channel.NewWriter(tx).Delete(ctx, feed.Key(), false)
				})
			}
			BeforeEach(func(ctx SpecContext) {
				commit(ctx)
				sensors = group.Group{
					Name: "Sensors", Parent: new(rig.ResourceID()),
					Scope: resource.TypeChannel,
				}
				feed = virtual("feed_pt")
				e.write(ctx, func(tx gorp.Tx) error {
					w := e.Channel.NewWriter(tx)
					return errors.Join(
						e.Group.NewWriter(tx).Create(ctx, &sensors),
						w.Create(ctx, &feed),
						w.SetGroup(ctx, &sensors.Key, feed.Key()),
					)
				})
			})

			It("Should go with the new name of the folder", func(ctx SpecContext) {
				commit(ctx)
				createRule(ctx)
				e.write(ctx, func(tx gorp.Tx) error {
					return e.Group.NewWriter(tx).Rename(ctx, sensors.Key, "SENSORS")
				})
				hash := commit(ctx)
				Expect(inGit(ctx, hash)).To(HaveKeyWithValue(ofFolder, SatisfyAll(
					ContainSubstring(`"SENSORS"`), ContainSubstring(`"30d"`),
				)))
				Expect(plan(ctx, hash).Lines).To(BeEmpty())
			})

			It("Should need a channel of the folder in Git", func(ctx SpecContext) {
				createRule(ctx)
				Expect(tryCommit(ctx, ofRig(ofFolder), all)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						ofFolder+" needs a file of a channel in its folder too",
					)),
				))
				hash := commit(ctx, ofFolder, channels)
				Expect(plan(ctx, hash).Lines).To(BeEmpty())
			})

			It("Should go with the last channel of the folder", func(ctx SpecContext) {
				createRule(ctx)
				commit(ctx)
				deleteFeed(ctx)
				Expect(inGit(ctx, commit(ctx, channels))).
					ToNot(HaveKey(HavePrefix(folder + "/channels/")))
			})

			It("Should go with the last channel beside a README", func(
				ctx SpecContext,
			) {
				readme := folder + "/channels/sensors/README.md"
				createRule(ctx)
				commit(ctx)
				push(ctx)
				theirs(ctx, func(on files) { on[readme] = "# Sensors" })
				deleteFeed(ctx)
				Expect(inGit(ctx, commit(ctx, channels))).
					To(SatisfyAll(HaveKey(readme), Not(HaveKey(ofFolder))))
			})

			It("Should leave the name of the folder", func(ctx SpecContext) {
				rule := createRule(ctx)
				commit(ctx)
				deleteRule(ctx, rule)
				Expect(changes(ctx, all)).To(HaveExactElements(
					changeOf(ofFolder, unit.ChangeKindChanged),
				))
				Expect(
					inGit(ctx, commit(ctx)),
				).To(HaveKeyWithValue(ofFolder, SatisfyAll(
					ContainSubstring(`"Sensors"`), Not(ContainSubstring("retention")),
				)))
			})

			It("Should go with a name that the directory has", func(ctx SpecContext) {
				rule := createRule(ctx)
				commit(ctx)
				e.write(ctx, func(tx gorp.Tx) error {
					return e.Group.NewWriter(tx).Rename(ctx, sensors.Key, "sensors")
				})
				deleteRule(ctx, rule)
				hash := commit(ctx, channels, ofFolder)
				Expect(inGit(ctx, hash)).ToNot(HaveKey(ofFolder))
				Expect(plan(ctx, hash).Lines).To(BeEmpty())
			})
		})

		It("Should keep the folder of a renamed project", func(ctx SpecContext) {
			commit(ctx)
			push(ctx)
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Project.NewWriter(tx).Rename(ctx, rig.Key, "Test stand")
			})
			Expect(changes(ctx, all)).To(Equal([]unit.FileChange{changeOf(
				folder+"/project.json", unit.ChangeKindChanged, rig.ResourceID(),
			)}))
			Expect(inGit(ctx, commit(ctx))).To(SatisfyAll(
				HaveLen(3),
				HaveKeyWithValue(
					folder+"/project.json", ContainSubstring(`"name": "Test stand"`),
				),
			))
			Expect(changes(ctx, all)).To(BeEmpty())
		})

		It("Should give a second project a folder of its own", func(ctx SpecContext) {
			commit(ctx)
			push(ctx)
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Project.NewWriter(tx).Rename(ctx, rig.Key, "Test stand")
			})
			other := createProject(ctx, "Rig")
			c := ofRig()
			c.Project = &other.Key
			Expect(tryCommit(ctx, c, all)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					`projects/rig/project.json in Git also names a project "Rig"`,
				)),
			))
			commit(ctx)
			Expect(inGit(ctx, MustSucceed(tryCommit(ctx, c, all)))).To(SatisfyAll(
				HaveKeyWithValue(
					folder+"/project.json", ContainSubstring(`"name": "Test stand"`),
				),
				HaveKeyWithValue(
					"projects/rig (1)/project.json", ContainSubstring(`"name": "Rig"`),
				),
			))
		})

		It("Should give a project a folder that differs in more than case", func(
			ctx SpecContext,
		) {
			repository.Commit(files{
				"synnax.json":               `{"format": 1}`,
				"projects/RIG/project.json": `{"name": "Other"}`,
			})
			Expect(inGit(ctx, commit(ctx))).
				To(HaveKey("projects/rig (1)/project.json"))
		})

		It("Should return the head when nothing changed", func(ctx SpecContext) {
			hash := commit(ctx)
			Expect(commit(ctx)).To(Equal(hash))
		})

		It("Should commit nothing for an empty list of paths", func(ctx SpecContext) {
			hash := commit(ctx, events)
			Expect(commit(ctx, []string{}...)).To(Equal(hash))
		})

		It("Should make no first commit for an empty list of paths", func(
			ctx SpecContext,
		) {
			Expect(tryCommit(ctx, ofRig([]string{}...), all)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the first commit needs a file")),
			))
			Expect(e.Git.NewReader(e.db).Heads(ctx)).To(BeEmpty())
		})

		It("Should refuse a path with no change", func(ctx SpecContext) {
			commit(ctx)
			Expect(tryCommit(ctx, ofRig(events), all)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(events+" has no change to commit")),
			))
		})

		It("Should refuse a commit with no message", func(ctx SpecContext) {
			c := ofRig()
			c.Message = " "
			Expect(tryCommit(ctx, c, all)).Error().
				To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a file that the person cannot retrieve", func(
			ctx SpecContext,
		) {
			var denied resource.DeniedError
			_, err := tryCommit(ctx, ofRig(), except(record.ResourceID()))
			Expect(errors.As(err, &denied)).To(BeTrue())
			Expect(denied.Refused).To(Equal(record.ResourceID()))
			Expect(e.Git.NewReader(e.db).Heads(ctx)).To(BeEmpty())
			Expect(tryCommit(
				ctx, ofRig(folder+"/project.json"), except(record.ResourceID()),
			)).ToNot(BeEmpty())
		})

		It("Should refuse a unit and a user that do not exist", func(ctx SpecContext) {
			c := ofRig()
			c.Project = new(uuid.New())
			Expect(tryCommit(ctx, c, all)).Error().To(MatchError(query.ErrNotFound))
			c = ofRig()
			c.User = uuid.New()
			Expect(tryCommit(ctx, c, all)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should work in the folder of the remote", func(ctx SpecContext) {
			e.write(ctx, func(tx gorp.Tx) error {
				var r remote.Remote
				if err := e.GitRemote.NewRetrieve().
					Entry(&r).
					Exec(ctx, tx); err != nil {
					return err
				}
				return e.GitRemote.NewWriter(tx).Apply(
					ctx, r.Key, remote.NewSetAction(remote.SetPayload{
						Path: []string{"folder"}, Value: "synnax/config",
					}),
				)
			})
			Expect(inGit(ctx, commit(ctx))).To(HaveKey("synnax/config/" + events))
			push(ctx)
			Expect(changes(ctx, all)).To(BeEmpty())
		})

		It("Should return an error when the remote changed meanwhile", func(
			ctx SpecContext,
		) {
			followed := MustSucceed(e.GitRemote.Followed(ctx))
			followed.Remote.Branch = "stand_3"
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Commit(ctx, tx, followed, ofRig(), all)
				return err
			})).To(MatchError(git.ErrMoved))
		})
	})

	Describe("Restore", func() {
		var first git.Hash
		ofFirst := func() unit.Restore {
			return unit.Restore{Project: &rig.Key, Commit: first}
		}
		// tryRestore restores r as Ana for a person whom allowed lets see a record.
		tryRestore := func(
			ctx context.Context,
			r unit.Restore,
			allowed func(resource.ID) bool,
			picks ...impact.UnitPick,
		) (restored unit.Restored, err error) {
			GinkgoHelper()
			found := MustSucceed(svc.ReadRestore(ctx, r, func(project.Key) bool {
				return true
			}))
			read := MustSucceed(e.Applier.Read(ctx, found.Unit))
			err = e.db.WithTx(ctx, func(tx gorp.Tx) error {
				restored, err = svc.Restore(
					ctx, tx, found, ana.Key, allowed,
					func() (session.UnitResult, error) {
						return e.Applier.Apply(ctx, tx, read, session.UnitOptions{
							Picks:   picks,
							Restore: true,
							Allows:  func(access.Action, resource.ID) bool { return true },
						})
					},
				)
				return err
			})
			return restored, err
		}
		restore := func(ctx context.Context, picks ...impact.UnitPick) unit.Restored {
			GinkgoHelper()
			return MustSucceed(tryRestore(ctx, ofFirst(), all, picks...))
		}
		// commitAll commits every change of the project, removed files included.
		commitAll := func(ctx context.Context) {
			GinkgoHelper()
			commit(ctx, lo.Map(
				changes(ctx, all),
				func(f unit.FileChange, _ int) string { return f.Path },
			)...)
		}
		// start pushes the project as first.
		start := func(ctx context.Context) {
			GinkgoHelper()
			commit(ctx)
			first = push(ctx)
		}
		head := func(ctx context.Context) git.Hash {
			GinkgoHelper()
			return MustSucceed(e.Git.NewReader(e.db).Head(ctx, "main"))
		}
		renameLog := func(ctx context.Context, key log.Key, name string) {
			GinkgoHelper()
			e.write(ctx, func(tx gorp.Tx) error {
				_, err := e.Log.NewWriter(tx).Apply(ctx, key, log.NewSetAction(
					log.SetPayload{Path: []string{"name"}, Value: name},
				))
				return err
			})
		}
		renamed := func(ctx context.Context, name string) {
			GinkgoHelper()
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Project.NewWriter(tx).Rename(ctx, rig.Key, name)
			})
		}

		DescribeTable("Should commit the files of the old commit after",
			func(ctx SpecContext, setUp func(context.Context) func()) {
				change := setUp(ctx)
				start(ctx)
				change()
				commitAll(ctx)
				second := push(ctx)
				Expect(inGit(ctx, second)).ToNot(Equal(inGit(ctx, first)))
				restored := restore(ctx)
				Expect(restored.Commit).ToNot(BeEmpty())
				Expect(inGit(ctx, restored.Commit)).To(Equal(inGit(ctx, first)))
				Expect(restored.LostEdits).To(BeZero())
				Expect(changes(ctx, all)).To(BeEmpty())
				Expect(plan(ctx, first).Lines).To(BeEmpty())
			},
			Entry("a change of a record", func(ctx context.Context) func() {
				return func() { edit(ctx) }
			}),
			Entry("a new record", func(ctx context.Context) func() {
				return func() { createLog(ctx, "Alarms", nil) }
			}),
			Entry("a delete of a record", func(ctx context.Context) func() {
				return func() { remove(ctx) }
			}),
			Entry("a new name of a record", func(ctx context.Context) func() {
				return func() {
					renameLog(ctx, record.Key, "Feed")
				}
			}),
			Entry("a new name of a folder", func(ctx context.Context) func() {
				feed := createGroup(ctx, "Feed")
				createLog(ctx, "Alarms", &feed.Key)
				return func() {
					e.write(ctx, func(tx gorp.Tx) error {
						return e.Group.NewWriter(tx).Rename(ctx, feed.Key, "Purge line")
					})
				}
			}),
			Entry("a new name of the project", func(ctx context.Context) func() {
				return func() { renamed(ctx, "Test stand") }
			}),
			Entry("a delete of one record in a list", func(ctx context.Context) func() {
				gone, stays := virtual("feed_pt"), virtual("feed_tc")
				e.write(ctx, func(tx gorp.Tx) error {
					w := e.Channel.NewWriter(tx)
					return errors.Join(w.Create(ctx, &gone), w.Create(ctx, &stays))
				})
				return func() {
					e.write(ctx, func(tx gorp.Tx) error {
						return e.Channel.NewWriter(tx).Delete(ctx, gone.Key(), false)
					})
				}
			}),
			Entry("a new record with a file of text", func(ctx context.Context) func() {
				return func() {
					program := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
						Name: "Start", Project: &rig.Key, Source: arc.Source{
							Variant: arc.TextSource{Text: text.Text{Raw: "a := 1\n"}},
						},
					}}}
					e.write(ctx, func(tx gorp.Tx) error {
						return e.Arc.NewWriter(tx).Create(ctx, &program)
					})
				}
			}),
		)

		It("Should name the project, the old commit, and the author", func(
			ctx SpecContext,
		) {
			start(ctx)
			renamed(ctx, "Test stand")
			commit(ctx)
			hash := restore(ctx).Commit
			Expect(e.Git.NewReader(e.db).Retrieve(ctx, hash)).To(SatisfyAll(
				HaveField("Message", ContainSubstring("Restored Rig from "+first[:10])),
				HaveField("Author", HaveField("Name", "Ana Ruiz")),
			))
			Expect(head(ctx)).To(Equal(hash))
		})

		It("Should restore the Global tier", func(ctx SpecContext) {
			hot := color.Named{Name: "Hot"}
			MustSucceed(tryCommit(ctx, ofGlobal(), all))
			first = push(ctx)
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Color.NewWriter(tx).Create(ctx, &hot)
			})
			MustSucceed(tryCommit(ctx, ofGlobal(), all))
			push(ctx)
			restored := MustSucceed(tryRestore(ctx, unit.Restore{Commit: first}, all))
			Expect(inGit(ctx, restored.Commit)).To(Equal(inGit(ctx, first)))
			Expect(e.Git.NewReader(e.db).Retrieve(ctx, restored.Commit)).To(HaveField(
				"Message", ContainSubstring("Restored the Global tier from "),
			))
		})

		It("Should count the edits that no commit holds and that it takes back", func(
			ctx SpecContext,
		) {
			start(ctx)
			edit(ctx)
			createLog(ctx, "Alarms", nil)
			restored := restore(ctx)
			Expect(restored.LostEdits).To(BeEquivalentTo(1))
			// Git holds the old file still, so there is nothing to commit.
			Expect(restored.Commit).To(BeEmpty())
			Expect(changes(ctx, all)).To(HaveExactElements(HaveField("Path", alarms)))
		})

		It("Should count a delete that no commit holds", func(ctx SpecContext) {
			start(ctx)
			remove(ctx)
			Expect(restore(ctx)).To(SatisfyAll(
				HaveField("LostEdits", BeEquivalentTo(1)),
				HaveField("Commit", BeEmpty()),
			))
			Expect(changes(ctx, all)).To(BeEmpty())
		})

		It("Should count a delete in a list that no commit holds", func(
			ctx SpecContext,
		) {
			gone, stays := virtual("feed_pt"), virtual("feed_tc")
			e.write(ctx, func(tx gorp.Tx) error {
				w := e.Channel.NewWriter(tx)
				return errors.Join(w.Create(ctx, &gone), w.Create(ctx, &stays))
			})
			start(ctx)
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Channel.NewWriter(tx).Delete(ctx, gone.Key(), false)
			})
			Expect(restore(ctx)).To(SatisfyAll(
				HaveField("LostEdits", BeEquivalentTo(1)),
				HaveField("Commit", BeEmpty()),
			))
			Expect(changes(ctx, all)).To(BeEmpty())
		})

		DescribeTable(
			"Should count a change of a retention rule that no commit holds",
			func(
				ctx SpecContext,
				change func(context.Context, retention.Writer, retention.Key) error,
			) {
				rule := retention.Rule{
					Target: new(rig.ResourceID()), Keep: new(30 * telem.Day),
				}
				e.write(ctx, func(tx gorp.Tx) error {
					return e.Retention.NewWriter(tx).Create(ctx, &rule)
				})
				start(ctx)
				e.write(ctx, func(tx gorp.Tx) error {
					return change(ctx, e.Retention.NewWriter(tx), rule.Key)
				})
				Expect(restore(ctx, impact.UnitPick{
					Path: "project.json:retention", Choice: new(impact.UnitChoiceApply),
				})).To(SatisfyAll(
					HaveField("LostEdits", BeEquivalentTo(1)),
					HaveField("Commit", BeEmpty()),
				))
				Expect(changes(ctx, all)).To(BeEmpty())
			},
			Entry("an edit", func(
				ctx context.Context, w retention.Writer, key retention.Key,
			) error {
				return w.Apply(ctx, key, retention.NewSetAction(retention.SetPayload{
					Path: []string{"keep"}, Value: 60 * telem.Day,
				}))
			}),
			Entry("a delete", func(
				ctx context.Context, w retention.Writer, key retention.Key,
			) error {
				return w.Delete(ctx, key)
			}),
		)

		It("Should not count the edits of a list that a commit holds", func(
			ctx SpecContext,
		) {
			list := lo.Map(
				[]string{"feed_pt", "feed_tc", "feed_lt", "purge_pt", "purge_tc"},
				func(name string, _ int) channel.Channel { return virtual(name) },
			)
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Channel.NewWriter(tx).CreateMany(ctx, &list)
			})
			start(ctx)
			change := func(renamed, gone channel.Channel) {
				GinkgoHelper()
				e.write(ctx, func(tx gorp.Tx) error {
					w := e.Channel.NewWriter(tx)
					return errors.Join(
						w.Rename(ctx, renamed.Key(), renamed.Name+"_2", false),
						w.Delete(ctx, gone.Key(), false),
					)
				})
			}
			change(list[0], list[1])
			commitAll(ctx)
			change(list[3], list[4])
			restored := restore(ctx)
			Expect(restored.Lines).To(HaveLen(4))
			Expect(restored.LostEdits).To(BeEquivalentTo(2))
		})

		It("Should not count an edit that a pick keeps", func(ctx SpecContext) {
			start(ctx)
			edit(ctx)
			Expect(restore(ctx, impact.UnitPick{
				Path: "logs/events.json", Choice: new(impact.UnitChoiceKeep),
			})).To(SatisfyAll(
				HaveField("LostEdits", BeZero()),
				HaveField("Commit", BeEmpty()),
			))
			Expect(changes(ctx, all)).To(HaveExactElements(HaveField("Path", events)))
		})

		It("Should keep the name that a person gave a file in Git", func(
			ctx SpecContext,
		) {
			const named = folder + "/logs/main log.json"
			start(ctx)
			theirs(ctx, func(f files) {
				f[named] = f[events]
				delete(f, events)
			})
			pulled := head(ctx)
			e.apply(ctx, &rig.Key, pulled, folder)
			edit(ctx)
			Expect(inGit(ctx, commit(ctx))).
				To(HaveKeyWithValue(named, ContainSubstring("true")))
			Expect(inGit(ctx, restore(ctx).Commit)).To(Equal(inGit(ctx, pulled)))
			Expect(changes(ctx, all)).To(BeEmpty())
		})

		It("Should leave a change of another file uncommitted", func(ctx SpecContext) {
			start(ctx)
			edit(ctx)
			commit(ctx)
			createLog(ctx, "Alarms", nil)
			restored := restore(ctx)
			Expect(inGit(ctx, restored.Commit)).To(Equal(inGit(ctx, first)))
			Expect(changes(ctx, all)).To(HaveExactElements(HaveField("Path", alarms)))
		})

		It("Should leave a change that both sides merge uncommitted", func(
			ctx SpecContext,
		) {
			alarm := createLog(ctx, "Alarms", nil)
			start(ctx)
			edit(ctx)
			commit(ctx)
			theirs(ctx, func(f files) {
				f["README.md"] = "The rig"
			})
			renameLog(ctx, alarm.Key, "Alerts")
			restored := restore(ctx, impact.UnitPick{
				Path: "logs/alarms.json", Choice: new(impact.UnitChoiceKeep),
			})
			Expect(inGit(ctx, restored.Commit)).To(Equal(lo.Assign(
				inGit(ctx, first), files{"README.md": "The rig"},
			)))
			Expect(changes(ctx, all)).To(ConsistOf(
				HaveField(
					"Path",
					alarms,
				),
				HaveField("Path", folder+"/logs/alerts.json"),
			))
		})

		It("Should not move the branch when no record changes", func(ctx SpecContext) {
			start(ctx)
			edit(ctx)
			own := commit(ctx)
			theirs(ctx, func(f files) { f["README.md"] = "The rig" })
			Expect(restore(ctx, impact.UnitPick{
				Path: "logs/events.json", Choice: new(impact.UnitChoiceKeep),
			}).Commit).To(BeEmpty())
			Expect(head(ctx)).To(Equal(own))
		})

		It("Should change nothing when Git has another change of a file", func(
			ctx SpecContext,
		) {
			start(ctx)
			edit(ctx)
			commit(ctx)
			push(ctx)
			theirs(ctx, func(f files) {
				f[events] = strings.Replace(f[events], "Events", "Feed", 1)
			})
			before := head(ctx)
			Expect(tryRestore(ctx, ofFirst(), all)).Error().
				To(MatchError(ContainSubstring("pull first")))
			Expect(head(ctx)).To(Equal(before))
			Expect(changes(ctx, all)).To(BeEmpty())
			Expect(plan(ctx, first).Lines).To(HaveLen(1))
		})

		It("Should make a project again from its folder", func(ctx SpecContext) {
			start(ctx)
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Project.NewWriter(tx).Delete(ctx, rig.Key)
			})
			restored := MustSucceed(tryRestore(ctx, unit.Restore{
				Folder: new(folder), Commit: first,
			}, all))
			// The branch has each file still.
			Expect(restored.Commit).To(BeEmpty())
			Expect(restored.Owner).ToNot(HaveValue(Equal(rig.Key)))
			rig.Key = *restored.Owner
			Expect(plan(ctx, first).Lines).To(BeEmpty())
		})

		It("Should commit each file of a deleted project that the branch lacks", func(
			ctx SpecContext,
		) {
			start(ctx)
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Project.NewWriter(tx).Delete(ctx, rig.Key)
			})
			theirs(ctx, func(f files) {
				maps.DeleteFunc(f, func(p, _ string) bool {
					return strings.HasPrefix(p, folder+"/")
				})
			})
			restored := MustSucceed(tryRestore(ctx, unit.Restore{
				Folder: new(folder), Commit: first,
			}, all))
			Expect(restored.Commit).ToNot(BeEmpty())
			Expect(inGit(ctx, restored.Commit)).To(Equal(inGit(ctx, first)))
		})

		It("Should not make a project again over another change in Git", func(
			ctx SpecContext,
		) {
			start(ctx)
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Project.NewWriter(tx).Delete(ctx, rig.Key)
			})
			theirs(ctx, func(f files) {
				changed := strings.Replace(f[events], "false", "true", 1)
				Expect(changed).ToNot(Equal(f[events]))
				f[events] = changed
			})
			before := head(ctx)
			Expect(tryRestore(ctx, unit.Restore{
				Folder: new(folder), Commit: first,
			}, all)).Error().To(MatchError(ContainSubstring("pull first")))
			Expect(head(ctx)).To(Equal(before))
			Expect(e.Project.NewRetrieve().
				Where(project.MatchNames("Rig")).
				Exists(ctx, e.db)).To(BeFalse())
		})

		It("Should leave the project that has the folder now alone", func(
			ctx SpecContext,
		) {
			start(ctx)
			renamed(ctx, "Test stand")
			commit(ctx)
			want := inGit(ctx, push(ctx))
			for p, text := range inGit(ctx, first) {
				if name, ok := strings.CutPrefix(p, folder+"/"); ok {
					want["projects/rig (1)/"+name] = text
				}
			}
			restored := MustSucceed(tryRestore(ctx, unit.Restore{
				Folder: new(folder), Commit: first,
			}, all))
			Expect(restored.Owner).ToNot(HaveValue(Equal(rig.Key)))
			Expect(inGit(ctx, restored.Commit)).To(Equal(want))
			Expect(changes(ctx, all)).To(BeEmpty())
		})

		It("Should refuse a file that the person cannot retrieve", func(
			ctx SpecContext,
		) {
			start(ctx)
			edit(ctx)
			commit(ctx)
			before := head(ctx)
			Expect(tryRestore(ctx, ofFirst(), except(record.ResourceID()))).Error().
				To(BeAssignableToTypeOf(resource.DeniedError{}))
			Expect(head(ctx)).To(Equal(before))
			Expect(plan(ctx, first).Lines).To(HaveLen(1))
		})

		It("Should return the error of the apply", func(ctx SpecContext) {
			start(ctx)
			found := MustSucceed(svc.ReadRestore(
				ctx, ofFirst(), func(project.Key) bool { return true },
			))
			failure := errors.New("no")
			before := head(ctx)
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Restore(ctx, tx, found, ana.Key, all, func() (
					session.UnitResult, error,
				) {
					return session.UnitResult{}, failure
				})
				return err
			})).To(MatchError(failure))
			Expect(head(ctx)).To(Equal(before))
		})
	})
})
