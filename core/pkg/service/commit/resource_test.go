// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package commit_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Resources", func() {
	It("Should name each commit by its hash", func(ctx SpecContext) {
		c := set(ctx, commit.Commit{
			Project: createProject(ctx, "stand_3"),
			Hash:    hashA,
		})
		id := commit.ResourceID(c.Key)
		Expect(id).To(Equal(resource.ID{
			Type: resource.TypeCommit,
			Key:  c.Key.String(),
		}))
		Expect(svc.Resources().Retrieve(ctx, db, []resource.ID{id})).
			To(Equal([]resource.Resource{{ID: id, Name: hashA}}))
	})

	It("Should leave commits out of each search and list", func(ctx SpecContext) {
		set(ctx, commit.Commit{Project: createProject(ctx, "stand_3"), Hash: hashA})
		Expect(MustSucceed(svc.Resources().Search(
			ctx,
			db,
			search.Query[resource.ID]{Term: hashA},
		)).Keys).To(BeEmpty())
		Expect(svc.Resources().List(ctx, db, 100, nil)).To(BeEmpty())
	})
})
