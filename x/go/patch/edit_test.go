// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package patch_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type device struct {
	Name  string `json:"name"`
	Ports []port `json:"ports"`
}

type labeled struct {
	Name string `json:"name"`
	Tag  string `json:"tag,omitzero"`
}

var _ = Describe("Edit", func() {
	var doc device
	BeforeEach(func() {
		doc = device{Name: "dev", Ports: []port{{Key: "a", Port: 1}}}
	})

	It("Should apply the action to the JSON form of the document", func() {
		next := MustSucceed(patch.Edit(doc, patch.Set{
			Path:  []string{"ports", "a"},
			Value: port{Key: "a", Port: 2},
		}))
		Expect(next).To(Equal(device{Name: "dev", Ports: []port{{Key: "a", Port: 2}}}))
		Expect(doc.Ports[0].Port).To(Equal(uint8(1)))
	})

	DescribeTable("Should refuse an action on a field that the document does not have",
		func(a patch.Action) {
			Expect(patch.Edit(doc, a)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("[rack]: the path names no editable field"),
				),
			))
		},
		Entry("a set", patch.Set{Path: []string{"rack"}, Value: 1}),
		Entry("a remove", patch.Remove{Key: "rack"}),
		Entry("a remove under it", patch.Remove{Path: []string{"rack"}, Key: "a"}),
		Entry("an insert", patch.Insert{Path: []string{"rack"}, Value: "a"}),
		Entry("a move", patch.Move{Path: []string{"rack"}, Key: "a"}),
	)

	It("Should leave an empty path to the action", func() {
		Expect(patch.Edit(doc, patch.Set{Value: 1})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("the path is empty")),
		))
	})

	It("Should reject a value that the document cannot hold", func() {
		Expect(patch.Edit(doc, patch.Set{Path: []string{"name"}, Value: 1})).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("decoding document")),
		))
	})

	It("Should reject the removal of a member that the document holds", func() {
		Expect(patch.Edit(doc, patch.Remove{Key: "name"})).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("[name]: the document requires a value")),
		))
	})

	It("Should reject the removal of a nested member", func() {
		type bounds struct {
			Low  int `json:"low"`
			High int `json:"high"`
		}
		type limits struct {
			Bounds bounds `json:"bounds"`
		}
		Expect(patch.Edit(
			limits{Bounds: bounds{High: 1}},
			patch.Remove{Path: []string{"bounds"}, Key: "high"},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				ContainSubstring("[bounds, high]: the document requires a value"),
			),
		))
	})

	It("Should reject a null for a member that the document holds", func() {
		Expect(patch.Edit(doc, patch.Set{Path: []string{"name"}})).
			Error().To(MatchError(
			ContainSubstring("[name]: the document requires a value"),
		))
	})

	It("Should accept the removal of an optional member", func() {
		Expect(patch.Edit(
			labeled{Name: "a", Tag: "b"},
			patch.Remove{Key: "tag"},
		)).To(Equal(labeled{Name: "a"}))
	})

	It("Should do nothing for the removal of an absent optional member", func() {
		Expect(patch.Edit(labeled{Name: "a"}, patch.Remove{Key: "tag"})).
			To(Equal(labeled{Name: "a"}))
	})

	It("Should return the error of the action", func() {
		Expect(patch.Edit(doc, patch.Remove{Path: []string{"name"}, Key: "a"})).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				ContainSubstring("[name]: the value is not an object or a list"),
			),
		))
	})

	It("Should reject a document that JSON cannot encode", func() {
		Expect(patch.Edit(make(chan int), patch.Set{Path: []string{"a"}, Value: 1})).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("encoding document")),
		))
	})

	It("Should reject a field that JSON cannot encode", func() {
		Expect(patch.Edit(doc, patch.Remove{Key: "\xff"})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("encoding field")),
		))
	})
})

