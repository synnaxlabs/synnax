// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package project_test

import (
	"context"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	apiimex "github.com/synnaxlabs/synnax/pkg/api/imex"
	apiproject "github.com/synnaxlabs/synnax/pkg/api/project"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Retrieve", func() {
	It("Should leave out the projects that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		granted := createProject(ctx, "leave-out-granted")
		createProject(ctx, "leave-out-denied")
		grantRetrieveOn(ctx, u.ResourceID(), granted.ResourceID())
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apiproject.RetrieveRequest{}))
		Expect(res.Projects).To(HaveExactElements(HaveField("Key", granted.Key)))
	})

	It("Should reject the request when retrieve is not granted on a match", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		p := createProject(ctx, "unretrievable")
		Expect(retrieve(AuthedCtx(ctx, u), apiproject.RetrieveRequest{
			Where: &project.Where{Key: &filter.Set[project.Key]{Eq: &p.Key}},
		})).Error().To(MatchError(access.ErrDenied))
	})
})

var _ = Describe("Export", func() {
	It(
		"Should export the bundle when retrieve is granted on the project and members",
		func(ctx SpecContext) {
			proj := createProject(ctx, "granted")
			l := createLog(ctx, proj.Key, "Metrics")
			grantRetrieveOn(
				ctx,
				author.ResourceID(),
				project.ResourceID(proj.Key),
				log.ResourceID(l.Key),
			)
			Expect(MustSucceed(export(
				AuthedCtx(ctx, author),
				apiproject.ExportRequest{Key: proj.Key, Encoding: apiimex.EncodingJSON},
			))).To(SatisfyAll(HaveKey("manifest.json"), HaveKey("Metrics.json")))
		},
	)
	It("Should reject an unsupported encoding", func(ctx SpecContext) {
		proj := createProject(ctx, "bad-encoding")
		grantRetrieveOn(ctx, author.ResourceID(), project.ResourceID(proj.Key))
		Expect(export(
			AuthedCtx(ctx, author),
			apiproject.ExportRequest{Key: proj.Key, Encoding: "YAML"},
		)).Error().To(MatchError(ContainSubstring("unsupported encoding")))
	})
	It("Should reject the request when retrieve is not granted on the project", func(
		ctx SpecContext,
	) {
		proj := createProject(ctx, "ungranted-project")
		Expect(export(
			AuthedCtx(ctx, author),
			apiproject.ExportRequest{Key: proj.Key, Encoding: apiimex.EncodingJSON},
		)).Error().To(MatchError(access.ErrDenied))
	})
	It("Should reject the request when retrieve is not granted on a member", func(
		ctx SpecContext,
	) {
		proj := createProject(ctx, "ungranted-member")
		createLog(ctx, proj.Key, "Metrics")
		grantRetrieveOn(ctx, author.ResourceID(), project.ResourceID(proj.Key))
		Expect(export(
			AuthedCtx(ctx, author),
			apiproject.ExportRequest{Key: proj.Key, Encoding: apiimex.EncodingJSON},
		)).Error().To(MatchError(access.ErrDenied))
	})
})

var (
	projectType = resource.ID{Type: resource.TypeProject}
	logType     = resource.ID{Type: resource.TypeLog}
)

func newBundle(name string) apiproject.ImportRequest {
	return zip.Files{
		"manifest.json": []byte(
			`{"version":1,"type":"project","name":"` + name + `"}`,
		),
		"Metrics.json": []byte(
			`{"version":2,"type":"log","name":"Metrics","channels":[]}`,
		),
	}
}

func importCtx(ctx SpecContext, u user.User) freighter.Context {
	fctx := AuthedCtx(ctx, u)
	fctx.Set("params", `{"filename":"Imported.zip"}`)
	return fctx
}

