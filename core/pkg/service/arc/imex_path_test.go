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
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/lsp/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("ImEx paths", func() {
	// importText imports a file of version, with the file type fileType, that holds an
	// Arc named name with the text raw, and returns the Arc that the Core stored.
	importText := func(
		ctx context.Context,
		version imex.Version,
		fileType, name, raw string,
	) arc.Base {
		GinkgoHelper()
		key := importArc(ctx, version, fileType, name, raw)
		var a arc.Arc
		Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
			To(Succeed())
		return a.Base()
	}
	rawOf := func(b arc.Base) string {
		GinkgoHelper()
		return textOf(b).Materialize().Raw
	}
	// storedGuard is the stored compile error of a text whose name reads a top-level
	// channel in place of a kept channel in a folder.
	storedGuard := func(name string) string {
		return `"` + name + `" now reads a channel that is not in a folder, but it ` +
			"read a channel in a folder before\n  note: open it in the editor to see " +
			"the channel and how to fix it"
	}
	// rawPlace returns a folder name with a double quote, whose path a raw format
	// string cannot hold, so an import keeps a bare name there.
	rawPlace := func() string { return `rig "` + rand.Text() + `"` }
	// rawRead returns text that reads name in a raw format string.
	rawRead := func(name string) string {
		return `func f() str { return rf"{` + name + `}" }`
	}
	// warnings returns the description of each warning status named name.
	warnings := func(ctx context.Context, name string) []string {
		GinkgoHelper()
		var statuses []status.Status[any]
		Expect(statusSvc.NewRetrieve[any]().
			Where(status.MatchNames[any](name)).
			Where(status.MatchVariants[any](status.VariantWarning)).
			Entries(&statuses).
			Exec(ctx, db)).To(Succeed())
		descriptions := make([]string, len(statuses))
		for i, s := range statuses {
			descriptions[i] = s.Description
		}
		return descriptions
	}

	It("Should write the path of a channel in a folder that an older file reads by a "+
		"bare name", func(ctx SpecContext) {
		folder, name := "plant_"+rand.Text(), channeltestutil.UniqueChannelName()
		createIn(ctx, folder, name)
		expected := "func f() f32 { return " + folder + "." + name + " }"
		b := importText(ctx, 4, "arc", "paths", "func f() f32 { return "+name+" }")
		Expect(rawOf(b)).To(Equal(expected))
	})

	It("Should put a value with no effect in a comment when it imports an older file",
		func(ctx SpecContext) {
			b := importText(ctx, 4, "arc", "lone_"+rand.Text(),
				"func f(x f64) {\n    x * 2\n}")
			Expect(rawOf(b)).To(Equal("func f(x f64) {\n    /* x * 2 */\n}"))
			Expect(warnings(ctx, b.Name)).To(BeEmpty())
		})

	It("Should put a value that can fail in a variable when it imports an older "+
		"file, and warn", func(ctx SpecContext) {
		raw := "func f(x i64) {\n    1 / x\n}"
		b := importText(ctx, 4, "arc", "lone_"+rand.Text(), raw)
		Expect(rawOf(b)).To(Equal("func f(x i64) {\n    unused := 1 / x\n}"))
		Expect(warnings(ctx, b.Name)).To(ConsistOf(
			ContainSubstring("only a value, at line 2, column 5"),
		))
	})

	It("Should rewrite a value of a stage that calls a stored module when it imports "+
		"an older file", func(ctx SpecContext) {
		module := "mod_" + rand.Text()
		place, name := "plant_"+rand.Text(), channeltestutil.UniqueChannelName()
		createIn(ctx, place, name)
		m := importText(ctx, 4, "arc-module", module,
			"export func f() f64 { return f64("+name+") }")
		Expect(rawOf(m)).To(ContainSubstring(place + "." + name))
		b := importText(ctx, 4, "arc", "lone_"+rand.Text(),
			"import "+module+"\ns := stage {\n    "+module+".f() + 1.0\n}\n")
		Expect(rawOf(b)).To(Equal(
			"import " + module + "\ns := stage {\n    " + module +
				".f() + 1.0 -> unused_value()\n}\n" +
				"\nfunc unused_value() {v f64} {}\n",
		))
	})

	It("Should read a bare name past a channel of a project, since an import is "+
		"global", func(ctx SpecContext) {
		folder, name := "plant_"+rand.Text(), channeltestutil.UniqueChannelName()
		createIn(ctx, folder, name)
		stand := project.Project{Name: "stand_" + rand.Text()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := projectSvc.NewWriter(tx).Create(ctx, &stand); err != nil {
				return err
			}
			return channelSvc.NewWriter(tx).Create(ctx, &channel.Channel{
				Name:     name,
				DataType: telem.Float32T,
				Virtual:  true,
				Project:  &stand.Key,
			})
		})).To(Succeed())
		text := func(name string) string { return "func f() f32 { return " + name + " }" }
		b := importText(ctx, 4, "arc", "paths_"+rand.Text(), text(name))
		Expect(rawOf(b)).To(Equal(text(folder + "." + name)))
		Expect(warnings(ctx, b.Name)).To(BeEmpty())
	})

	It("Should write in quotes the path of a channel in a folder with a space", func(
		ctx SpecContext,
	) {
		name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
		createIn(ctx, place, name)
		b := importText(ctx, 4, "arc", "paths", "func f() f32 { return "+name+" }")
		Expect(rawOf(b)).
			To(Equal("func f() f32 { return '" + place + "." + name + "' }"))
		MustSucceed(svc.CompileProgram(ctx, b.Key))
	})

	It("Should keep a name in a raw format string that cannot hold its path, and list "+
		"its channel", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		ch := createIn(ctx, rawPlace(), name)
		b := importText(ctx, 4, "arc", "paths", rawRead(name))
		Expect(rawOf(b)).To(Equal(rawRead(name)))
		Expect(b.Reads).To(Equal([]channel.Key{ch.Key()}))
		Expect(b.Writes).To(BeEmpty())
	})

	It("Should give the caches the lists of an Arc that an older file reads by a bare "+
		"name", func(ctx SpecContext) {
		var (
			mu      sync.Mutex
			batches []actions.Scoped[arc.Key, arc.Action]
		)
		DeferCleanup(svc.OnAction(
			func(_ context.Context, b actions.Scoped[arc.Key, arc.Action]) {
				mu.Lock()
				defer mu.Unlock()
				batches = append(batches, b)
			},
		))
		name := channeltestutil.UniqueChannelName()
		ch := createIn(ctx, rawPlace(), name)
		b := importText(ctx, 4, "arc", "paths", rawRead(name))
		Expect(b.Reads).To(Equal([]channel.Key{ch.Key()}))
		mu.Lock()
		defer mu.Unlock()
		// A cache applies the actions in order, so the last create is the Arc it holds.
		var last *arc.Arc
		for _, batch := range batches {
			if batch.Key != b.Key {
				continue
			}
			Expect(batch.DispatchKey).To(BeEmpty())
			for _, a := range batch.Actions {
				if a.Type == arc.ActionTypeCreate {
					last = &a.Create.Arc
				}
			}
		}
		Expect(last).ToNot(BeNil())
		Expect(last.Base().Reads).To(Equal([]channel.Key{ch.Key()}))
		Expect(last.Base().Writes).To(BeEmpty())
	})

	It("Should list the channel in a folder that an older file that does not parse "+
		"reads by a bare name", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		ch := createIn(ctx, "plant_"+rand.Text(), name)
		text := "func f() f32 { return " + name
		b := importText(ctx, 4, "arc", "paths", text)
		Expect(rawOf(b)).To(Equal(text))
		Expect(b.Reads).To(Equal([]channel.Key{ch.Key()}))
		Expect(b.Writes).To(BeEmpty())
	})

	It("Should refuse to compile a kept name that a top-level channel takes after the "+
		"import", func(ctx SpecContext) {
		name, place := channeltestutil.UniqueChannelName(), rawPlace()
		createIn(ctx, place, name)
		b := importText(ctx, 4, "arc", "paths", rawRead(name))
		createIn(ctx, "", name)
		Expect(svc.CompileProgram(ctx, b.Key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring(storedGuard(name)),
			Not(ContainSubstring(place)),
		)))
	})

	DescribeTable(
		"Should read the top-level channel of a name that a newer channel in a folder "+
			"also holds",
		func(ctx SpecContext, place string) {
			name := channeltestutil.UniqueChannelName()
			top := createIn(ctx, "", name)
			other := createIn(ctx, place, name)
			Expect(other.Key()).To(BeNumerically(">", top.Key()))
			text := "func f() f32 { return " + name + " }"
			b := importText(ctx, 4, "arc", "paths_"+rand.Text(), text)
			Expect(rawOf(b)).To(Equal(text))
			Expect(b.Reads).To(BeEmpty())
			Expect(b.Writes).To(BeEmpty())
			MustSucceed(svc.CompileProgram(ctx, b.Key))
			Expect(warnings(ctx, b.Name)).To(ConsistOf(SatisfyAll(
				ContainSubstring(`reads "`+name+`", which 2 channels hold`),
				Not(ContainSubstring(place)),
				ContainSubstring("It reads the top-level channel"),
			)))
		},
		Entry("whose path needs no quotes", "plant_"+rand.Text()),
		Entry("whose path needs quotes", "Stand "+rand.Text()),
	)

	It("Should keep a name that only channels in several folders hold, warn, and "+
		"refuse its compile", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		first, second := "plant_"+rand.Text(), "plant_"+rand.Text()
		createIn(ctx, first, name)
		createIn(ctx, second, name)
		text := "func f() f32 { return " + name + " }"
		b := importText(ctx, 4, "arc", "paths_"+rand.Text(), text)
		Expect(rawOf(b)).To(Equal(text))
		Expect(b.Reads).To(BeEmpty())
		Expect(b.Writes).To(BeEmpty())
		Expect(svc.CompileProgram(ctx, b.Key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring(`channels in folders have the name "`+name+`". read one `+
				`by its path`),
			Not(ContainSubstring(first)),
			Not(ContainSubstring(second)),
		)))
		Expect(warnings(ctx, b.Name)).To(ConsistOf(SatisfyAll(
			ContainSubstring(`reads "`+name+`", which 2 channels hold`),
			ContainSubstring("No top-level channel holds the name"),
			Not(ContainSubstring(first)),
			Not(ContainSubstring(second)),
		)))
	})

	It("Should warn about a name that several channels hold that a text writes", func(
		ctx SpecContext,
	) {
		name := channeltestutil.UniqueChannelName()
		src := channeltestutil.UniqueChannelName()
		place := "plant_" + rand.Text()
		createIn(ctx, "", name)
		createIn(ctx, place, name)
		createIn(ctx, "", src)
		text := "func mirror() { " + name + " = " + src + " }\n" + src + " -> mirror()"
		b := importText(ctx, 4, "arc", "paths_"+rand.Text(), text)
		Expect(rawOf(b)).To(Equal(text))
		Expect(warnings(ctx, b.Name)).To(ConsistOf(SatisfyAll(
			ContainSubstring(`reads "`+name+`", which 2 channels hold`),
			Not(ContainSubstring(place)),
		)))
	})

	It("Should write the path of each other name of a text that keeps a name that "+
		"several channels hold", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		other := channeltestutil.UniqueChannelName()
		folder := "plant_" + rand.Text()
		createIn(ctx, "plant_"+rand.Text(), name)
		createIn(ctx, "plant_"+rand.Text(), name)
		createIn(ctx, folder, other)
		b := importText(
			ctx,
			4,
			"arc",
			"paths",
			"func f() f32 { return "+name+" + "+other+" }",
		)
		Expect(rawOf(b)).To(Equal(
			"func f() f32 { return " + name + " + " + folder + "." + other + " }",
		))
	})

	It("Should not warn about a name that one channel holds", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		createIn(ctx, "plant_"+rand.Text(), name)
		b := importText(
			ctx,
			4,
			"arc",
			"paths_"+rand.Text(),
			"func f() f32 { return "+name+" }",
		)
		Expect(warnings(ctx, b.Name)).To(BeEmpty())
	})

	It("Should list a kept channel of an imported Arc that imports a module, and "+
		"refuse its compile", func(ctx SpecContext) {
		name, place := channeltestutil.UniqueChannelName(), rawPlace()
		kept := createIn(ctx, place, name)
		module := "m_" + strings.ToLower(rand.Text())
		importText(ctx, 4, "arc-module", module, "export func f() f32 { return 1.0 }")
		text := "import " + module + "\nfunc g() str { return rf\"{" + name + "} {" +
			module + ".f()}\" }"
		b := importText(ctx, 4, "arc", "paths", text)
		createIn(ctx, "", name)
		Expect(rawOf(b)).To(Equal(text))
		Expect(b.Reads).To(Equal([]channel.Key{kept.Key()}))
		Expect(b.Writes).To(BeEmpty())
		Expect(svc.CompileProgram(ctx, b.Key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring(storedGuard(name)),
			Not(ContainSubstring(place)),
		)))
	})

	It("Should warn about a name that several channels hold in an imported Arc that "+
		"imports a module", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		folder := "plant_" + rand.Text()
		createIn(ctx, "", name)
		createIn(ctx, folder, name)
		module := "m_" + strings.ToLower(rand.Text())
		importText(ctx, 4, "arc-module", module, "export func f() f32 { return 1.0 }")
		arcName := "paths_" + rand.Text()
		text := "import " + module + "\nfunc g() f32 { return " + name + " + " +
			module + ".f() }"
		b := importText(ctx, 4, "arc", arcName, text)
		Expect(rawOf(b)).To(Equal(text))
		Expect(warnings(ctx, arcName)).To(ConsistOf(SatisfyAll(
			ContainSubstring(`reads "`+name+`", which 2 channels hold`),
			Not(ContainSubstring(folder)),
			ContainSubstring("It reads the top-level channel"),
		)))
	})

	It("Should refuse to build an automation that imports a module whose kept name a "+
		"top-level channel takes", func(ctx SpecContext) {
		name, place := channeltestutil.UniqueChannelName(), rawPlace()
		kept := createIn(ctx, place, name)
		module := "m_" + strings.ToLower(rand.Text())
		m := importText(ctx, 4, "arc-module", module, "export "+rawRead(name))
		Expect(m.Reads).To(Equal([]channel.Key{kept.Key()}))
		createIn(ctx, "", name)
		a := newAutomation(arc.Base{
			Name: "uses_" + module,
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
				Raw: "import " + module + "\n\nfunc g() str { return " + module +
					".f() }",
			}}},
		})
		createScoped(ctx, &a)
		Expect(svc.CompileProgram(ctx, a.Base().Key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring(`module "`+module+`"`),
			ContainSubstring(storedGuard(name)),
			Not(ContainSubstring(place)),
		)))
	})

	Context("In the editor", func() {
		// documentURI returns the URI of an editor of kind for the resource id, with
		// the colon of id escaped as Monaco writes it.
		documentURI := func(kind string, id resource.ID) uri.URI {
			escaped := strings.ReplaceAll(id.String(), ":", "%3A")
			return uri.URI("arc://" + kind + "/" + escaped + "/" + rand.Text())
		}
		// allowExcept returns an access read that refuses each record that refused
		// returns true for.
		allowExcept := func(
			refused func(resource.ID) bool,
		) func(context.Context) (func(resource.ID) bool, error) {
			return func(context.Context) (func(resource.ID) bool, error) {
				return func(id resource.ID) bool { return !refused(id) }, nil
			}
		}
		refuseFolders := allowExcept(func(id resource.ID) bool {
			return id.Type == resource.TypeGroup
		})
		// edit opens raw at doc in an editor of the subject whose access allowed reads,
		// with rename as its rename, and returns the server and the client.
		edit := func(
			ctx context.Context,
			allowed func(context.Context) (func(resource.ID) bool, error),
			rename func(context.Context, channel.Key, string) error,
			doc uri.URI,
			raw string,
		) (*lsp.Server, *MockClient) {
			GinkgoHelper()
			server := MustSucceed(svc.NewLSP(arc.LSPConfig{
				Allowed: allowed,
				Rename:  rename,
			}))
			DeferCleanup(func(ctx SpecContext) {
				Expect(server.Shutdown(ctx)).To(Succeed())
			})
			client := &MockClient{}
			server.SetClient(client)
			OpenArcDocument(server, ctx, doc, raw)
			return server, client
		}
		// at returns the range of the characters from start to end of line 0.
		at := func(start, end int) protocol.Range {
			return protocol.Range{
				Start: protocol.Position{Line: 0, Character: uint32(start)},
				End:   protocol.Position{Line: 0, Character: uint32(end)},
			}
		}
		// guardText matches the text of a diagnostic of a bare name guard.
		guardText := WithTransform(
			DiagnosticMessage,
			ContainSubstring("now reads a channel that is not in a folder"),
		)
		// note returns the message of the note of d.
		note := func(d protocol.Diagnostic) string {
			GinkgoHelper()
			Expect(d.RelatedInformation).To(HaveLen(1))
			return d.RelatedInformation[0].Message
		}

		DescribeTable(
			"Should place the guard error of a stored Arc at each read of its bare name",
			func(ctx SpecContext, shown bool) {
				name, place := channeltestutil.UniqueChannelName(), rawPlace()
				createIn(ctx, place, name)
				text := `func f() str { return rf"{` + name + `} {` + name + `}" }`
				b := importText(ctx, 4, "arc", "paths", text)
				createIn(ctx, "", name)
				allowed := refuseFolders
				if shown {
					allowed = readAll
				}
				_, client := edit(
					ctx,
					allowed,
					noRename,
					documentURI("automation", arc.ResourceID(b.Key)),
					text,
				)
				diags := client.Diagnostics()
				n := len(name)
				Expect(diags).To(HaveLen(2))
				Expect(diags[0].Range).To(Equal(at(26, 26+n)))
				Expect(diags[1].Range).To(Equal(at(29+n, 29+2*n)))
				_, err := svc.CompileProgram(ctx, b.Key)
				stored := MustBeOK(errors.AsType[*diagnostics.Diagnostics](err))
				Expect(*stored).To(HaveLen(1))
				for _, d := range diags {
					Expect(d.Severity).To(Equal(protocol.DiagnosticSeverityError))
					if shown {
						path := place + "." + name
						Expect(DiagnosticMessage(d)).To(Equal(fmt.Sprintf(
							"%q now reads a channel that is not in a folder, but it "+
								"read channel %q before",
							name,
							path,
						)))
						Expect(note(d)).To(HavePrefix(
							"write '" + path + "' to read that channel",
						))
						continue
					}
					Expect(DiagnosticMessage(d)).To(Equal((*stored)[0].Message))
					Expect(note(d)).To(Equal((*stored)[0].Notes[0].Message))
					Expect(storedGuard(name)).
						To(HavePrefix(DiagnosticMessage(d)))
				}
			},
			Entry("to a viewer who may see the folder", true),
			Entry("as the stored compile gives it, to a viewer who may not", false),
		)

		It("Should name no path of a kept channel that the viewer may not retrieve",
			func(ctx SpecContext) {
				name, place := channeltestutil.UniqueChannelName(), rawPlace()
				kept := createIn(ctx, place, name)
				text := rawRead(name)
				b := importText(ctx, 4, "arc", "paths", text)
				_, client := edit(
					ctx,
					allowExcept(func(id resource.ID) bool {
						return id == kept.ResourceID() || id.Type == resource.TypeGroup
					}),
					noRename,
					documentURI("automation", arc.ResourceID(b.Key)),
					text,
				)
				Expect(client.Diagnostics()).To(HaveEach(SatisfyAll(
					Not(guardText),
					WithTransform(DiagnosticMessage, Not(ContainSubstring(place))),
				)))
			})

		It(
			"Should read a bare name as the top-level channel, and leave a path through "+
				"a folder unknown, to a viewer who may not see the folder of a kept channel",
			func(ctx SpecContext) {
				name, folder := channeltestutil.UniqueChannelName(), "plant_"+rand.Text()
				kept := createIn(ctx, folder, name)
				top := channel.Channel{
					Name:     name,
					DataType: telem.Float64T,
					Virtual:  true,
					RawKey:   channel.FreeKey,
				}
				channeltestutil.Create(ctx, db, channelSvc, &top)
				path := folder + "." + name
				text := "func f() f32 { return " + path + " }\n" +
					"func g() f64 { return " + name + " }"
				b := importText(ctx, versions.PathVersion, "arc", "paths", text)
				Eventually(func(g Gomega) {
					var stored arc.Arc
					g.Expect(svc.NewRetrieve().
						Where(arc.MatchKeys(b.Key)).
						Entry(&stored).
						Exec(ctx, db)).To(Succeed())
					g.Expect(stored.Base().Reads).To(ConsistOf(kept.Key(), top.Key()))
				}).WithTimeout(5 * time.Second).Should(Succeed())
				doc := documentURI("automation", arc.ResourceID(b.Key))
				server, client := edit(ctx, refuseFolders, noRename, doc, text)
				Expect(client.Diagnostics()).To(ConsistOf(SatisfyAll(
					WithTransform(
						DiagnosticMessage,
						Equal("channel "+path+" does not exist"),
					),
					HaveField("Range", at(22, 22+len(path))),
				)))
				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: doc},
					Position:     protocol.Position{Line: 1, Character: 22},
				}))
				Expect(HoverContents(hover)).To(ContainSubstring("chan f64"))
			},
		)

		// refuseNone refuses no record.
		refuseNone := func(arc.Key) func(resource.ID) bool {
			return func(resource.ID) bool { return false }
		}

		DescribeTable("Should check no guard", func(
			ctx SpecContext,
			doc func(arc.Key, channel.Key) uri.URI,
			refused func(arc.Key) func(resource.ID) bool,
		) {
			name := channeltestutil.UniqueChannelName()
			kept := createIn(ctx, rawPlace(), name)
			text := rawRead(name)
			b := importText(ctx, 4, "arc", "paths", text)
			Expect(b.Reads).To(Equal([]channel.Key{kept.Key()}))
			createIn(ctx, "", name)
			_, client := edit(
				ctx,
				allowExcept(refused(b.Key)),
				noRename,
				doc(b.Key, kept.Key()),
				text,
			)
			Expect(client.Diagnostics()).To(BeEmpty())
		},
			Entry(
				"at a random URI",
				func(arc.Key, channel.Key) uri.URI { return "file:///editor.arc" },
				refuseNone,
			),
			Entry(
				"of an Arc that the viewer cannot read",
				func(k arc.Key, _ channel.Key) uri.URI {
					return documentURI("automation", arc.ResourceID(k))
				},
				func(k arc.Key) func(resource.ID) bool {
					return func(id resource.ID) bool { return id == arc.ResourceID(k) }
				},
			),
			Entry(
				"of a resource that is not an Arc or a channel",
				func(k arc.Key, _ channel.Key) uri.URI {
					return documentURI(
						"automation",
						resource.ID{Type: resource.TypeGroup, Key: k.String()},
					)
				},
				refuseNone,
			),
			Entry(
				"of a channel that no calculation writes",
				func(_ arc.Key, kept channel.Key) uri.URI {
					return documentURI("automation", channel.ResourceID(kept))
				},
				refuseNone,
			),
			Entry(
				"whose resource does not parse",
				func(arc.Key, channel.Key) uri.URI { return "arc://automation/nope/1" },
				refuseNone,
			),
		)

		It("Should rename the channel of a quoted path in stored text, and leave the "+
			"edit of the text to the Core", func(ctx SpecContext) {
			name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
			ch := createIn(ctx, place, name)
			text := "func f() f32 { return '" + place + "." + name + "' }"
			b := importText(ctx, versions.PathVersion, "arc", "paths", text)
			var renamed []channel.Key
			doc := documentURI("automation", arc.ResourceID(b.Key)) + "?stored"
			server, _ := edit(
				ctx,
				readAll,
				func(_ context.Context, key channel.Key, _ string) error {
					renamed = append(renamed, key)
					return nil
				},
				doc,
				text,
			)
			Expect(MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: doc},
				Position:     at(24+len(place), 0).Start,
				NewName:      name + "_b",
			})).Changes).To(BeEmpty())
			Expect(renamed).To(Equal([]channel.Key{ch.Key()}))
		})

		It("Should leave the guard error of an imported module out of the editor of "+
			"an automation, and place it in the editor of the module", func(
			ctx SpecContext,
		) {
			name, place := channeltestutil.UniqueChannelName(), rawPlace()
			createIn(ctx, place, name)
			module := "m_" + strings.ToLower(rand.Text())
			moduleText := "export " + rawRead(name)
			m := importText(ctx, 4, "arc-module", module, moduleText)
			createIn(ctx, "", name)
			raw := "import " + module + "\n\nfunc g() str { return " + module + ".f() }"
			a := newAutomation(arc.Base{
				Name:   "uses_" + module,
				Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
			})
			createScoped(ctx, &a)
			_, automation := edit(
				ctx,
				readAll,
				noRename,
				documentURI("automation", a.ResourceID()),
				raw,
			)
			Expect(automation.Diagnostics()).ToNot(ContainElement(guardText))
			_, editor := edit(
				ctx,
				readAll,
				noRename,
				documentURI("module", arc.ResourceID(m.Key)),
				moduleText,
			)
			Expect(editor.Diagnostics()).To(ConsistOf(SatisfyAll(
				guardText,
				HaveField("Range", at(33, 33+len(name))),
			)))
		})

		Context("Calculation", func() {
			// keep creates a calculation that reads the top-level channel of a name and
			// keeps a channel of the name in a folder with a space. It returns
			// the calculation, its expression, and the kept channel.
			keep := func(
				ctx SpecContext,
			) (calculation.Calculation, string, channel.Channel) {
				GinkgoHelper()
				calculations := calctestutil.Creator{
					DB:          db,
					Channel:     channelSvc,
					Calculation: calculationSvc,
				}
				name := channeltestutil.UniqueChannelName()
				createIn(ctx, "", name)
				expression := "return " + name + " * 2"
				output := MustSucceed(calculations.Create(ctx, calctestutil.Calculation{
					Name:       channeltestutil.UniqueChannelName(),
					Expression: expression,
				}))
				kept := createIn(ctx, "Stand "+rand.Text(), name)
				calc := MustSucceed(calculations.CalculationOf(ctx, output.Key()))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return calculationSvc.NewWriter(tx).
						SetReads(ctx, calc, []channel.Key{kept.Key()})
				})).To(Succeed())
				return calc, expression, kept
			}
			// blockURI returns the URI of the editor of the expression of calc.
			blockURI := func(calc calculation.Calculation) uri.URI {
				return documentURI("block", channel.ResourceID(calc.Output)) +
					"#eyJpc19ibG9jayI6dHJ1ZX0"
			}

			It("Should place the guard error of a calculation edited by its channel",
				func(ctx SpecContext) {
					calc, expression, kept := keep(ctx)
					_, client := edit(
						ctx,
						readAll,
						noRename,
						blockURI(calc),
						expression,
					)
					Expect(client.Diagnostics()).To(ConsistOf(SatisfyAll(
						WithTransform(DiagnosticMessage, HavePrefix(
							`"`+kept.Name+`" now reads a channel that is not in a folder, `+
								`but it read channel "Stand `,
						)),
						HaveField("Range", at(7, 7+len(kept.Name))),
					)))
				})

			It("Should check no guard for a viewer who may read the channel but not "+
				"its calculation", func(ctx SpecContext) {
				calc, expression, _ := keep(ctx)
				_, client := edit(
					ctx,
					allowExcept(func(id resource.ID) bool {
						return id == calculation.ResourceID(calc.Key)
					}),
					noRename,
					blockURI(calc),
					expression,
				)
				Expect(client.Diagnostics()).To(BeEmpty())
			})
		})
	})

	It("Should keep the text of a file of the path version", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		createIn(ctx, "plant_"+rand.Text(), name)
		text := "func f() f32 { return " + name + " }"
		Expect(
			rawOf(importText(ctx, versions.PathVersion, "arc", "paths", text)),
		).To(Equal(text))
	})
})
