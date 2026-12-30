// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Describe", func() {
	const change = " Change the config, then deploy the task."
	DescribeTable("Should return the text of an error for a task status",
		func(err error, description string) {
			Expect(task.Describe(err)).To(Equal(description))
		},
		Entry("an error that is not a validation error",
			errors.New("connection refused"), "connection refused",
		),
		Entry("a validation error as a sentence that says to change the config",
			validate.Errorf("the task has no enabled targets"),
			"The task has no enabled targets."+change,
		),
		Entry("a validation error with no config path",
			validate.PathedError(
				validate.Errorf("channel 4 does not exist"),
				"entries", "0", "channel",
			),
			"Channel 4 does not exist."+change,
		),
		Entry("the text that wraps a validation error with a config path",
			errors.Wrap(
				validate.PathedError(
					validate.Errorf("field v: 120 is above the max 100"),
					"bindings", "1", "value",
				),
				"target plant/max",
			),
			"Target plant/max: field v: 120 is above the max 100."+change,
		),
		Entry("a validation error that ends in a period with one period",
			validate.Errorf("message %q has no fields.", "Ping"),
			`Message "Ping" has no fields.`+change,
		),
		Entry("a joined validation error with a line for each member",
			errors.Join(
				validate.PathedError(
					validate.Errorf("channel 4 does not exist"), "entries", "0",
				),
				validate.PathedError(
					validate.Errorf("channel 5 does not exist"), "entries", "1",
				),
			),
			"Channel 4 does not exist.\nChannel 5 does not exist."+change,
		),
	)
})

var _ = DescribeTable("ErrorText",
	func(err error, text string) {
		Expect(task.ErrorText(err)).To(Equal(text))
	},
	Entry("Should keep an error that is not a validation error",
		errors.New("connection refused"), "connection refused",
	),
	Entry("Should keep the config path and drop the validation suffix",
		validate.PathedError(
			errors.Wrap(validate.ErrValidation, "must be non-empty"), "topics",
		),
		"topics: must be non-empty",
	),
	Entry("Should drop the suffix of a wrapped and marked validation error",
		errors.Mark(
			errors.Wrap(
				errors.Wrap(validate.ErrValidation, "1.5 does not fit"), "tag count",
			),
			errors.New("temporary"),
		),
		"tag count: 1.5 does not fit",
	),
	Entry("Should drop the suffix of each member of a joined error",
		errors.Join(
			errors.Wrap(validate.ErrValidation, "tag a"),
			errors.Wrap(validate.ErrValidation, "tag b"),
		),
		"tag a\ntag b",
	),
)

var _ = Describe("Sentences", func() {
	DescribeTable("Should return an error as sentences with no config path",
		func(err error, text string) {
			Expect(task.Sentences(err)).To(Equal(text))
		},
		Entry("an error that is not a validation error",
			errors.New("connection refused"), "Connection refused.",
		),
		Entry(
			"a validation error with no suffix",
			validate.Errorf(
				"the cluster has no brokers",
			),
			"The cluster has no brokers.",
		),
		Entry("a validation error with no config path",
			validate.PathedError(validate.Errorf("the broker has no host"), "location"),
			"The broker has no host.",
		),
		Entry("a joined validation error with a line for each member",
			errors.Join(
				validate.PathedError(
					validate.Errorf("the cluster has no brokers"),
					"a",
				),
				validate.PathedError(
					validate.Errorf("the CA certificate requires TLS"),
					"b",
				),
			),
			"The cluster has no brokers.\nThe CA certificate requires TLS.",
		),
	)
})
