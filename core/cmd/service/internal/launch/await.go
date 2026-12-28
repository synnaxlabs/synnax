// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package launch

import (
	"context"
	"time"

	"github.com/synnaxlabs/synnax/pkg/installation"
)

const (
	awaitTimeout  = 5 * time.Second
	awaitInterval = 100 * time.Millisecond
)

// Await waits until the state in the state folder dir fits, or for at most 5 seconds.
// It returns at once when no Core serves, because then none reports a new state.
func Await(ctx context.Context, dir string, fits func(installation.State) bool) {
	ctx, cancel := context.WithTimeout(ctx, awaitTimeout)
	defer cancel()
	ticker := time.NewTicker(awaitInterval)
	defer ticker.Stop()
	for {
		state, err := installation.ReadState(dir)
		if err != nil || state == nil || state.Phase != installation.PhaseRunning ||
			fits(*state) {
			return
		}
		if live, err := state.Live(); err != nil || !live {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
