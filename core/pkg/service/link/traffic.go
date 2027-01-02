// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link

import (
	"cmp"
	"slices"
	"sync"
	"time"

	"github.com/synnaxlabs/x/telem"
)

// CountSent adds size, bytes of copies that this Core sent over the link with key, to
// Traffic. It does nothing for a link that this Core does not hold.
func (s *Service) CountSent(key Key, size telem.Size) {
	if p, ok := s.peer(key); ok {
		p.sent.add(s.cfg.Clock.Now(), size)
	}
}

// CountReceived adds size, bytes of copies that this Core read back over the link with
// key, to Traffic. It does nothing for a link that this Core does not hold.
func (s *Service) CountReceived(key Key, size telem.Size) {
	if p, ok := s.peer(key); ok {
		p.received.add(s.cfg.Clock.Now(), size)
	}
}

// Traffic returns what goes over each link that is connected now, in the order of their
// keys.
func (s *Service) Traffic() []Traffic {
	now := s.cfg.Clock.Now()
	s.peers.Lock()
	defer s.peers.Unlock()
	all := make([]Traffic, 0, len(s.peers.byKey))
	for key, p := range s.peers.byKey {
		if delay, ok := p.caller.Calls().Delay(); ok {
			all = append(all, Traffic{
				Link:     key,
				Delay:    telem.TimeSpan(delay),
				Sent:     p.sent.rate(now),
				Received: p.received.rate(now),
			})
		}
	}
	slices.SortFunc(all, func(a, b Traffic) int {
		return cmp.Compare(a.Link.String(), b.Link.String())
	})
	return all
}

// meterSeconds is how many full seconds the rate of a meter covers.
const meterSeconds = 10

// meter tells how many bytes went by in a second. The zero value is ready.
type meter struct {
	mu sync.Mutex
	// seconds holds the bytes of each second at its number modulo the length. One is
	// the second that goes on, which no rate counts.
	seconds [meterSeconds + 1]struct {
		number int64
		size   telem.Size
	}
}

func (m *meter) add(now time.Time, size telem.Size) {
	m.mu.Lock()
	defer m.mu.Unlock()
	number := now.Unix()
	second := &m.seconds[number%int64(len(m.seconds))]
	if second.number != number {
		second.number, second.size = number, 0
	}
	second.size += size
}

// rate returns the mean bytes of a second over the last full seconds before now.
func (m *meter) rate(now time.Time) telem.Size {
	m.mu.Lock()
	defer m.mu.Unlock()
	var sum telem.Size
	for _, second := range m.seconds {
		if age := now.Unix() - second.number; age >= 1 && age <= meterSeconds {
			sum += second.size
		}
	}
	return sum / meterSeconds
}
