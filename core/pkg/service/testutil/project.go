// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
)

// CreateGroupInNewProject creates a project and a group in it, and returns the group.
func CreateGroupInNewProject(
	ctx context.Context,
	db *gorp.DB,
	projects *project.Service,
	groups *group.Service,
) group.Group {
	ginkgo.GinkgoHelper()
	p := project.Project{Name: uuid.New().String()}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return projects.NewWriter(tx).Create(ctx, &p)
	})).To(gomega.Succeed())
	g := group.Group{Name: "in other", Parent: new(project.ResourceID(p.Key))}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return groups.NewWriter(tx).Create(ctx, &g)
	})).To(gomega.Succeed())
	return g
}
