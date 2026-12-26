// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package loop runs the steps of the owner of a state until its stop.
package loop

import "context"

// Loop runs a step each time Wake asks for one, one step at a time.
type Loop struct {
	step    func()
	stepped chan error
	wake    chan struct{}
	exec    func(f func())
	after   <-chan struct{}
}

// New returns the loop of step. The executor exec, which must run every function that
// it gets, runs each step. A nil exec runs it on the goroutine of Run. Once the context
// of Run is done, the loop goes on until after closes. A nil after stops the loop as
// soon as the context is done.
func New(step func() error, exec func(f func()), after <-chan struct{}) *Loop {
	l := &Loop{
		stepped: make(chan error, 1),
		wake:    make(chan struct{}, 1),
		exec:    exec,
		after:   after,
	}
	l.step = func() { l.stepped <- step() }
	return l
}

// Wake asks for a step and returns at once. A step that starts after the call sees what
// the caller did before it. Wake is safe for concurrent use, also before Run.
func (l *Loop) Wake() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Run runs a step after a Wake, and one step can serve several Wakes. Once ctx is done
// and after closes, it calls stop, runs a last step, and returns nil. A step that
// returns an error, also the last one, ends Run at once with that error, so stop may
// never be called. Call Run once.
func (l *Loop) Run(ctx context.Context, stop func()) error {
	var (
		done  = ctx.Done()
		after <-chan struct{}
	)
	for last := false; !last; {
		select {
		case <-done:
			done, after = nil, l.after
			if after != nil {
				continue
			}
			last = true
		case <-after:
			last = true
		case <-l.wake:
		}
		if last {
			stop()
		}
		if l.exec == nil {
			l.step()
		} else {
			l.exec(l.step)
		}
		if err := <-l.stepped; err != nil {
			return err
		}
	}
	return nil
}
