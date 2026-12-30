// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import (
	"sync"
	"time"

	"github.com/synnaxlabs/alamos"
	xtime "github.com/synnaxlabs/x/time"
	"go.uber.org/zap"
)

// progressInterval is the most time that a conversion or an undo logs nothing.
const progressInterval = 10 * time.Second

// progress logs that a long step of a start begins, goes on, and ends, so that a person
// who watches the start does not take it for one that hangs.
type progress struct {
	ins   alamos.Instrumentation
	clock xtime.Clock
	// begins, continues, and ends are the messages.
	begins, continues, ends string
	mu                      struct {
		sync.Mutex
		start time.Time
		timer xtime.Timer
		// done and total count channels. total is 0 while the step counts none.
		done, total int
	}
}

// set stores the count of channels done and their total. The first call logs that the
// step begins.
func (p *progress) set(done, total int, fields ...zap.Field) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mu.done, p.mu.total = done, total
	if p.mu.timer != nil {
		return
	}
	p.mu.start = p.clock.Now()
	p.ins.L.Info(p.begins, append(fields, p.count()...)...)
	p.schedule()
}

// count returns the fields of the count of channels. The caller holds mu.
func (p *progress) count() []zap.Field {
	if p.mu.total == 0 {
		return nil
	}
	return []zap.Field{
		zap.Int("channels_done", p.mu.done),
		zap.Int("channels", p.mu.total),
	}
}

// schedule logs the count after progressInterval, again and again until stop. The
// caller holds mu.
func (p *progress) schedule() {
	p.mu.timer = p.clock.RunAt(p.clock.Now().Add(progressInterval), func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.mu.timer == nil {
			return
		}
		p.ins.L.Info(p.continues, p.count()...)
		p.schedule()
	})
}

// stop ends the messages. When the step began and err is nil, it logs that the step
// ended.
func (p *progress) stop(err error, fields ...zap.Field) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mu.timer == nil {
		return
	}
	p.mu.timer.Stop()
	p.mu.timer = nil
	if err == nil {
		p.ins.L.Info(p.ends, append(
			fields,
			zap.Duration("duration", p.clock.Now().Sub(p.mu.start)),
		)...)
	}
}
