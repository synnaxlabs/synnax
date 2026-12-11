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
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Check: the stored compile hint of a misspelled channel name", func() {
	It("Should name no channel that the text does not write in the compile error of "+
		"an automation that misspells it", func(ctx SpecContext) {
		ch := channel.Channel{
			Name:     "hidden_hint_" + strings.ToLower(rand.Text()),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		typo := ch.Name[:len(ch.Name)-1]
		a := newArc(arc.TypeAutomation, arc.Base{
			Name: "hidden_hint_a",
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: "func g() f64 { return " + typo + " }"},
			}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		key := a.Base().Key
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})
		Expect(svc.CompileProgram(ctx, key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring("undefined symbol: "+typo),
			Not(ContainSubstring(ch.Name)),
		)))
	})
})
