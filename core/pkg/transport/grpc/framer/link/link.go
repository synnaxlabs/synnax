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

	xtime "github.com/synnaxlabs/x/time"
)

const (
	// MinDelay is the least delay that a Receiver looks into. It does not report a
	// shorter one.
	MinDelay = time.Second
	// MaxHold is the longest time that a Receiver holds a message.
	MaxHold = 2 * time.Second
	// MaxHeld is the most messages that a Receiver holds.
	MaxHeld = 4096
)

// Message is a message of a stream.
type Message interface {
	// GetSent returns the uptime of the sender when it sent the message, in
	// nanoseconds, or zero when the sender did not tell.
	GetSent() int64
	// GetEcho reports whether the message only answers Config.RequestEcho.
	GetEcho() bool
}

// Config configures a Receiver. Every field is required.
type Config[M Message] struct {
	// Receive returns the next message of the stream, and blocks until it arrives. It
	// must return once the stream ends.
	Receive func() (M, error)
	// RequestEcho asks the sender for an echo message with its uptime at once. It runs
	// beside Receive, and can block. It needs no error, since Receive returns the one
	// that ended the stream. The Receiver asks again only once an echo arrived.
	RequestEcho func()
	// Uptime is the uptime of this host.
	Uptime func() time.Duration
	// After returns a channel that gives a value after the duration.
	After func(time.Duration) <-chan time.Time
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
// A message that took much longer than the ones before was late, or the clock of the
// sender stopped, as in a paused virtual machine. To tell, the Receiver holds the
// message and those after it until an echo arrives. When the sender sent a later
// message S after this one by its own clock, and it arrived R after this one, this one
// took at least S-R. A stopped clock only makes S smaller, so the delay is never too
// high. It is too low when no later message arrives fast before MaxHold, and when a
// sender that left the last echo request open is late again.
//
// A Receiver is not safe for concurrent use.
type Receiver[M Message] struct {
	cfg   Config[M]
	delay xtime.Delay
	// asked is true while the sender has not answered an echo request.
	asked bool
	// ready holds the messages to return before the next one of the stream.
	ready []arrival[M]
	// next gives the result of a Receive that a hold did not wait for.
	next chan arrival[M]
}

// NewReceiver returns a Receiver on the stream of cfg.
func NewReceiver[M Message](cfg Config[M]) *Receiver[M] {
	return &Receiver[M]{cfg: cfg}
}

// Receive returns the next message that is not an echo, and the uptime of this host
// when the sender sent it. The uptime is zero when the sender did not tell.
func (r *Receiver[M]) Receive() (M, time.Duration, error) {
	for {
		if len(r.ready) > 0 {
			a := r.ready[0]
			r.ready = r.ready[1:]
			return a.msg, a.sent, a.err
		}
		a := r.receive()
		echo := r.take(a)
		if a.err != nil || a.msg.GetSent() == 0 {
			return a.msg, 0, a.err
		}
		late := r.delay.Observe(time.Duration(a.msg.GetSent()), a.at) >= MinDelay
		if echo {
			continue
		}
		if !late {
			return a.msg, a.at, nil
		}
		r.hold(a)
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
	msg, err := r.cfg.Receive()
	return arrival[M]{msg: msg, err: err, at: r.cfg.Uptime()}
}

// take records an echo, and reports whether a is one.
func (r *Receiver[M]) take(a arrival[M]) bool {
	echo := a.err == nil && a.msg.GetEcho()
	r.asked = r.asked && !echo
	return echo
}

// hold receives messages after first until an echo arrives or a limit ends the hold,
// and makes them ready.
func (r *Receiver[M]) hold(first arrival[M]) {
	held := []arrival[M]{first}
	if !r.asked {
		r.asked = true
		go r.cfg.RequestEcho()
		deadline := r.cfg.After(MaxHold)
		for open := true; open && len(held) < MaxHeld; {
			if r.next == nil {
				next := make(chan arrival[M], 1)
				r.next = next
				go func() { next <- r.read() }()
			}
			select {
			case a := <-r.next:
				r.next = nil
				held = append(held, a)
				open = a.err == nil && !r.take(a)
			case <-deadline:
				open = false
			}
		}
	}
	// The fastest of the later messages gives the best bound. The messages before the
	// hold no longer count, since the clock of the sender can have stopped after them.
	var (
		fastest time.Duration
		known   bool
	)
	r.delay = xtime.Delay{}
	for i := len(held) - 1; i >= 0; i-- {
		a := &held[i]
		if a.err != nil || a.msg.GetSent() == 0 {
			continue
		}
		offset := a.at - time.Duration(a.msg.GetSent())
		if !known || offset < fastest {
			fastest, known = offset, true
		}
		a.sent = time.Duration(a.msg.GetSent()) + fastest
	}
	for _, a := range held {
		if a.err != nil {
			r.ready = append(r.ready, a)
			continue
		}
		if a.msg.GetSent() != 0 {
			r.delay.Observe(time.Duration(a.msg.GetSent()), a.at)
		}
		if !a.msg.GetEcho() {
			r.ready = append(r.ready, a)
		}
	}
}
