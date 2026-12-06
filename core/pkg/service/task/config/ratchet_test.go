// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// part is a part of an entry, and the error that a check of it returns.
type part struct {
	key string
	err error
}

// checkParts returns the error of the first part of e that keep does not go on past.
func checkParts(e *[]part, keep config.Keep) error {
	for _, p := range *e {
		if p.err != nil && (keep == nil || !keep(p.key, p.err)) {
			return p.err
		}
	}
	return nil
}

var _ = Describe("Ratchet", func() {
	var (
		broken = errors.Wrap(validate.ErrValidation, "part is broken")
		failed = errors.New("retrieve failed")
	)

	It("Should return no Keep and run no check for a new entry", func() {
		ran := false
		keep := MustSucceed(config.Ratchet(nil, func(*[]part, config.Keep) error {
			ran = true
			return nil
		}))
		Expect(keep).To(BeNil())
		Expect(ran).To(BeFalse())
	})

	DescribeTable("Should go on past an error only for a part that the stored entry "+
		"broke",
		func(key string, err error, kept bool) {
			stored := []part{
				{key: "a", err: broken},
				{key: "b"},
				{err: broken},
				{key: "c", err: broken},
			}
			keep := MustSucceed(config.Ratchet(&stored, checkParts))
			Expect(keep(key, err)).To(Equal(kept))
		},
		Entry("a validation error of a broken part", "a", broken, true),
		Entry("a validation error of a later broken part", "c", broken, true),
		Entry("a validation error of a part that passed", "b", broken, false),
		Entry("a validation error of a new part", "d", broken, false),
		Entry("a validation error of a part with no key", "", broken, false),
		Entry("an error of a broken part that is not a validation error", "a", failed,
			false),
	)

	It("Should return an error of the stored check that is not a validation error",
		func() {
			stored := []part{{key: "a", err: failed}}
			Expect(config.Ratchet(&stored, checkParts)).Error().To(MatchError(failed))
		},
	)

	It("Should keep the parts noted before a validation error that the check returns",
		func() {
			stored := []part{{key: "a", err: broken}}
			keep := MustSucceed(config.Ratchet(&stored, func(
				e *[]part,
				keep config.Keep,
			) error {
				Expect(checkParts(e, keep)).To(Succeed())
				return broken
			}))
			Expect(keep("a", broken)).To(BeTrue())
			Expect(keep("b", broken)).To(BeFalse())
		},
	)
})
