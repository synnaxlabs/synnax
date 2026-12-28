// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package access_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ = Describe("Subject", func() {
	var (
		alice = resource.ID{Type: resource.TypeUser, Key: "alice"}
		bob   = resource.ID{Type: resource.TypeUser, Key: "bob"}
		scope = &auth.Scope{Name: "Alice, through Core B"}
		full  = access.SubjectOf(auth.Session{Subject: alice})
		// narrowed is the subject of a session of alice that a scope narrows.
		narrowed = access.SubjectOf(auth.Session{Subject: alice, Scope: scope})
	)

	Describe("SubjectOf", func() {
		It("Should take the subject and the scope of the session", func() {
			Expect(narrowed.ID()).To(Equal(alice))
			Expect(narrowed.Scope()).To(Equal(scope))
		})
	})

	Describe("ID", func() {
		It("Should be the user or rack that logged in", func() {
			Expect(full.ID()).To(Equal(alice))
		})
	})

	Describe("Scope", func() {
		It("Should be nil for a full session", func() {
			Expect(full.Scope()).To(BeNil())
		})
	})

	DescribeTable("Is",
		func(subject *access.Subject, id resource.ID, expected bool) {
			Expect(subject.Is(id)).To(Equal(expected))
		},
		Entry("the user of a full session", &full, alice, true),
		Entry("another user", &full, bob, false),
		Entry("the user of a narrowed session", &narrowed, alice, false),
	)

	DescribeTable("String",
		func(subject *access.Subject, expected string) {
			Expect(subject.String()).To(Equal(expected))
		},
		Entry("a full session", &full, "user:alice"),
		Entry("a narrowed session", &narrowed, "Alice, through Core B (user:alice)"),
	)
})
