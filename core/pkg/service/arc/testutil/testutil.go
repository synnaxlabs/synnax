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
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/x/testutil"
)

// awaitBound stops a wait that no commit will end, so a regression fails and does not
// hang. A passing wait ends at a commit long before it.
const awaitBound = 30 * time.Second

// AwaitLists blocks until the stored base of the Arc with key satisfies matcher. It
// reads the base again after each commit that changes the Arc, such as the resync that
// stores its channel lists, so it waits on commits and not on a time. AwaitLists fails
// the spec when ctx ends, or 30 seconds pass, first.
func AwaitLists(
	ctx context.Context,
	svc *arc.Service,
	db *gorp.DB,
	key arc.Key,
	matcher types.GomegaMatcher,
) {
	ginkgo.GinkgoHelper()
	ctx, cancel := context.WithTimeout(ctx, awaitBound)
	defer cancel()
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
		if testutil.MustSucceed(matcher.Match(base)) {
			return
		}
		// A commit that came in before ctx ended is read first.
		select {
		case <-committed:
			continue
		default:
		}
		select {
		case <-committed:
		case <-ctx.Done():
			gomega.Expect(base).To(matcher, "the wait ended before a commit matched")
			return
		}
	}
}
