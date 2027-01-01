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
	"github.com/samber/lo"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[video.Key, *video.Video] {
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[video.Key, *video.Video]{
		Tx: tx,
		New: func(name string, h handle.Handle) *video.Video {
			return &video.Video{
				Key:     uuid.New(),
				Name:    name,
				Handle:  h,
				Project: &proj.Key,
			}
		},
		Handle: func(e *video.Video) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *video.Video, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key video.Key,
			field string,
			value any,
		) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, video.NewSetAction(
				video.SetPayload{Path: []string{field}, Value: value},
			))
			return err
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*video.Video, error) {
			match, err := video.MatchWhere(video.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []video.Video
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
