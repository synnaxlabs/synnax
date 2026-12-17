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
	"crypto/rand"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apiarc "github.com/synnaxlabs/synnax/pkg/api/arc"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/x/filter"
)

var _ = Describe("Check: a fetch of an automation whose module fails", func() {
	It("Should keep the importer's own error beside the failure of its module",
		func(ctx SpecContext) {
			lower := func() string { return strings.ToLower(rand.Text()) }
			module := "mf_" + lower()
			inModule, inImporter := "mfm_"+lower(), "mfi_"+lower()
			textOf := func(raw string) arc.Source {
				return arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}}
			}
			m := arc.Arc{Variant: arc.ModuleArc{Base: arc.Base{
				Name:   module,
				Source: textOf("export func g() f32 { return " + inModule + " }"),
			}}}
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: "mf_" + lower(),
				Source: textOf("import " + module + "\n\nfunc f() f32 { return " +
					module + ".g() }\n\nfunc k() f32 { return " + inImporter + " }"),
			}}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := arcSvc.NewWriter(tx)
				if err := w.Create(ctx, &m); err != nil {
					return err
				}
				return w.Create(ctx, &a)
			})).To(Succeed())
			keys := []arc.Key{a.Base().Key, m.Base().Key}
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Delete(ctx, keys...)
				})).To(Succeed())
			})
			grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
			_, err := retrieve(AuthedCtx(ctx, author), apiarc.RetrieveRequest{
				Where:          &arc.Where{Key: &filter.Set[arc.Key]{In: keys[:1]}},
				IncludeProgram: true,
			})
			Expect(err).To(BeAssignableToTypeOf(apiarc.CompileError{}))
			Expect(err).To(MatchError(SatisfyAll(
				ContainSubstring(inModule),
				ContainSubstring(inImporter),
			)))
		})
})
