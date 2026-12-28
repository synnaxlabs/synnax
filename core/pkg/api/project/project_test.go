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
	"fmt"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiimex "github.com/synnaxlabs/synnax/pkg/api/imex"
	apiproject "github.com/synnaxlabs/synnax/pkg/api/project"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Carriers", func() {
	It("Should name the tables that take their records into a project", func() {
		Expect(apiproject.Carriers()).To(Equal(map[string]string{
			"ni_chassis":      "project",
			"ethercat_master": "project",
		}))
	})
})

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
		"Should export the project when retrieve is granted on it and on its records",
		func(ctx SpecContext) {
			proj := createProject(ctx, "exported")
			l := createLog(ctx, proj.Key, "Metrics")
			grantRetrieveOn(
				ctx,
				author.ResourceID(),
				project.ResourceID(proj.Key),
				log.ResourceID(l.Key),
			)
			res := MustSucceed(export(
				AuthedCtx(ctx, author),
				apiproject.ExportRequest{Key: proj.Key, Encoding: apiimex.EncodingJSON},
			))
			Expect(res.Unnamed).To(BeEmpty())
			Expect(res.Files).To(SatisfyAll(
				HaveKey("synnax.json"),
				HaveKey("projects/exported/project.json"),
				HaveKey("projects/exported/logs/metrics.json"),
			))
		},
	)
	It("Should list each left-out link with a name that the subject can read", func(
		ctx SpecContext,
	) {
		proj := createProject(ctx, "left-out")
		fills := make([]ranger.Range, 2)
		view := panel.Panel{Name: "Operations", Project: &proj.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			tabs := make([]panel.Tab, len(fills))
			for i := range fills {
				fills[i] = ranger.Range{
					Name:      fmt.Sprintf("Fill %d", i+1),
					TimeRange: telem.NewRangeSeconds(1, 2),
				}
				if err := rangerSvc.NewWriter(tx).Create(ctx, &fills[i]); err != nil {
					return err
				}
				tabs[i] = panel.Tab{Variant: panel.ResourceTab{
					Key: uuid.New(), Resource: fills[i].ResourceID(),
				}}
			}
			view.Root = panel.Node{Variant: panel.LeafNode{Tabs: tabs}}
			return panelSvc.NewWriter(tx).Create(ctx, &view)
		})).To(Succeed())
		u := createUser(ctx)
		grantRetrieveOn(
			ctx,
			u.ResourceID(),
			proj.ResourceID(),
			panel.ResourceID(view.Key),
			fills[0].ResourceID(),
		)
		const at = "projects/left-out/panels/operations.json"
		res := MustSucceed(export(
			AuthedCtx(ctx, u),
			apiproject.ExportRequest{Key: proj.Key, Encoding: apiimex.EncodingJSON},
		))
		Expect(res.Files).To(HaveKey(at))
		Expect(res.Unnamed).To(ConsistOf(
			apiimex.UnnamedLink{
				Path:   at,
				Record: panel.ResourceID(view.Key),
				Field:  "root.tabs.0.resource",
				Target: fills[0].ResourceID(),
				Name:   new("Fill 1"),
			},
			apiimex.UnnamedLink{
				Path:   at,
				Record: panel.ResourceID(view.Key),
				Field:  "root.tabs.1.resource",
				Target: fills[1].ResourceID(),
			},
		))
	})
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
	It("Should reject the request when retrieve is not granted on a record", func(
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
	It("Should reject a calculation that reads a channel the subject cannot retrieve, "+
		"without its name", func(ctx SpecContext) {
		var (
			proj   = createProject(ctx, "calculated")
			secret = channel.Channel{
				Name:     "secret_" + uuid.New().String()[:8],
				DataType: telem.Float32T,
				Virtual:  true,
			}
			output = channel.Channel{
				Name:     "double",
				DataType: telem.Float32T,
				Virtual:  true,
				Project:  &proj.Key,
			}
			calc = calculation.Calculation{
				Expression: "return " + secret.Name + " * 2",
			}
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := channelSvc.NewWriter(tx)
			if err := w.Create(ctx, &secret); err != nil {
				return err
			}
			if err := w.Create(ctx, &output); err != nil {
				return err
			}
			calc.Output = output.Key()
			return calculationSvc.NewWriter(tx).Create(ctx, &calc)
		})).To(Succeed())
		u := createUser(ctx)
		grantRetrieveOn(
			ctx,
			u.ResourceID(),
			project.ResourceID(proj.Key),
			output.ResourceID(),
			calculation.ResourceID(calc.Key),
		)
		Expect(export(
			AuthedCtx(ctx, u),
			apiproject.ExportRequest{Key: proj.Key, Encoding: apiimex.EncodingJSON},
		)).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			Not(MatchError(ContainSubstring(secret.ResourceID().String()))),
		))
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
		Expect(importBundle(importCtx(ctx, u), newBundle(uuid.New().String()))).Error().
			To(deniedOnType(u, access.ActionCreate, resource.TypeProject))
	})
	It("Should reject the request when create is granted on the project alone", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType)
		Expect(importBundle(importCtx(ctx, u), newBundle(uuid.New().String()))).Error().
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
	It("Should number a taken name when the params ask for it", func(ctx SpecContext) {
		u := createUser(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionCreate, projectType, logType)
		files := newBundle("Stand 3")
		MustSucceed(importBundle(importCtx(ctx, u), files))
		Expect(importBundle(importCtx(ctx, u), files)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("Stand 3 already exists")),
		))
		fctx := AuthedCtx(ctx, u)
		fctx.Set("params", `{"filename":"Imported.zip","rename_if_taken":true}`)
		res := MustSucceed(importBundle(fctx, files))
		Expect(res.Project.Name).To(Equal("Stand 3 (1)"))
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
		Expect(importBundle(AuthedCtx(ctx, u), newBundle(uuid.New().String()))).Error().
			To(MatchError(ContainSubstring("params")))
	})
	It("Should reject an invalid bundle before any access check", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		files := zip.Files{"Metrics.json": []byte("{}")}
		Expect(importBundle(importCtx(ctx, u), files)).Error().
			To(MatchError(ContainSubstring("bundle holds no synnax.json")))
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

		ItFailsStaleReplay(
			send,
			func(ctx context.Context, res apiproject.CreateResponse) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return projectSvc.NewWriter(tx).Delete(ctx, res.Projects[0].Key)
				})).To(Succeed())
			},
		)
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
	rename := func(p project.Project) apiproject.DispatchRequest {
		return apiproject.DispatchRequest{
			Key: p.Key,
			Actions: []project.Action{project.NewSetAction(project.SetPayload{
				Path:  []string{"name"},
				Value: "Renamed " + p.Key.String(),
			})},
		}
	}
	It("Should refuse the dispatch without update on the project", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		p := createProject(ctx, "Dispatch denied")
		Expect(dispatch(AuthedCtx(ctx, u), rename(p))).Error().
			To(Denied(u, access.ActionUpdate, p.ResourceID()))
		Expect(retrieveProject(ctx, p.Key).Name).To(Equal("Dispatch denied"))
	})
	It("Should apply the actions with update on the project", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		p := createProject(ctx, "Dispatch granted")
		grantOn(ctx, u.ResourceID(), access.ActionUpdate, p.ResourceID())
		MustSucceed(dispatch(AuthedCtx(ctx, u), rename(p)))
		Expect(retrieveProject(ctx, p.Key).Name).
			To(Equal("Renamed " + p.Key.String()))
	})
})

var _ = Describe("DeleteRequest", func() {
	It("Should return the resource ID of each project", func() {
		a, b := uuid.New(), uuid.New()
		Expect(apiproject.DeleteRequest{Keys: []project.Key{a, b}}.Records()).
			To(Equal([]resource.ID{project.ResourceID(a), project.ResourceID(b)}))
	})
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

func retrieveProject(ctx SpecContext, key project.Key) project.Project {
	GinkgoHelper()
	var p project.Project
	Expect(projectSvc.NewRetrieve().
		Where(project.MatchKeys(key)).
		Entry(&p).
		Exec(ctx, db)).To(Succeed())
	return p
}
