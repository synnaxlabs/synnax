// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller_test

import (
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base controller.Controller
	BeforeEach(func() {
		base = newController(1)
		base.Key = uuid.New()
	})
	set := func(path []string, value any) controller.Action {
		return controller.NewSetAction(controller.SetPayload{Path: path, Value: value})
	}

	It("Should reject a create", func() {
		Expect(controller.Reduce(
			base,
			controller.NewCreateAction(controller.CreatePayload{Controller: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				ContainSubstring("only the Core dispatches a Logix controller create"),
			),
		))
	})

	It("Should set the name and keep the other fields", func() {
		res := MustSucceed(controller.Reduce(base, set([]string{"name"}, "Mixer PLC")))
		Expect(res.Name).To(Equal("Mixer PLC"))
		Expect(res.Address).To(Equal(base.Address))
		Expect(res.Path).To(Equal(base.Path))
	})

	It("Should set the host and keep the port", func() {
		res := MustSucceed(controller.Reduce(
			base,
			set([]string{"address", "port"}, 1502),
			set([]string{"address", "host"}, "mixer"),
		))
		Expect(res.Address.Host).To(Equal("mixer"))
		Expect(res.Address.Port).To(HaveValue(BeEquivalentTo(1502)))
	})

	It("Should set and then remove the port", func() {
		res := MustSucceed(controller.Reduce(
			base,
			set([]string{"address", "port"}, 1502),
		))
		Expect(res.Address.Port).To(HaveValue(BeEquivalentTo(1502)))
		res = MustSucceed(controller.Reduce(res, controller.NewRemoveAction(
			controller.RemovePayload{Path: []string{"address"}, Key: "port"},
		)))
		Expect(res.Address.Port).To(BeNil())
	})

	It("Should set the path and keep the address", func() {
		res := MustSucceed(controller.Reduce(base, set([]string{"path"}, "1,3")))
		Expect(res.Path).To(Equal("1,3"))
		Expect(res.Address).To(Equal(base.Address))
	})

	It("Should reject a remove of the required name", func() {
		Expect(controller.Reduce(base, controller.NewRemoveAction(
			controller.RemovePayload{Path: []string{}, Key: "name"},
		))).Error().To(MatchError(validate.ErrValidation))
	})

	Describe("Bindings", func() {
		insert := func(list string, binding any) controller.Action {
			return controller.NewInsertAction(controller.InsertPayload{
				Path:  []string{list},
				Value: binding,
				After: new(""),
			})
		}
		remove := func(list, key string) controller.Action {
			return controller.NewRemoveAction(controller.RemovePayload{
				Path: []string{list},
				Key:  key,
			})
		}
		BeforeEach(func() {
			base.Reads = []controller.Read{read("Speed", 2), read("Level", 3)}
			base.Writes = []controller.Write{write("Start", 4), write("Stop", 5)}
		})

		It("Should insert a read last and keep the others", func() {
			added := read("Flow", 6)
			res := MustSucceed(controller.Reduce(base, insert("reads", added)))
			Expect(res.Reads).To(Equal(append(slices.Clone(base.Reads), added)))
			Expect(res.Writes).To(Equal(base.Writes))
		})

		It("Should insert a write last and keep the others", func() {
			added := write("Reset", 6)
			res := MustSucceed(controller.Reduce(base, insert("writes", added)))
			Expect(res.Writes).To(Equal(append(slices.Clone(base.Writes), added)))
			Expect(res.Reads).To(Equal(base.Reads))
		})

		It("Should remove one read by its key", func() {
			res := MustSucceed(controller.Reduce(base, remove("reads", "2")))
			Expect(res.Reads).To(Equal(base.Reads[1:]))
			Expect(res.Writes).To(Equal(base.Writes))
		})

		It("Should remove one write by its key", func() {
			res := MustSucceed(controller.Reduce(base, remove("writes", "4")))
			Expect(res.Writes).To(Equal(base.Writes[1:]))
			Expect(res.Reads).To(Equal(base.Reads))
		})

		DescribeTable("Should reject an insert with no key",
			func(list string, binding any) {
				Expect(controller.Reduce(base, insert(list, binding))).Error().
					To(MatchError(validate.ErrValidation))
			},
			Entry("a read", "reads", map[string]any{"channel": 6}),
			Entry("a write", "writes", map[string]any{"channel": 6}),
		)
	})

	It("Should reject a path past the rack", func() {
		Expect(controller.Reduce(base, set([]string{"rack", "key"}, 2))).Error().
			To(MatchError(validate.ErrValidation))
	})

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(controller.Reduce(base, set(path, "x"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})
