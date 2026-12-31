// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apiarc "github.com/synnaxlabs/synnax/pkg/api/arc"
	apiarcfolder "github.com/synnaxlabs/synnax/pkg/api/arc/folder"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Folders", func() {
	uniqueName := func() string {
		return "d_" + strings.ReplaceAll(uuid.New().String(), "-", "_")
	}
	retrieveFolder := func(ctx SpecContext, key folder.Key) folder.Folder {
		GinkgoHelper()
		var d folder.Folder
		Expect(arcSvc.NewFolderRetrieve().
			Where(folder.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, db)).To(Succeed())
		return d
	}
	parentsOf := func(ctx SpecContext, id resource.ID) []resource.ID {
		GinkgoHelper()
		key := MustSucceed(resource.ParseUUIDKey(id))
		if id.Type != resource.TypeArc {
			return []resource.ID{
				folder.ResourceID(*retrieveFolder(ctx, key).Parent),
			}
		}
		var a arc.Arc
		Expect(arcSvc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&a).
			Exec(ctx, db)).To(Succeed())
		return []resource.ID{folder.ResourceID(*a.Base().Folder)}
	}
	// newFolder creates a folder under the root as the Core, deleted on cleanup.
	newFolder := func(ctx SpecContext) folder.Folder {
		GinkgoHelper()
		d := folder.Folder{Name: uniqueName()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return arcSvc.NewWriter(tx).CreateFolder(ctx, &d, root)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return arcSvc.NewWriter(tx).DeleteFolder(ctx, d.Key)
			})).To(Succeed())
		})
		return d
	}
	Describe("RetrieveFolders", func() {
		retrieve := func(ctx SpecContext) ([]folder.Folder, error) {
			res, err := retrieveFolders(
				AuthedCtx(ctx, author),
				apiarcfolder.RetrieveRequest{
					Where: &folder.Where{Parents: []folder.Key{root}},
				},
			)
			return res.Folders, err
		}
		It("Should retrieve the folders a folder holds", func(ctx SpecContext) {
			d := newFolder(ctx)
			grantOn(ctx, author.ResourceID(), access.ActionRetrieve, d.ResourceID())
			Expect(retrieve(ctx)).To(ContainElement(d))
		})
		It(
			"Should leave out the folders that the caller cannot retrieve",
			func(ctx SpecContext) {
				d := newFolder(ctx)
				Expect(retrieve(ctx)).ToNot(ContainElement(d))
			},
		)
		It(
			"Should deny a named folder that the caller cannot retrieve",
			func(ctx SpecContext) {
				d := newFolder(ctx)
				Expect(retrieveFolders(
					AuthedCtx(ctx, author),
					apiarcfolder.RetrieveRequest{
						Where: &folder.Where{
							Key: &filter.Set[folder.Key]{Eq: new(d.Key)},
						},
					},
				)).Error().To(MatchError(access.Denied(
					author.ResourceID(),
					access.ActionRetrieve,
					d.ResourceID(),
				).Error()))
			},
		)
	})

	Describe("CreateFolder", func() {
		createIn := func(
			ctx SpecContext,
			parent folder.Key,
		) (apiarc.CreateFolderResponse, error) {
			return createFolder(
				AuthedCtx(ctx, author),
				apiarc.CreateFolderRequest{
					Folders: []folder.Folder{
						{Name: uniqueName(), Parent: &parent},
					},
				},
			)
		}
		grantCreate := func(ctx SpecContext, parent folder.Key) {
			grantOn(
				ctx,
				author.ResourceID(),
				access.ActionCreate,
				resource.ID{Type: resource.TypeArcFolder},
			)
			grantUpdateOn(ctx, author.ResourceID(), folder.ResourceID(parent))
		}
		It(
			"Should create a folder with create access and update on its parent",
			func(ctx SpecContext) {
				grantCreate(ctx, root)
				res := MustSucceed(createIn(ctx, root))
				Expect(res.Folders).To(HaveLen(1))
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return arcSvc.NewWriter(tx).
							DeleteFolder(ctx, res.Folders[0].Key)
					})).To(Succeed())
				})
				Expect(parentsOf(ctx, res.Folders[0].ResourceID())).
					To(ConsistOf(folder.ResourceID(root)))
			},
		)
		It(
			"Should create a folder inside one created before it",
			func(ctx SpecContext) {
				grantCreate(ctx, root)
				outer := folder.Folder{
					Key:    uuid.New(),
					Name:   uniqueName(),
					Parent: &root,
				}
				res := MustSucceed(createFolder(
					AuthedCtx(ctx, author),
					apiarc.CreateFolderRequest{Folders: []folder.Folder{
						outer,
						{Name: uniqueName(), Parent: &outer.Key},
					}},
				))
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						w := arcSvc.NewWriter(tx)
						inner := res.Folders[1].Key
						if err := w.DeleteFolder(ctx, inner); err != nil {
							return err
						}
						return w.DeleteFolder(ctx, outer.Key)
					})).To(Succeed())
				})
				Expect(parentsOf(ctx, res.Folders[1].ResourceID())).
					To(ConsistOf(folder.ResourceID(outer.Key)))
			},
		)
		It("Should reject a request that holds no folders", func(ctx SpecContext) {
			grantCreate(ctx, root)
			Expect(createFolder(
				AuthedCtx(ctx, author),
				apiarc.CreateFolderRequest{},
			)).Error().To(MatchError(validate.ErrRequired))
		})
		It(
			"Should create no folder when a later one in the request fails",
			func(ctx SpecContext) {
				grantCreate(ctx, root)
				first := folder.Folder{
					Key:    uuid.New(),
					Name:   uniqueName(),
					Parent: &root,
				}
				Expect(createFolder(
					AuthedCtx(ctx, author),
					apiarc.CreateFolderRequest{Folders: []folder.Folder{
						first,
						{Name: uniqueName()},
					}},
				)).Error().To(MatchError(validate.ErrRequired))
				var res folder.Folder
				Expect(arcSvc.NewFolderRetrieve().
					Where(folder.MatchKeys(first.Key)).
					Entry(&res).
					Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)
		It("Should put a used name at the position of its folder", func(
			ctx SpecContext,
		) {
			grantCreate(ctx, root)
			name := uniqueName()
			Expect(createFolder(
				AuthedCtx(ctx, author),
				apiarc.CreateFolderRequest{Folders: []folder.Folder{
					{Name: name, Parent: &root},
					{Name: name, Parent: &root},
				}},
			)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(
					"folders.1.name: a folder with this name already exists",
				),
			))
		})
		It("Should reject a folder without a parent", func(ctx SpecContext) {
			grantCreate(ctx, root)
			Expect(createFolder(
				AuthedCtx(ctx, author),
				apiarc.CreateFolderRequest{
					Folders: []folder.Folder{{Name: uniqueName()}},
				},
			)).Error().To(MatchError(validate.ErrRequired))
		})
		It("Should deny a caller without create access", func(ctx SpecContext) {
			grantUpdateOn(ctx, author.ResourceID(), folder.ResourceID(root))
			Expect(createIn(ctx, root)).Error().To(MatchError(access.ErrDenied))
		})
		It(
			"Should deny a caller without update access to the parent",
			func(ctx SpecContext) {
				parent := newFolder(ctx)
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionCreate,
					resource.ID{Type: resource.TypeArcFolder},
				)
				Expect(createIn(ctx, parent.Key)).Error().
					To(denied(author, access.ActionUpdate, parent.ResourceID()))
			},
		)
	})

	Describe("DispatchFolder", func() {
		set := func(path string, value any) folder.Action {
			return folder.NewSetAction(
				folder.SetPayload{Path: []string{path}, Value: value},
			)
		}
		apply := func(
			ctx SpecContext,
			d folder.Folder,
			acts ...folder.Action,
		) error {
			_, err := dispatchFolder(
				AuthedCtx(ctx, author),
				apiarc.DispatchFolderRequest{Key: d.Key, Actions: acts},
			)
			return err
		}
		It("Should rename a folder with update access to it", func(ctx SpecContext) {
			d := newFolder(ctx)
			grantUpdateOn(ctx, author.ResourceID(), d.ResourceID())
			name := uniqueName()
			Expect(apply(ctx, d, set("name", name))).To(Succeed())
			Expect(retrieveFolder(ctx, d.Key).Name).To(Equal(name))
		})
		It("Should deny a caller without update access", func(ctx SpecContext) {
			d := newFolder(ctx)
			Expect(apply(ctx, d, set("name", uniqueName()))).
				To(denied(author, access.ActionUpdate, d.ResourceID()))
			Expect(retrieveFolder(ctx, d.Key).Name).To(Equal(d.Name))
		})
		It(
			"Should move a folder with update access to it and both parents",
			func(ctx SpecContext) {
				dst := newFolder(ctx)
				d := newFolder(ctx)
				grantUpdateOn(
					ctx,
					author.ResourceID(),
					d.ResourceID(),
					folder.ResourceID(root),
					dst.ResourceID(),
				)
				Expect(apply(ctx, d, set("parent", dst.Key))).To(Succeed())
				Expect(parentsOf(ctx, d.ResourceID())).To(ConsistOf(dst.ResourceID()))
			},
		)
		It(
			"Should deny a move without update access to the new parent",
			func(ctx SpecContext) {
				dst := newFolder(ctx)
				d := newFolder(ctx)
				grantUpdateOn(
					ctx,
					author.ResourceID(),
					d.ResourceID(),
					folder.ResourceID(root),
				)
				Expect(apply(ctx, d, set("parent", dst.Key))).
					To(denied(author, access.ActionUpdate, dst.ResourceID()))
				Expect(parentsOf(ctx, d.ResourceID())).
					To(ConsistOf(folder.ResourceID(root)))
			},
		)
	})

	Describe("DeleteFolder", func() {
		deleteDir := func(ctx SpecContext, d folder.Folder) error {
			_, err := deleteFolder(
				AuthedCtx(ctx, author),
				apiarc.DeleteFolderRequest{Keys: []folder.Key{d.Key}},
			)
			return err
		}
		It(
			"Should delete a folder with delete access and update on its parent",
			func(ctx SpecContext) {
				d := folder.Folder{Name: uniqueName()}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).CreateFolder(ctx, &d, root)
				})).
					To(Succeed())
				grantOn(ctx, author.ResourceID(), access.ActionDelete, d.ResourceID())
				grantUpdateOn(ctx, author.ResourceID(), folder.ResourceID(root))
				Expect(deleteDir(ctx, d)).To(Succeed())
				var res folder.Folder
				Expect(arcSvc.NewFolderRetrieve().
					Where(folder.MatchKeys(d.Key)).
					Entry(&res).
					Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)
		It("Should deny a caller without delete access", func(ctx SpecContext) {
			d := newFolder(ctx)
			grantUpdateOn(ctx, author.ResourceID(), folder.ResourceID(root))
			Expect(deleteDir(ctx, d)).
				To(denied(author, access.ActionDelete, d.ResourceID()))
			Expect(retrieveFolder(ctx, d.Key).Name).To(Equal(d.Name))
		})
		It(
			"Should deny a caller without update access to the parent",
			func(ctx SpecContext) {
				d := newFolder(ctx)
				grantOn(ctx, author.ResourceID(), access.ActionDelete, d.ResourceID())
				Expect(deleteDir(ctx, d)).
					To(denied(author, access.ActionUpdate, folder.ResourceID(root)))
				Expect(retrieveFolder(ctx, d.Key).Name).To(Equal(d.Name))
			},
		)
	})

	Describe("A move between a project and the Core-wide Arcs", func() {
		var proj project.Project
		BeforeEach(func(ctx SpecContext) {
			proj = project.Project{Name: uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Project.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())
		})
		projectPath := []string{"project"}
		// moveArc dispatches a move of a into the project, or out of it when in is
		// false.
		moveArc := func(ctx SpecContext, a arc.Arc, in bool) error {
			action := arc.NewRemoveAction(arc.RemovePayload{Key: "project"})
			if in {
				action = arc.NewSetAction(
					arc.SetPayload{Path: projectPath, Value: proj.Key},
				)
			}
			_, err := dispatch(AuthedCtx(ctx, author), apiarc.DispatchRequest{
				Key:     a.Base().Key,
				Actions: []arc.Action{action},
			})
			return err
		}
		moveFolder := func(
			ctx SpecContext,
			d folder.Folder,
			in bool,
		) error {
			action := folder.NewRemoveAction(folder.RemovePayload{Key: "project"})
			if in {
				action = folder.NewSetAction(
					folder.SetPayload{Path: projectPath, Value: proj.Key},
				)
			}
			_, err := dispatchFolder(
				AuthedCtx(ctx, author),
				apiarc.DispatchFolderRequest{
					Key:     d.Key,
					Actions: []folder.Action{action},
				},
			)
			return err
		}
		projectOf := func(ctx SpecContext, a arc.Arc) *project.Key {
			GinkgoHelper()
			var stored arc.Arc
			Expect(arcSvc.NewRetrieve().
				Where(arc.MatchKeys(a.Base().Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			return stored.Base().Project
		}

		It("Should move an Arc with update on it and on the project", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, uniqueName())
			grantUpdateOn(ctx, author.ResourceID(), a.ResourceID(), proj.ResourceID())
			Expect(moveArc(ctx, a, true)).To(Succeed())
			Expect(projectOf(ctx, a)).To(Equal(&proj.Key))
			Expect(moveArc(ctx, a, false)).To(Succeed())
			Expect(projectOf(ctx, a)).To(BeNil())
		})

		It("Should refuse to move an Arc into a project without update on it", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, uniqueName())
			grantUpdateOn(ctx, author.ResourceID(), a.ResourceID())
			Expect(moveArc(ctx, a, true)).
				To(denied(author, access.ActionUpdate, proj.ResourceID()))
			Expect(projectOf(ctx, a)).To(BeNil())
		})

		It("Should refuse to move an Arc out of a project without update on it", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, uniqueName())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return arcSvc.NewWriter(tx).Apply(ctx, a.Base().Key, arc.NewSetAction(
					arc.SetPayload{Path: projectPath, Value: proj.Key},
				))
			})).To(Succeed())
			grantUpdateOn(ctx, author.ResourceID(), a.ResourceID())
			Expect(moveArc(ctx, a, false)).
				To(denied(author, access.ActionUpdate, proj.ResourceID()))
			Expect(projectOf(ctx, a)).To(Equal(&proj.Key))
		})

		It("Should move a folder with update on it and on the project", func(
			ctx SpecContext,
		) {
			d := newFolder(ctx)
			grantUpdateOn(ctx, author.ResourceID(), d.ResourceID(), proj.ResourceID())
			Expect(moveFolder(ctx, d, true)).To(Succeed())
			Expect(retrieveFolder(ctx, d.Key).Project).To(Equal(&proj.Key))
			Expect(moveFolder(ctx, d, false)).To(Succeed())
			Expect(retrieveFolder(ctx, d.Key).Project).To(BeNil())
		})

		It("Should refuse to move a folder into a project without update on it",
			func(ctx SpecContext) {
				d := newFolder(ctx)
				grantUpdateOn(ctx, author.ResourceID(), d.ResourceID())
				Expect(moveFolder(ctx, d, true)).
					To(denied(author, access.ActionUpdate, proj.ResourceID()))
				Expect(retrieveFolder(ctx, d.Key).Project).To(BeNil())
			},
		)

		Describe("of a folder that holds an Arc", func() {
			var (
				d folder.Folder
				a arc.Arc
			)
			BeforeEach(func(ctx SpecContext) {
				d, a = newFolder(ctx), createArc(ctx, uniqueName())
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return arcSvc.NewWriter(tx).Delete(ctx, a.Base().Key)
					})).To(Succeed())
				})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Move(ctx, root, d.Key, a.ResourceID())
				})).To(Succeed())
			})

			It("Should move the Arc too with update on all three", func(
				ctx SpecContext,
			) {
				grantUpdateOn(
					ctx,
					author.ResourceID(),
					d.ResourceID(),
					a.ResourceID(),
					proj.ResourceID(),
				)
				Expect(moveFolder(ctx, d, true)).To(Succeed())
				Expect(projectOf(ctx, a)).To(Equal(&proj.Key))
			})

			It("Should move neither without update on the Arc", func(ctx SpecContext) {
				grantUpdateOn(
					ctx,
					author.ResourceID(),
					d.ResourceID(),
					proj.ResourceID(),
				)
				Expect(moveFolder(ctx, d, true)).
					To(MatchError(access.ErrDenied))
				Expect(retrieveFolder(ctx, d.Key).Project).To(BeNil())
				Expect(projectOf(ctx, a)).To(BeNil())
			})
		})
	})

	Describe("Dispatch set folder", func() {
		// createArcIn creates an Arc in the folder d, deleted on cleanup.
		createArcIn := func(ctx SpecContext, d folder.Folder) arc.Arc {
			GinkgoHelper()
			a := createArc(ctx, uniqueName())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Delete(ctx, a.Base().Key)
				})).To(Succeed())
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return arcSvc.NewWriter(tx).Move(ctx, root, d.Key, a.ResourceID())
			})).
				To(Succeed())
			return a
		}
		setFolder := func(ctx SpecContext, a arc.Arc, to folder.Folder) error {
			_, err := dispatch(AuthedCtx(ctx, author), apiarc.DispatchRequest{
				Key: a.Base().Key,
				Actions: []arc.Action{
					arc.NewSetFolderAction(
						arc.SetFolderPayload{Folder: to.Key},
					),
				},
			})
			return err
		}
		It(
			"Should move an Arc with update access to it and both folders",
			func(ctx SpecContext) {
				src := newFolder(ctx)
				dst := newFolder(ctx)
				a := createArcIn(ctx, src)
				grantUpdateOn(
					ctx,
					author.ResourceID(),
					a.ResourceID(),
					src.ResourceID(),
					dst.ResourceID(),
				)
				Expect(setFolder(ctx, a, dst)).To(Succeed())
				Expect(parentsOf(ctx, a.ResourceID())).To(ConsistOf(dst.ResourceID()))
			},
		)
		DescribeTable(
			"Should refuse the move and keep the Arc in its folder",
			func(ctx SpecContext, refusedOn func(a arc.Arc, src, dst folder.Folder) resource.ID) {
				src := newFolder(ctx)
				dst := newFolder(ctx)
				a := createArcIn(ctx, src)
				refused := refusedOn(a, src, dst)
				grantUpdateOn(ctx, author.ResourceID(), lo.Without(
					[]resource.ID{a.ResourceID(), src.ResourceID(), dst.ResourceID()},
					refused,
				)...)
				Expect(setFolder(ctx, a, dst)).
					To(denied(author, access.ActionUpdate, refused))
				Expect(parentsOf(ctx, a.ResourceID())).To(ConsistOf(src.ResourceID()))
			},
			Entry(
				"without update on the source",
				func(_ arc.Arc, src, _ folder.Folder) resource.ID {
					return src.ResourceID()
				},
			),
			Entry(
				"without update on the destination",
				func(_ arc.Arc, _, dst folder.Folder) resource.ID {
					return dst.ResourceID()
				},
			),
			Entry(
				"without update on the Arc",
				func(a arc.Arc, _, _ folder.Folder) resource.ID {
					return a.ResourceID()
				},
			),
		)
	})
})
