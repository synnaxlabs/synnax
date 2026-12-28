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
	"strconv"
	"strings"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/distribution/control"
	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	xcontrol "github.com/synnaxlabs/x/control"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/set"
)

// blocked tracks the written channels of a task that other writers control. Safe for
// concurrent use.
type blocked struct {
	// source is the task, as the subject of its writer names it.
	source xcontrol.Reference
	// keys holds the written channels in key order.
	keys channel.Keys
	// names holds the name of each written channel.
	names map[channel.Key]string
	// shared holds the written channels whose writers share control.
	shared set.Set[channel.Key]
	mu     sync.Mutex
	// authorities holds the authority of the task on each written channel.
	authorities map[channel.Key]xcontrol.Authority
	// holders holds the control state of each written channel that a writer controls.
	holders map[channel.Key]control.State
	// running is true from start to stop, and makes changes of holders reach channels.
	running bool
	// channels holds the state of each blocked channel, in key order.
	channels []control.State
	// changed holds a signal while a change of channels waits for the reader.
	changed chan struct{}
	// applied holds the channels that apply recorded before the seed, which skips them
	// because its state can be older. It is nil after the seed.
	applied set.Set[channel.Key]
}

// newBlocked returns a tracker of the channels that deps writes, for the writer whose
// subject has source. Seed it with seed.
func newBlocked(source xcontrol.Reference, deps runtime.Dependencies) *blocked {
	b := &blocked{
		source:      source,
		keys:        slices.Sorted(maps.Keys(deps.Writes)),
		names:       make(map[channel.Key]string, len(deps.Writes)),
		shared:      make(set.Set[channel.Key]),
		authorities: make(map[channel.Key]xcontrol.Authority, len(deps.Writes)),
		holders:     make(map[channel.Key]control.State),
		changed:     make(chan struct{}, 1),
		applied:     make(set.Set[channel.Key]),
	}
	for k := range deps.Writes {
		b.names[k] = deps.Names[k]
		if deps.Shared.Contains(k) {
			b.shared.Add(k)
		}
	}
	return b
}

// openBlocked returns the tracker of the channels that deps writes, for a writer that
// opens on keys at authorities, or nil when keys is empty. It adds the closer of its
// control subscription to closers. Call it before the writer opens, so the transfers of
// the open reach the tracker.
func (t *impl) openBlocked(
	ctx context.Context,
	deps runtime.Dependencies,
	keys channel.Keys,
	authorities []xcontrol.Authority,
	closers *xio.MultiCloser,
) (*blocked, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	b := newBlocked(*framer.SubjectReference(t.task.ResourceID()), deps)
	b.setAuthorities(keys, authorities)
	*closers = append(
		*closers,
		xio.NoFailCloserFunc(t.factoryCfg.Control.OnChange(b.apply)),
	)
	states, err := t.factoryCfg.Control.Retrieve(ctx, deps.Writes.Slice()...)
	if err != nil {
		return nil, err
	}
	b.seed(states)
	return b, nil
}

// seed records states, read after the tracker began to observe transfers. It skips a
// channel that a transfer already updated, since states can be older than it.
func (b *blocked) seed(states []control.State) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range states {
		if !b.applied.Contains(s.Resource) {
			b.set(s.Resource, &s)
		}
	}
	b.applied = nil
}

// start checks the channels now and on each change of control. Call it once the writer
// opens and the task runs. It always signals once, so the first write of the run
// replaces a warning that an earlier run left.
func (b *blocked) start() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.running = true
	b.refresh()
	b.signal()
}

// stop ends the checks. Call it as the runtime exits, before its writer releases
// control, so that the release writes no warning.
func (b *blocked) stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.running = false
}

// set records that s controls key, or that no writer does when s is nil. Requires mu.
func (b *blocked) set(key channel.Key, s *control.State) {
	if _, ok := b.names[key]; !ok {
		return
	}
	if s == nil {
		delete(b.holders, key)
	} else {
		b.holders[key] = *s
	}
	b.refresh()
}

// setAuthorities records that the task writes keys at authorities, in the form of a
// framer.WriterConfig: one authority applies to every key.
func (b *blocked) setAuthorities(keys channel.Keys, authorities []xcontrol.Authority) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, key := range keys {
		if len(authorities) == 1 {
			b.authorities[key] = authorities[0]
		} else {
			b.authorities[key] = authorities[i]
		}
	}
	b.refresh()
}

// blocks reports whether h keeps the writes of the task to key out. It follows the rule
// of the gate of the writer: on a shared channel, a write goes through at the authority
// of the holder or above. Requires mu.
func (b *blocked) blocks(key channel.Key, h control.State) bool {
	if h.Subject.Source != nil && *h.Subject.Source == b.source {
		return false
	}
	return !b.shared.Contains(key) || h.Authority > b.authorities[key]
}

// refresh sets channels to the written channels that another writer keeps the task out
// of, and signals when they change. Requires mu.
func (b *blocked) refresh() {
	if !b.running {
		return
	}
	var next []control.State
	for _, key := range b.keys {
		if h, ok := b.holders[key]; ok && b.blocks(key, h) {
			next = append(next, h)
		}
	}
	same := func(a, b control.State) bool {
		return a.Resource == b.Resource && a.Authority == b.Authority &&
			a.Subject.Key == b.Subject.Key && a.Subject.Name == b.Subject.Name
	}
	if slices.EqualFunc(next, b.channels, same) {
		return
	}
	b.channels = next
	b.signal()
}

func (b *blocked) signal() {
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
		channels = make(map[string][]string)
	)
	for _, s := range b.channels {
		key := s.Subject.Key
		if _, ok := channels[key]; !ok {
			holders = append(holders, s.Subject)
		}
		channels[key] = append(
			channels[key],
			b.names[s.Resource]+"["+strconv.Itoa(int(s.Authority))+"]",
		)
	}
	sentences := make([]string, 0, len(holders)+1)
	for _, h := range holders {
		sentences = append(
			sentences,
			h.Name+" controls "+strings.Join(channels[h.Key], ", ")+".",
		)
	}
	sentences = append(
		sentences,
		"Release these channels or raise the authority of the task.",
	)
	return driver.Warning{
		Message:     "Writes blocked",
		Description: strings.Join(sentences, " "),
	}
}