var _ = Describe("EditMap", func() {
	var root []string
	BeforeEach(func() {
		root = []string{"ports"}
	})
	var (
		ports   map[string]port
		checked []string
	)
	check := func(key string, p port) error {
		checked = append(checked, key)
		if p.Port == 0 {
			return errors.Wrapf(validate.ErrValidation, "%s: the port is zero", key)
		}
		return nil
	}
	BeforeEach(func() {
		ports = map[string]port{"a": {Key: "a", Port: 1}, "b": {Key: "b"}}
		checked = nil
	})

	It("Should edit and check only the entry that the path names", func() {
		Expect(patch.EditMap(ports, root, patch.Set{
			Path:  []string{"ports", "a", "port"},
			Value: 2,
		}, check)).To(Equal(map[string]port{
			"a": {Key: "a", Port: 2},
			"b": {Key: "b"},
		}))
		Expect(checked).To(Equal([]string{"a"}))
	})

	It("Should return the error of check", func() {
		Expect(patch.EditMap(ports, root, patch.Set{
			Path:  []string{"ports", "a", "port"},
			Value: 0,
		}, check)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("a: the port is zero")),
		))
	})

	It("Should delete the entry that the action removes", func() {
		Expect(patch.EditMap(ports, root, patch.Remove{
			Path: []string{"ports"},
			Key:  "b",
		}, check)).To(Equal(map[string]port{"a": {Key: "a", Port: 1}}))
		Expect(checked).To(BeEmpty())
	})

	It("Should reject an action that replaces the whole map", func() {
		Expect(patch.EditMap(ports, root, patch.Set{
			Path:  []string{"ports"},
			Value: map[string]port{"c": {Key: "c", Port: 1}},
		}, check)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"[ports]: the path is not inside an entry of [ports]",
			)),
		))
	})

	It("Should reject a removal of the whole map", func() {
		Expect(patch.EditMap(ports, []string{"device", "ports"}, patch.Remove{
			Path: []string{"device"},
			Key:  "ports",
		}, check)).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should let a guard read another entry", func() {
		set := func(guard string) patch.Set {
			return patch.Set{
				Path:  []string{"ports", "a", "port"},
				Value: 3,
				Guards: []patch.Guard{
					{Path: []string{"ports", "b", "key"}, Value: guard},
				},
			}
		}
		Expect(patch.EditMap(ports, root, set("c"), check)).
			To(HaveKeyWithValue("a", port{Key: "a", Port: 1}))
		Expect(patch.EditMap(ports, root, set("b"), check)).
			To(HaveKeyWithValue("a", port{Key: "a", Port: 3}))
	})

	It("Should edit a map at a nested root", func() {
		Expect(patch.EditMap(ports, []string{"device", "ports"}, patch.Set{
			Path:  []string{"device", "ports", "b", "port"},
			Value: 4,
		}, check)).To(HaveKeyWithValue("b", port{Key: "b", Port: 4}))
	})

	It("Should add an entry to a nil map", func() {
		Expect(patch.EditMap[port](nil, root, patch.Set{
			Path:  []string{"ports", "a"},
			Value: port{Key: "a", Port: 1},
		}, nil)).To(Equal(map[string]port{"a": {Key: "a", Port: 1}}))
	})

	It("Should reject a path outside root", func() {
		Expect(patch.EditMap(ports, root, patch.Set{
			Path:  []string{"name"},
			Value: "dev",
		}, check)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("the path is not inside an entry of")),
		))
	})

	It("Should reject an entry that does not decode", func() {
		Expect(patch.EditMap(ports, root, patch.Set{
			Path:  []string{"ports", "a", "rack"},
			Value: 1,
		}, check)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("decoding entries")),
		))
	})

	It("Should return the error of the action", func() {
		Expect(patch.EditMap(ports, root, patch.Set{
			Path:   []string{"ports", "a", "port"},
			Value:  2,
			Guards: []patch.Guard{{}},
		}, check)).Error().To(MatchError(ContainSubstring("a guard needs a path")))
	})
})

var _ = Describe("Field", func() {
	DescribeTable("Should return the top-level field that the action writes",
		func(a patch.Action, field string) {
			Expect(patch.Field(a)).To(Equal(field))
		},
		Entry("set", patch.Set{Path: []string{"ports", "a"}}, "ports"),
		Entry("remove of a field", patch.Remove{Key: "name"}, "name"),
		Entry("remove of a list entry", patch.Remove{
			Path: []string{"ports"},
			Key:  "a",
		}, "ports"),
		Entry("insert", patch.Insert{Path: []string{"ports"}}, "ports"),
		Entry("move", patch.Move{Path: []string{"ports"}, Key: "a"}, "ports"),
		Entry("empty path", patch.Set{}, ""),
	)
})
