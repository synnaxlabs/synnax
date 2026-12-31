// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package video_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/video"
)

var _ = svctestutil.DescribeAppliedMoves("video", "videos", moves)

var _ = Describe("Writer in concurrent transactions", func() {
	svctestutil.ItKeepsConcurrentMoves("video", moves)
})

func moves() svctestutil.Moves[video.Key, *video.Video, video.Action, video.Writer] {
	return svctestutil.Moves[video.Key, *video.Video, video.Action, video.Writer]{
		DB:        db,
		Groups:    groupSvc,
		Projects:  projectSvc,
		Project:   proj.Key,
		NewWriter: svc.NewWriter,
		New: func(name string, p project.Key) *video.Video {
			return new(video.Video{Name: name, Project: &p})
		},
		NewInGroup: func(name string, g group.Key, p *project.Key) *video.Video {
			return &video.Video{Name: name, Group: &g, Project: p}
		},
		Retrieve: func(
			ctx context.Context,
			snap gorp.Snapshot,
			key video.Key,
		) (*video.Video, error) {
			var e video.Video
			if err := svc.NewRetrieve().
				Where(video.MatchKeys(key)).
				Entry(&e).
				Exec(ctx, snap); err != nil {
				return nil, err
			}
			return &e, nil
		},
		Location: func(e *video.Video) (*group.Key, *project.Key) {
			return e.Group, e.Project
		},
		SetGroup:   setGroup,
		SetProject: setProject,
		SetName: func(name string) video.Action {
			return video.NewSetAction(
				video.SetPayload{Path: []string{"name"}, Value: name},
			)
		},
		Resource: resource.TypeVideo,
		HasGroup: func(
			ctx context.Context,
			snap gorp.Snapshot,
			keys []video.Key,
			grouped bool,
		) ([]*video.Video, error) {
			var es []video.Video
			err := svc.NewRetrieve().
				Where(video.MatchKeys(keys...)).
				Where(video.MatchHasGroup(grouped)).
				Entries(&es).
				Exec(ctx, snap)
			return lo.ToSlicePtr(es), err
		},
		OnAction:      svc.Actions().OnChange,
		MoveGroups:    svc.MoveGroups,
		RemoveGroup:   removeGroup,
		RemoveProject: video.NewRemoveAction(video.RemovePayload{Key: "project"}),
	}
}

// setGroup returns the action that moves a video view into the group with key g.
func setGroup(g group.Key) video.Action {
	return video.NewSetAction(video.SetPayload{Path: []string{"group"}, Value: g})
}

// setProject returns the action that moves a video view into the project with key p.
func setProject(p project.Key) video.Action {
	return video.NewSetAction(
		video.SetPayload{Path: []string{"project"}, Value: p},
	)
}

// removeGroup is the action that moves a video view out of its group.
var removeGroup = video.NewRemoveAction(video.RemovePayload{Key: "group"})
