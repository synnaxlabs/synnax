// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"fmt"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
)

// crashes returns the crashes that each step of a change takes: one that keeps nothing
// that is not durable, one that keeps all of it, and unordered and ordered entries that
// each keep a part. A crash that keeps a part keeps each block of data with the chance
// data, and an unordered one tears a block with the chance torn.
func crashes(data, torn float64) []fault.CrashConfig {
	const keys = 6
	cfgs := make([]fault.CrashConfig, 0, 2+2*keys)
	cfgs = append(
		cfgs,
		fault.CrashConfig{},
		fault.CrashConfig{EntrySurvivalRate: 1, DataSurvivalRate: 1},
	)
	for key := range uint64(keys) {
		cfgs = append(
			cfgs,
			fault.CrashConfig{
				RunKey:            key,
				EntrySurvivalRate: 0.5,
				DataSurvivalRate:  data,
				TornRate:          torn,
			},
			fault.CrashConfig{
				RunKey:            key,
				EntrySurvivalRate: 0.5,
				EntriesOrdered:    true,
				DataSurvivalRate:  data,
			},
		)
	}
	return cfgs
}

// createCrashes are the crashes that each step after a create takes.
var createCrashes = crashes(0.5, 0.2)

// createImage is a crash image of a disk at one step after a create.
type createImage struct {
	disk *fault.FS
	step string
}

// createImager takes a crash image of disk for each of its crashes after each change to
// it while armed.
type createImager struct {
	disk *fault.FS
	// crashes, when set, replaces createCrashes.
	crashes []fault.CrashConfig
	err     error
	images  []createImage
	mu      sync.Mutex
	armed   atomic.Bool
}

func (m *createImager) take(step string) {
	if !m.armed.Load() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	crashes := m.crashes
	if crashes == nil {
		crashes = createCrashes
	}
	for i, cfg := range crashes {
		image, err := m.disk.Crash(cfg)
		if err != nil {
			m.err = errors.Join(m.err, err)
			continue
		}
		m.images = append(m.images, createImage{
			disk: image,
			step: fmt.Sprintf("%s, crash %d", step, i),
		})
	}
}

// afterSteps returns disk with a rule that calls take after each change, with the name
// of the change.
func afterSteps(disk xfs.FS, take func(step string)) *fstestutil.Interceptor {
	GinkgoHelper()
	steps := fstestutil.Intercept(disk)
	steps.Add(fstestutil.Changes, func(c *fstestutil.Call, next func() error) error {
		err := next()
		take(string(c.Op) + " of " + c.Path)
		return err
	})
	return steps
}
