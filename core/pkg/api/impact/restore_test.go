// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"context"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	gittestutil "github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	logversions "github.com/synnaxlabs/synnax/pkg/service/log/versions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Restore", func() {
	const (
		folder      = "projects/stand"
		projectFile = folder + "/project.json"
		pressures   = folder + "/logs/pressures.json"
		flows       = folder + "/logs/flows.json"
	)
	var (
		layer      *service.Layer
		db         *gorp.DB
		svc        *apiimpact.Service
		binder     *bind.Service
		repository gittestutil.Repository
		stand      project.Project
		u          user.User
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc, binder = openRoutes(db, layer)
		repository = gittestutil.NewRepository()
		stand = createProject(ctx, db, layer, "Stand")
		u = CreateUser(ctx, db, layer)
	})
	// allow grants u every action on each record of types.
	allow := func(ctx context.Context, types ...resource.Type) {
		GinkgoHelper()
		for _, t := range types {
			Grant(
				ctx, db, layer, u,
				append(Writes(), access.ActionRetrieve),
				resource.ID{Type: t},
			)
		}
	}
	follow := func(ctx context.Context) {
		GinkgoHelper()
		svclayer.FollowGit(ctx, db, layer, repository.ServeHTTPS(nil), "")
	}
	write := func(ctx context.Context, f func(gorp.Tx) error) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, f)).To(Succeed())
	}
	plan := func(
		ctx context.Context,
		req apiimpact.RestorePlanRequest,
	) (apiimpact.RestorePlan, error) {
		return svc.RestorePlanHandler(binder)(AuthedCtx(ctx, u), req)
	}
	apply := func(
		ctx context.Context,
		req apiimpact.RestorePlanRequest,
		token string,
	) (apiimpact.RestorePlan, error) {
		return svc.RestoreApplyHandler(binder)(
			AuthedCtx(ctx, u),
			apiimpact.RestoreApplyRequest{RestorePlanRequest: req, Token: token},
		)
	}
	planPull := func(ctx context.Context) apiimpact.PullPlan {
		GinkgoHelper()
		return MustSucceed(svc.PullPlanHandler(binder)(
			AuthedCtx(ctx, u), apiimpact.PullPlanRequest{Project: &stand.Key},
		))
	}
	// pull applies the head of the branch to the project.
	pull := func(ctx context.Context) {
		GinkgoHelper()
		MustSucceed(svc.PullApplyHandler(binder)(
			AuthedCtx(ctx, u), apiimpact.PullApplyRequest{
				Project: &stand.Key,
			},
		))
	}
	// commitAll commits each change of the project in the Core.
	commitAll := func(ctx context.Context) git.Hash {
		GinkgoHelper()
		all := func(resource.ID) bool { return true }
		var paths []string
		for _, c := range MustSucceed(layer.GitUnit.Changes(ctx, all)) {
			if c.Project != nil && *c.Project == stand.Key {
				paths = lo.Map(c.Files, func(f unit.FileChange, _ int) string {
					return f.Path
				})
			}
		}
		followed := MustSucceed(layer.GitRemote.Followed(ctx))
		var hash git.Hash
		write(ctx, func(tx gorp.Tx) (err error) {
			hash, err = layer.GitUnit.Commit(ctx, tx, followed, unit.Commit{
				Project: &stand.Key, User: u.Key, Paths: paths, Message: "Change it",
			}, all)
			return err
		})
		return hash
	}
	// logFile is a file of a log with name and the JSON fields of extra.
	logFile := func(name, extra string) string {
		return fmt.Sprintf(
			`{"type":"log","version":%d,"name":%q,"channels":[]%s}`,
			logversions.Latest, name, extra,
		)
	}
	// tree holds the project with one log.
	tree := func() map[string]string {
		return map[string]string{
			"synnax.json": `{"format": 1}`,
			projectFile:   `{"type":"project","version":4,"name":"Stand"}`,
			pressures:     logFile("Pressures", ""),
		}
	}
	logs := func(ctx context.Context) []log.Log {
		GinkgoHelper()
		var all []log.Log
		Expect(layer.Log.NewRetrieve().Entries(&all).Exec(ctx, db)).To(Succeed())
		return all
	}
	// hideTimes changes the one log of the Core as a person in the Console does.
	hideTimes := func(ctx context.Context) {
		GinkgoHelper()
		Expect(logs(ctx)).To(HaveLen(1))
		key := logs(ctx)[0].Key
		write(ctx, func(tx gorp.Tx) error {
			_, err := layer.Log.NewWriter(tx).Apply(
				ctx, key, log.NewSetTimestampsHiddenAction(
					log.SetTimestampsHiddenPayload{TimestampsHidden: true},
				),
			)
			return err
		})
	}
	lastCommit := func(ctx context.Context, p *project.Key) git.Hash {
		GinkgoHelper()
		var last commit.Commit
		Expect(layer.Commit.NewRetrieve().
			Where(commit.MatchUnit(p)).
			Entry(&last).
			Exec(ctx, db)).To(Succeed())
		return last.Hash
	}
	// head returns the head of the Core's own branch.
	head := func(ctx context.Context) git.Hash {
		GinkgoHelper()
		followed := MustSucceed(layer.GitRemote.Followed(ctx))
		return followed.Own
	}

	Describe("The files of a project", func() {
		var first git.Hash
		BeforeEach(func(ctx SpecContext) {
			allow(ctx, resource.TypeProject, resource.TypeLog, resource.TypeCommit)
			first = repository.Commit(tree())
			follow(ctx)
			pull(ctx)
		})
		ofStand := func(at git.Hash) apiimpact.RestorePlanRequest {
			return apiimpact.RestorePlanRequest{Project: &stand.Key, Commit: at}
		}

		It("Should take back an edit of the Console, and count it", func(
			ctx SpecContext,
		) {
			hideTimes(ctx)
			seen := MustSucceed(plan(ctx, ofStand(first)))
			Expect(seen).To(SatisfyAll(
				HaveField("Folder", folder),
				HaveField("Commit", first),
				HaveField("BaseCommit", HaveValue(Equal(first))),
				HaveField("LostEdits", BeEquivalentTo(1)),
				HaveField("Restored", BeNil()),
				HaveField("Lines", ConsistOf(SatisfyAll(
					HaveField("Path", "logs/pressures.json"),
					HaveField("Side", impact.UnitSideCore),
					HaveField("Choice", HaveValue(Equal(impact.UnitChoiceApply))),
				))),
			))
			Expect(logs(ctx)).To(ConsistOf(HaveField("TimestampsHidden", BeTrue())))
			Expect(apply(ctx, ofStand(first), seen.Token)).To(SatisfyAll(
				HaveField("LostEdits", BeEquivalentTo(1)),
				HaveField("Restored", BeNil()),
			))
			Expect(logs(ctx)).To(ConsistOf(HaveField("TimestampsHidden", BeFalse())))
		})

		It("Should not count an edit that a commit of the Core holds", func(
			ctx SpecContext,
		) {
			hideTimes(ctx)
			own := commitAll(ctx)
			before := MustSucceed(plan(ctx, ofStand(first)))
			Expect(before).To(SatisfyAll(
				HaveField("LostEdits", BeZero()),
				HaveField("Restored", BeNil()),
				HaveField("Lines", HaveLen(1)),
			))
			Expect(head(ctx)).To(Equal(own))
			restored := MustSucceed(apply(ctx, ofStand(first), before.Token))
			Expect(restored.Restored).To(HaveValue(Equal(head(ctx))))
			Expect(head(ctx)).ToNot(Equal(own))
		})

		It("Should keep an edit that a pick keeps", func(ctx SpecContext) {
			hideTimes(ctx)
			req := ofStand(first)
			req.Picks = []impact.UnitPick{{
				Path: "logs/pressures.json", Choice: new(impact.UnitChoiceKeep),
			}}
			Expect(apply(ctx, req, "")).To(SatisfyAll(
				HaveField("LostEdits", BeZero()), HaveField("Restored", BeNil()),
			))
			Expect(logs(ctx)).To(ConsistOf(HaveField("TimestampsHidden", BeTrue())))
		})

		It("Should make one commit that a push sends, and keep the stored one", func(
			ctx SpecContext,
		) {
			second := repository.Commit(map[string]string{
				pressures: logFile("Pressures", `,"timestamps_hidden":true`),
				flows:     logFile("Flows", ""),
			})
			pull(ctx)
			Expect(logs(ctx)).To(HaveLen(2))
			restored := MustSucceed(apply(ctx, ofStand(first), ""))
			Expect(restored.BaseCommit).To(HaveValue(Equal(second)))
			Expect(logs(ctx)).To(ConsistOf(SatisfyAll(
				HaveField("Name", "Pressures"),
				HaveField("TimestampsHidden", BeFalse()),
			)))
			Expect(lastCommit(ctx, &stand.Key)).To(Equal(second))
			hash := *restored.Restored
			Expect(layer.Git.NewReader(db).Retrieve(ctx, hash)).To(SatisfyAll(
				HaveField("Message", ContainSubstring(
					"Restored Stand from "+first[:10],
				)),
				HaveField("Parents", Equal([]git.Hash{second})),
			))
			By("Keeping the restored records in a pull before the push")
			Expect(planPull(ctx).Lines).To(HaveEach(HaveField(
				"Choice", HaveValue(Equal(impact.UnitChoiceKeep)),
			)))
			MustSucceed(layer.GitUnit.Push(ctx, u.Key))
			Expect(repository.Git(nil, "rev-parse", "main")).To(Equal(hash))
			Expect(repository.Git(nil, "ls-tree", "-r", "--name-only", "main")).
				ToNot(ContainSubstring(flows))
			Expect(planPull(ctx).Lines).To(BeEmpty())
			Expect(lastCommit(ctx, &stand.Key)).To(Equal(hash))
		})

		It("Should refuse a token of another plan", func(ctx SpecContext) {
			hideTimes(ctx)
			seen := MustSucceed(plan(ctx, ofStand(first)))
			req := ofStand(first)
			req.Picks = []impact.UnitPick{{
				Path: "logs/pressures.json", Choice: new(impact.UnitChoiceKeep),
			}}
			Expect(apply(ctx, req, seen.Token)).Error().
				To(BeAssignableToTypeOf(impact.PlanChangedError{}))
		})

		It("Should change no record when Git has another change of a file", func(
			ctx SpecContext,
		) {
			hideTimes(ctx)
			commitAll(ctx)
			MustSucceed(layer.GitUnit.Push(ctx, u.Key))
			repository.Commit(map[string]string{
				pressures: logFile("Pressures", `,"channel_names_hidden":true`),
			})
			MustSucceed(layer.GitRemote.Fetch(ctx))
			before := head(ctx)
			Expect(plan(ctx, ofStand(first))).Error().
				To(MatchError(ContainSubstring("pull first")))
			Expect(apply(ctx, ofStand(first), "")).Error().
				To(MatchError(ContainSubstring("pull first")))
			Expect(logs(ctx)).To(ConsistOf(HaveField("TimestampsHidden", BeTrue())))
			Expect(head(ctx)).To(Equal(before))
		})

		It("Should read a file of an older version", func(ctx SpecContext) {
			old := repository.Commit(map[string]string{
				pressures: `{"type":"log","version":2,"name":"Pressures",` +
					`"channels":[],"timestamp_precision":3}`,
			})
			Expect(apply(ctx, ofStand(old), "")).To(HaveField("Lines", HaveLen(1)))
			Expect(
				logs(ctx),
			).To(ConsistOf(HaveField("TimestampPrecision", BeEquivalentTo(3))))
		})

		It("Should make a deleted project again only when the caller asks", func(
			ctx SpecContext,
		) {
			write(ctx, func(tx gorp.Tx) error {
				return errors.Join(
					layer.Log.NewWriter(tx).Delete(ctx, logs(ctx)[0].Key),
					layer.Project.NewWriter(tx).Delete(ctx, stand.Key),
				)
			})
			req := apiimpact.RestorePlanRequest{Folder: new(folder), Commit: first}
			seen := MustSucceed(plan(ctx, req))
			Expect(seen.Project).To(BeNil())
			Expect(seen.Lines).To(HaveLen(2))
			Expect(apply(ctx, req, seen.Token)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(folder+" is the folder of a project")),
			))
			Expect(logs(ctx)).To(BeEmpty())
			req.NewProject = true
			MustSucceed(apply(ctx, req, seen.Token))
			Expect(logs(ctx)).To(ConsistOf(SatisfyAll(
				HaveField("Name", "Pressures"),
				HaveField("Project", Not(HaveValue(Equal(stand.Key)))),
			)))
		})
	})

	It("Should link a record to the new key of a channel that comes back", func(
		ctx SpecContext,
	) {
		allow(
			ctx,
			resource.TypeChannel,
			resource.TypeCommit,
			resource.TypeGroup,
			resource.TypeLog,
			resource.TypeProject,
			resource.TypeStatus,
		)
		repository.Commit(map[string]string{"synnax.json": `{"format": 1}`})
		follow(ctx)
		ch := channel.Channel{
			Name:     "feed_pt",
			DataType: telem.Float32T,
			Virtual:  true,
			Project:  &stand.Key,
		}
		events := defaults.Fill(log.Log{Name: "Events", Project: &stand.Key})
		write(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			w := layer.Log.NewWriter(tx)
			if err := w.Create(ctx, &events); err != nil {
				return err
			}
			_, err := w.Apply(ctx, events.Key, log.NewAddChannelAction(
				log.AddChannelPayload{Channel: ch.Key()},
			))
			return err
		})
		commitAll(ctx)
		MustSucceed(layer.GitUnit.Push(ctx, u.Key))
		old := lastCommit(ctx, &stand.Key)
		write(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})
		MustSucceed(apply(ctx, apiimpact.RestorePlanRequest{
			Project: &stand.Key, Commit: old,
		}, ""))
		var back channel.Channel
		Expect(layer.Channel.NewRetrieve().
			Where(channel.MatchHandles("feed_pt")).
			Entry(&back).
			Exec(ctx, db)).To(Succeed())
		Expect(back.Key()).ToNot(Equal(ch.Key()))
		Expect(logs(ctx)).To(ConsistOf(HaveField("Channels", ConsistOf(
			HaveField("Channel", back.Key()),
		))))
	})

	Describe("A running task", func() {
		var old git.Hash
		// push commits and pushes each change of the global records.
		push := func(ctx context.Context) {
			GinkgoHelper()
			followed := MustSucceed(layer.GitRemote.Followed(ctx))
			write(ctx, func(tx gorp.Tx) error {
				_, err := layer.GitUnit.Commit(ctx, tx, followed, unit.Commit{
					User: u.Key, Message: "Save the global records",
				}, func(resource.ID) bool { return true })
				return err
			})
			MustSucceed(layer.GitUnit.Push(ctx, u.Key))
		}
		BeforeEach(func(ctx SpecContext) {
			allow(
				ctx,
				resource.TypeCertificate,
				resource.TypeChannel,
				resource.TypeColor,
				resource.TypeCommit,
				resource.TypeDevice,
				resource.TypeEnumeration,
				resource.TypeGroup,
				resource.TypeModbusServer,
				resource.TypePolicy,
				resource.TypeRack,
				resource.TypeRole,
				resource.TypeSecret,
				resource.TypeStatus,
				resource.TypeTask,
			)
			repository.Commit(map[string]string{"synnax.json": `{"format": 1}`})
			follow(ctx)
			push(ctx)
			// The branch had a tree before the push, so only a pull gives the Global
			// tier its first commit.
			MustSucceed(svc.PullApplyHandler(binder)(
				AuthedCtx(ctx, u), apiimpact.PullApplyRequest{},
			))
			old = head(ctx)
		})

		It("Should stop before the restore deletes it", func(ctx SpecContext) {
			ch := channel.Channel{
				Name: "pressure", DataType: telem.Float32T, Virtual: true,
			}
			write(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})
			running := createRunningTask(ctx, db, layer, ch.Key())
			push(ctx)
			driver := expectStop(ctx, db, layer, running, func() {
				reportStopped(ctx, db, layer, running)
			})
			restored := MustSucceed(apply(
				ctx, apiimpact.RestorePlanRequest{Commit: old}, "",
			))
			Eventually(driver).Should(BeClosed())
			Expect(taskExists(ctx, db, layer, running.Key)).To(BeFalse())
			Expect(restored.Restored).To(HaveValue(Equal(head(ctx))))
			Expect(layer.Git.NewReader(db).Retrieve(ctx, head(ctx))).To(HaveField(
				"Message", ContainSubstring("Restored the Global tier from "),
			))
		})

		It("Should run on when the restore cannot commit", func(ctx SpecContext) {
			ch := channel.Channel{
				Name: "pressure", DataType: telem.Float32T, Virtual: true,
			}
			write(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})
			running := createRunningTask(ctx, db, layer, ch.Key())
			push(ctx)
			file := repository.Git(
				nil,
				"grep",
				"--files-with-matches",
				"pressure",
				"main",
				"--",
				"channels",
			)
			repository.Commit(map[string]string{
				strings.TrimPrefix(file, "main:"): strings.ReplaceAll(
					repository.Git(nil, "show", file), "pressure", "flow",
				),
			})
			MustSucceed(layer.GitRemote.Fetch(ctx))
			commands := streamCommands(ctx, layer)
			Expect(apply(ctx, apiimpact.RestorePlanRequest{Commit: old}, "")).Error().
				To(MatchError(ContainSubstring("pull first")))
			Consistently(commands).
				WithTimeout(500 * time.Millisecond).
				ShouldNot(Receive())
			Expect(taskExists(ctx, db, layer, running.Key)).To(BeTrue())
		})
	})

	Describe("Access", func() {
		var req apiimpact.RestorePlanRequest
		BeforeEach(func(ctx SpecContext) {
			req = apiimpact.RestorePlanRequest{
				Project: &stand.Key, Commit: repository.Commit(tree()),
			}
			follow(ctx)
		})

		It("Should need the retrieve of the project", func(ctx SpecContext) {
			allow(ctx, resource.TypeLog, resource.TypeCommit)
			Expect(plan(ctx, req)).Error().
				To(Denied(u, access.ActionRetrieve, stand.ResourceID()))
		})

		It("Should need the write of the commit of the unit, for a plan too", func(
			ctx SpecContext,
		) {
			allow(ctx, resource.TypeProject, resource.TypeLog)
			id := commit.UnitResourceID(&stand.Key)
			Expect(plan(ctx, req)).Error().To(Denied(u, access.ActionCreate, id))
			Expect(apply(ctx, req, "")).Error().To(Denied(u, access.ActionCreate, id))
			Grant(ctx, db, layer, u, []access.Action{access.ActionCreate}, id)
			MustSucceed(plan(ctx, req))
			pull(ctx)
			Expect(plan(ctx, req)).Error().To(Denied(u, access.ActionUpdate, id))
		})

		It("Should need every project for a folder that none of theirs has", func(
			ctx SpecContext,
		) {
			allow(ctx, resource.TypeLog, resource.TypeCommit)
			Grant(
				ctx, db, layer, u,
				append(Writes(), access.ActionRetrieve), stand.ResourceID(),
			)
			Expect(plan(ctx, req)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(folder)),
			))
			mine := u
			u = CreateUser(ctx, db, layer)
			allow(ctx, resource.TypeProject, resource.TypeLog, resource.TypeCommit)
			pull(ctx)
			u = mine
			MustSucceed(plan(ctx, req))
		})

		It("Should fetch no commit for a user who cannot write one", func(
			ctx SpecContext,
		) {
			allow(ctx, resource.TypeProject, resource.TypeLog)
			req.Commit = repository.Commit(map[string]string{"notes.md": "Morning"})
			lacks := func() {
				GinkgoHelper()
				Expect(layer.Git.NewReader(db).Retrieve(ctx, req.Commit)).Error().
					To(MatchError(query.ErrNotFound))
			}
			lacks()
			Expect(plan(ctx, req)).Error().To(Denied(
				u, access.ActionCreate, commit.UnitResourceID(&stand.Key),
			))
			lacks()
			allow(ctx, resource.TypeCommit)
			MustSucceed(plan(ctx, req))
			MustSucceed(layer.Git.NewReader(db).Retrieve(ctx, req.Commit))
		})

		It("Should need the create of every commit for a new project", func(
			ctx SpecContext,
		) {
			allow(ctx, resource.TypeProject, resource.TypeLog)
			req.Project, req.Folder = nil, new(folder)
			Expect(plan(ctx, req)).Error().To(Denied(
				u, access.ActionCreate, commit.UnitResourceID(&project.Key{}),
			))
		})

		It("Should not name a hidden record of the project", func(ctx SpecContext) {
			allow(ctx, resource.TypeProject, resource.TypeLog, resource.TypeCommit)
			pull(ctx)
			hideTimes(ctx)
			u = CreateUser(ctx, db, layer)
			allow(ctx, resource.TypeProject, resource.TypeCommit)
			Expect(plan(ctx, req)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				Not(MatchError(ContainSubstring(logs(ctx)[0].Key.String()))),
			))
		})

		It("Should need a user, which each commit names", func(ctx SpecContext) {
			Expect(svc.RestorePlanHandler(binder)(
				SubjectCtx(ctx, resource.ID{Type: resource.TypeRack, Key: "1"}), req,
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("a rack cannot restore a unit")),
			))
		})
	})

	DescribeTable("Should refuse a commit that is not a full hash",
		func(ctx SpecContext, commit string) {
			// With no remote, a request that passes the check returns another error.
			allow(ctx, resource.TypeCommit)
			Expect(
				plan(ctx, apiimpact.RestorePlanRequest{Commit: commit}),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("must be a full commit hash")),
				))
		},
		Entry("the short form", "3b4fcf4924"),
		Entry("with a space", " 3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e"),
		Entry("in capitals", "3B4FCF4924F0C1D2E3F405162738495A6B7C8D9E"),
		Entry("none", ""),
	)

	It("Should fail when the Core has no remote", func(ctx SpecContext) {
		allow(ctx, resource.TypeCommit)
		Expect(plan(ctx, apiimpact.RestorePlanRequest{
			Commit: "3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e",
		})).Error().To(MatchError(query.ErrNotFound))
	})
})
