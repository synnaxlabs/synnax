// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state

import "context"

// askRequest is a request that answers done with what f returns once it ran.
type askRequest struct {
	f    func() error
	done chan error
}

func (r *askRequest) run(*State) { r.done <- r.f() }

func (r *askRequest) fail(err error) { r.done <- err }

// ask runs f on the owner and returns its error, or that of a failed or closed state.
// Once it returns, f has ended or never runs, so f may set variables of the caller.
func (s *State) ask(f func() error) error {
	r := &askRequest{f: f, done: make(chan error, 1)}
	if err := s.enqueue(r); err != nil {
		return err
	}
	return wait(s, r.done)
}

// ask is State.ask with the answers of w.
func (w *Writer) ask(f func() error) error {
	return w.call(&askRequest{f: f, done: w.done})
}

// retry calls try until it returns no released channel, and returns its error. It waits
// for each released channel to close before the next call. Once the owner stops, the
// next call gets its error.
func (s *State) retry(try func() (<-chan struct{}, error)) error {
	for {
		released, err := try()
		if err != nil || released == nil {
			return err
		}
		select {
		case <-released:
		case <-s.exit:
		}
	}
}

// admitted runs f on the owner until it returns no released channel of a delete claim,
// as retry does, and answers on done. With a pre, it loads the records that f lacks.
// When ctx ends before the owner takes f, f never runs, and when it ends during a wait,
// admitted returns its error.
func (s *State) admitted(
	ctx context.Context,
	pre *preloads,
	done chan error,
	f func() (<-chan struct{}, error),
) error {
	return s.retry(func() (released <-chan struct{}, err error) {
		step := func() error {
			return waitFor(ctx, s, &askRequest{done: done, f: func() (err error) {
				released, err = f()
				return err
			}}, done)
		}
		if pre == nil {
			err = step()
		} else {
			err = s.preloaded(pre, step)
		}
		if err != nil || released == nil {
			return nil, err
		}
		select {
		case <-released:
		case <-s.exit:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return released, nil
	})
}