var _ = Describe("Import", func() {
	It("Should import the bundle with create on every kind alone", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType, logType)
		res := MustSucceed(importBundle(importCtx(ctx, u), newBundle("Imported")))
		Expect(res.Project.Name).To(Equal("Imported"))
	})
	It("Should reject the request when create is not granted on the project", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionCreate, logType)
		Expect(importBundle(importCtx(ctx, u), newBundle("Imported"))).Error().
			To(deniedOnType(u, access.ActionCreate, resource.TypeProject))
	})
	It("Should reject the request when create is granted on the project alone", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType)
		Expect(importBundle(importCtx(ctx, u), newBundle("Imported"))).Error().
			To(deniedOnType(u, access.ActionCreate, resource.TypeLog))
	})
	It("Should import a member into a new folder with create on every kind", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		groupType := resource.ID{Type: resource.TypeGroup}
		grantOn(
			ctx,
			u.ResourceID(),
			access.ActionCreate,
			projectType,
			logType,
			groupType,
		)
		files := newBundle("Foldered")
		files["Folder/Metrics.json"] = files["Metrics.json"]
		delete(files, "Metrics.json")
		res := MustSucceed(importBundle(importCtx(ctx, u), files))
		Expect(res.Project.Name).To(Equal("Foldered"))
	})
	It("Should name an unnamed project from the legacy file_name param", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType, logType)
		fctx := AuthedCtx(ctx, u)
		fctx.Set("params", `{"file_name":"Legacy.zip"}`)
		res := MustSucceed(importBundle(fctx, newBundle("")))
		Expect(res.Project.Name).To(Equal("Legacy"))
	})
	It("Should reject a request with no params", func(ctx SpecContext) {
		u := createUser(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType, logType)
		Expect(importBundle(AuthedCtx(ctx, u), newBundle("Imported"))).Error().
			To(MatchError(ContainSubstring("params")))
	})
	It("Should reject an invalid bundle before any access check", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		files := zip.Files{"Metrics.json": []byte("{}")}
		Expect(importBundle(importCtx(ctx, u), files)).Error().
			To(MatchError(ContainSubstring("bundle holds no manifest.json")))
	})
	It("Should decode the bundle before it waits for the write lock", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		files := zip.Files{"Metrics.json": []byte("{}")}
		DeferCleanup(db.OpenTx().Close)
		errs := make(chan error, 1)
		go func() {
			_, err := importBundle(importCtx(ctx, u), files)
			errs <- err
		}()
		Eventually(errs).Should(Receive(MatchError(validate.ErrValidation)))
	})
	It("Should migrate each member once an open transaction ends", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		files := newBundle("Too new")
		files["Metrics.json"] = []byte(
			`{"version":99,"type":"log","name":"Metrics","channels":[]}`,
		)
		writing := DeferClose(db.OpenTx())
		errs := make(chan error, 1)
		go func() {
			_, err := importBundle(importCtx(ctx, u), files)
			errs <- err
		}()
		Consistently(errs).WithTimeout(50 * time.Millisecond).ShouldNot(Receive())
		Expect(writing.Close()).To(Succeed())
		Eventually(errs).Should(Receive(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("newer than this Core supports")),
		)))
	})
	It("Should not resolve a path to a channel the importer cannot retrieve", func(
		ctx SpecContext,
	) {
		ch := channel.Channel{
			Name:     "hidden_" + uuid.New().String()[:8],
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		u := createUser(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType, logType)
		files := newBundle("Hidden")
		files["Metrics.json"] = []byte(`{"version":2,"type":"log","name":"Metrics",` +
			`"channels":[{"channel":"` + ch.Name + `"}]}`)
		Expect(importBundle(importCtx(ctx, u), files)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("no channel is at %q", ch.Name)),
			Not(MatchError(access.ErrDenied)),
		))
	})
})

