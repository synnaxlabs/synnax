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
	"encoding/json/v2"
	"strings"
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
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
	// createIn creates a channel named name in the top-level folder named folder, or at
	// the top level when folder is empty.
	createIn := func(ctx context.Context, folder, name string) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:        name,
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}
		if folder != "" {
			f := MustSucceed(
				groupSvc.CreateOrRetrieve(ctx, folder, resource.TypeChannel),
			)
			ch.Group = &f.Key
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// importText imports a file of version, with the file type fileType, that holds an
	// Arc named name with the text raw, and returns the Arc that the Core stored.
	importText := func(
		ctx context.Context,
		version imex.Version,
		fileType, name, raw string,
	) arc.Base {
		GinkgoHelper()
		file := MustSucceed(json.Marshal(map[string]any{
			"version": version,
			"type":    fileType,
			"name":    name,
			"source": map[string]any{
				"mode": "text",
				"text": map[string]any{"raw": raw},
			},
		}))
		var env imex.Envelope
		Expect(json.Unmarshal(file, &env)).To(Succeed())
		var id resource.ID
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = imexSvc.Import(
				ctx,
				tx,
				env,
				imex.ImportOptions{Parent: testParent},
			)
			return err
		})).To(Succeed())
		key := MustSucceed(uuid.Parse(id.Key))
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})
		var a arc.Arc
		Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
			To(Succeed())
		return a.Base()
	}
	rawOf := func(b arc.Base) string {
		GinkgoHelper()
		return textOf(b).Materialize().Raw
	}
	// storedGuard returns the stored compile error of a text that reads by name a kept
	// channel in a folder that Arc cannot read by its path. topLevel is whether a
	// channel that is not in a folder has the name.
	storedGuard := func(name string, topLevel bool) string {
		guard := `"` + name + `" read a channel in a folder that Arc cannot read by ` +
			`its path, but a bare name now reads only a channel that is not in a folder`
		if !topLevel {
			guard += ", and no such channel has the name"
		}
		return guard + "\n  note: open it in the editor to see the channel and how " +
			"to fix it"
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

	It("Should leave a bare name whose path Arc cannot read, and list its "+
		"channel", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		ch := createIn(ctx, "Stand "+rand.Text(), name)
		text := "func f() f32 { return " + name + " }"
		b := importText(ctx, 4, "arc", "paths", text)
		Expect(rawOf(b)).To(Equal(text))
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
		ch := createIn(ctx, "Stand "+rand.Text(), name)
		b := importText(ctx, 4, "arc", "paths", "func f() f32 { return "+name+" }")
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

	It("Should refuse to compile an imported bare name of a channel in a folder that "+
		"Arc cannot read", func(ctx SpecContext) {
		name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
		createIn(ctx, place, name)
		b := importText(ctx, 4, "arc", "paths", "func f() f32 { return "+name+" }")
		Expect(svc.CompileProgram(ctx, b.Key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring(storedGuard(name, false)),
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
		Entry("whose path Arc can read", "plant_"+rand.Text()),
		Entry("whose path Arc cannot read", "Stand "+rand.Text()),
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
		name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
		kept := createIn(ctx, place, name)
		module := "m_" + strings.ToLower(rand.Text())
		importText(ctx, 4, "arc-module", module, "export func f() f32 { return 1.0 }")
		text := "import " + module + "\nfunc g() f32 { return " + name + " + " +
			module + ".f() }"
		b := importText(ctx, 4, "arc", "paths", text)
		Expect(rawOf(b)).To(Equal(text))
		Expect(b.Reads).To(Equal([]channel.Key{kept.Key()}))
		Expect(b.Writes).To(BeEmpty())
		Expect(svc.CompileProgram(ctx, b.Key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring(storedGuard(name, false)),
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

	DescribeTable("Should refuse to build an automation that imports a module that "+
		"reads by a bare name a listed channel in a folder that Arc cannot read", func(
		ctx SpecContext,
		topLevel bool,
	) {
		name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
		kept := createIn(ctx, place, name)
		module := "m_" + strings.ToLower(rand.Text())
		m := importText(
			ctx,
			4,
			"arc-module",
			module,
			"export func f() f32 { return "+name+" }",
		)
		Expect(m.Reads).To(Equal([]channel.Key{kept.Key()}))
		if topLevel {
			createIn(ctx, "", name)
		}
		a := newAutomation(arc.Base{
			Name: "uses_" + module,
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
				Raw: "import " + module + "\n\nfunc g() f32 { return " + module +
					".f() }",
			}}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, a.Base().Key)
			})).To(Succeed())
		})
		Expect(svc.CompileProgram(ctx, a.Base().Key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring(`module "`+module+`"`),
			ContainSubstring(storedGuard(name, topLevel)),
			Not(ContainSubstring(place)),
		)))
	},
		Entry("beside a top-level channel of the name", true),
		Entry("with no top-level channel of the name", false),
	)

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
			ContainSubstring("a bare name now reads only a channel"),
		)
		// note returns the message of the note of d.
		note := func(d protocol.Diagnostic) string {
			GinkgoHelper()
			Expect(d.RelatedInformation).To(HaveLen(1))
			return d.RelatedInformation[0].Message
		}

		DescribeTable(
			"Should place the guard error of a stored Arc at each read of its bare name",
			func(ctx SpecContext, topLevel, shown bool) {
				name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
				createIn(ctx, place, name)
				text := "func f() f32 { return " + name + " + " + name + " }"
				b := importText(ctx, 4, "arc", "paths", text)
				if topLevel {
					createIn(ctx, "", name)
				}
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
				Expect(diags[0].Range).To(Equal(at(22, 22+n)))
				Expect(diags[1].Range).To(Equal(at(25+n, 25+2*n)))
				_, err := svc.CompileProgram(ctx, b.Key)
				stored := MustBeOk(errors.AsType[*diagnostics.Diagnostics](err))
				Expect(*stored).To(HaveLen(1))
				for _, d := range diags {
					Expect(d.Severity).To(Equal(protocol.DiagnosticSeverityError))
					if shown {
						Expect(DiagnosticMessage(d)).To(Equal(`"` + name +
							`" reads channel "` + place + `.` + name + `", but a bare ` +
							`name now reads only a channel that is not in a folder`))
						Expect(
							note(d),
						).To(HaveSuffix("then write the path of the channel"))
						continue
					}
					Expect(DiagnosticMessage(d)).To(Equal((*stored)[0].Message))
					Expect(note(d)).To(Equal((*stored)[0].Notes[0].Message))
					Expect(storedGuard(name, topLevel)).
						To(HavePrefix(DiagnosticMessage(d)))
				}
			},
			Entry("to a viewer who may see the folder", false, true),
			Entry("to a viewer who may not see the folder", false, false),
			Entry("beside a top-level channel of the name, to a viewer who may see "+
				"the folder", true, true),
			Entry("beside a top-level channel of the name, as the stored compile "+
				"gives it", true, false),
		)

		It("Should name no path of a kept channel that the viewer may not retrieve",
			func(ctx SpecContext) {
				name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
				kept := createIn(ctx, place, name)
				text := "func f() f32 { return " + name + " }"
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
				"a folder unknown, to a viewer who may not see the folder of a kept channel "+
				"whose path Arc can read",
			func(ctx SpecContext) {
				name, folder := channeltestutil.UniqueChannelName(), "plant_"+rand.Text()
				kept := createIn(ctx, folder, name)
				top := channel.Channel{
					Name:        name,
					DataType:    telem.Float64T,
					Virtual:     true,
					Leaseholder: node.KeyFree,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &top)
				})).To(Succeed())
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
					WithTransform(DiagnosticMessage, Equal(path+" does not exist")),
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
			kept := createIn(ctx, "Stand "+rand.Text(), name)
			text := "func f() f32 { return " + name + " }"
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
			Expect(client.Diagnostics()).To(ConsistOf(
				HaveField("Severity", protocol.DiagnosticSeverityWarning),
			))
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

		It("Should rename the kept channel of a bare name in stored text, and leave "+
			"the edit of the text to the Core", func(ctx SpecContext) {
			name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
			kept := createIn(ctx, place, name)
			text := "func f() f32 { return " + name + " }"
			b := importText(ctx, 4, "arc", "paths", text)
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
				Position:     protocol.Position{Line: 0, Character: 23},
				NewName:      name + "_b",
			})).Changes).To(BeEmpty())
			Expect(renamed).To(Equal([]channel.Key{kept.Key()}))
		})

		It("Should leave the guard error of an imported module out of the editor of "+
			"an automation, and place it in the editor of the module", func(
			ctx SpecContext,
		) {
			name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
			createIn(ctx, place, name)
			module := "m_" + strings.ToLower(rand.Text())
			moduleText := "export func f() f32 { return " + name + " }"
			m := importText(ctx, 4, "arc-module", module, moduleText)
			createIn(ctx, "", name)
			raw := "import " + module + "\n\nfunc g() f32 { return " + module + ".f() }"
			a := newAutomation(arc.Base{
				Name:   "uses_" + module,
				Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, a.Base().Key)
				})).To(Succeed())
			})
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
				HaveField("Range", at(29, 29+len(name))),
			)))
		})

		Context("Calculation", func() {
			// keep creates a calculation that reads the top-level channel of a name and
			// keeps a channel of the name in a folder that Arc cannot read. It returns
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
							`"`+kept.Name+`" reads channel "Stand `,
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
				Expect(client.Diagnostics()).To(ConsistOf(
					HaveField("Severity", protocol.DiagnosticSeverityWarning),
				))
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
