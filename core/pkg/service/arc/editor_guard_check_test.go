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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/crdt"
	. "github.com/synnaxlabs/x/lsp/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("Editor guard checks", func() {
	// createIn creates a channel named name in the top-level folder named folder, or at
	// the top level when folder is empty.
	createIn := func(ctx context.Context, folder, name string) {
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
	}
	// createBoth creates a channel named name at the top level and one in a new folder
	// whose path Arc can read, and returns the name of the folder.
	createBoth := func(ctx context.Context, name string) string {
		GinkgoHelper()
		folder := "plant_" + strings.ToLower(rand.Text())
		createIn(ctx, "", name)
		createIn(ctx, folder, name)
		return folder
	}
	// documentURI returns the URI of an editor of kind for the record with id, as the
	// Console builds it.
	documentURI := func(kind string, id resource.ID) uri.URI {
		escaped := strings.ReplaceAll(id.String(), ":", "%3A")
		return uri.URI("arc://" + kind + "/" + escaped + "/" + rand.Text())
	}
	refuseFolders := func(context.Context) (func(resource.ID) bool, error) {
		return func(id resource.ID) bool { return id.Type != resource.TypeGroup }, nil
	}
	// edit opens raw at doc in an editor of the subject whose access allowed reads, and
	// returns the messages of the errors that the editor shows.
	edit := func(
		ctx context.Context,
		allowed func(context.Context) (func(resource.ID) bool, error),
		doc uri.URI,
		raw string,
	) []string {
		GinkgoHelper()
		server := MustSucceed(svc.NewLSP(arc.LSPConfig{
			Allowed: allowed,
			Rename:  noRename,
		}))
		DeferCleanup(func(ctx SpecContext) {
			Expect(server.Shutdown(ctx)).To(Succeed())
		})
		client := &MockClient{}
		server.SetClient(client)
		OpenArcDocument(server, ctx, doc, raw)
		var errs []string
		for _, d := range client.Diagnostics() {
			if d.Severity == protocol.DiagnosticSeverityError {
				errs = append(errs, DiagnosticMessage(d))
			}
		}
		return errs
	}

	Context("For a viewer who may not see a folder whose path Arc can read", func() {
		It("Should accept in the calculation editor a bare name that the save accepts",
			func(ctx SpecContext) {
				name := channeltestutil.UniqueChannelName()
				folder := createBoth(ctx, name)
				calculations := calctestutil.Creator{
					DB:          db,
					Channel:     channelSvc,
					Calculation: calculationSvc,
				}
				output := MustSucceed(calculations.Create(ctx, calctestutil.Calculation{
					Name:       channeltestutil.UniqueChannelName(),
					Expression: "return " + folder + "." + name + " + " + name,
				}))
				calc := MustSucceed(calculations.CalculationOf(ctx, output.Key()))
				Expect(calc.Reads).To(HaveLen(2))
				edited := "return " + name + " * 2"
				tx := DeferClose(db.OpenTx())
				access := MustSucceed(refuseFolders(ctx))
				MustSucceed(calculationSvc.NewWriter(tx).WithAllowed(access).Apply(
					ctx,
					calc.Key,
					calculation.NewSetAction(calculation.SetPayload{
						Path:  []string{"expression"},
						Value: edited,
					}),
				))
				block := "#eyJpc19ibG9jayI6dHJ1ZX0"
				doc := documentURI("block", output.ResourceID()) + uri.URI(block)
				Expect(edit(ctx, refuseFolders, doc, edited)).To(BeEmpty())
			})

		It("Should accept in the Arc editor a bare name that the save accepts",
			func(ctx SpecContext) {
				name := channeltestutil.UniqueChannelName()
				folder := createBoth(ctx, name)
				file := MustSucceed(json.Marshal(map[string]any{
					"version": 4,
					"type":    "arc",
					"name":    "paths_" + strings.ToLower(rand.Text()),
					"source": map[string]any{
						"mode": "text",
						"text": map[string]any{
							"raw": "func f() f32 { return " + folder + "." + name +
								" + " + name + " }",
						},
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
					Expect(write(ctx, func(w arc.Writer) error {
						return w.Delete(ctx, key)
					})).To(Succeed())
				})
				var a arc.Arc
				// The compile after the create stores the lists of the stored text.
				Eventually(func(g Gomega) {
					g.Expect(svc.NewRetrieve().
						Where(arc.MatchKeys(key)).
						Entry(&a).
						Exec(ctx, db)).To(Succeed())
					g.Expect(a.Base().Reads).To(HaveLen(2))
				}).Should(Succeed())
				edited := "func f() f32 { return " + name + " }"
				// A save that succeeds stores new lists, so the editor reads the lists
				// of the stored text first.
				shown := edit(ctx, refuseFolders, documentURI("automation", id), edited)
				src := textOf(a.Base())
				doc := crdt.New(9)
				doc.Load(src.Doc.Inserts, src.Doc.Deletes)
				deletes := doc.Delete(0, doc.Len())
				inserts := insertCharActions(doc.Insert(0, edited))
				acts := make([]arc.Action, 0, len(deletes)+len(inserts))
				for _, d := range deletes {
					acts = append(
						acts,
						arc.NewDeleteCharAction(arc.DeleteCharPayload{ID: d.ID}),
					)
				}
				acts = append(acts, inserts...)
				Expect(write(ctx, func(w arc.Writer) error {
					return w.Apply(ctx, key, acts...)
				})).To(Succeed())
				Expect(svc.NewRetrieve().
					Where(arc.MatchKeys(key)).
					Entry(&a).
					Exec(ctx, db)).To(Succeed())
				Expect(textOf(a.Base()).Materialize().Raw).To(Equal(edited))
				MustSucceed(svc.CompileProgram(ctx, key))
				Expect(shown).To(BeEmpty())
			})
	})
})
