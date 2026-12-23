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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
)

// moduleName returns a fresh name for an Arc that another Arc imports.
func moduleName() string { return "mf_" + strings.ToLower(rand.Text()) }

var _ = Describe("Check: a build that a module fails to load", func() {
	It("Should refuse a module that fails at depth 2, with no folder named",
		func(ctx SpecContext) {
			name := channeltestutil.UniqueChannelName()
			holders := createRepeatHolders(ctx, name, placeUnquoted, placeUnquoted)
			inner, outer := moduleName(), moduleName()
			importOlderArc(
				ctx,
				"arc-module",
				inner,
				"export func h() f32 { return "+name+" }",
			)
			importOlderArc(
				ctx,
				"arc-module",
				outer,
				"import "+inner+"\n\nexport func g() f32 { return "+inner+".h() }",
			)
			importer := importOlderArc(
				ctx,
				"arc",
				"mf_"+rand.Text(),
				"import "+outer+"\n\nfunc f() f32 { return "+outer+".g() }",
			)
			Expect(svc.CompileProgram(ctx, importer)).Error().
				To(storedHint(name, foldersOf(holders)...))
		})

	It("Should keep the importer's own error beside the failure of its module",
		func(ctx SpecContext) {
			name := channeltestutil.UniqueChannelName()
			holders := createRepeatHolders(ctx, name, placeUnquoted, placeUnquoted)
			module := moduleName()
			importOlderArc(
				ctx,
				"arc-module",
				module,
				"export func g() f32 { return "+name+" }",
			)
			missing := "missing_" + strings.ToLower(rand.Text())
			importer := importOlderArc(
				ctx,
				"arc",
				"mf_"+rand.Text(),
				"import "+module+"\n\nfunc f() f32 { return "+module+".g() }\n\n"+
					"func k() f32 { return "+missing+" }",
			)
			_, err := svc.CompileProgram(ctx, importer)
			Expect(err).To(storedHint(name, foldersOf(holders)...))
			Expect(err).To(MatchError(ContainSubstring(missing)))
		})

	It("Should fail the build of an importer of two modules that import each other",
		func(ctx SpecContext) {
			first, second := moduleName(), moduleName()
			importOlderArc(
				ctx,
				"arc-module",
				first,
				"import "+second+"\n\nexport func g() f32 { return "+second+".h() }",
			)
			importOlderArc(
				ctx,
				"arc-module",
				second,
				"import "+first+"\n\nexport func h() f32 { return "+first+".g() }",
			)
			importer := importOlderArc(
				ctx,
				"arc",
				"mf_"+rand.Text(),
				"import "+first+"\n\nfunc f() f32 { return "+first+".g() }",
			)
			Expect(svc.CompileProgram(ctx, importer)).Error().
				To(MatchError(ContainSubstring(first)))
		}, SpecTimeout(time.Minute))

	It("Should fail the build of an importer of an automation, and name the "+
		"automation", func(ctx SpecContext) {
		automation := moduleName()
		importOlderArc(ctx, "arc", automation, "func h() f32 { return 1.0 }")
		importer := importOlderArc(
			ctx,
			"arc",
			"mf_"+rand.Text(),
			"import "+automation+"\n\nfunc f() f32 { return "+automation+".h() }",
		)
		Expect(svc.CompileProgram(ctx, importer)).Error().
			To(MatchError(ContainSubstring(automation)))
	})
})
