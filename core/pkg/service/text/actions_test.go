// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	xcolor "github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Reduce", func() {
	var base text.Style
	BeforeEach(func() {
		base = text.Style{Key: uuid.New(), Name: "Banner", Size: 33, Weight: 600}
	})
	set := func(value any, path ...string) text.Action {
		return text.NewSetAction(text.SetPayload{Path: path, Value: value})
	}

	It("Should set the size and the weight", func() {
		res := MustSucceed(text.Reduce(base, set(40, "size"), set(500, "weight")))
		Expect(res).To(Equal(text.Style{
			Key: base.Key, Name: "Banner", Size: 40, Weight: 500,
		}))
	})

	It("Should set the color, then remove it", func() {
		res := MustSucceed(text.Reduce(base, set(
			map[string]any{"type": "fixed", "value": "#ff0000"}, "color",
		)))
		Expect(res.Color).To(Equal(&color.Ref{Variant: color.FixedRef{
			Value: MustSucceed(xcolor.Parse("#ff0000")),
		}}))
		res = MustSucceed(text.Reduce(res, text.NewRemoveAction(
			text.RemovePayload{Key: "color"},
		)))
		Expect(res).To(Equal(base))
	})

	DescribeTable("Should reject", func(act func() text.Action, msg string) {
		Expect(text.Reduce(base, act())).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(msg)),
		))
	},
		Entry(
			"a change to the key",
			func() text.Action { return set(uuid.New().String(), "key") },
			"[key]: the path names no editable field",
		),
		Entry(
			"the removal of the size",
			func() text.Action {
				return text.NewRemoveAction(text.RemovePayload{Key: "size"})
			},
			"[size]: the document requires a value",
		),
		Entry(
			"an insert into a list the text style does not declare",
			func() text.Action {
				return text.NewInsertAction(text.InsertPayload{
					Path:  []string{"tags"},
					Value: map[string]any{"key": "a"},
				})
			},
			"[tags]: the path names no editable field",
		),
		Entry(
			"a move in a list the text style does not declare",
			func() text.Action {
				return text.NewMoveAction(
					text.MovePayload{Path: []string{"tags"}, Key: "a"},
				)
			},
			"[tags]: the path names no editable field",
		),
		Entry(
			"a create",
			func() text.Action {
				return text.NewCreateAction(text.CreatePayload{Style: base})
			},
			"only the Core dispatches a text style create",
		),
	)
})
