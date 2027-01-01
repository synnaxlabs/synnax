// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v2"
	channelversions "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Arc", func() {
	Describe("ExportBody", func() {
		key := uuid.New()
		source := v5.Source{
			Variant: v5.TextSource{Text: text.Text{Doc: text.Create("x := 1")}},
		}
		base := v5.Base{
			Key:    key,
			Name:   "m",
			Source: source,
			Reads:  []channel.Key{1},
			Writes: []channel.Key{2},
		}
		old := v4.Base{Key: key, Name: "m", Source: source}
		body := func(exporter imex.BodyExporter) map[string]any {
			GinkgoHelper()
			var b map[string]any
			raw := MustSucceed(json.Marshal(exporter.ExportBody()))
			Expect(json.Unmarshal(raw, &b)).To(Succeed())
			return b
		}
		DescribeTable("Should carry the body of v4 and no channel lists",
			func(a v5.Arc, want v4.Arc, fileType string) {
				b := body(v5.File{Arc: a})
				Expect(b).To(Equal(body(want)))
				Expect(b).To(HaveKeyWithValue("type", fileType))
				Expect(b).ToNot(HaveKey("reads"))
				Expect(b).ToNot(HaveKey("writes"))
			},
			Entry(
				"a module",
				v5.Arc{Variant: v5.ModuleArc{Base: base}},
				v4.Arc{Variant: v4.ModuleArc{Base: old}},
				"arc-module",
			),
			Entry(
				"an automation",
				v5.Arc{Variant: v5.AutomationArc{Base: base}},
				v4.Arc{Variant: v4.AutomationArc{Base: old}},
				"arc-automation",
			),
		)

		It("Should carry the units of the file", func() {
			a := v5.Arc{Variant: v5.AutomationArc{Base: base}}
			b := body(v5.File{Arc: a, Units: []channelversions.FileUnit{
				{Channel: 1, Unit: "psi"}, {Channel: 2},
			}})
			Expect(b).To(HaveKeyWithValue("units", HaveExactElements(
				map[string]any{"channel": 1.0, "unit": "psi"},
				map[string]any{"channel": 2.0, "unit": ""},
			)))
			delete(b, "units")
			Expect(b).To(Equal(body(v4.Arc{Variant: v4.AutomationArc{Base: old}})))
		})
	})
})
