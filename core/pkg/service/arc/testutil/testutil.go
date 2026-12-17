// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides test helpers for working with Arcs.
package testutil

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
)

// AwaitLists blocks until the stored base of the Arc with key satisfies matcher. It
// reads the base again after each commit that changes the Arc, such as the resync that
// stores its channel lists, so it waits on commits and not on a time. AwaitLists fails
// the spec when ctx ends first.
func AwaitLists(
	ctx context.Context,
	svc *arc.Service,
	db *gorp.DB,
	key arc.Key,
	matcher types.GomegaMatcher,
) {
	ginkgo.GinkgoHelper()
	committed := make(chan struct{}, 1)
	disconnect := svc.OnAction(func(
		_ context.Context,
		s actions.Scoped[arc.Key, arc.Action],
	) {
		if s.Key != key {
			return
		}
		select {
		case committed <- struct{}{}:
		default:
		}
	})
	defer disconnect()
	for {
		var a arc.Arc
		gomega.Expect(svc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&a).
			Exec(ctx, db)).To(gomega.Succeed())
		base := a.Base()
		matched, err := matcher.Match(base)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		if matched {
			return
		}
		select {
		case <-committed:
		case <-ctx.Done():
			gomega.Expect(base).To(matcher, "ctx ended before a commit matched")
			return
		}
	}
}
