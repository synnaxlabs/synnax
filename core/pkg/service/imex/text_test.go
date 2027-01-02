// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex_test

import (
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("TextFile", func() {
	beside := imex.TextFile{
		Extension: ".arc",
		Path:      "source.text.raw",
		Union:     "source.mode",
		Variant:   "text",
	}
	read := func(text string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(text), &env)).To(Succeed())
		return env
	}
	bodyOf := func(env imex.Envelope) string {
		GinkgoHelper()
		return string(MustSucceed(json.Marshal(MustSucceed(env.Decode[any]()))))
	}
	const (
		whole = `{"version":1,"type":"arc","name":"interlock",` +
			`"source":{"mode":"text","text":{"raw":"a -> b\n"}},"task":{}}`
		without = `{"version":1,"type":"arc","name":"interlock",` +
			`"source":{"mode":"text"},"task":{}}`
		drawn = `{"version":1,"type":"arc","name":"interlock",` +
			`"source":{"mode":"graph","graph":{}}}`
	)

	Describe("TakeText", func() {
		It("Should take the text out with the object that held it", func() {
			env := read(whole)
			rest, text, ok, err := env.TakeText(beside)
			Expect(err).ToNot(HaveOccurred())
			Expect(ok).To(BeTrue())
			Expect(text).To(Equal("a -> b\n"))
			Expect(bodyOf(rest)).To(MatchJSON(without))
			Expect(rest.Name).To(Equal("interlock"))
		})

		It("Should leave a file with no text as it is", func() {
			env := read(drawn)
			rest, text, ok, err := env.TakeText(beside)
			Expect(err).ToNot(HaveOccurred())
			Expect(ok).To(BeFalse())
			Expect(text).To(BeEmpty())
			Expect(bodyOf(rest)).To(MatchJSON(drawn))
		})

		It("Should take an empty text", func() {
			env := read(`{"source":{"mode":"text","text":{"raw":""}}}`)
			rest, _, ok, err := env.TakeText(beside)
			Expect(err).ToNot(HaveOccurred())
			Expect(ok).To(BeTrue())
			Expect(bodyOf(rest)).To(MatchJSON(`{"source":{"mode":"text"}}`))
		})
	})

	Describe("PutText", func() {
		It("Should undo TakeText", func() {
			env := read(without)
			Expect(bodyOf(MustSucceed(env.PutText(beside, new("a -> b\n"))))).
				To(MatchJSON(whole))
		})

		It("Should leave a file that needs no text as it is", func() {
			env := read(drawn)
			Expect(bodyOf(MustSucceed(env.PutText(beside, nil)))).
				To(MatchJSON(drawn))
		})

		DescribeTable("Should refuse", func(file string, text *string, message string) {
			env := read(file)
			Expect(env.PutText(beside, text)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
			Entry("a text file with no file beside it",
				without, nil, "source.mode: needs a .arc file beside this file"),
			Entry("a graph file with a file beside it",
				drawn, new("a -> b"), `source.mode: must be "text"`),
			Entry("a file with no source and a file beside it",
				`{"name":"interlock"}`, new("a -> b"), `source.mode: must be "text"`),
			Entry("a file that holds the text itself",
				whole, new("a -> b"), "source.text.raw: belongs in the .arc file"),
			Entry("a file that holds the text itself, alone",
				whole, nil, "source.text.raw: belongs in the .arc file"),
			Entry("a source that is not an object",
				`{"source":"a -> b"}`, new("a -> b"), "source: must be an object"),
			Entry("a text that is not an object",
				`{"source":{"mode":"text","text":"a -> b"}}`, new("a -> b"),
				"source.text: must be an object"),
		)
	})
})

var _ = Describe("Add", func() {
	It("Should append the field to the body that Encode built", func() {
		env := imex.Envelope{Version: testVersion, Type: "color", Name: "Trip"}
		Expect(env.Encode(linked{Name: "Trip", Color: "red"})).To(Succeed())
		env.Add("task", map[string]any{"auto_start": true})
		Expect(string(MustSucceed(json.Marshal(env)))).
			To(HaveSuffix(`,"task":{"auto_start":true}}`))
	})
})
