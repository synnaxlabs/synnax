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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type binding struct {
	Field   string `json:"field"`
	Channel int    `json:"channel"`
}

type part struct {
	Key      string    `json:"key"`
	Value    int       `json:"value"`
	Bindings []binding `json:"bindings"`
}

type entry struct {
	Targets []part `json:"targets"`
}

var errBroken = errors.Wrap(validate.ErrValidation, "value is broken")

// at returns a validation error at path, given as dot-separated segments.
func at(path string) error {
	return validate.PathError{Err: errBroken, Path: strings.Split(path, ".")}
}

// linkedAt is at for a rule that also reads the field named linked beside path.
func linkedAt(path, linked string) error {
	v := validate.New()
	v.TernaryLinked(path, true, "value is broken", linked)
	return v.Error()
}

// report returns a check that reports each of errs, and returns the first one that keep
// does not go on past.
func report(errs ...error) func(*entry, config.Keep) error {
	return func(_ *entry, keep config.Keep) error {
		for _, err := range errs {
			if keep == nil || !keep(err) {
				return err
			}
		}
		return nil
	}
}

func createStored() entry {
	return entry{Targets: []part{
		{Key: "t1", Value: -1, Bindings: []binding{{Field: "a"}}},
		{Value: -1},
	}}
}

// storedErrors are the errors of the entry that createStored returns. Field b of t1 has
// no binding.
var storedErrors = []error{
	at("targets.0.value"),
	at("targets.0.bindings.0.channel"),
	at("targets.0.bindings.b"),
	at("targets.1.value"),
	linkedAt("targets.0.value", "key"),
	linkedAt("targets.0.value", "bindings"),
}

var _ = Describe("Ratchet", func() {
	It("Should return no Keep and run no check for a new entry", func() {
		ran := false
		e := createStored()
		keep := MustSucceed(config.Ratchet(nil, &e, func(*entry, config.Keep) error {
			ran = true
			return nil
		}))
		Expect(keep).To(BeNil())
		Expect(ran).To(BeFalse())
	})

	DescribeTable("Should go on past an error only at a path that the stored entry "+
		"broke, with the same value",
		func(edit func(e *entry), err error, kept bool) {
			stored := createStored()
			e := createStored()
			edit(&e)
			keep := MustSucceed(config.Ratchet(&stored, &e, report(storedErrors...)))
			Expect(keep(err)).To(Equal(kept))
		},
		Entry("an unchanged value", func(*entry) {}, at("targets.0.value"), true),
		Entry("a changed value",
			func(e *entry) { e.Targets[0].Value = -2 }, at("targets.0.value"), false),
		Entry("a path that passed", func(*entry) {}, at("targets.0.key"), false),
		Entry("an unchanged value of an element that moved",
			func(e *entry) { e.Targets = append([]part{{Key: "t0"}}, e.Targets...) },
			at("targets.1.value"), true),
		Entry("an unchanged binding that moved",
			func(e *entry) {
				e.Targets[0].Bindings = append(
					[]binding{{Field: "c", Channel: 1}},
					e.Targets[0].Bindings...,
				)
			},
			at("targets.0.bindings.1.channel"), true),
		Entry("a field that is still unbound",
			func(*entry) {}, at("targets.0.bindings.b"), true),
		Entry("a field that is now bound",
			func(e *entry) {
				e.Targets[0].Bindings = append(
					e.Targets[0].Bindings,
					binding{Field: "b"},
				)
			},
			at("targets.0.bindings.1"), false),
		Entry("a value in a new place of a field that is now bound",
			func(e *entry) {
				e.Targets[0].Bindings = append(
					e.Targets[0].Bindings,
					binding{Field: "b"},
				)
			},
			at("targets.0.bindings.1.channel"), false),
		Entry("an unchanged value of an element with no key at its index",
			func(*entry) {}, at("targets.1.value"), true),
		Entry("an unchanged value of an element with no key at a new index",
			func(e *entry) { e.Targets = append([]part{{Key: "t0"}}, e.Targets...) },
			at("targets.2.value"), false),
		Entry("members that the stored entry all broke",
			func(*entry) {},
			errors.Join(at("targets.0.value"), at("targets.1.value")), true),
		Entry("members of which one is new",
			func(*entry) {},
			errors.Join(at("targets.0.value"), at("targets.0.key")), false),
		Entry("an unchanged value with an unchanged linked field",
			func(*entry) {}, linkedAt("targets.0.value", "bindings"), true),
		Entry("an unchanged value with a changed linked field",
			func(e *entry) { e.Targets[0].Bindings[0].Channel = 1 },
			linkedAt("targets.0.value", "bindings"), false),
		Entry("an unchanged value that another rule broke",
			func(*entry) {}, linkedAt("targets.1.value", "bindings"), false),
		Entry("an error with no path", func(*entry) {}, errBroken, false),
		Entry("an error that is not a validation error",
			func(*entry) {},
			validate.PathError{
				Err:  errors.New("retrieve failed"),
				Path: []string{"targets", "0", "value"},
			},
			false),
	)

	It("Should return an error of the stored check that is not a validation error",
		func() {
			stored := createStored()
			failed := errors.New("retrieve failed")
			Expect(config.Ratchet(&stored, &stored, report(failed))).
				Error().To(MatchError(failed))
		},
	)

	It("Should keep the paths noted before a validation error that the check returns",
		func() {
			stored := createStored()
			keep := MustSucceed(config.Ratchet(&stored, &stored, func(
				e *entry,
				keep config.Keep,
			) error {
				Expect(report(at("targets.0.value"))(e, keep)).To(Succeed())
				return errBroken
			}))
			Expect(keep(at("targets.0.value"))).To(BeTrue())
			Expect(keep(at("targets.1.value"))).To(BeFalse())
		},
	)
})
