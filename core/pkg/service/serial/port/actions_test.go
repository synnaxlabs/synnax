// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package port_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base port.Port
	BeforeEach(func() {
		base = port.Port{
			Key:  uuid.New(),
			Rack: 1,
			Name: "GPS receiver",
			Path: "/dev/ttyUSB0",
			Line: port.Line{BaudRate: 9600, DataBits: 8},
		}
	})
	set := func(path []string, value any) port.Action {
		return port.NewSetAction(port.SetPayload{Path: path, Value: value})
	}

	It("Should reject a create", func() {
		Expect(port.Reduce(
			base,
			port.NewCreateAction(port.CreatePayload{Port: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"only the Core dispatches a serial port create",
			)),
		))
	})

	It("Should set the baud rate and keep the other line settings", func() {
		res := MustSucceed(
			port.Reduce(base, set([]string{"line", "baud_rate"}, 115200)),
		)
		Expect(res.Line).To(Equal(port.Line{BaudRate: 115200, DataBits: 8}))
		Expect(res.Path).To(Equal(base.Path))
	})

	It("Should set the path", func() {
		res := MustSucceed(port.Reduce(base, set([]string{"path"}, "COM3")))
		Expect(res.Path).To(Equal("COM3"))
	})

	DescribeTable("Should refuse to remove a required field",
		func(path []string, key string) {
			Expect(port.Reduce(base, port.NewRemoveAction(
				port.RemovePayload{Path: path, Key: key},
			))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the document requires a value")),
			))
		},
		Entry("the path", []string{}, "path"),
		Entry("the baud rate", []string{"line"}, "baud_rate"),
	)

	It("Should refuse an insert into the line settings", func() {
		Expect(port.Reduce(base, port.NewInsertAction(port.InsertPayload{
			Path:  []string{"line"},
			Value: map[string]any{"key": "a"},
		}))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("[line]: the value is not a list")),
		))
	})

	It("Should refuse a move in the line settings", func() {
		Expect(port.Reduce(base, port.NewMoveAction(port.MovePayload{
			Path: []string{"line"},
			Key:  "a",
		}))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("[line]: the value is not a list")),
		))
	})

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(port.Reduce(base, set(path, "x"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})
