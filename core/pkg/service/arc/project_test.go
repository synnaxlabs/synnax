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
	"context"
	"crypto/rand"
	"maps"
	"slices"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/lsp/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("Projects", func() {
	const moduleF = "export func f() i64 { return 1 }"
	var (
		root           directory.Key
		stand3, stand4 *project.Key
	)
	createProject := func(ctx SpecContext, name string) *project.Key {
		GinkgoHelper()
		p := project.Project{Name: name}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projectSvc.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return projectSvc.NewWriter(tx).Delete(ctx, p.Key)
			})).To(Succeed())
		})
		return &p.Key
	}
	BeforeEach(func(ctx SpecContext) {
		root = rootDirectory(ctx, db).Key
		stand3 = createProject(ctx, "stand_3")
		stand4 = createProject(ctx, "stand_4")
	})
	createDirectory := func(
		ctx SpecContext,
		name string,
		parent directory.Key,
		p *project.Key,
	) directory.Directory {
		GinkgoHelper()
		d := directory.Directory{Name: name, Project: p}
		Expect(write(ctx, func(w arc.Writer) error {
			return w.CreateDirectory(ctx, &d, parent)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(write(ctx, func(w arc.Writer) error {
				return w.DeleteDirectory(ctx, d.Key)
			})).To(Succeed())
		})
		return d
	}
	createArc := func(
		ctx SpecContext,
		t arc.Type,
		p *project.Key,
		name, raw string,
	) arc.Arc {
		GinkgoHelper()
		return createDeleted(ctx, newArc(t, arc.Base{
			Name:    name,
			Project: p,
			Source:  arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
		}))
	}
	// createIn creates the module limits in the directory parent.
	createIn := func(ctx SpecContext, parent directory.Key) arc.Arc {
		GinkgoHelper()
		a := createArc(ctx, arc.TypeModule, nil, "limits", moduleF)
		Expect(write(ctx, func(w arc.Writer) error {
			return w.Move(ctx, root, parent, a.ResourceID())
		})).To(Succeed())
		return a
	}
	storedArc := func(ctx SpecContext, a arc.Arc) arc.Base {
		GinkgoHelper()
		var stored arc.Arc
		Expect(svc.NewRetrieve().
			Where(arc.MatchKeys(a.Base().Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		return stored.Base()
	}
	storedDirectory := func(ctx SpecContext, key directory.Key) directory.Directory {
		GinkgoHelper()
		var stored directory.Directory
		Expect(svc.NewDirectoryRetrieve().
			Where(directory.MatchKeys(key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		return stored
	}
	setProject := func(p *project.Key) arc.Action {
		if p == nil {
			return arc.NewRemoveAction(arc.RemovePayload{Key: "project"})
		}
		return arc.NewSetAction(arc.SetPayload{Path: []string{"project"}, Value: *p})
	}
	setDirectoryProject := func(p *project.Key) directory.Action {
		if p == nil {
			return directory.NewRemoveAction(directory.RemovePayload{Key: "project"})
		}
		return directory.NewSetAction(
			directory.SetPayload{Path: []string{"project"}, Value: *p},
		)
	}
	moveArc := func(ctx SpecContext, a arc.Arc, p *project.Key) error {
		return dispatch(ctx, a.Base().Key, "move", []arc.Action{setProject(p)})
	}
	moveDirectory := func(ctx SpecContext, key directory.Key, p *project.Key) error {
		return write(ctx, func(w arc.Writer) error {
			return w.ApplyDirectory(ctx, key, setDirectoryProject(p))
		})
	}
	// moveWithDirectory puts a in a new directory of its project and moves the
	// directory to p.
	moveWithDirectory := func(ctx SpecContext, a arc.Arc, p *project.Key) error {
		GinkgoHelper()
		d := createDirectory(ctx, "interlocks", root, a.Base().Project)
		DeferCleanup(func(ctx SpecContext) {
			Expect(write(ctx, func(w arc.Writer) error {
				return w.Move(ctx, d.Key, root, a.ResourceID())
			})).To(Succeed())
		})
		Expect(write(ctx, func(w arc.Writer) error {
			return w.Move(ctx, root, d.Key, a.ResourceID())
		})).To(Succeed())
		return moveDirectory(ctx, d.Key, p)
	}
	// afterResync waits for a debounced resync, which can take over a second to compile
	// on a loaded computer.
	afterResync := func(actual any) AsyncAssertion {
		GinkgoHelper()
		return Eventually(actual).WithTimeout(5 * time.Second)
	}

	Describe("Placement", func() {
		It("Should store the project of a new Arc in the root directory", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, arc.TypeAutomation, stand3, "pressure_interlock", "")
			stored := storedArc(ctx, a)
			Expect(stored.Project).To(Equal(stand3))
			Expect(stored.Directory).To(HaveValue(Equal(root)))
		})

		It("Should store the project of a new directory in the root directory", func(
			ctx SpecContext,
		) {
			d := createDirectory(ctx, "interlocks", root, stand3)
			Expect(d.Project).To(Equal(stand3))
			Expect(storedDirectory(ctx, d.Key).Project).To(Equal(stand3))
		})

		It("Should give a deeper directory the project of its parent", func(
			ctx SpecContext,
		) {
			parent := createDirectory(ctx, "interlocks", root, stand3)
			child := createDirectory(ctx, "valves", parent.Key, stand4)
			Expect(storedDirectory(ctx, child.Key).Project).To(Equal(stand3))
		})

		It("Should refuse an Arc in a project that does not exist", func(
			ctx SpecContext,
		) {
			a := newModule(arc.Base{
				Name:    "limits",
				Project: new(uuid.New()),
				Source:  arc.Source{Variant: arc.TextSource{}},
			})
			Expect(write(ctx, func(w arc.Writer) error { return w.Create(ctx, &a) })).
				To(MatchError(ContainSubstring("project")))
		})

		It("Should move an Arc into the project of its new directory", func(
			ctx SpecContext,
		) {
			d := createDirectory(ctx, "interlocks", root, stand3)
			a := createIn(ctx, d.Key)
			stored := storedArc(ctx, a)
			Expect(stored.Project).To(Equal(stand3))
			Expect(stored.Directory).To(HaveValue(Equal(d.Key)))
		})

		It("Should keep the project of an Arc that moves to the root", func(
			ctx SpecContext,
		) {
			d := createDirectory(ctx, "interlocks", root, stand3)
			a := createIn(ctx, d.Key)
			Expect(write(ctx, func(w arc.Writer) error {
				return w.Move(ctx, d.Key, root, a.ResourceID())
			})).To(Succeed())
			Expect(storedArc(ctx, a).Project).To(Equal(stand3))
		})

		DescribeTable("Should move an Arc to the root when only its project changes",
			func(ctx SpecContext, core bool) {
				d := createDirectory(ctx, "interlocks", root, stand3)
				a := createIn(ctx, d.Key)
				to := stand4
				if core {
					to = nil
				}
				Expect(moveArc(ctx, a, to)).To(Succeed())
				stored := storedArc(ctx, a)
				Expect(stored.Project).To(Equal(to))
				Expect(stored.Directory).To(HaveValue(Equal(root)))
			},
			Entry("into another project", false),
			Entry("into the Core-wide part", true),
		)

		It("Should move a directory to the root when only its project changes", func(
			ctx SpecContext,
		) {
			parent := createDirectory(ctx, "interlocks", root, stand3)
			child := createDirectory(ctx, "valves", parent.Key, nil)
			Expect(moveDirectory(ctx, child.Key, stand4)).To(Succeed())
			stored := storedDirectory(ctx, child.Key)
			Expect(stored.Project).To(Equal(stand4))
			Expect(stored.Parent).To(HaveValue(Equal(root)))
		})

		DescribeTable("Should move all that a directory holds with it",
			func(ctx SpecContext, move func(SpecContext, directory.Key) error) {
				parent := createDirectory(ctx, "interlocks", root, nil)
				child := createDirectory(ctx, "valves", parent.Key, nil)
				outer := createIn(ctx, parent.Key)
				inner := createIn(ctx, child.Key)
				Expect(move(ctx, parent.Key)).To(Succeed())
				Expect(storedDirectory(ctx, parent.Key).Project).To(Equal(stand3))
				Expect(storedDirectory(ctx, child.Key).Project).To(Equal(stand3))
				Expect(storedDirectory(ctx, child.Key).Parent).
					To(HaveValue(Equal(parent.Key)))
				Expect(storedArc(ctx, outer).Project).To(Equal(stand3))
				Expect(storedArc(ctx, inner).Project).To(Equal(stand3))
				Expect(storedArc(ctx, inner).Directory).
					To(HaveValue(Equal(child.Key)))
			},
			Entry("by its project", func(ctx SpecContext, key directory.Key) error {
				return moveDirectory(ctx, key, stand3)
			}),
			Entry("by its parent", func(ctx SpecContext, key directory.Key) error {
				GinkgoHelper()
				to := createDirectory(ctx, "stand_3_programs", root, stand3)
				DeferCleanup(func(ctx SpecContext) {
					Expect(write(ctx, func(w arc.Writer) error {
						return w.Move(ctx, to.Key, root, directory.ResourceID(key))
					})).To(Succeed())
				})
				return write(ctx, func(w arc.Writer) error {
					return w.Move(ctx, root, to.Key, directory.ResourceID(key))
				})
			}),
		)

		It("Should broadcast the root directory that a new project sets", func(
			ctx SpecContext,
		) {
			d := createDirectory(ctx, "interlocks", root, stand3)
			a := createIn(ctx, d.Key)
			rec := &Recorder[arc.Key, arc.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(moveArc(ctx, a, stand4)).To(Succeed())
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(2))
			Expect(seen[0].DispatchKey).To(Equal("move"))
			Expect(seen[0].Actions).To(Equal([]arc.Action{setProject(stand4)}))
			Expect(seen[1].DispatchKey).To(BeEmpty())
			Expect(seen[1].Actions).To(Equal([]arc.Action{
				arc.NewSetDirectoryAction(arc.SetDirectoryPayload{Directory: root}),
			}))
		})

		It("Should broadcast the project that a new directory sets", func(
			ctx SpecContext,
		) {
			d := createDirectory(ctx, "interlocks", root, stand3)
			a := createArc(ctx, arc.TypeModule, nil, "limits", moduleF)
			rec := &Recorder[arc.Key, arc.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(write(ctx, func(w arc.Writer) error {
				return w.Move(ctx, root, d.Key, a.ResourceID())
			})).To(Succeed())
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(2))
			Expect(seen[1].Actions).To(Equal([]arc.Action{setProject(stand3)}))
		})

		It("Should broadcast the change to each entry of a moved directory", func(
			ctx SpecContext,
		) {
			parent := createDirectory(ctx, "interlocks", root, nil)
			child := createDirectory(ctx, "valves", parent.Key, nil)
			rec := &Recorder[directory.Key, directory.Action]{}
			DeferCleanup(svc.OnDirectoryAction(rec.Record))
			Expect(write(ctx, func(w arc.Writer) error {
				return w.WithDispatchKey("move").
					ApplyDirectory(ctx, parent.Key, setDirectoryProject(stand3))
			})).To(Succeed())
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(2))
			Expect(seen[0].Key).To(Equal(parent.Key))
			Expect(seen[0].DispatchKey).To(Equal("move"))
			Expect(seen[1].Key).To(Equal(child.Key))
			Expect(seen[1].DispatchKey).To(BeEmpty())
			Expect(seen[1].Actions).
				To(Equal([]directory.Action{setDirectoryProject(stand3)}))
		})
	})

	Describe("Names", func() {
		It("Should let two projects each hold a pressure_interlock program", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, arc.TypeAutomation, stand3, "pressure_interlock", "")
			b := createArc(ctx, arc.TypeAutomation, stand4, "pressure_interlock", "")
			Expect(storedArc(ctx, a).Name).To(Equal(storedArc(ctx, b).Name))
		})

		DescribeTable("Should refuse a name that the new Arc's tier or the other holds",
			func(ctx SpecContext, held, made func() *project.Key, message string) {
				createArc(ctx, arc.TypeModule, held(), "limits", moduleF)
				a := newModule(arc.Base{
					Name:    "limits",
					Project: made(),
					Source:  arc.Source{Variant: arc.TextSource{}},
				})
				Expect(write(ctx, func(w arc.Writer) error {
					return w.Create(ctx, &a)
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry(
				"in one project",
				func() *project.Key { return stand3 },
				func() *project.Key { return stand3 },
				"name: an Arc with this name already exists in this project",
			),
			Entry(
				"in a project, held Core-wide",
				func() *project.Key { return nil },
				func() *project.Key { return stand3 },
				"name: an Arc with this name already exists in Global",
			),
			Entry(
				"Core-wide, held in a project",
				func() *project.Key { return stand3 },
				func() *project.Key { return nil },
				"name: an Arc with this name already exists in a project",
			),
		)

		It("Should refuse a directory whose name a Core-wide module holds", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, nil, "limits", moduleF)
			d := directory.Directory{Name: "limits", Project: stand3}
			Expect(write(ctx, func(w arc.Writer) error {
				return w.CreateDirectory(ctx, &d, root)
			})).To(MatchError(ContainSubstring(
				"name: an Arc with this name already exists in Global",
			)))
		})

		It("Should refuse a move into the Core-wide part when a project holds the name",
			func(ctx SpecContext) {
				a := createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
				createArc(ctx, arc.TypeModule, stand4, "limits", moduleF)
				Expect(moveArc(ctx, a, nil)).To(MatchError(ContainSubstring(
					`name: an Arc named "limits" already exists in a project`,
				)))
				Expect(storedArc(ctx, a).Project).To(Equal(stand3))
			},
		)

		It("Should refuse a move into a project that holds the name", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
			createArc(ctx, arc.TypeModule, stand4, "limits", moduleF)
			Expect(moveArc(ctx, a, stand4)).To(MatchError(ContainSubstring(
				`name: an Arc named "limits" already exists in this project`,
			)))
		})

		Describe("NameProject", func() {
			name := func(key project.Key) (string, bool) {
				return "stand_3", key == *stand3
			}
			// create makes the module limits in p.
			create := func(ctx SpecContext, p *project.Key) error {
				a := newModule(arc.Base{
					Name:    "limits",
					Project: p,
					Source:  arc.Source{Variant: arc.TextSource{}},
				})
				return write(ctx, func(w arc.Writer) error { return w.Create(ctx, &a) })
			}

			DescribeTable("Should name the project that holds the name", func(
				ctx SpecContext,
				made func() *project.Key,
			) {
				createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
				const named = "name: an Arc with this name already exists " +
					`in the project "stand_3"`
				err := arc.NameProject(create(ctx, made()), name)
				Expect(err).To(SatisfyAll(
					MatchError(validate.ErrValidation), MatchError(named),
				))
				codec := errors.NewCodec(validate.ErrorProvider())
				Expect(codec.Decode(codec.Encode(err, false))).To(MatchError(named))
			},
				Entry("for a new global Arc", func() *project.Key { return nil }),
				Entry("for a new Arc of the project", func() *project.Key {
					return stand3
				}),
			)

			It("Should name the project in the error of a move", func(ctx SpecContext) {
				createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
				a := createArc(ctx, arc.TypeModule, stand4, "limits", moduleF)
				Expect(arc.NameProject(moveArc(ctx, a, nil), name)).To(MatchError(
					`name: an Arc named "limits" already exists in the project "stand_3"`,
				))
			})

			It("Should keep the path of the error", func(ctx SpecContext) {
				createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
				err := arc.NameProject(
					validate.PathedError(create(ctx, nil), "0"), name,
				)
				Expect(MustBeOK(errors.AsType[validate.PathError](err)).Path).
					To(Equal([]string{"0", "name"}))
				Expect(err).To(MatchError(HaveSuffix(`in the project "stand_3"`)))
			})

			It("Should keep the text for a project with no name to show", func(
				ctx SpecContext,
			) {
				createArc(ctx, arc.TypeModule, stand4, "limits", moduleF)
				err := create(ctx, nil)
				Expect(err).To(MatchError(ContainSubstring("in a project")))
				Expect(arc.NameProject(err, name)).To(Equal(err))
			})

			It("Should return any other error unchanged", func(ctx SpecContext) {
				asked := false
				unnamed := func(project.Key) (string, bool) {
					asked = true
					return "", false
				}
				Expect(arc.NameProject(nil, unnamed)).To(Succeed())
				Expect(arc.NameProject(validate.ErrValidation, unnamed)).
					To(Equal(validate.ErrValidation))
				createArc(ctx, arc.TypeModule, nil, "limits", moduleF)
				err := create(ctx, stand3)
				Expect(err).To(MatchError(ContainSubstring("in Global")))
				Expect(arc.NameProject(err, unnamed)).To(Equal(err))
				Expect(asked).To(BeFalse())
			})
		})

		It("Should let a directory hold a name that the Core-wide part holds", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, nil, "common_limits", moduleF)
			d := createDirectory(ctx, "interlocks", root, stand3)
			a := createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
			Expect(write(ctx, func(w arc.Writer) error {
				if err := w.Move(ctx, root, d.Key, a.ResourceID()); err != nil {
					return err
				}
				return w.Apply(ctx, a.Base().Key, arc.NewSetAction(arc.SetPayload{
					Path: []string{"name"}, Value: "common_limits",
				}))
			})).To(Succeed())
		})
	})

	Describe("Sight", func() {
		compile := func(
			ctx SpecContext,
			p *project.Key,
			raw string,
		) error {
			GinkgoHelper()
			a := createArc(ctx, arc.TypeAutomation, p, "pressure_interlock", raw)
			_, err := svc.CompileProgram(ctx, a.Base().Key)
			return err
		}
		unknown := func(path string) OmegaMatcher {
			return MatchError(ContainSubstring(
				"import failed: unknown module \"" + path + "\"",
			))
		}

		It("Should import a Core-wide module and a module of its own project", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, nil, "shared", moduleF)
			createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
			Expect(compile(ctx, stand3, "import shared\nimport limits\n\n"+
				"func g() i64 { return shared.f() + limits.f() }")).To(Succeed())
		})

		It("Should not see a module of another project", func(ctx SpecContext) {
			createArc(ctx, arc.TypeModule, stand4, "limits", moduleF)
			Expect(compile(
				ctx, stand3, "import limits\n\nfunc g() i64 { return limits.f() }",
			)).To(unknown("limits"))
		})

		It("Should not see a module below a directory of another project", func(
			ctx SpecContext,
		) {
			d := createDirectory(ctx, "interlocks", root, stand4)
			createIn(ctx, d.Key)
			const raw = "import interlocks.limits\n\n" +
				"func g() i64 { return limits.f() }"
			Expect(compile(ctx, stand3, raw)).To(unknown("interlocks.limits"))
			Expect(compile(ctx, stand4, raw)).To(Succeed())
		})

		It("Should not show a module of a project to a Core-wide program", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
			Expect(compile(
				ctx, nil, "import limits\n\nfunc g() i64 { return limits.f() }",
			)).To(unknown("limits"))
		})

		It("Should read each project's own module at one import path", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
			createArc(
				ctx,
				arc.TypeModule,
				stand4,
				"limits",
				"export func high() i64 { return 2 }",
			)
			Expect(compile(
				ctx, stand3, "import limits\n\nfunc g() i64 { return limits.f() }",
			)).To(Succeed())
			Expect(compile(
				ctx, stand4, "import limits\n\nfunc g() i64 { return limits.high() }",
			)).To(Succeed())
		})

		It("Should compile again when the program leaves its project during a compile",
			func(ctx SpecContext) {
				createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
				a := createArc(
					ctx,
					arc.TypeAutomation,
					stand3,
					"pressure_interlock",
					"import limits\n\nfunc g() i64 { return limits.f() }",
				)
				moved := false
				s := openService(ctx, compileThen(func(
					compileCtx context.Context,
					_ arc.AutomationArc,
				) {
					// A resync compiles too, on a context of its own.
					if compileCtx.Value(deployMarker{}) == nil || moved {
						return
					}
					moved = true
					Expect(moveArc(ctx, a, nil)).To(Succeed())
				}))
				Expect(s.CompileProgram(
					context.WithValue(ctx, deployMarker{}, true), a.Base().Key,
				)).Error().To(unknown("limits"))
			},
		)

		It("Should refuse a Core-wide module that imports a module of a project", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
			createArc(
				ctx,
				arc.TypeModule,
				nil,
				"shared",
				"import limits\n\nexport func f() i64 { return limits.f() }",
			)
			Expect(compile(
				ctx, stand3, "import shared\n\nfunc g() i64 { return shared.f() }",
			)).To(SatisfyAll(
				MatchError(ContainSubstring("shared")),
				unknown("limits"),
			))
		})
	})

	Describe("Channels", func() {
		var (
			// at3 and at4 are pressure.pt_01 in the two projects, and wide is
			// facility.pt_01 in Global.
			at3, at4, wide channel.Channel
			folder4        group.Group
		)
		createFolder := func(
			ctx SpecContext,
			p *project.Key,
			name string,
		) (group.Group, error) {
			g := group.Group{Name: name, Scope: resource.TypeChannel}
			if p != nil {
				g.Parent = new(project.ResourceID(*p))
			}
			if err := db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &g)
			}); err != nil {
				return group.Group{}, err
			}
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := channelSvc.NewWriter(tx)
					if err := w.DeleteTombstones(ctx, g.Key); err != nil {
						return err
					}
					return groupSvc.NewWriter(tx).Delete(ctx, g.Key)
				})).To(Succeed())
			})
			return g, nil
		}
		createIn := func(ctx SpecContext, g group.Group) channel.Channel {
			GinkgoHelper()
			chs := []channel.Channel{{
				Name:     "pt_01",
				DataType: telem.Float64T,
				Virtual:  true,
				Group:    &g.Key,
			}}
			createChannels(ctx, chs)
			return chs[0]
		}
		BeforeEach(func(ctx SpecContext) {
			at3 = createIn(ctx, MustSucceed(createFolder(ctx, stand3, "pressure")))
			folder4 = MustSucceed(createFolder(ctx, stand4, "pressure"))
			at4 = createIn(ctx, folder4)
			wide = createIn(ctx, MustSucceed(createFolder(ctx, nil, "facility")))
		})
		reading := func(path string) string {
			return "func f() f64 { return " + path + " }"
		}
		reads := func(ctx SpecContext, a arc.Arc) []channel.Key {
			GinkgoHelper()
			program := MustSucceed(svc.CompileProgram(ctx, a.Base().Key)).Program
			return lo.Map(
				slices.Collect(maps.Keys(program.Functions[0].Channels.Read)),
				func(k uint32, _ int) channel.Key { return channel.Key(k) },
			)
		}

		It("Should compile a program of each project against its own channel", func(
			ctx SpecContext,
		) {
			for p, ch := range map[*project.Key]channel.Channel{
				stand3: at3, stand4: at4,
			} {
				a := createArc(
					ctx, arc.TypeAutomation, p, "monitor", reading("pressure.pt_01"),
				)
				Expect(reads(ctx, a)).To(ConsistOf(ch.Key()))
			}
		})

		// storedReads returns the reads list of a as the Core stores it.
		storedReads := func(ctx SpecContext, a arc.Arc) func() []channel.Key {
			return func() []channel.Key { return storedArc(ctx, a).Reads }
		}

		DescribeTable("Should compile a program that moves against the channel of its "+
			"new project",
			func(ctx SpecContext, move func(SpecContext, arc.Arc) error) {
				a := createArc(
					ctx,
					arc.TypeAutomation,
					stand3,
					"monitor",
					reading("pressure.pt_01"),
				)
				afterResync(storedReads(ctx, a)).Should(ConsistOf(at3.Key()))
				Expect(move(ctx, a)).To(Succeed())
				Expect(storedArc(ctx, a).Project).To(Equal(stand4))
				Expect(reads(ctx, a)).To(ConsistOf(at4.Key()))
				afterResync(storedReads(ctx, a)).Should(ConsistOf(at4.Key()))
			},
			Entry("by its project", func(ctx SpecContext, a arc.Arc) error {
				return moveArc(ctx, a, stand4)
			}),
			Entry("by its directory", func(ctx SpecContext, a arc.Arc) error {
				return moveWithDirectory(ctx, a, stand4)
			}),
		)

		It("Should move a program that reads a deleted channel", func(ctx SpecContext) {
			a := createArc(
				ctx, arc.TypeAutomation, stand3, "monitor", reading("pressure.pt_01"),
			)
			afterResync(storedReads(ctx, a)).Should(ConsistOf(at3.Key()))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, at3.Key(), false)
			})).To(Succeed())
			Expect(moveArc(ctx, a, stand4)).To(Succeed())
			Expect(reads(ctx, a)).To(ConsistOf(at4.Key()))
		})

		It("Should keep the channels that the Driver took when a deployed program "+
			"moves, until the next deploy", func(ctx SpecContext) {
			a := createArc(
				ctx, arc.TypeAutomation, stand3, "monitor", reading("pressure.pt_01"),
			)
			key := a.Base().Key
			taken := func() []channel.Key {
				GinkgoHelper()
				return MustSucceed(svc.RetrieveDrift(ctx, db, key))[key].Reads
			}
			deploy(ctx, key)
			Expect(taken()).To(ConsistOf(at3.Key()))
			Expect(moveArc(ctx, a, stand4)).To(Succeed())
			Expect(taken()).To(ConsistOf(at3.Key()))
			deploy(ctx, key)
			Expect(taken()).To(ConsistOf(at4.Key()))
		})

		It("Should list only the channels that a program still sees when it moves to "+
			"Global", func(ctx SpecContext) {
			a := createArc(
				ctx,
				arc.TypeAutomation,
				stand3,
				"monitor",
				reading("pressure.pt_01 + facility.pt_01")+
					"\n\nfacility.pt_01 * 2.0 -> pressure.pt_01",
			)
			afterResync(storedReads(ctx, a)).Should(ConsistOf(at3.Key(), wide.Key()))
			Expect(storedArc(ctx, a).Writes).To(ConsistOf(at3.Key()))
			Expect(moveArc(ctx, a, nil)).To(Succeed())
			stored := storedArc(ctx, a)
			Expect(stored.Reads).To(ConsistOf(wide.Key()))
			Expect(stored.Writes).To(BeEmpty())
			Expect(svc.CompileProgram(ctx, a.Base().Key)).Error().
				To(MatchError(ContainSubstring("pressure.pt_01")))
		})

		It("Should refuse to move a graph away from the channel of a node", func(
			ctx SpecContext,
		) {
			b := pipeBase("monitor", at3.Key(), wide.Key())
			b.Project = stand3
			a := createDeleted(ctx, newArc(arc.TypeAutomation, b))
			Expect(moveArc(ctx, a, stand4)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot reference channel "+at3.Key().String(),
				)),
			))
			Expect(storedArc(ctx, a).Project).To(Equal(stand3))
		})

		It("Should compile a program of any project against a global channel", func(
			ctx SpecContext,
		) {
			for name, p := range map[string]*project.Key{
				"monitor_all": nil, "monitor_3": stand3, "monitor_4": stand4,
			} {
				a := createArc(
					ctx, arc.TypeAutomation, p, name, reading("facility.pt_01"),
				)
				Expect(reads(ctx, a)).To(ConsistOf(wide.Key()))
			}
		})

		It(
			"Should not compile a global program that names a project's channel",
			func(
				ctx SpecContext,
			) {
				a := createArc(
					ctx, arc.TypeAutomation, nil, "monitor", reading("pressure.pt_01"),
				)
				Expect(svc.CompileProgram(ctx, a.Base().Key)).Error().
					To(MatchError(ContainSubstring("pressure.pt_01")))
			},
		)

		It("Should refuse a global folder with the name of a project's folder", func(
			ctx SpecContext,
		) {
			Expect(createFolder(ctx, nil, "pressure")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists in a project")),
			))
		})

		It("Should read the text of an Arc with its project", func(ctx SpecContext) {
			raw := reading("pressure.pt_01")
			a := createArc(ctx, arc.TypeAutomation, stand3, "monitor", raw)
			text, ok := MustSucceed2(svc.ReadText(ctx, db, a.Base().Key))
			Expect(ok).To(BeTrue())
			Expect(text).To(Equal(resolver.Text{Source: raw, Project: stand3}))
		})

		Describe("Editor", func() {
			// diagnose opens a document for the resource id that names path, as a
			// subject that can retrieve every record but hidden, and returns the
			// messages of its diagnostics.
			diagnose := func(
				ctx SpecContext,
				id resource.ID,
				path string,
				hidden ...resource.ID,
			) []string {
				GinkgoHelper()
				server := MustSucceed(svc.NewLSP(arc.LSPConfig{
					Allowed: func(context.Context) (func(resource.ID) bool, error) {
						return func(id resource.ID) bool {
							return !slices.Contains(hidden, id)
						}, nil
					},
					Rename: noRename,
				}))
				DeferCleanup(func(ctx SpecContext) {
					Expect(server.Shutdown(ctx)).To(Succeed())
				})
				client := &MockClient{}
				server.SetClient(client)
				doc := uri.URI("arc://text/" +
					strings.ReplaceAll(id.String(), ":", "%3A") + "/" + rand.Text())
				OpenArcDocument(server, ctx, doc, reading(path))
				return lo.Map(client.Diagnostics(), func(
					d protocol.Diagnostic, _ int,
				) string {
					return DiagnosticMessage(d)
				})
			}
			undefined := ContainElement(ContainSubstring("pressure"))

			It("Should read the channels of the project of an open program", func(
				ctx SpecContext,
			) {
				a := createArc(ctx, arc.TypeAutomation, stand3, "monitor", "")
				Expect(diagnose(ctx, a.ResourceID(), "pressure.pt_01")).To(BeEmpty())
				wide := createArc(ctx, arc.TypeAutomation, nil, "monitor_all", "")
				Expect(diagnose(ctx, wide.ResourceID(), "pressure.pt_01")).
					To(undefined)
			})

			It("Should read the channels of the place of a new channel", func(
				ctx SpecContext,
			) {
				Expect(diagnose(ctx, project.ResourceID(*stand4), "pressure.pt_01")).
					To(BeEmpty())
				Expect(diagnose(ctx, folder4.ResourceID(), "pressure.pt_01")).
					To(BeEmpty())
				facility := group.ResourceID(*wide.Group)
				Expect(diagnose(ctx, facility, "pressure.pt_01")).To(undefined)
				Expect(diagnose(ctx, facility, "facility.pt_01")).To(BeEmpty())
			})

			It("Should read only global channels for a place the subject cannot "+
				"retrieve", func(ctx SpecContext) {
				id := folder4.ResourceID()
				Expect(diagnose(ctx, id, "pressure.pt_01", id)).To(undefined)
				Expect(diagnose(ctx, id, "facility.pt_01", id)).To(BeEmpty())
			})
		})
	})

	Describe("Editor", func() {
		// open opens raw as the text of a and returns the labels that the editor offers
		// at a position, and the client.
		open := func(
			ctx SpecContext,
			a arc.Arc,
			raw string,
		) (func(line, char uint32) []string, *MockClient) {
			GinkgoHelper()
			server := MustSucceed(svc.NewLSP(lspConfig))
			DeferCleanup(func(ctx SpecContext) {
				Expect(server.Shutdown(ctx)).To(Succeed())
			})
			client := &MockClient{}
			server.SetClient(client)
			doc := uri.URI("arc://text/" +
				strings.ReplaceAll(a.ResourceID().String(), ":", "%3A") + "/" +
				rand.Text())
			OpenArcDocument(server, ctx, doc, raw)
			return func(line, char uint32) []string {
				GinkgoHelper()
				items := Completion(server, ctx, doc, line, char).Items
				labels := make([]string, len(items))
				for i, item := range items {
					labels[i] = item.Label
				}
				return labels
			}, client
		}
		unknown := ConsistOf(WithTransform(
			DiagnosticMessage, ContainSubstring(`unknown module "limits"`),
		))
		const importer = "import limits\n\nfunc g() i64 { return limits.f() }"

		It("Should show a program the modules of its own project", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
			a := createArc(ctx, arc.TypeAutomation, stand3, "pressure_interlock", "")
			_, client := open(ctx, a, importer)
			Expect(client.Diagnostics()).To(BeEmpty())
		})

		It("Should report a module of another project as unknown", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, stand4, "limits", moduleF)
			a := createArc(ctx, arc.TypeAutomation, stand3, "pressure_interlock", "")
			_, client := open(ctx, a, importer)
			Expect(client.Diagnostics()).To(unknown)
		})

		It("Should offer only the modules that the program sees", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, nil, "limits_shared", moduleF)
			createArc(ctx, arc.TypeModule, stand3, "limits_own", moduleF)
			createArc(ctx, arc.TypeModule, stand4, "limits_other", moduleF)
			a := createArc(ctx, arc.TypeAutomation, stand3, "pressure_interlock", "")
			complete, _ := open(ctx, a, "import limits_")
			Expect(complete(0, 14)).To(SatisfyAll(
				ContainElements("limits_shared", "limits_own"),
				Not(ContainElement("limits_other")),
			))
		})

		It("Should analyze an open program again when it moves into a project", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
			a := createArc(ctx, arc.TypeAutomation, nil, "pressure_interlock", "")
			_, client := open(ctx, a, importer)
			Expect(client.Diagnostics()).To(unknown)
			Expect(moveArc(ctx, a, stand3)).To(Succeed())
			Eventually(client.Diagnostics).Should(BeEmpty())
		})
	})

	Describe("Tasks", func() {
		const importer = "import limits\n\nfunc g() i64 { return limits.f() }"
		// deployed deploys a and returns the key of its task.
		deployed := func(ctx SpecContext, a arc.Arc) task.Key {
			GinkgoHelper()
			var tsk *task.Task
			Expect(write(ctx, func(w arc.Writer) (err error) {
				tsk, err = w.UpdateTask(
					ctx, a.Base().Key, arc.TaskUpdate{Rack: new(testRack.Key)},
				)
				return err
			})).To(Succeed())
			return tsk.Key
		}
		configHash := func(ctx SpecContext, key task.Key) func() string {
			return func() string { return retrieveTask(ctx, db, key).ConfigHash }
		}
		// settled waits until no resync changes the hash of the task and returns it.
		settled := func(ctx SpecContext, key task.Key) string {
			GinkgoHelper()
			var hash string
			afterResync(func(g Gomega) {
				hash = configHash(ctx, key)()
				g.Consistently(
					configHash(ctx, key), 30*time.Millisecond, 5*time.Millisecond,
				).Should(Equal(hash))
			}).Should(Succeed())
			return hash
		}

		It("Should create the task in the project of its Arc", func(ctx SpecContext) {
			a := createArc(ctx, arc.TypeAutomation, stand3, "pressure_interlock", "")
			Expect(retrieveTask(ctx, db, deployed(ctx, a)).Project).To(Equal(stand3))
		})

		It("Should give a task to each of two Arcs that share a name", func(
			ctx SpecContext,
		) {
			const name = "pressure_interlock"
			for _, dir := range []string{"interlocks", "valves"} {
				d := createDirectory(ctx, dir, root, stand3)
				a := createArc(ctx, arc.TypeAutomation, stand3, name, "")
				Expect(write(ctx, func(w arc.Writer) error {
					return w.Move(ctx, root, d.Key, a.ResourceID())
				})).To(Succeed())
				Expect(retrieveTask(ctx, db, deployed(ctx, a)).Name).To(Equal(name))
			}
		})

		DescribeTable("Should move the task in the write that moves its Arc",
			func(ctx SpecContext, move func(SpecContext, arc.Arc) error) {
				a := createArc(ctx, arc.TypeAutomation, nil, "pressure_interlock", "")
				key := deployed(ctx, a)
				Expect(retrieveTask(ctx, db, key).Project).To(BeNil())
				Expect(move(ctx, a)).To(Succeed())
				Expect(retrieveTask(ctx, db, key).Project).To(Equal(stand3))
			},
			Entry("by its project", func(ctx SpecContext, a arc.Arc) error {
				return moveArc(ctx, a, stand3)
			}),
			Entry("by its directory", func(ctx SpecContext, a arc.Arc) error {
				return moveWithDirectory(ctx, a, stand3)
			}),
		)

		DescribeTable("Should refuse to move a task away from the project of its Arc",
			func(ctx SpecContext, move func() task.Action) {
				a := createArc(
					ctx,
					arc.TypeAutomation,
					stand3,
					"pressure_interlock",
					"",
				)
				key := deployed(ctx, a)
				settled(ctx, key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := taskSvc.NewWriter(tx).Apply(ctx, key, move())
					return err
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"cannot reference arc "+a.Base().Key.String()+
							" of project "+stand3.String(),
					)),
				))
				Expect(retrieveTask(ctx, db, key).Project).To(Equal(stand3))
			},
			Entry("to another project", func() task.Action {
				return task.NewSetAction(
					task.SetPayload{Path: []string{"project"}, Value: *stand4},
				)
			}),
			Entry("to Global", func() task.Action {
				return task.NewRemoveAction(task.RemovePayload{Key: "project"})
			}),
		)

		It("Should drift importers in every project when a Core-wide module changes",
			func(ctx SpecContext) {
				m := createArc(ctx, arc.TypeModule, nil, "limits", moduleF)
				own := deployed(ctx, createArc(
					ctx, arc.TypeAutomation, stand3, "pressure_interlock", importer,
				))
				other := deployed(ctx, createArc(
					ctx, arc.TypeAutomation, stand4, "pressure_interlock", importer,
				))
				ownBefore, otherBefore := settled(ctx, own), settled(ctx, other)
				replaceText(ctx, storedArc(ctx, m), 700, "edit", strings.Replace(
					moduleF, "return 1", "return 2", 1,
				))
				afterResync(configHash(ctx, own)).ShouldNot(Equal(ownBefore))
				afterResync(configHash(ctx, other)).ShouldNot(Equal(otherBefore))
			},
		)

		It("Should leave the importers of another project's module at one path", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
			createArc(ctx, arc.TypeModule, stand4, "limits", moduleF)
			own := deployed(ctx, createArc(
				ctx, arc.TypeAutomation, stand3, "pressure_interlock", importer,
			))
			other := deployed(ctx, createArc(
				ctx, arc.TypeAutomation, stand4, "pressure_interlock", importer,
			))
			ownBefore, otherBefore := settled(ctx, own), settled(ctx, other)
			replaceText(ctx, storedArc(ctx, m), 701, "edit", strings.Replace(
				moduleF, "return 1", "return 2", 1,
			))
			afterResync(configHash(ctx, own)).ShouldNot(Equal(ownBefore))
			Expect(settled(ctx, other)).To(Equal(otherBefore))
		})

		It("Should drift the importer when its module moves to another project", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
			key := deployed(ctx, createArc(
				ctx, arc.TypeAutomation, stand3, "pressure_interlock", importer,
			))
			before := settled(ctx, key)
			Expect(moveArc(ctx, m, stand4)).To(Succeed())
			afterResync(configHash(ctx, key)).ShouldNot(Equal(before))
		})
	})

	Describe("Import and export", func() {
		It("Should export no project", func(ctx SpecContext) {
			a := createArc(ctx, arc.TypeAutomation, stand3, "pressure_interlock", "")
			env := WireRoundTrip(MustSucceed(svc.Export(ctx, db, a.ResourceID())))
			Expect(MustSucceed(env.Decode[arc.Base]()).Project).To(BeNil())
		})

		It("Should import an Arc as Core-wide when its file names a project", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, arc.TypeAutomation, stand3, "pressure_interlock", "")
			env := MustSucceed(svc.Export(ctx, db, a.ResourceID()))
			Expect(env.Encode(map[string]any{
				"name":    "imported_interlock",
				"project": stand3,
				"source": map[string]any{
					"mode": "text", "text": map[string]any{"raw": ""},
				},
			})).To(Succeed())
			env = WireRoundTrip(env)
			Expect(MustSucceed(env.Decode[arc.Base]()).Project).To(Equal(stand3))
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = MustSucceed(svc.Decode(ctx, env))(
					ctx, tx, imex.ImportOptions{},
				)
				return err
			})).To(Succeed())
			var imported arc.Arc
			Expect(svc.NewRetrieve().
				Where(arc.MatchKeys(MustSucceed(resource.ParseUUIDKey(id)))).
				Entry(&imported).
				Exec(ctx, db)).To(Succeed())
			Expect(imported.Base().Name).To(Equal("imported_interlock"))
			Expect(imported.Base().Project).To(BeNil())
		})
	})

	Describe("Filters", func() {
		arcKeys := func(ctx SpecContext, f arc.Filter) []arc.Key {
			GinkgoHelper()
			var arcs []arc.Arc
			Expect(svc.NewRetrieve().Where(f).Entries(&arcs).Exec(ctx, db)).
				To(Succeed())
			return lo.Map(arcs, func(a arc.Arc, _ int) arc.Key { return a.Base().Key })
		}
		directoryKeys := func(ctx SpecContext, f directory.Filter) []directory.Key {
			GinkgoHelper()
			var dirs []directory.Directory
			Expect(svc.NewDirectoryRetrieve().Where(f).Entries(&dirs).Exec(ctx, db)).
				To(Succeed())
			return lo.Map(dirs, func(d directory.Directory, _ int) directory.Key {
				return d.Key
			})
		}

		It("Should match Arcs by project and by whether they have one", func(
			ctx SpecContext,
		) {
			own := createArc(ctx, arc.TypeModule, stand3, "limits", moduleF).Base().Key
			other := createArc(
				ctx,
				arc.TypeModule,
				stand4,
				"limits",
				moduleF,
			).Base().
				Key
			wide := createArc(ctx, arc.TypeModule, nil, "shared", moduleF).Base().Key
			Expect(arcKeys(ctx, arc.MatchProjects(*stand3))).
				To(Equal([]arc.Key{own}))
			Expect(arcKeys(ctx, arc.MatchHasProject(true))).
				To(SatisfyAll(ContainElements(own, other), Not(ContainElement(wide))))
			Expect(arcKeys(ctx, arc.MatchHasProject(false))).
				To(SatisfyAll(ContainElement(wide), Not(ContainElement(own))))
		})

		It("Should match directories by project and by whether they have one", func(
			ctx SpecContext,
		) {
			own := createDirectory(ctx, "interlocks", root, stand3).Key
			other := createDirectory(ctx, "interlocks", root, stand4).Key
			Expect(directoryKeys(ctx, directory.MatchProjects(*stand3))).
				To(Equal([]directory.Key{own}))
			Expect(directoryKeys(ctx, directory.MatchHasProject(true))).
				To(SatisfyAll(ContainElements(own, other), Not(ContainElement(root))))
			Expect(directoryKeys(ctx, directory.MatchHasProject(false))).
				To(SatisfyAll(ContainElement(root), Not(ContainElement(own))))
		})
	})

	Describe("PlanDelete", func() {
		It("Should list the task that runs the Arc as a holder that refuses", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, arc.TypeAutomation, stand3, "pressure_interlock", "")
			key := deploy(ctx, a.Base().Key)
			effects := MustSucceed(svc.PlanDelete(ctx, db, []arc.Key{a.Base().Key}))
			Expect(effects.Restricts).To(HaveLen(1))
			Expect(effects.Restricts[0].Holder.Key).To(Equal(key.String()))
			Expect(effects.Restricts[0].Target).To(Equal(arcTarget(a.Base().Key)))
		})

		It("Should plan the delete of an Arc that nothing runs", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, arc.TypeModule, stand3, "limits", moduleF)
			effects := MustSucceed(svc.PlanDelete(ctx, db, []arc.Key{a.Base().Key}))
			Expect(effects.Restricts).To(BeEmpty())
		})

		It("Should plan nothing for an Arc that does not exist", func(
			ctx SpecContext,
		) {
			Expect(svc.PlanDelete(ctx, db, []arc.Key{uuid.New()})).
				To(Equal(gorp.DeleteEffects{}))
		})
	})
})
