// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/drift"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/crdt"
	. "github.com/synnaxlabs/x/lsp/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/uri"
)

var _ = Describe("Change propagation", Ordered, func() {
	const (
		moduleV1 = "export func f() {t u8} i64 { return 1 }"
		moduleV2 = "export func f() {t u8} i64 { return 2 }"
		importer = "import pt_m\n\npt_trig -> pt_m.f() -> pt_out"
	)
	var root folder.Key
	// resynced waits for actual to reach a state that a debounced resync writes. A
	// loaded CI runner can take over a second to compile.
	resynced := func(actual any) AsyncAssertion {
		GinkgoHelper()
		return Eventually(actual).WithTimeout(5 * time.Second)
	}
	textSource := func(raw string) arc.Source {
		return arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}}
	}
	createArc := func(ctx SpecContext, t arc.Type, name, raw string) arc.Arc {
		GinkgoHelper()
		return createDeleted(
			ctx,
			newArc(t, arc.Base{Name: name, Source: textSource(raw)}),
		)
	}
	// editor is the last replica that overwrite used. Each call takes a new one, so its
	// character ids never collide with an earlier call's.
	var editor uint32 = 100
	// overwrite dispatches the edits that replace the text of a with raw and returns
	// the Arc as stored.
	overwrite := func(ctx SpecContext, a arc.Arc, raw string) arc.Arc {
		GinkgoHelper()
		key := a.Base().Key
		var stored arc.Arc
		Expect(svc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		editor++
		replaceText(ctx, stored.Base(), editor, "dk", raw)
		Expect(svc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		return stored
	}
	deploy := func(ctx SpecContext, a arc.Arc) task.Key {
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
	createFolder := func(
		ctx SpecContext,
		name string,
		parent folder.Key,
	) folder.Folder {
		GinkgoHelper()
		d := folder.Folder{Name: name}
		Expect(write(ctx, func(w arc.Writer) error {
			return w.CreateFolder(ctx, &d, parent)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(write(ctx, func(w arc.Writer) error {
				return w.DeleteFolder(ctx, d.Key)
			})).To(Succeed())
		})
		return d
	}
	move := func(ctx SpecContext, a arc.Arc, to folder.Key) {
		GinkgoHelper()
		Expect(write(ctx, func(w arc.Writer) error {
			return w.Move(ctx, root, to, a.ResourceID())
		})).To(Succeed())
	}
	// settledHash waits out the resync that creating or deploying an Arc schedules
	// and returns the task's config hash once it holds still.
	settledHash := func(ctx SpecContext, key task.Key) string {
		GinkgoHelper()
		var hash string
		resynced(func(g Gomega) {
			hash = taskConfigHash(ctx, key)()
			g.Consistently(taskConfigHash(ctx, key), 30*time.Millisecond, 5*time.Millisecond).
				Should(Equal(hash))
		}).Should(Succeed())
		return hash
	}
	// setup creates the module and a deployed importer and returns the importer's
	// task key.
	setup := func(ctx SpecContext) (arc.Arc, task.Key) {
		GinkgoHelper()
		m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
		a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
		return m, deploy(ctx, a)
	}
	BeforeEach(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			root = rootFolder(ctx, tx).Key
			return nil
		})).To(Succeed())
	})
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		for name, dt := range map[string]telem.DataType{
			"pt_trig":  telem.Uint8T,
			"pt_out":   telem.Int64T,
			"pt_relay": telem.Int64T,
		} {
			ch := &channel.Channel{Name: name, Virtual: true, DataType: dt}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
		}
	})

	Describe("Compiled hash", func() {
		It("Should hash equal programs equally", func(ctx SpecContext) {
			createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			first := MustSucceed(svc.CompileProgram(ctx, a.Base().Key))
			second := MustSucceed(svc.CompileProgram(ctx, a.Base().Key))
			Expect(MustSucceed(arc.HashProgram(*first.Program))).
				To(Equal(MustSucceed(arc.HashProgram(*second.Program))))
		})

		It("Should hash different programs differently", func(ctx SpecContext) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			first := MustSucceed(svc.CompileProgram(ctx, a.Base().Key))
			overwrite(ctx, m, moduleV2)
			second := MustSucceed(svc.CompileProgram(ctx, a.Base().Key))
			Expect(MustSucceed(arc.HashProgram(*first.Program))).
				ToNot(Equal(MustSucceed(arc.HashProgram(*second.Program))))
		})

		It("Should store the compiled hash in the task config", func(ctx SpecContext) {
			createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			var tsk task.Task
			Expect(taskSvc.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&tsk).
				Exec(ctx, db)).To(Succeed())
			compiled := MustSucceed(svc.CompileProgram(ctx, a.Base().Key))
			Expect(tsk.Config["hash"]).
				To(Equal(MustSucceed(arc.HashProgram(*compiled.Program))))
		})

		It("Should hash its content when the automation does not compile", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			var tsk task.Task
			Expect(taskSvc.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&tsk).
				Exec(ctx, db)).To(Succeed())
			records := MustSucceed(svc.RetrieveDrift(ctx, db, a.Base().Key))
			stored := records[a.Base().Key].Stored
			Expect(stored.Text).To(Equal(MustSucceed(arc.Hash(a.Base()))))
			Expect(tsk.Config["hash"]).To(Equal(MustSucceed(arc.HashContent(stored))))
		})
	})

	Describe("Module edits", func() {
		It("Should drift the importer when a module is overwritten", func(
			ctx SpecContext,
		) {
			m, key := setup(ctx)
			before := settledHash(ctx, key)
			overwrite(ctx, m, moduleV2)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
		})

		It("Should drift the importer when a module is edited", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", "")
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			client := crdt.New(2)
			ops := client.Insert(0, moduleV1)
			acts := make([]arc.Action, len(ops))
			for i, op := range ops {
				acts[i] = arc.NewInsertCharAction(arc.InsertCharPayload{
					ID: op.ID, Origin: op.Origin, Side: op.Side, Char: op.Char,
				})
			}
			Expect(dispatch(ctx, m.Base().Key, "dk", acts)).To(Succeed())
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
		})

		It("Should drift an importer two modules away", func(ctx SpecContext) {
			m := createArc(ctx, arc.TypeModule, "pt_inner", moduleV1)
			createArc(
				ctx,
				arc.TypeModule,
				"pt_m",
				"import pt_inner\n\nexport func f() {t u8} i64 { return pt_inner.f(t) }",
			)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			overwrite(ctx, m, moduleV2)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
		})

		It("Should drift the importer of a module whose names are not its path", func(
			ctx SpecContext,
		) {
			d := folder.Folder{Name: "PT lib (2)", Handle: "pt_lib"}
			Expect(write(ctx, func(w arc.Writer) error {
				return w.CreateFolder(ctx, &d, root)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(write(ctx, func(w arc.Writer) error {
					return w.DeleteFolder(ctx, d.Key)
				})).To(Succeed())
			})
			inner := createDeleted(ctx, newArc(arc.TypeModule, arc.Base{
				Name: "PT inner (2)", Handle: "pt_inner", Source: textSource(moduleV1),
			}))
			move(ctx, inner, d.Key)
			createDeleted(ctx, newArc(arc.TypeModule, arc.Base{
				Name:   "PT module (2)",
				Handle: "pt_m",
				Source: textSource("import pt_lib.pt_inner\n\n" +
					"export func f() {t u8} i64 { return pt_inner.f(t) }"),
			}))
			key := deploy(ctx, createArc(ctx, arc.TypeAutomation, "pt_a", importer))
			before := settledHash(ctx, key)
			overwrite(ctx, inner, moduleV2)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
		})

		It("Should leave an automation that does not import the module", func(
			ctx SpecContext,
		) {
			m, _ := setup(ctx)
			other := createArc(ctx, arc.TypeAutomation, "pt_other", "pt_trig -> pt_out")
			key := deploy(ctx, other)
			before := taskConfigHash(ctx, key)()
			overwrite(ctx, m, moduleV2)
			Consistently(
				taskConfigHash(ctx, key),
				50*time.Millisecond,
				5*time.Millisecond,
			).Should(Equal(before))
		})
	})

	Describe("Channel changes", func() {
		const compare = "func f() i64 {\n\tif pt_in > 2 {\n\t\treturn 1\n\t}\n" +
			"\treturn 0\n}\n"
		var in, out channel.Channel
		retype := func(ctx SpecContext, key channel.Key, dt telem.DataType) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).ChangeDataType(ctx, key, dt)
			})).To(Succeed())
		}
		BeforeEach(func(ctx SpecContext) {
			in = channel.Channel{Name: "pt_in", Virtual: true, DataType: telem.Int64T}
			out = channel.Channel{
				Name:     "pt_result",
				Virtual:  true,
				DataType: telem.Int64T,
			}
			chs := []*channel.Channel{&in, &out}
			for _, ch := range chs {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
			}
			DeferCleanup(func(ctx SpecContext) {
				for _, ch := range chs {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), true)
					})).To(Succeed())
				}
			})
		})

		DescribeTable(
			"Should drift an automation until a channel's data type goes back",
			func(ctx SpecContext, raw string, changed func() channel.Key) {
				a := createArc(ctx, arc.TypeAutomation, "pt_a", raw)
				key := deploy(ctx, a)
				before := settledHash(ctx, key)
				retype(ctx, changed(), telem.Float32T)
				resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
				retype(ctx, changed(), telem.Int64T)
				resynced(taskConfigHash(ctx, key)).Should(Equal(before))
			},
			Entry(
				"that it reads",
				compare+"pt_in -> f() -> pt_out",
				func() channel.Key { return in.Key() },
			),
			Entry(
				"that it writes",
				"func g() {\n\tpt_result = 3\n}\npt_trig -> g()",
				func() channel.Key { return out.Key() },
			),
			Entry(
				"in a flow that then does not compile",
				"pt_in -> pt_result",
				func() channel.Key { return in.Key() },
			),
		)

		It("Should drift the importer of a module that follows a new unit", func(
			ctx SpecContext,
		) {
			setUnit := func(text string, keep func(tx gorp.Tx) error) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if _, err := channelSvc.NewWriter(tx).Apply(ctx, in.Key(),
						channel.NewSetUnitAction(channel.SetUnitPayload{Unit: text}),
					); err != nil {
						return err
					}
					return keep(tx)
				})).To(Succeed())
			}
			var psi channel.UnitKey
			setUnit("psi", func(tx gorp.Tx) error {
				var ch channel.Channel
				if err := channelSvc.NewRetrieve().
					Where(channel.MatchKeys(in.Key())).
					Entry(&ch).
					Exec(ctx, tx); err != nil {
					return err
				}
				psi = ch.Unit
				return nil
			})
			m := createArc(
				ctx,
				arc.TypeModule,
				"pt_m",
				"export func f() {t u8} i64 {\n"+
					"\tif pt_in > 2 {\n\t\treturn 1\n\t}\n\treturn 0\n}\n",
			)
			key := deploy(ctx, createArc(ctx, arc.TypeAutomation, "pt_a", importer))
			// KeepUnits finds the module by its stored reads, which its resync writes.
			resynced(func() []channel.Key {
				return retrieveArc(ctx, m.Base().Key).Base().Reads
			}).Should(ConsistOf(in.Key()))
			first := settledHash(ctx, key)
			setUnit("bar", func(tx gorp.Tx) error {
				return svc.KeepUnits(ctx, tx, in.Key(), channel.UnitMove{
					Key: psi, Old: "psi", New: "bar",
				}, nil)
			})
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(first))
			before := settledHash(ctx, key)
			Expect(dispatch(ctx, m.Base().Key, "dk", []arc.Action{
				arc.NewFollowUnitAction(arc.FollowUnitPayload{Channel: in.Key()}),
			})).To(Succeed())
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
		})

		It("Should drift an automation whose module reads the channel", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, "pt_m", "export "+compare)
			a := createArc(
				ctx,
				arc.TypeAutomation,
				"pt_a",
				"import pt_m\n\npt_trig -> pt_m.f() -> pt_out",
			)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			retype(ctx, in.Key(), telem.Float32T)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
		})

		It("Should drift an automation until a channel's name goes back", func(
			ctx SpecContext,
		) {
			a := createArc(
				ctx,
				arc.TypeAutomation,
				"pt_a",
				compare+"pt_in -> f() -> pt_out",
			)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			rename := func(name string) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Rename(ctx, in.Key(), name, false)
				})).To(Succeed())
			}
			rename("pt_in_2")
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
			rename("pt_in")
			resynced(taskConfigHash(ctx, key)).Should(Equal(before))
		})

		It("Should show the compile error of a flow until the type goes back", func(
			ctx SpecContext,
		) {
			server := MustSucceed(svc.NewLSP(lspConfig))
			DeferCleanup(func() { Expect(server.Shutdown(ctx)).To(Succeed()) })
			client := &MockClient{}
			server.SetClient(client)
			StartRun(server.Run)
			OpenArcDocument(
				server,
				ctx,
				uri.URI("file:///pt_a.arc"),
				"pt_in -> pt_result",
			)
			Expect(client.Diagnostics()).To(BeEmpty())
			retype(ctx, in.Key(), telem.Float32T)
			Eventually(client.Diagnostics).ShouldNot(BeEmpty())
			retype(ctx, in.Key(), telem.Int64T)
			Eventually(client.Diagnostics).Should(BeEmpty())
		})
	})

	Describe("Path changes", func() {
		It("Should drift the importer when the module takes a new handle", func(
			ctx SpecContext,
		) {
			m, key := setup(ctx)
			before := settledHash(ctx, key)
			Expect(dispatch(ctx, m.Base().Key, "", []arc.Action{
				arc.NewSetAction(
					arc.SetPayload{Path: []string{"handle"}, Value: "pt_renamed"},
				),
			})).To(Succeed())
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
		})

		It("Should keep the importer when the module's name changes", func(
			ctx SpecContext,
		) {
			m, key := setup(ctx)
			before := settledHash(ctx, key)
			Expect(dispatch(ctx, m.Base().Key, "", []arc.Action{
				arc.NewSetAction(
					arc.SetPayload{Path: []string{"name"}, Value: "Pressure (2)"},
				),
			})).To(Succeed())
			Consistently(
				taskConfigHash(ctx, key),
				50*time.Millisecond,
				5*time.Millisecond,
			).Should(Equal(before))
		})

		It("Should drift the importer when the module is moved", func(
			ctx SpecContext,
		) {
			d := createFolder(ctx, "pt_lib", root)
			m, key := setup(ctx)
			before := settledHash(ctx, key)
			move(ctx, m, d.Key)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
		})

		It(
			"Should drift the importer when a dispatch sets the module's folder",
			func(ctx SpecContext) {
				d := createFolder(ctx, "pt_lib", root)
				m, key := setup(ctx)
				before := settledHash(ctx, key)
				Expect(dispatch(ctx, m.Base().Key, "", []arc.Action{
					arc.NewSetFolderAction(
						arc.SetFolderPayload{Folder: d.Key},
					),
				})).To(Succeed())
				resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
			},
		)

		It(
			"Should drift the importer when the module's folder has a new handle",
			func(
				ctx SpecContext,
			) {
				d := createFolder(ctx, "pt_lib", root)
				m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
				move(ctx, m, d.Key)
				a := createArc(
					ctx,
					arc.TypeAutomation,
					"pt_a",
					"import pt_lib.pt_m\n\npt_trig -> pt_m.f() -> pt_out",
				)
				key := deploy(ctx, a)
				before := settledHash(ctx, key)
				Expect(write(ctx, func(w arc.Writer) error {
					return w.ApplyFolder(ctx, d.Key, folder.NewSetAction(
						folder.SetPayload{
							Path:  []string{"handle"},
							Value: "pt_lib2",
						},
					))
				})).To(Succeed())
				resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
			},
		)

		It(
			"Should keep the importer when the name of the module's folder changes",
			func(ctx SpecContext) {
				d := createFolder(ctx, "pt_lib", root)
				m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
				move(ctx, m, d.Key)
				a := createArc(
					ctx,
					arc.TypeAutomation,
					"pt_a",
					"import pt_lib.pt_m\n\npt_trig -> pt_m.f() -> pt_out",
				)
				key := deploy(ctx, a)
				before := settledHash(ctx, key)
				Expect(write(ctx, func(w arc.Writer) error {
					return renameFolder(ctx, w, d.Key, "Pressure library")
				})).To(Succeed())
				// The new name of the importer reaches its task with a new compile.
				Expect(dispatch(ctx, a.Base().Key, "", []arc.Action{
					arc.NewSetAction(
						arc.SetPayload{Path: []string{"name"}, Value: "Importer"},
					),
				})).To(Succeed())
				resynced(func(g Gomega) {
					var t task.Task
					g.Expect(taskSvc.NewRetrieve().
						Where(task.MatchKeys(key)).
						Entry(&t).
						Exec(ctx, db)).To(Succeed())
					g.Expect(t.Name).To(Equal("Importer"))
				}).Should(Succeed())
				Expect(taskConfigHash(ctx, key)()).To(Equal(before))
			},
		)

		It("Should drift the importer when the module is deleted", func(
			ctx SpecContext,
		) {
			m := newModule(arc.Base{Name: "pt_m", Source: textSource(moduleV1)})
			Expect(write(ctx, func(w arc.Writer) error { return w.Create(ctx, &m) })).
				To(Succeed())
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			Expect(write(ctx, func(w arc.Writer) error {
				return w.Delete(ctx, m.Base().Key)
			})).To(Succeed())
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
		})

		It("Should drift the importer when its module is created", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
		})
	})

	Describe("Module status", func() {
		moduleStatus := func(ctx SpecContext, key arc.Key) func() arc.Status {
			return func() arc.Status {
				var stat arc.Status
				if err := statusSvc.NewRetrieve[struct{}]().
					Where(status.MatchOwners[struct{}](arc.ResourceID(key))).
					Entry(&stat).
					Exec(ctx, db); err != nil {
					return arc.Status{}
				}
				return stat
			}
		}
		// settledVariant waits for the module's status and returns its variant once it
		// holds still.
		settledVariant := func(ctx SpecContext, key arc.Key) status.Variant {
			GinkgoHelper()
			variant := func() status.Variant { return moduleStatus(ctx, key)().Variant }
			var settled status.Variant
			resynced(func(g Gomega) {
				settled = variant()
				g.Expect(settled).ToNot(BeEmpty())
				g.Consistently(variant, 30*time.Millisecond, 5*time.Millisecond).
					Should(Equal(settled))
			}).Should(Succeed())
			return settled
		}

		It("Should store a success status for a module that compiles", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			resynced(moduleStatus(ctx, m.Base().Key)).Should(SatisfyAll(
				HaveField("Variant", status.VariantSuccess),
				HaveField("Message", "Compiled"),
				HaveField("Name", "pt_m"),
			))
		})

		It("Should store an error status for a module that does not compile", func(
			ctx SpecContext,
		) {
			m := createArc(
				ctx,
				arc.TypeModule,
				"pt_m",
				"export func f() i64 { return x }",
			)
			resynced(moduleStatus(ctx, m.Base().Key)).Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Failed to compile"),
				HaveField("Description", ContainSubstring("x")),
			))
		})

		It("Should store the syntax error of a module that does not parse", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", "export func f( {")
			resynced(moduleStatus(ctx, m.Base().Key)).Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Failed to compile"),
				HaveField("Description", ContainSubstring("syntax error")),
			))
		})

		It("Should update the status when an imported module breaks", func(
			ctx SpecContext,
		) {
			inner := createArc(ctx, arc.TypeModule, "pt_inner", moduleV1)
			m := createArc(
				ctx,
				arc.TypeModule,
				"pt_m",
				"import pt_inner\n\nexport func f() {t u8} i64 { return pt_inner.f(t) }",
			)
			Expect(settledVariant(ctx, m.Base().Key)).To(Equal(status.VariantSuccess))
			overwrite(ctx, inner, "export func g() i64 { return 1 }")
			resynced(func() status.Variant {
				return moduleStatus(ctx, m.Base().Key)().Variant
			}).Should(Equal(status.VariantError))
		})

		It(
			"Should update the status of an importer with a line error when an imported "+
				"module breaks",
			func(ctx SpecContext) {
				inner := createArc(ctx, arc.TypeModule, "pt_inner", moduleV1)
				m := createArc(
					ctx,
					arc.TypeModule,
					"pt_m",
					"import pt_inner\n\nexport func f() {t u8} i64 {\n"+
						"    x := 1 y := 2\n    return pt_inner.f(t)\n}",
				)
				Expect(settledVariant(ctx, m.Base().Key)).To(Equal(status.VariantError))
				description := func() string {
					return moduleStatus(ctx, m.Base().Key)().Description
				}
				before := description()
				overwrite(ctx, inner, "export func g() i64 { return 1 }")
				resynced(description).ShouldNot(Equal(before))
			},
		)

		It("Should update the status of an importer in a folder", func(
			ctx SpecContext,
		) {
			lib := createFolder(ctx, "pt_lib", root)
			sub := createFolder(ctx, "pt_sub", lib.Key)
			inner := createArc(ctx, arc.TypeModule, "pt_inner", moduleV1)
			move(ctx, inner, sub.Key)
			m := createArc(
				ctx,
				arc.TypeModule,
				"pt_m",
				"import pt_lib.pt_sub.pt_inner\n\n"+
					"export func f() {t u8} i64 { return pt_inner.f(t) }",
			)
			move(ctx, m, lib.Key)
			Expect(settledVariant(ctx, m.Base().Key)).To(Equal(status.VariantSuccess))
			overwrite(ctx, inner, "export func g() i64 { return 1 }")
			resynced(func() status.Variant {
				return moduleStatus(ctx, m.Base().Key)().Variant
			}).Should(Equal(status.VariantError))
		})

		It("Should fail every module above a renamed export in a chain", func(
			ctx SpecContext,
		) {
			l1 := createFolder(ctx, "pt_l1", root)
			l2 := createFolder(ctx, "pt_l2", l1.Key)
			l3 := createFolder(ctx, "pt_l3", l2.Key)
			c := createArc(
				ctx,
				arc.TypeModule,
				"pt_c",
				"export func value() i64 { return 40 }",
			)
			move(ctx, c, l3.Key)
			b := createArc(
				ctx,
				arc.TypeModule,
				"pt_b",
				"import pt_l1.pt_l2.pt_l3.pt_c\n\n"+
					"export doubled := pt_out * 2\n\n"+
					"export func value() i64 { return pt_c.value() + 1 }",
			)
			move(ctx, b, l2.Key)
			a := createArc(ctx, arc.TypeModule, "pt_a", "import pt_l1.pt_l2.pt_b\n\n"+
				"export func value() {t u8} i64 { return pt_b.value() + 1 }\n\n"+
				"export stage relay() { pt_b.doubled + 1 -> pt_relay }")
			move(ctx, a, l1.Key)
			auto := createArc(
				ctx,
				arc.TypeAutomation,
				"pt_auto",
				"import pt_l1.pt_a\n\npt_trig -> pt_a.value() -> pt_out\n"+
					"pt_trig == 1 => pt_a.relay()",
			)
			key := deploy(ctx, auto)
			before := taskConfigHash(ctx, key)()
			for _, m := range []arc.Arc{a, b, c} {
				Expect(
					settledVariant(ctx, m.Base().Key),
				).To(Equal(status.VariantSuccess))
			}
			overwrite(ctx, c, "export func renamed() i64 { return 40 }")
			for _, m := range []arc.Arc{b, a} {
				resynced(func() status.Variant {
					return moduleStatus(ctx, m.Base().Key)().Variant
				}).Should(Equal(status.VariantError))
			}
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
		})

		It("Should delete the status with the module", func(ctx SpecContext) {
			m := newModule(arc.Base{Name: "pt_m", Source: textSource(moduleV1)})
			Expect(write(ctx, func(w arc.Writer) error { return w.Create(ctx, &m) })).
				To(Succeed())
			resynced(
				moduleStatus(ctx, m.Base().Key),
			).ShouldNot(HaveField("Key", BeEmpty()))
			Expect(write(ctx, func(w arc.Writer) error {
				return w.Delete(ctx, m.Base().Key)
			})).To(Succeed())
			Expect(moduleStatus(ctx, m.Base().Key)().Key).To(BeEmpty())
		})
	})

	Describe("Deploy record", func() {
		const broken = "import pt_m\n\npt_trig -> pt_m.g() -> pt_out"
		record := func(ctx SpecContext, a arc.Arc) drift.Record {
			GinkgoHelper()
			records := MustSucceed(svc.RetrieveDrift(ctx, db, a.Base().Key))
			Expect(records).To(HaveKey(a.Base().Key))
			return records[a.Base().Key]
		}
		hashOf := func(a arc.Arc) string {
			GinkgoHelper()
			return MustSucceed(arc.Hash(a.Base()))
		}
		// run reports the task as running the config it holds, as the Driver does.
		run := func(ctx SpecContext, key task.Key) {
			GinkgoHelper()
			stat := &task.Status{
				Owner:   new(task.ResourceID(key)),
				Name:    "pt_a",
				Variant: status.VariantSuccess,
				Time:    telem.Now(),
				Details: task.StatusDetails{
					Running:    true,
					ConfigHash: taskConfigHash(ctx, key)(),
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Set(ctx, stat)
			})).To(Succeed())
		}

		It("Should record the text hash and each module's hash at deploy", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			deploy(ctx, a)
			rec := record(ctx, a)
			Expect(rec.Stored.Text).To(Equal(hashOf(a)))
			Expect(rec.Stored.Modules).To(Equal(map[string]string{"pt_m": hashOf(m)}))
			Expect(rec.Deployed).To(Equal(drift.Hashes{}))
		})

		It("Should record a module imported through another module", func(
			ctx SpecContext,
		) {
			const outer = "import pt_inner\n\n" +
				"export func f() {t u8} i64 { return pt_inner.f(t) }"
			inner := createArc(ctx, arc.TypeModule, "pt_inner", moduleV1)
			m := createArc(ctx, arc.TypeModule, "pt_m", outer)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			deploy(ctx, a)
			Expect(record(ctx, a).Stored.Modules).To(Equal(map[string]string{
				"pt_inner": hashOf(inner),
				"pt_m":     hashOf(m),
			}))
		})

		It("Should keep the deployed hashes empty until the Driver runs", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			edited := overwrite(ctx, m, moduleV2)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
			rec := record(ctx, a)
			Expect(rec.Stored.Modules["pt_m"]).To(Equal(hashOf(edited)))
			Expect(rec.Deployed).To(Equal(drift.Hashes{}))
		})

		It("Should promote the stored hashes once the Driver runs them", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			run(ctx, key)
			edited := overwrite(ctx, m, moduleV2)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
			rec := record(ctx, a)
			Expect(rec.Deployed.Text).To(Equal(hashOf(a)))
			Expect(rec.Deployed.Modules["pt_m"]).To(Equal(hashOf(m)))
			Expect(rec.Stored.Modules["pt_m"]).To(Equal(hashOf(edited)))
		})

		It("Should not promote while the Driver runs an older config", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			first := settledHash(ctx, key)
			run(ctx, key)
			overwrite(ctx, m, moduleV2)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(first))
			second := settledHash(ctx, key)
			restored := overwrite(ctx, m, moduleV1)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(second))
			rec := record(ctx, a)
			Expect(rec.Deployed.Modules["pt_m"]).To(Equal(hashOf(m)))
			Expect(rec.Stored.Modules["pt_m"]).To(Equal(hashOf(restored)))
		})

		It("Should name nothing once the Driver runs the edit", func(ctx SpecContext) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			run(ctx, key)
			overwrite(ctx, m, moduleV2)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
			Expect(arc.Changes(record(ctx, a))).ToNot(BeEmpty())
			run(ctx, key)
			Expect(arc.Changes(record(ctx, a))).To(BeEmpty())
		})

		It("Should keep the module hashes when the automation stops compiling", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			edited := overwrite(ctx, a, broken)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
			rec := record(ctx, a)
			Expect(rec.Stored.Text).To(Equal(hashOf(edited)))
			Expect(rec.Stored.Modules).To(Equal(map[string]string{"pt_m": hashOf(m)}))
		})

		It("Should rehash a module whose edit breaks the automation", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			edited := overwrite(ctx, m, "export func g() {t u8} i64 { return 1 }")
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
			rec := record(ctx, a)
			Expect(rec.Stored.Text).To(Equal(hashOf(a)))
			Expect(
				rec.Stored.Modules,
			).To(Equal(map[string]string{"pt_m": hashOf(edited)}))
		})

		It("Should rehash a module edited while the automation does not compile", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			a = overwrite(ctx, a, broken)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
			brokenHash := settledHash(ctx, key)
			edited := overwrite(ctx, m, moduleV2)
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(brokenHash))
			Expect(record(ctx, a).Stored.Modules["pt_m"]).To(Equal(hashOf(edited)))
		})

		It("Should leave the record when a module edit keeps the program", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			overwrite(ctx, m, moduleV1+"\n// unchanged")
			Consistently(func() map[string]string {
				return record(ctx, a).Stored.Modules
			}, 50*time.Millisecond, 5*time.Millisecond).Should(
				Equal(map[string]string{"pt_m": hashOf(m)}),
			)
			Expect(taskConfigHash(ctx, key)()).To(Equal(before))
		})

		It("Should drop a module that left its path from a broken automation", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			key := deploy(ctx, a)
			before := settledHash(ctx, key)
			Expect(dispatch(ctx, m.Base().Key, "", []arc.Action{
				arc.NewSetAction(
					arc.SetPayload{Path: []string{"handle"}, Value: "pt_gone"},
				),
			})).To(Succeed())
			resynced(taskConfigHash(ctx, key)).ShouldNot(Equal(before))
			Expect(record(ctx, a).Stored.Modules).To(BeEmpty())
		})

		It("Should name the automation first, then each module by path", func() {
			Expect(arc.Changes(drift.Record{
				Stored: drift.Hashes{
					Text: "t2",
					Modules: map[string]string{
						"pt_b": "b2",
						"pt_c": "c1",
						"pt_d": "d1",
					},
				},
				Deployed: drift.Hashes{
					Text: "t1",
					Modules: map[string]string{
						"pt_a": "a1",
						"pt_b": "b1",
						"pt_c": "c1",
					},
				},
			})).To(Equal([]arc.Change{
				{Type: arc.TypeAutomation, Kind: arc.ChangeKindChanged},
				{Type: arc.TypeModule, Path: "pt_a", Kind: arc.ChangeKindRemoved},
				{Type: arc.TypeModule, Path: "pt_b", Kind: arc.ChangeKindChanged},
				{Type: arc.TypeModule, Path: "pt_d", Kind: arc.ChangeKindAdded},
			}))
		})

		It("Should name nothing before the task is deployed", func() {
			hashes := drift.Hashes{Text: "t1", Modules: map[string]string{"pt_m": "m1"}}
			Expect(arc.Changes(drift.Record{Stored: hashes})).To(BeEmpty())
		})

		It("Should name nothing when the task runs what is stored", func() {
			hashes := drift.Hashes{Text: "t1", Modules: map[string]string{"pt_m": "m1"}}
			Expect(
				arc.Changes(drift.Record{Stored: hashes, Deployed: hashes}),
			).To(BeEmpty())
		})

		It("Should delete the record when the automation is unbound", func(
			ctx SpecContext,
		) {
			createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			a := createArc(ctx, arc.TypeAutomation, "pt_a", importer)
			deploy(ctx, a)
			record(ctx, a)
			Expect(write(ctx, func(w arc.Writer) error {
				tsk, err := w.UpdateTask(
					ctx,
					a.Base().Key,
					arc.TaskUpdate{Unbind: true},
				)
				Expect(tsk).To(BeNil())
				return err
			})).To(Succeed())
			Expect(MustSucceed(svc.RetrieveDrift(ctx, db, a.Base().Key))).To(BeEmpty())
		})

		It("Should delete the record with the automation", func(ctx SpecContext) {
			a := newArc(arc.TypeAutomation, arc.Base{
				Name: "pt_a", Source: textSource("pt_trig -> pt_out"),
			})
			Expect(write(ctx, func(w arc.Writer) error { return w.Create(ctx, &a) })).
				To(Succeed())
			deploy(ctx, a)
			record(ctx, a)
			Expect(write(ctx, func(w arc.Writer) error {
				return w.Delete(ctx, a.Base().Key)
			})).To(Succeed())
			Expect(MustSucceed(svc.RetrieveDrift(ctx, db, a.Base().Key))).To(BeEmpty())
		})
	})

	Describe("Language server", func() {
		It("Should republish an importer's diagnostics when a module changes", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			server := MustSucceed(svc.NewLSP(lspConfig))
			DeferCleanup(func() { Expect(server.Shutdown(ctx)).To(Succeed()) })
			client := &MockClient{}
			server.SetClient(client)
			StartRun(server.Run)
			OpenArcDocument(server, ctx, uri.URI("file:///pt_a.arc"), importer)
			Expect(client.Diagnostics()).To(BeEmpty())
			overwrite(ctx, m, "export func g() i64 { return 1 }")
			Eventually(client.Diagnostics).ShouldNot(BeEmpty())
		})

		It("Should republish an importer's diagnostics on a new folder handle", func(
			ctx SpecContext,
		) {
			d := createFolder(ctx, "pt_lib", root)
			m := createArc(ctx, arc.TypeModule, "pt_m", moduleV1)
			move(ctx, m, d.Key)
			server := MustSucceed(svc.NewLSP(lspConfig))
			DeferCleanup(func() { Expect(server.Shutdown(ctx)).To(Succeed()) })
			client := &MockClient{}
			server.SetClient(client)
			StartRun(server.Run)
			OpenArcDocument(
				server,
				ctx,
				uri.URI("file:///pt_a.arc"),
				"import pt_lib.pt_m\n\npt_trig -> pt_m.f() -> pt_out",
			)
			Expect(client.Diagnostics()).To(BeEmpty())
			Expect(write(ctx, func(w arc.Writer) error {
				return w.ApplyFolder(ctx, d.Key, folder.NewSetAction(
					folder.SetPayload{Path: []string{"handle"}, Value: "pt_core"},
				))
			})).To(Succeed())
			Eventually(client.Diagnostics).ShouldNot(BeEmpty())
		})
	})
})