var _ = Describe("Create", func() {
	Describe("With an idempotency key", func() {
		var (
			u   user.User
			key string
		)
		BeforeEach(func(ctx SpecContext) {
			u = createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType)
			grantOn(ctx, u.ResourceID(), access.ActionRetrieve, projectType)
			key = uuid.New().String()
		})
		send := func(ctx context.Context, name string) (apiproject.CreateResponse, error) {
			return create(KeyedCtx(AuthedCtx(ctx, u), key), apiproject.CreateRequest{
				Projects: []project.Project{{Name: name}},
			})
		}

		It("Should return the same project for a retry", func(ctx SpecContext) {
			first := MustSucceed(send(ctx, key))
			second := MustSucceed(send(ctx, key))
			Expect(second.Projects).To(HaveLen(1))
			Expect(second.Projects[0].Key).To(Equal(first.Projects[0].Key))
			Expect(second.Projects[0].Name).To(Equal(key))
		})

		It("Should return a not found error for a deleted project", func(
			ctx SpecContext,
		) {
			first := MustSucceed(send(ctx, key))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return projectSvc.NewWriter(tx).Delete(ctx, first.Projects[0].Key)
			})).To(Succeed())
			Expect(send(ctx, key)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should return a mismatch for another request", func(ctx SpecContext) {
			MustSucceed(send(ctx, key))
			Expect(send(ctx, "other")).Error().To(MatchError(idempotency.ErrMismatch))
		})
	})

	It("Should refuse the create without create on the project", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		p := project.Project{Key: uuid.New(), Name: "Denied"}
		Expect(create(AuthedCtx(ctx, u), apiproject.CreateRequest{
			Projects: []project.Project{p},
		})).Error().To(Denied(u, access.ActionCreate, p.ResourceID()))
		Expect(projectExists(ctx, p.Key)).To(BeFalse())
	})
	It(
		"Should stamp the dispatch key onto the create broadcast",
		func(ctx SpecContext) {
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType)
			rec := &Recorder[project.Key, project.Action]{}
			DeferCleanup(projectSvc.Actions().OnChange(rec.Record))
			MustSucceed(create(AuthedCtx(ctx, u), apiproject.CreateRequest{
				Projects:    []project.Project{{Name: "Stamped"}},
				DispatchKey: "dk-create",
			}))
			frames := rec.Snapshot()
			Expect(frames).To(HaveLen(1))
			Expect(frames[0].DispatchKey).To(Equal("dk-create"))
		},
	)
	It("Should create the project with create on it", func(ctx SpecContext) {
		u := createUser(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType)
		res := MustSucceed(create(AuthedCtx(ctx, u), apiproject.CreateRequest{
			Projects: []project.Project{{Name: "Granted"}},
		}))
		Expect(retrieveProject(ctx, res.Projects[0].Key).Name).To(Equal("Granted"))
	})
})

var _ = Describe("Dispatch", func() {
	setGroup := func(g group.Key) []project.Action {
		return []project.Action{project.NewSetAction(project.SetPayload{
			Path:  []string{"group"},
			Value: g,
		})}
	}
	It("Should refuse the dispatch without update on the project", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		p := createProject(ctx, "Dispatch denied")
		g := createProjectGroup(ctx, "Dispatch denied")
		grantOn(ctx, u.ResourceID(), access.ActionUpdate, g.ResourceID())
		Expect(dispatch(AuthedCtx(ctx, u), apiproject.DispatchRequest{
			Key:     p.Key,
			Actions: setGroup(g.Key),
		})).Error().To(Denied(u, access.ActionUpdate, p.ResourceID()))
		Expect(retrieveProject(ctx, p.Key).Group).To(BeNil())
	})
	It("Should refuse a group change without update on the group", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		p := createProject(ctx, "Dispatch group denied")
		g := createProjectGroup(ctx, "Dispatch group denied")
		grantOn(ctx, u.ResourceID(), access.ActionUpdate, p.ResourceID())
		Expect(dispatch(AuthedCtx(ctx, u), apiproject.DispatchRequest{
			Key:     p.Key,
			Actions: setGroup(g.Key),
		})).Error().To(Denied(u, access.ActionUpdate, g.ResourceID()))
		Expect(retrieveProject(ctx, p.Key).Group).To(BeNil())
	})
	It("Should apply the actions with update on the project and the group", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		p := createProject(ctx, "Dispatch granted")
		g := createProjectGroup(ctx, "Dispatch granted")
		grantOn(
			ctx,
			u.ResourceID(),
			access.ActionUpdate,
			p.ResourceID(),
			g.ResourceID(),
		)
		MustSucceed(dispatch(AuthedCtx(ctx, u), apiproject.DispatchRequest{
			Key:     p.Key,
			Actions: setGroup(g.Key),
		}))
		Expect(retrieveProject(ctx, p.Key).Group).To(Equal(&g.Key))
	})
})

