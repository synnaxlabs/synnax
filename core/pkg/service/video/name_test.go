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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/video"
)

var _ = svctestutil.DescribeNames(func(
	_ SpecContext,
) svctestutil.Names[video.Key, *video.Video] {
	return svctestutil.Names[video.Key, *video.Video]{
		DB:   db,
		Kind: "a video",
		New: func(name string) *video.Video {
			return &video.Video{Key: uuid.New(), Name: name, Project: &proj.Key}
		},
		Name: func(e *video.Video) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *video.Video,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *video.Video,
			name string,
		) error {
			_, err := svc.NewWriter(tx).Apply(ctx, e.Key, video.NewSetAction(
				video.SetPayload{Path: []string{"name"}, Value: name},
			))
			return err
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
	}
})
