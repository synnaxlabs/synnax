// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package link measures how long the messages of a stream were on their way.
package link

import (
	"time"

	"github.com/synnaxlabs/x/validate"
)

// Message is a message of a stream.
type Message interface {
	// GetSent returns the uptime of the sender when it sent the message, in
	// nanoseconds, or zero when the sender did not tell.
	GetSent() int64
	// GetEcho reports whether the message only answers Config.RequestEcho.
	GetEcho() bool
}

// Config configures a Receiver.
type Config[M Message] struct {
	// Receive returns the next message of the stream, and blocks until it arrives. It
	// must return once the stream ends.
	//
	// [REQUIRED]
	Receive func() (M, error)
	// RequestEcho asks the sender for an echo message with its uptime at once. It runs
	// beside Receive, and can block. The Receiver asks again only once an echo arrived.
	//
	// [REQUIRED]
	RequestEcho func()
	// Uptime is the uptime of this host.
	//
	// [REQUIRED]
	Uptime func() time.Duration
	// After returns a channel that gives a value after the duration.
	//
	// [REQUIRED]
	After func(time.Duration) <-chan time.Time
	// MinDelay is the least delay that the Receiver looks into. It does not report a
	// shorter one.
	//
	// [REQUIRED]
	MinDelay time.Duration
	// MaxHold is the longest time that the Receiver holds a message.
	//
	// [REQUIRED]
	MaxHold time.Duration
	// MaxHeld is the most messages that the Receiver holds. When one more comes, it
	// returns the oldest with the delay that the others prove.
	//
	// [REQUIRED]
	MaxHeld int
}

func (c Config[M]) validate() error {
	v := validate.New()
	v.NotNil("receive", c.Receive)
	v.NotNil("request_echo", c.RequestEcho)
	v.NotNil("uptime", c.Uptime)
	v.NotNil("after", c.After)
	v.Positive("min_delay", c.MinDelay)
	v.Positive("max_hold", c.MaxHold)
	v.Positive("max_held", c.MaxHeld)
	return v.Error()
}

type arrival[M Message] struct {
	msg M
	err error
	// at is when the message arrived, and sent when the sender sent it. Both are on
	// the clock of this host once the arrival is ready.
	at, sent time.Duration
}

// Receiver receives the messages of a stream in order, each with the time that the
// sender sent it. It never compares the clocks of the two hosts.
//
// A message that took much longer than the fastest one before was late, or the clock of
// the sender stopped, as in a paused virtual machine. To tell, the Receiver holds the
// message and those after it until an echo arrives. When the sender sent a later
// message S after this one by its own clock, and it arrived R after this one, this one
// took at least S-R. A stopped clock only makes S smaller, so the delay is never too
// high. It is too low when no later message arrives fast before MaxHold.
//
// A sender that stops to answer has its messages held once, for MaxHold. After that the
// Receiver holds none of them, and counts a late one from its arrival, until an echo
// arrives.
//
// A Receiver is not safe for concurrent use.
type Receiver[M Message] struct {
	cfg Config[M]
	// fastest is the smallest difference of the two clocks since the last hold. It
	// counts once known is true.
	fastest time.Duration
	known   bool
	// asked is true while the sender has not answered an echo request.
	asked bool
	// held holds the messages to return before the next one of the stream.
	held []arrival[M]
	// deadline ends the open hold. It is nil when none is open.
	deadline <-chan time.Time
	// next gives the result of a Receive that a hold did not wait for.
	next chan arrival[M]
}

// NewReceiver returns a Receiver on the stream of cfg. It returns a validation error
// when cfg misses a field.
func NewReceiver[M Message](cfg Config[M]) (*Receiver[M], error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &Receiver[M]{cfg: cfg}, nil
}

// Receive returns the next message that is not an echo, and the uptime of this host
// when the sender sent it. The uptime is zero when the sender did not tell.
func (r *Receiver[M]) Receive() (M, time.Duration, error) {
	for {
		if r.deadline != nil && len(r.held) < r.cfg.MaxHeld {
			r.hold()
			continue
		}
		if len(r.held) > 0 {
			if r.deadline != nil {
				r.prove()
			}
			a := r.held[0]
			r.held = r.held[1:]
			if a.err == nil && a.msg.GetEcho() {
				continue
			}
			return a.msg, a.sent, a.err
		}
		a := r.receive()
		echo := r.take(a)
		if a.err != nil || a.msg.GetSent() == 0 {
			return a.msg, 0, a.err
		}
		late := r.observe(a) >= r.cfg.MinDelay
		if echo {
			continue
		}
		if !late {
			return a.msg, a.at, nil
		}
		if r.asked {
			r.known = false
			r.observe(a)
			return a.msg, a.at, nil
		}
		r.asked = true
		r.held = append(r.held, a)
		r.deadline = r.cfg.After(r.cfg.MaxHold)
		go r.cfg.RequestEcho()
	}
}

// receive returns the next message of the stream.
func (r *Receiver[M]) receive() arrival[M] {
	if r.next == nil {
		return r.read()
	}
	a := <-r.next
	r.next = nil
	return a
}

func (r *Receiver[M]) read() arrival[M] {
	var a arrival[M]
	// Uptime is slow on Linux, and only a message with a sent time needs it.
	if a.msg, a.err = r.cfg.Receive(); a.err == nil && a.msg.GetSent() != 0 {
		a.at = r.cfg.Uptime()
	}
	return a
}

// take records an echo, and reports whether a is one.
func (r *Receiver[M]) take(a arrival[M]) bool {
	echo := a.err == nil && a.msg.GetEcho()
	r.asked = r.asked && !echo
	return echo
}

// hold receives one more message into the open hold. An echo, an error, or the deadline
// ends the hold.
func (r *Receiver[M]) hold() {
	if r.next == nil {
		next := make(chan arrival[M], 1)
		r.next = next
		go func() { next <- r.read() }()
	}
	select {
	case a := <-r.next:
		r.next = nil
		r.held = append(r.held, a)
		if a.err == nil && !r.take(a) {
			return
		}
	case <-r.deadline:
	}
	r.deadline = nil
	r.prove()
}

// prove sets when the sender sent each held message, from the delay that the messages
// after it prove. The fastest of those gives the best bound. The messages before the
// hold no longer count, since the clock of the sender can have stopped after them.
func (r *Receiver[M]) prove() {
	r.known = false
	for i := len(r.held) - 1; i >= 0; i-- {
		a := &r.held[i]
		if a.err != nil || a.msg.GetSent() == 0 {
			continue
		}
		r.observe(*a)
		a.sent = time.Duration(a.msg.GetSent()) + r.fastest
	}
}

// observe returns how much longer a took than the fastest message since the last hold.
func (r *Receiver[M]) observe(a arrival[M]) time.Duration {
	offset := a.at - time.Duration(a.msg.GetSent())
	if !r.known || offset < r.fastest {
		r.fastest, r.known = offset, true
	}
	return offset - r.fastest
}
