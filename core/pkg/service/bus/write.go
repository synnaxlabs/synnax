// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus

import (
	"context"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
)

// Writes returns the framed write of each enabled target of targets, at targets.i of a
// config.
func Writes(targets []WriteTarget) []write.Write {
	var writes []write.Write
	for i, t := range targets {
		if t.Disabled {
			continue
		}
		writes = append(writes, write.Write{
			Path:    []string{"targets", strconv.Itoa(i)},
			ICD:     t.ICD,
			Message: t.Message,
			Framed:  true,
		})
	}
	return writes
}

// DetachTargets detaches the message of each of targets with r, as write.DetachEach
// does.
func DetachTargets(
	ctx context.Context,
	snap gorp.Snapshot,
	r write.Resolver,
	targets []WriteTarget,
) (bool, error) {
	return write.DetachEach(
		ctx,
		snap,
		r,
		targets,
		func(t WriteTarget) (icd.Key, icd.WriteMessage, bool) {
			return t.ICD, t.Message, true
		},
		func(t WriteTarget, wm icd.WriteMessage) WriteTarget {
			t.Message = wm
			return t
		},
	)
}
