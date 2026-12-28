// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cleanup_test

import (
	"encoding/json/v2"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var tx gorp.Tx
	BeforeEach(func() { tx = DeferClose(db.OpenTx()) })
	read := func(text string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(text), &env)).To(Succeed())
		return env
	}

	It("Should report the form of its files", func() {
		Expect(svc.Type()).To(Equal(resource.TypeCleanupRule))
		Expect(svc.Match(map[string]any{"keep": "30d"})).To(BeFalse())
		Expect(svc.RequiresLinks()).To(BeFalse())
		Expect(svc.Format("")).To(SatisfyAll(
			HaveField("Type", resource.TypeCleanupRule),
			HaveField("Version", versions.Latest),
			HaveField("Added", And(HaveKey("keep"), HaveKey("keep_longer"))),
		))
	})

	It("Should write a rule with no name, key, or target", func(ctx SpecContext) {
		l := label.Label{Name: "Acceptance"}
		Expect(labels.NewWriter(tx).Create(ctx, &l)).To(Succeed())
		r := cleanup.Rule{
			Keep: new(90 * telem.Day),
			KeepLonger: []cleanup.Protection{
				{Label: &l.Key}, {Keep: new(180 * telem.Day)},
			},
		}
		Expect(svc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
		env := MustSucceed(svc.Export(ctx, tx, cleanup.ResourceID(r.Key)))
		Expect(string(MustSucceed(json.Marshal(env)))).To(Equal(fmt.Sprintf(
			`{"version":0,"type":"cleanup_rule","keep":"90d","keep_longer":[`+
				`{"label":%q,"keep":"forever"},{"keep":"180d"}]}`,
			l.Key,
		)))
	})

	It("Should lift a file to the form that an export writes", func(ctx SpecContext) {
		env := MustSucceed(svc.Lift(ctx, read(
			`{"version":0,"type":"cleanup_rule","keep_longer":[],"keep":"48h"}`,
		)))
		Expect(string(MustSucceed(json.Marshal(env)))).To(Equal(
			`{"version":0,"type":"cleanup_rule","keep":"2d","keep_longer":[]}`,
		))
	})

	It("Should refuse to lift a file with a time in words", func(ctx SpecContext) {
		Expect(svc.Lift(ctx, read(
			`{"version":0,"type":"cleanup_rule","keep":"30 days","keep_longer":[]}`,
		))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`keep: must be "forever"`)),
		))
	})

	It("Should refuse to export a rule that the Core does not hold", func(
		ctx SpecContext,
	) {
		Expect(svc.Export(ctx, tx, cleanup.ResourceID(uuid.New()))).Error().
			To(MatchError(query.ErrNotFound))
	})

	DescribeTable("Should refuse to import a rule by itself",
		func(ctx SpecContext, text string) {
			Expect(svc.Decode(ctx, read(text))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"a cleanup_rule file cannot be imported by itself",
				)),
			))
		},
		Entry("that is valid",
			`{"version":0,"type":"cleanup_rule","keep":"30d","keep_longer":[]}`),
		Entry("that is empty", `{"version":0,"type":"cleanup_rule"}`),
	)
})
