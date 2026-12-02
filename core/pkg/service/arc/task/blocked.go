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
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/distribution/control"
	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// blocked tracks the channels whose last write another writer refused. A channel stops
// being blocked when no other writer controls it. Safe for concurrent use.
type blocked struct {
	// subject is the key of the writer whose writes blocked tracks.
	subject string
	// names holds the name of each channel that the writer writes.
	names map[channel.Key]string
	mu    sync.Mutex
	// holders holds the subject of each written channel that another writer controls.
	holders map[channel.Key]control.Subject
	// channels holds the holder of each blocked channel.
	channels map[channel.Key]control.Subject
	// changed holds a signal while a change of channels waits for the reader.
	changed chan struct{}
	// applied holds the channels that apply recorded before the seed, which skips them
	// because its state can be older. It is nil after the seed.
	applied set.Set[channel.Key]
}

// openBlocked returns the tracker of the channels that deps writes, and adds the closer
// of its control subscription to closers. Call it before the writer opens, so the
// transfers of the open reach the tracker.
func (t *impl) openBlocked(
	ctx context.Context,
	deps runtime.Dependencies,
	closers *xio.MultiCloser,
) (*blocked, error) {
	b := &blocked{
		subject:  t.task.Key.String(),
		names:    make(map[channel.Key]string, len(deps.Writes)),
		holders:  make(map[channel.Key]control.Subject),
		channels: make(map[channel.Key]control.Subject),
		changed:  make(chan struct{}, 1),
		applied:  make(set.Set[channel.Key]),
	}
	for k := range deps.Writes {
		b.names[k] = deps.Names[k]
	}
	*closers = append(
		*closers,
		xio.NoFailCloserFunc(t.factoryCfg.Control.OnChange(b.apply)),
	)
	states, err := t.factoryCfg.Control.Retrieve(ctx, deps.Writes.Slice()...)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range states {
		if !b.applied.Contains(s.Resource) {
			b.set(s.Resource, &s)
		}
	}
	b.applied = nil
	return b, nil
}

// set records that s controls key, or that no other writer does when s is nil.
// Requires mu.
func (b *blocked) set(key channel.Key, s *control.State) {
	if _, ok := b.names[key]; !ok {
		return
	}
	if s == nil || s.Subject.Key == b.subject {
		delete(b.holders, key)
		if _, ok := b.channels[key]; ok {
			delete(b.channels, key)
			b.notify()
		}
		return
	}
	b.holders[key] = s.Subject
	if h, ok := b.channels[key]; ok && h != s.Subject {
		b.channels[key] = s.Subject
		b.notify()
	}
}

// notify signals a change of channels. It never blocks. Requires mu.
func (b *blocked) notify() {
	select {
	case b.changed <- struct{}{}:
	default:
	}
}

// apply records the transfers of u. It never blocks, so storage calls it inline.
func (b *blocked) apply(_ context.Context, u control.Update) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, t := range u.Transfers {
		var key channel.Key
		switch {
		case t.To != nil:
			key = t.To.Resource
			b.set(key, t.To)
		case t.From != nil:
			key = t.From.Resource
			b.set(key, nil)
		default:
			continue
		}
		if b.applied != nil {
			b.applied.Add(key)
		}
	}
}

// wrote records a write of fr.
func (b *blocked) wrote(fr telem.Frame[uint32]) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.holders) == 0 {
		return
	}
	for k := range fr.Keys() {
		key := channel.Key(k)
		if h, ok := b.holders[key]; ok && b.channels[key] != h {
			b.channels[key] = h
			b.notify()
		}
	}
}

// warning returns the warning for the blocked channels, or an empty warning when no
// channel is blocked.
func (b *blocked) warning() driver.Warning {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.channels) == 0 {
		return driver.Warning{}
	}
	var (
		holders  []control.Subject
		channels = make(map[control.Subject][]string)
	)
	for _, key := range slices.Sorted(maps.Keys(b.channels)) {
		h := b.channels[key]
		if _, ok := channels[h]; !ok {
			holders = append(holders, h)
		}
		channels[h] = append(channels[h], b.names[key])
	}
	sentences := make([]string, 0, len(holders)+1)
	for _, h := range holders {
		name := h.Name
		if name == "" {
			name = "Another writer"
		}
		sentences = append(
			sentences,
			name+" controls "+strings.Join(channels[h], ", ")+".",
		)
	}
	sentences = append(
		sentences,
		"The task cannot write to these channels until it gets control.",
	)
	return driver.Warning{
		Message:     "Writes blocked",
		Description: strings.Join(sentences, " "),
	}
}
