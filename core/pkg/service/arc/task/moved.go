// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	stdtime "time"

	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
)

// moved counts the samples of a runtime that the Core stored later than their stamps.
// Safe for concurrent use.
type moved struct {
	// names holds the name of each written channel.
	names map[channel.Key]string
	mu    sync.Mutex
	// samples holds the counts of each channel with moved samples, in key order.
	samples []framer.MovedSamples
	// changed holds a signal while a change of samples waits for the reader.
	changed chan struct{}
}

func newMoved(deps runtime.Dependencies) *moved {
	return &moved{names: deps.Names, changed: make(chan struct{}, 1)}
}

// add adds the counts of more. It never blocks.
func (m *moved) add(more []framer.MovedSamples) {
	if len(more) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range more {
		i, ok := slices.BinarySearchFunc(
			m.samples,
			s.Key,
			func(s framer.MovedSamples, key channel.Key) int {
				return cmp.Compare(s.Key, key)
			},
		)
		if !ok {
			m.samples = slices.Insert(m.samples, i, s)
			continue
		}
		m.samples[i].Count += s.Count
		m.samples[i].Largest = max(m.samples[i].Largest, s.Largest)
	}
	select {
	case m.changed <- struct{}{}:
	default:
	}
}

// movedWindow is the time that a warning of moved samples shows. Its counts change at
// most once in it.
const movedWindow = 5 * stdtime.Second

// warning returns the warning for the moved samples, or an empty one with none.
func (m *moved) warning() driver.Warning {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.samples) == 0 {
		return driver.Warning{}
	}
	counts := make([]string, len(m.samples))
	for i, s := range m.samples {
		noun := "samples"
		if s.Count == 1 {
			noun = "sample"
		}
		largest := s.Largest
		if largest >= telem.Millisecond {
			largest = largest.Truncate(telem.Millisecond)
		}
		counts[i] = fmt.Sprintf(
			"%d %s of %s up to %s",
			s.Count,
			noun,
			m.names[s.Key],
			largest,
		)
	}
	return driver.Warning{
		Message: "Command times moved",
		Description: "Stored " + strings.Join(counts, ", ") + " later than their " +
			"stamps, most often because the clock of the last writer is ahead of " +
			"the clock of this host. Synchronize both clocks with NTP.",
	}
}
