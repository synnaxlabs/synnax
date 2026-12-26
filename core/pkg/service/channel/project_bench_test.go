// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"testing"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// BenchmarkMoveGroupIntoProject measures the move of a group with 10,000 channels into
// a project and back to the Core-wide part.
func BenchmarkMoveGroupIntoProject(b *testing.B) {
	const count = 10_000
	env := newBenchEnv(b, 1)
	defer env.close(b)
	projects, err := project.OpenService(b.Context(), project.ServiceConfig{DB: env.db})
	if err != nil {
		b.Fatalf("failed to open project service: %v", err)
	}
	defer func() {
		if err := projects.Close(); err != nil {
			b.Errorf("failed to close project service: %v", err)
		}
	}()
	stand := &project.Project{Name: "stand_3"}
	if err := env.db.WithTx(b.Context(), func(tx gorp.Tx) error {
		return projects.NewWriter(tx).Create(b.Context(), stand)
	}); err != nil {
		b.Fatalf("failed to create project: %v", err)
	}
	g := createBenchGroup(b, env, "bench_moved")
	channels := benchChannelsIn(g, count)
	if err := env.db.WithTx(b.Context(), func(tx gorp.Tx) error {
		return env.svc.NewWriter(tx).CreateMany(b.Context(), &channels)
	}); err != nil {
		b.Fatalf("failed to create channels: %v", err)
	}
	parents := []*resource.ID{new(project.ResourceID(stand.Key)), nil}
	b.ReportAllocs()
	n := 0
	for b.Loop() {
		if err := env.db.WithTx(b.Context(), func(tx gorp.Tx) error {
			return env.groups.NewWriter(tx).SetParent(b.Context(), parents[n%2], g.Key)
		}); err != nil {
			b.Fatalf("failed to move group: %v", err)
		}
		n++
	}
	var moved channel.Channel
	if err := env.svc.NewRetrieve().
		Where(channel.MatchKeys(channels[0].Key())).
		Entry(&moved).
		Exec(b.Context(), env.db); err != nil {
		b.Fatalf("failed to retrieve a moved channel: %v", err)
	}
	if (moved.Project != nil) != (n%2 == 1) {
		b.Fatalf("the channels did not move with their group")
	}
}
