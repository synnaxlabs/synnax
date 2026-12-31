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

// writesOf returns the write of each enabled target of cfg, at targets.i of cfg.
func (s *Service[R, W, PR, PW]) writesOf(cfg PW) []write.Write {
	var writes []write.Write
	for i, t := range s.targets(cfg) {
		if t.Disabled {
			continue
		}
		writes = append(writes, s.writeOf(i, t))
	}
	return writes
}

// writeOf returns the write of t, the target at i of a config.
func (s *Service[R, W, PR, PW]) writeOf(i int, t WriteTarget) write.Write {
	return write.Write{
		Path:    []string{"targets", strconv.Itoa(i), "message"},
		ICD:     t.ICD,
		Message: t.Message,
		Framed:  s.framed,
	}
}

func detachTargets(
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
