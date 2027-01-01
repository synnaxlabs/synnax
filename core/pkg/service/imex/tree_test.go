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
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Tree", func() {
	colors := imex.Format{List: "colors"}
	frozen := func(name, color string) imex.Envelope {
		GinkgoHelper()
		env := imex.Envelope{Version: testVersion, Type: "color", Name: name}
		Expect(env.Encode(linked{Name: name, Color: color})).To(Succeed())
		return MustSucceed(env.Freeze())
	}
	text := func(env imex.Envelope) string {
		GinkgoHelper()
		return string(MustSucceed(json.Marshal(env)))
	}
	read := func(text string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(text), &env)).To(Succeed())
		return env
	}

	Describe("TreeFormat", func() {
		It("Should write a format that the Core reads", func() {
			file := text(MustSucceed(imex.TreeFormat()))
			Expect(file).To(Equal(`{"format":1}`))
			Expect(imex.CheckTreeFormat(file)).To(Succeed())
		})
	})

	DescribeTable("CheckTreeFormat", func(file, message string) {
		Expect(imex.CheckTreeFormat(file)).To(SatisfyAll(
			MatchError(validate.ErrValidation), MatchError(ContainSubstring(message)),
		))
	},
		Entry("a newer format", `{"format":2}`, "format: format 2 is newer"),
		Entry("no format", `{}`, "format: must be a number from 1 to 1"),
		Entry("a format below 1", `{"format":0}`, "format: must be a number"),
		Entry("a format that is no number", `{"format":"1"}`, "invalid file"),
		Entry("text that is not JSON", `{"format"`, "invalid file"),
	)

	Describe("Folder", func() {
		It("Should hold the true name of the folder and nothing else", func() {
			env := MustSucceed(imex.Folder("Tank A/B"))
			Expect(env.Name).To(Equal("Tank A/B"))
			Expect(text(env)).To(Equal(`{"name":"Tank A/B"}`))
		})
	})

	Describe("Pack", func() {
		It("Should write the version and the type once, and the list in order", func() {
			packed := MustSucceed(imex.Pack("colors", []imex.Envelope{
				frozen("Trip", "red"), frozen("Open", "green"),
			}))
			Expect(packed.Type).To(Equal("color"))
			Expect(packed.Version).To(Equal(testVersion))
			Expect(text(packed)).To(Equal(
				`{"version":1,"type":"color","colors":[` +
					`{"name":"Trip","color":"red","labels":[],"parts":[],` +
					`"named":{},"owner":""},` +
					`{"name":"Open","color":"green","labels":[],"parts":[],` +
					`"named":{},"owner":""}]}`,
			))
		})

		It("Should refuse a list with no record", func() {
			Expect(imex.Pack("colors", nil)).Error().
				To(MatchError(ContainSubstring("at least one record")))
		})

		It("Should refuse records at two versions", func() {
			newer := imex.Envelope{
				Version: testVersion + 1,
				Type:    "color",
				Name:    "Open",
			}
			Expect(newer.Encode(linked{Name: "Open"})).To(Succeed())
			Expect(imex.Pack("colors", []imex.Envelope{
				frozen("Trip", "red"), MustSucceed(newer.Freeze()),
			})).Error().To(MatchError(
				"a list file holds one version, but its records have 1 and 2",
			))
		})
	})

	Describe("Unpack", func() {
		It("Should return the file of each record that Pack took", func() {
			first, second := frozen("Trip", "red"), frozen("Open", "green")
			packed := read(text(MustSucceed(
				imex.Pack("colors", []imex.Envelope{first, second}),
			)))
			Expect(packed.Unpack(colors)).To(Equal(
				[]string{text(first), text(second)},
			))
		})

		It("Should return an empty list for a list with no entry", func() {
			packed := read(`{"version":1,"type":"color","colors":[]}`)
			Expect(packed.Unpack(colors)).To(BeEmpty())
		})

		DescribeTable("Should refuse a file",
			func(list, message string) {
				packed := read(`{"version":1,"type":"color"` + list + `}`)
				Expect(packed.Unpack(colors)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("with no list", ``, "colors: must be a list"),
			Entry("with an object for the list", `,"colors":{}`,
				"colors: must be a list"),
			Entry("with an entry that is no object", `,"colors":["Trip"]`,
				"colors.0: must be an object"),
			Entry("with a version in an entry", `,"colors":[{"version":1}]`,
				"colors.0.version: the version stands once"),
			Entry("with a type in an entry", `,"colors":[{"type":"color"}]`,
				"colors.0.type: the type stands once"),
			Entry("with one name twice",
				`,"colors":[{"name":"Trip"},{"name":"Trip"}]`,
				`colors.1.name: another entry has the name "Trip"`),
		)
	})

	Describe("CheckTree", func() {
		It("Should accept a file of a tree and refuse any other", func() {
			Expect(imex.ImportOptions{Tree: true}.CheckTree(resource.TypeSecret)).
				To(Succeed())
			Expect(imex.ImportOptions{}.CheckTree(resource.TypeSecret)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"type: a secret file cannot be imported by itself",
				)),
			))
		})
	})
})
