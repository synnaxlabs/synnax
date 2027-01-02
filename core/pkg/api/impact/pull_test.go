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
	"encoding/json/v2"
	"fmt"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	gittestutil "github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	logversions "github.com/synnaxlabs/synnax/pkg/service/log/versions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Pull", func() {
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
	plan := func(
		ctx context.Context,
		req apiimpact.PullPlanRequest,
	) (apiimpact.PullPlan, error) {
		return svc.PullPlanHandler(binder)(AuthedCtx(ctx, u), req)
	}
	apply := func(
		ctx context.Context,
		req apiimpact.PullApplyRequest,
	) (apiimpact.PullPlan, error) {
		return svc.PullApplyHandler(binder)(AuthedCtx(ctx, u), req)
	}
	// pull applies the head of the branch to the project.
	pull := func(ctx context.Context) apiimpact.PullPlan {
		GinkgoHelper()
		return MustSucceed(apply(ctx, apiimpact.PullApplyRequest{
			Project: &stand.Key,
		}))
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
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Log.NewWriter(tx).Apply(
				ctx, logs(ctx)[0].Key, log.NewSetTimestampsHiddenAction(
					log.SetTimestampsHiddenPayload{TimestampsHidden: true},
				),
			)
			return err
		})).To(Succeed())
	}
	lastCommit := func(ctx context.Context, p *project.Key) commit.Commit {
		GinkgoHelper()
		var last commit.Commit
		Expect(layer.Commit.NewRetrieve().
			Where(commit.MatchUnit(p)).
			Entry(&last).
			Exec(ctx, db)).To(Succeed())
		return last
	}

	Describe("The files of a project", func() {
		BeforeEach(func(ctx SpecContext) {
			allow(ctx, resource.TypeProject, resource.TypeLog, resource.TypeCommit)
			follow(ctx)
		})

		It("Should write nothing with the plan, and each record with the apply", func(
			ctx SpecContext,
		) {
			head := repository.Commit(tree())
			req := apiimpact.PullPlanRequest{Project: &stand.Key}
			seen := MustSucceed(plan(ctx, req))
			Expect(seen).To(SatisfyAll(
				HaveField("Path", folder),
				HaveField("Commit", head),
				HaveField("BaseCommit", BeNil()),
				HaveField("Project", HaveValue(Equal(stand.Key))),
				HaveField("Lines", ConsistOf(SatisfyAll(
					HaveField("Path", "logs/pressures.json"),
					HaveField("Change", impact.UnitChangeCreate),
				))),
			))
			Expect(logs(ctx)).To(BeEmpty())
			Expect(layer.Commit.NewRetrieve().
				Where(commit.MatchUnit(&stand.Key)).
				Exists(ctx, db)).To(BeFalse())
			req.Commit = &head
			Expect(apply(ctx, apiimpact.PullApplyRequest{
				PullPlanRequest: req, Token: seen.Token,
			})).To(HaveField("Lines", Equal(seen.Lines)))
			Expect(logs(ctx)).To(ConsistOf(SatisfyAll(
				HaveField("Name", "Pressures"),
				HaveField("Project", HaveValue(Equal(stand.Key))),
			)))
			Expect(lastCommit(ctx, &stand.Key)).To(SatisfyAll(
				HaveField("Hash", head),
				HaveField("Path", folder),
				HaveField("User", HaveValue(Equal(u.Key))),
			))
		})

		It("Should apply the commit of the plan after another push", func(
			ctx SpecContext,
		) {
			first := repository.Commit(tree())
			req := apiimpact.PullPlanRequest{Project: &stand.Key}
			seen := MustSucceed(plan(ctx, req))
			second := repository.Commit(map[string]string{flows: logFile("Flows", "")})
			Expect(plan(ctx, req)).To(HaveField("Commit", second))
			req.Commit = &first
			MustSucceed(apply(ctx, apiimpact.PullApplyRequest{
				PullPlanRequest: req, Token: seen.Token,
			}))
			Expect(logs(ctx)).To(ConsistOf(HaveField("Name", "Pressures")))
			Expect(pull(ctx)).To(SatisfyAll(
				HaveField(
					"Commit",
					second,
				),
				HaveField("BaseCommit", HaveValue(Equal(first))),
			))
			Expect(logs(ctx)).To(ConsistOf(
				HaveField("Name", "Pressures"), HaveField("Name", "Flows"),
			))
			Expect(plan(ctx, req)).Error().To(MatchError(impact.PlanChangedError{}))
		})

		It("Should refuse a token of another plan", func(ctx SpecContext) {
			repository.Commit(tree())
			req := apiimpact.PullPlanRequest{Project: &stand.Key}
			seen := MustSucceed(plan(ctx, req))
			pull(ctx)
			req.Commit = &seen.Commit
			Expect(apply(ctx, apiimpact.PullApplyRequest{
				PullPlanRequest: req, Token: seen.Token,
			})).Error().To(BeAssignableToTypeOf(impact.PlanChangedError{}))
		})

		It("Should keep a change of the Console", func(ctx SpecContext) {
			repository.Commit(tree())
			pull(ctx)
			hideTimes(ctx)
			repository.Commit(map[string]string{flows: logFile("Flows", "")})
			pull(ctx)
			Expect(logs(ctx)).To(ConsistOf(
				SatisfyAll(
					HaveField("Name", "Pressures"),
					HaveField("TimestampsHidden", BeTrue()),
				),
				HaveField("Name", "Flows"),
			))
		})

		It("Should take the file of a record that both sides changed, or keep it", func(
			ctx SpecContext,
		) {
			repository.Commit(tree())
			pull(ctx)
			hideTimes(ctx)
			repository.Commit(map[string]string{
				pressures: logFile("Pressures", `,"channel_names_hidden":true`),
			})
			req := apiimpact.PullPlanRequest{Project: &stand.Key}
			seen := MustSucceed(plan(ctx, req))
			Expect(seen.Lines).To(ConsistOf(SatisfyAll(
				HaveField("Side", impact.UnitSideBoth),
				HaveField("Choice", HaveValue(Equal(impact.UnitChoiceApply))),
			)))
			req.Commit = &seen.Commit
			keep := req
			keep.Picks = []impact.UnitPick{{
				Path: "logs/pressures.json", Choice: new(impact.UnitChoiceKeep),
			}}
			By("Refusing the token of a plan with other picks")
			Expect(apply(ctx, apiimpact.PullApplyRequest{
				PullPlanRequest: keep, Token: seen.Token,
			})).Error().To(BeAssignableToTypeOf(impact.PlanChangedError{}))
			Expect(plan(ctx, keep)).To(HaveField("Lines", ConsistOf(
				HaveField("Choice", HaveValue(Equal(impact.UnitChoiceKeep))),
			)))
			MustSucceed(apply(ctx, apiimpact.PullApplyRequest{
				PullPlanRequest: req, Token: seen.Token,
			}))
			Expect(logs(ctx)).To(ConsistOf(SatisfyAll(
				HaveField("TimestampsHidden", BeFalse()),
				HaveField("ChannelNamesHidden", BeTrue()),
			)))
		})

		It("Should leave a commit of the Core for its push", func(ctx SpecContext) {
			repository.Commit(tree())
			pull(ctx)
			hideTimes(ctx)
			followed := MustSucceed(layer.GitRemote.Followed(ctx))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.GitUnit.Commit(ctx, tx, followed, unit.Commit{
					Project: &stand.Key,
					User:    u.Key,
					Paths:   []string{pressures},
					Message: "Hide the times",
				}, func(resource.ID) bool { return true })
				return err
			})).To(Succeed())
			repository.Commit(map[string]string{flows: logFile("Flows", "")})
			pull(ctx)
			Expect(logs(ctx)).To(HaveLen(2))
			MustSucceed(layer.GitUnit.Push(ctx, u.Key))
			Expect(repository.Git(nil, "show", "main:"+pressures)).
				To(ContainSubstring("timestamps_hidden"))
			Expect(repository.Git(nil, "show", "main:"+flows)).
				To(ContainSubstring("Flows"))
			Expect(pull(ctx)).To(HaveField("Lines", BeEmpty()))
			Expect(
				logs(ctx),
			).To(ContainElement(HaveField("TimestampsHidden", BeTrue())))
		})
	})

	Describe("A folder with no project", func() {
		var req apiimpact.PullPlanRequest
		BeforeEach(func(ctx SpecContext) {
			allow(ctx, resource.TypeLog)
			follow(ctx)
			files := tree()
			files[projectFile] = `{"type":"project","version":4,"name":"Pump stand"}`
			repository.Commit(files)
			req.Path = folder
		})

		It("Should make a new project only when the caller asks for it", func(
			ctx SpecContext,
		) {
			allow(ctx, resource.TypeProject, resource.TypeCommit)
			seen := MustSucceed(plan(ctx, req))
			Expect(seen.Project).To(BeNil())
			Expect(seen.Lines).ToNot(BeEmpty())
			apply := func() (apiimpact.PullPlan, error) {
				return apply(ctx, apiimpact.PullApplyRequest{
					PullPlanRequest: req, Token: seen.Token,
				})
			}
			Expect(apply()).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("no project that "+folder+" belongs to")),
			))
			Expect(logs(ctx)).To(BeEmpty())
			req.NewProject = true
			Expect(apply()).To(HaveField("Project", BeNil()))
			var made project.Project
			Expect(layer.Project.NewRetrieve().
				Where(project.MatchNames("Pump stand")).
				Entry(&made).
				Exec(ctx, db)).To(Succeed())
			Expect(lastCommit(ctx, &made.Key)).To(HaveField("Hash", seen.Commit))
			Expect(logs(ctx)).
				To(ConsistOf(HaveField("Project", HaveValue(Equal(made.Key)))))
		})

		It("Should need the create of every commit", func(ctx SpecContext) {
			allow(ctx, resource.TypeProject)
			Grant(
				ctx, db, layer, u,
				[]access.Action{access.ActionCreate},
				commit.UnitResourceID(&stand.Key),
			)
			Expect(plan(ctx, req)).Error().To(Denied(
				u, access.ActionCreate, commit.UnitResourceID(&project.Key{}),
			))
		})
	})

	Describe("Access", func() {
		BeforeEach(func(ctx SpecContext) {
			follow(ctx)
			repository.Commit(tree())
		})

		It("Should need the retrieve of the project", func(ctx SpecContext) {
			allow(ctx, resource.TypeLog, resource.TypeCommit)
			Expect(plan(ctx, apiimpact.PullPlanRequest{Project: &stand.Key})).Error().
				To(Denied(u, access.ActionRetrieve, stand.ResourceID()))
		})

		It("Should need the write of the commit of the unit, for a plan too", func(
			ctx SpecContext,
		) {
			allow(ctx, resource.TypeProject, resource.TypeLog)
			req := apiimpact.PullPlanRequest{Project: &stand.Key}
			id := commit.UnitResourceID(&stand.Key)
			Expect(plan(ctx, req)).Error().To(Denied(u, access.ActionCreate, id))
			Grant(ctx, db, layer, u, []access.Action{access.ActionCreate}, id)
			MustSucceed(plan(ctx, req))
			pull(ctx)
			Expect(plan(ctx, req)).Error().To(Denied(u, access.ActionUpdate, id))
		})

		It("Should not name the hidden project of a folder", func(ctx SpecContext) {
			allow(ctx, resource.TypeLog, resource.TypeCommit)
			Expect(plan(ctx, apiimpact.PullPlanRequest{Path: folder})).Error().
				To(SatisfyAll(
					MatchError(access.ErrDenied),
					Not(MatchError(ContainSubstring(stand.Key.String()))),
				))
		})

		It("Should need every project for a folder that none of theirs has", func(
			ctx SpecContext,
		) {
			allow(ctx, resource.TypeLog, resource.TypeCommit)
			Grant(
				ctx, db, layer, u,
				append(Writes(), access.ActionRetrieve), stand.ResourceID(),
			)
			req, mine := apiimpact.PullPlanRequest{Project: &stand.Key}, u
			Expect(plan(ctx, req)).Error().To(MatchError(access.ErrDenied))
			u = CreateUser(ctx, db, layer)
			allow(ctx, resource.TypeProject, resource.TypeLog, resource.TypeCommit)
			pull(ctx)
			u = mine
			MustSucceed(plan(ctx, req))
		})

		It("Should not name a hidden record of the project", func(ctx SpecContext) {
			allow(ctx, resource.TypeProject, resource.TypeLog, resource.TypeCommit)
			pull(ctx)
			u = CreateUser(ctx, db, layer)
			allow(ctx, resource.TypeProject, resource.TypeCommit)
			Expect(plan(ctx, apiimpact.PullPlanRequest{Project: &stand.Key})).Error().
				To(SatisfyAll(
					MatchError(access.ErrDenied),
					Not(MatchError(ContainSubstring(logs(ctx)[0].Key.String()))),
				))
		})
	})

	It("Should stop a running task before it deletes it", func(ctx SpecContext) {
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
		follow(ctx)
		ch := channel.Channel{
			Name: "pressure", DataType: telem.Float32T, Virtual: true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		running := createRunningTask(ctx, db, layer, ch.Key())
		files := MustSucceed(session.NewTree(
			ctx,
			layer.ImEx,
			layer.Channel,
			layer.Resource,
			db,
			nil,
			resource.ID{},
		).Files(resource.TypeTask))
		Expect(files).To(HaveLen(1))
		first := repository.Commit(map[string]string{
			"synnax.json": `{"format": 1}`,
			files[0].Path: string(MustSucceed(json.Marshal(files[0].Envelope))),
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Commit.NewWriter(tx).Set(ctx, &commit.Commit{Hash: first})
		})).To(Succeed())
		repository.Remove(files[0].Path)
		seen := MustSucceed(plan(ctx, apiimpact.PullPlanRequest{}))
		Expect(seen.Lines).To(ConsistOf(SatisfyAll(
			HaveField("Record", HaveValue(Equal(running.ResourceID()))),
			HaveField("Change", impact.UnitChangeDelete),
			HaveField("Running", BeTrue()),
		)))
		driver := expectStop(ctx, db, layer, running, func() {
			reportStopped(ctx, db, layer, running)
		})
		MustSucceed(apply(ctx, apiimpact.PullApplyRequest{
			Commit: &seen.Commit,
			Token:  seen.Token,
		}))
		Eventually(driver).Should(BeClosed())
		Expect(taskExists(ctx, db, layer, running.Key)).To(BeFalse())
	})

	It("Should hold up no write while it waits for the host", func(ctx SpecContext) {
		allow(ctx, resource.TypeCommit)
		arrived := make(chan struct{}, 1)
		svclayer.FollowGit(ctx, db, layer, repository.ServeHTTPS(
			func(http.Handler) http.Handler {
				return http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					select {
					case arrived <- struct{}{}:
					default:
					}
					gittestutil.Stall(r)
				})
			},
		), "")
		waiting, cancel := context.WithCancel(ctx)
		defer cancel()
		answered, wrote := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := plan(waiting, apiimpact.PullPlanRequest{})
			answered <- err
		}()
		Eventually(arrived).Should(Receive())
		go func() {
			wrote <- db.WithTx(ctx, func(gorp.Tx) error { return nil })
		}()
		Eventually(wrote).Should(Receive(Succeed()))
		Expect(answered).ToNot(Receive())
		cancel()
		Eventually(answered).Should(Receive(MatchError(context.Canceled)))
	})

	DescribeTable("Should refuse a commit that is not a full hash",
		func(ctx SpecContext, commit string) {
			// With no remote, a request that passes the check returns another error.
			allow(ctx, resource.TypeCommit)
			Expect(
				plan(ctx, apiimpact.PullPlanRequest{Commit: &commit}),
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
		Expect(plan(ctx, apiimpact.PullPlanRequest{})).Error().
			To(MatchError(query.ErrNotFound))
	})
})