var _ = Describe("Delete", func() {
	var (
		u user.User
		p project.Project
		l log.Log
	)
	BeforeEach(func(ctx SpecContext) {
		u = createUser(ctx)
		p = createProject(ctx, "Deleted")
		l = createLog(ctx, p.Key, "Cascaded")
	})
	deleteAs := func(ctx SpecContext) (struct{}, error) {
		return del(AuthedCtx(ctx, u), apiproject.DeleteRequest{
			Keys: []project.Key{p.Key},
		})
	}
	It("Should refuse the delete without delete on the project", func(
		ctx SpecContext,
	) {
		grantOn(ctx, u.ResourceID(), access.ActionDelete, l.ResourceID())
		Expect(deleteAs(ctx)).Error().
			To(Denied(u, access.ActionDelete, p.ResourceID()))
		Expect(projectExists(ctx, p.Key)).To(BeTrue())
	})
	It("Should refuse the delete without delete on a log it cascades to", func(
		ctx SpecContext,
	) {
		grantOn(ctx, u.ResourceID(), access.ActionDelete, p.ResourceID())
		grantOn(ctx, u.ResourceID(), access.ActionRetrieve, l.ResourceID())
		Expect(deleteAs(ctx)).Error().
			To(Denied(u, access.ActionDelete, l.ResourceID()))
		Expect(projectExists(ctx, p.Key)).To(BeTrue())
	})
	It(
		"Should delete the project and its log with delete on both alone",
		func(ctx SpecContext) {
			grantOn(
				ctx,
				u.ResourceID(),
				access.ActionDelete,
				p.ResourceID(),
				l.ResourceID(),
			)
			MustSucceed(deleteAs(ctx))
			Expect(projectExists(ctx, p.Key)).To(BeFalse())
			Expect(logSvc.NewRetrieve().
				Where(log.MatchKeys(l.Key)).
				Exists(ctx, db)).To(BeFalse())
		},
	)
})

// deniedOnType matches an error that denies u the action on a record of type t.
func deniedOnType(
	u user.User,
	action access.Action,
	t resource.Type,
) types.GomegaMatcher {
	return SatisfyAll(
		MatchError(access.ErrDenied),
		MatchError(ContainSubstring("%s cannot %s %s:", u.ResourceID(), action, t)),
	)
}

func projectExists(ctx SpecContext, key project.Key) bool {
	GinkgoHelper()
	return MustSucceed(projectSvc.NewRetrieve().
		Where(project.MatchKeys(key)).
		Exists(ctx, db))
}

// createProjectGroup creates a project group with no top parent.
func createProjectGroup(ctx SpecContext, name string) group.Group {
	GinkgoHelper()
	g := group.Group{Name: name, Scope: resource.TypeProject}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return groupSvc.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return g
}

func retrieveProject(ctx SpecContext, key project.Key) project.Project {
	GinkgoHelper()
	var p project.Project
	Expect(projectSvc.NewRetrieve().
		Where(project.MatchKeys(key)).
		Entry(&p).
		Exec(ctx, db)).To(Succeed())
	return p
}

var _ = Describe("Create in a group", func() {
	projectType := resource.ID{Type: resource.TypeProject}
	It(
		"Should refuse the create without update on the group",
		func(ctx SpecContext) {
			u := createUser(ctx)
			g := createProjectGroup(ctx, "Create denied")
			grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType)
			Expect(create(
				AuthedCtx(ctx, u),
				apiproject.CreateRequest{
					Projects: []project.Project{{Name: "Denied", Group: &g.Key}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		},
	)
	It("Should create the project with update on the group", func(ctx SpecContext) {
		u := createUser(ctx)
		g := createProjectGroup(ctx, "Create granted")
		grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType)
		grantOn(ctx, u.ResourceID(), access.ActionUpdate, g.ResourceID())
		res := MustSucceed(create(
			AuthedCtx(ctx, u),
			apiproject.CreateRequest{
				Projects: []project.Project{{Name: "Granted", Group: &g.Key}},
			},
		))
		Expect(retrieveProject(ctx, res.Projects[0].Key).Group).To(Equal(&g.Key))
	})
})
