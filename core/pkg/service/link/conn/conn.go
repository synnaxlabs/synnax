// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package conn carries HTTP between two Cores over a connection that either of them
// can dial. The Core that dials sends an ordinary request to the port of the other one
// and keeps its connection by an upgrade. Then a Caller on one side sends requests, and
// a Listener on the other side hands them to an ordinary HTTP server. Neither knows who
// dialed.
package conn

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/x/errors"
	xtime "github.com/synnaxlabs/x/time"
)

const (
	// maxAge is the most time from when a byte leaves the other Core until a Conn hands
	// it over.
	maxAge = time.Second
	// beatInterval is the time between two beats of an idle Conn. A reader must count
	// it as part of the age of a byte.
	beatInterval = 50 * time.Millisecond
	// maxTransit is the most data that a Conn sends before the other Core proves that
	// it took some. On a line that is full both ways, a beat waits behind this much
	// data, and its return behind as much data of the other Core. Both waits and the
	// delay of the line must stay well inside maxAge. On the slowest line that one Conn
	// supports, 2 Mbit/s, they take 0.6 s. Two Conns that share a line need 3 Mbit/s.
	maxTransit = 64 << 10
	// maxFrame is the most data in one frame. A stream is copied in pieces of 32 KiB,
	// and HTTP/2 puts a head of 9 bytes in front of each, so only one whole piece fits
	// in maxTransit. Small frames also use the room that is left. Without them the line
	// stands still until the return of that one piece.
	maxFrame = 8 << 10
	// headSize is the size of the kind and the length in front of each frame.
	headSize = 5
	// beatSize is the size of a beat: when it left, and how much data left before it.
	beatSize = 16
)

// The kinds of a frame.
const (
	frameData byte = iota
	// frameBeat asks the other side to return its content.
	frameBeat
	// frameEcho returns the content of a beat.
	frameEcho
	// frameLeave says that the Core that sends it shuts down.
	frameLeave
)

// ErrStale is the cause of the end of a Conn that got no proof of fresh data in time.
var ErrStale = errors.Newf("no data younger than %s came from the other Core", maxAge)

// ErrShutDown is the cause of the end of a Conn whose other Core said that it shuts
// down.
var ErrShutDown = errors.New("the other Core shut down")

// Conn is a connection to another Core that hands over no byte which left that Core
// more than one second ago. When it cannot prove that, it ends. So a message that
// waited on a cut or a full line never arrives late.
//
// Each side sends beats, and the other one returns them in line with its data. Data
// behind a returned beat left after that beat did, so it is younger. This compares no
// clocks of two hosts.
//
// A Conn hands over what it took before it ended. Data on the way when the other side
// closes can be lost, as on any TCP connection.
//
// A Conn has no deadlines. It ends by itself.
type Conn struct {
	net.Conn
	r      *bufio.Reader
	uptime func() time.Duration

	writeMu sync.Mutex
	// written is the data that left, guarded by writeMu.
	written uint64
	// ready closes once this side has returned a beat, so its data has a proof in front
	// of it.
	ready chan struct{}
	// owed holds the newest beat that this side has not returned.
	owed chan [beatSize]byte
	// owes wakes the goroutine that returns the beat in owed when no writer does.
	owes chan struct{}

	// transit is the data that writers sent or are about to send, and how much of it
	// the other Core took.
	transit struct {
		sync.Mutex
		room        *sync.Cond
		sent, taken uint64
	}

	// proven is when the last returned beat left.
	proven atomic.Int64
	expiry *time.Timer
	trips  roundTrips

	// unread is the data that no Read returned yet.
	unread struct {
		sync.Mutex
		arrived *sync.Cond
		pieces  []piece
	}

	// isLeaving is true once leave began, so the other Core ends c next.
	isLeaving atomic.Bool

	end      sync.Once
	cause    error
	done     chan struct{}
	routines sync.WaitGroup
}

// piece is data and when the last beat that came back before it left.
type piece struct {
	proven time.Duration
	data   []byte
}

func newConn(carrier net.Conn, r *bufio.Reader, uptime func() time.Duration) *Conn {
	if uptime == nil {
		uptime = xtime.Uptime
	}
	c := &Conn{
		Conn:   carrier,
		r:      r,
		uptime: uptime,
		ready:  make(chan struct{}),
		owed:   make(chan [beatSize]byte, 1),
		owes:   make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
	c.transit.room = sync.NewCond(&c.transit)
	c.unread.arrived = sync.NewCond(&c.unread)
	c.expiry = time.AfterFunc(maxAge, func() { c.stop(ErrStale) })
	c.routines.Go(c.beat)
	c.routines.Go(c.receive)
	return c
}

// NetConn returns the connection that carries c.
func (c *Conn) NetConn() net.Conn { return c.Conn }

// wait waits until c ends and returns why.
func (c *Conn) wait() error {
	<-c.done
	return c.cause
}

// Close implements net.Conn. It waits until the goroutines of c exit.
func (c *Conn) Close() error {
	c.stop(net.ErrClosed)
	c.routines.Wait()
	return nil
}

// leave tells the other Core that this one shuts down, and ends c. It waits until the
// other Core has closed the connection, for maxAge at most, because a close at once can
// lose what is on the way.
func (c *Conn) leave() {
	defer time.AfterFunc(maxAge, func() { c.stop(net.ErrClosed) }).Stop()
	c.isLeaving.Store(true)
	// A write that fails waits for the end of c too.
	if c.writeLeave() == nil {
		<-c.done
	}
}

func (c *Conn) stop(cause error) {
	c.end.Do(func() {
		// The first cause says more than the error of a close that follows it.
		c.cause = errors.Combine(cause, errors.Skip(c.Conn.Close(), net.ErrClosed))
		c.expiry.Stop()
		close(c.done)
		c.transit.Lock()
		c.transit.room.Broadcast()
		c.transit.Unlock()
		c.unread.Lock()
		c.unread.arrived.Broadcast()
		c.unread.Unlock()
	})
}

// SetDeadline implements net.Conn.
func (*Conn) SetDeadline(time.Time) error { return os.ErrNoDeadline }

// SetReadDeadline implements net.Conn.
func (*Conn) SetReadDeadline(time.Time) error { return os.ErrNoDeadline }

// SetWriteDeadline implements net.Conn.
func (*Conn) SetWriteDeadline(time.Time) error { return os.ErrNoDeadline }

// hasEnded returns true once c has ended, so its cause is set.
func (c *Conn) hasEnded() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// Read implements net.Conn. What came before the end of c goes first.
func (c *Conn) Read(p []byte) (int, error) {
	n, proven, ok := c.take(p)
	if !ok {
		return 0, c.cause
	}
	// The data can have waited here, for a slow reader or while the host slept.
	if c.uptime()-proven > maxAge {
		c.stop(ErrStale)
		return 0, c.cause
	}
	return n, nil
}

// take waits for data and moves it to p. It returns false when c ended.
func (c *Conn) take(p []byte) (n int, proven time.Duration, ok bool) {
	c.unread.Lock()
	defer c.unread.Unlock()
	for len(c.unread.pieces) == 0 {
		if c.hasEnded() {
			return 0, 0, false
		}
		c.unread.arrived.Wait()
	}
	first := &c.unread.pieces[0]
	n, proven = copy(p, first.data), first.proven
	if first.data = first.data[n:]; len(first.data) == 0 {
		first.data = nil
		c.unread.pieces = c.unread.pieces[1:]
	}
	return n, proven, true
}

// keep holds data for the next Read. It never waits for one, because the proofs of the
// data that this side sends come behind it. Two limits bound what it holds: HTTP/2 lets
// the other Core send only what the windows of the open streams allow, and a reader
// that is stuck for maxAge ends the connection.
func (c *Conn) keep(data []byte) error {
	proven := time.Duration(c.proven.Load())
	c.unread.Lock()
	defer c.unread.Unlock()
	if len(c.unread.pieces) > 0 && c.uptime()-c.unread.pieces[0].proven > maxAge {
		return ErrStale
	}
	c.unread.pieces = append(c.unread.pieces, piece{proven: proven, data: data})
	c.unread.arrived.Signal()
	return nil
}

// Write implements net.Conn.
func (c *Conn) Write(p []byte) (n int, err error) {
	select {
	case <-c.ready:
	case <-c.done:
		return 0, c.cause
	}
	for part := range slices.Chunk(p, maxFrame) {
		if err := c.waitForRoom(len(part)); err != nil {
			return n, err
		}
		if err := c.writeData(part); err != nil {
			return n, err
		}
		n += len(part)
	}
	return n, nil
}

func (c *Conn) waitForRoom(n int) error {
	c.transit.Lock()
	defer c.transit.Unlock()
	for c.transit.sent-c.transit.taken+uint64(n) > maxTransit {
		if c.hasEnded() {
			return c.cause
		}
		c.transit.room.Wait()
	}
	c.transit.sent += uint64(n)
	return nil
}

// writeData writes data and a beat behind it, whose return makes room again. The beat
// that this side owes goes first, or it would wait behind data that came after it.
func (c *Conn) writeData(data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.written += uint64(len(data))
	frames := make([]byte, 0, 3*headSize+len(data)+2*beatSize)
	return c.write(c.appendBeat(appendFrame(c.appendOwed(frames), frameData, data)))
}

func (c *Conn) writeBeat() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.write(c.appendBeat(nil))
}

// writeOwed returns the beat that this side owes, unless a writer already did.
func (c *Conn) writeOwed() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	echo := c.appendOwed(nil)
	if len(echo) == 0 {
		return nil
	}
	return c.write(echo)
}

func (c *Conn) writeLeave() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.write(appendFrame(nil, frameLeave, nil))
}

// appendOwed appends the return of the beat that this side owes, if there is one. The
// caller holds writeMu.
func (c *Conn) appendOwed(b []byte) []byte {
	select {
	case beat := <-c.owed:
		return appendFrame(b, frameEcho, beat[:])
	default:
		return b
	}
}

// appendBeat appends a beat with the data that is in front of it. The caller holds
// writeMu until the beat has left, so beats and data keep their order.
func (c *Conn) appendBeat(b []byte) []byte {
	beat := binary.BigEndian.AppendUint64(nil, uint64(c.uptime()))
	return appendFrame(b, frameBeat, binary.BigEndian.AppendUint64(beat, c.written))
}

func appendFrame(b []byte, kind byte, content []byte) []byte {
	b = binary.BigEndian.AppendUint32(append(b, kind), uint32(len(content)))
	return append(b, content...)
}

// write writes frames. A write that fails does not end c, because data that came before
// can still wait in the connection. The goroutine that receives takes it and then ends
// c, after maxAge at the latest.
func (c *Conn) write(frames []byte) error {
	if _, err := c.Conn.Write(frames); err != nil {
		return c.wait()
	}
	return nil
}

// beat sends the beats of an idle connection and returns those of the other side.
func (c *Conn) beat() {
	ticker := time.NewTicker(beatInterval)
	defer ticker.Stop()
	err := c.writeBeat()
	for isReady := false; err == nil; {
		select {
		case <-ticker.C:
			err = c.writeBeat()
		case <-c.owes:
			if err = c.writeOwed(); err == nil && !isReady {
				isReady = true
				close(c.ready)
			}
		case <-c.done:
			return
		}
	}
}

// receive takes frames, also while nobody reads: HTTP/2 can stop reading until a write
// ends, and that write waits for a proof that only receive takes.
func (c *Conn) receive() {
	for {
		if err := c.receiveFrame(); err != nil {
			if c.isLeaving.Load() {
				err = net.ErrClosed
			}
			c.stop(err)
			return
		}
	}
}

func (c *Conn) receiveFrame() error {
	var head [headSize]byte
	if _, err := io.ReadFull(c.r, head[:]); err != nil {
		return err
	}
	kind, size := head[0], binary.BigEndian.Uint32(head[1:])
	if !isFrame(kind, size) {
		return errors.Newf("got a frame of kind %d with %d bytes", kind, size)
	}
	content := make([]byte, size)
	if _, err := io.ReadFull(c.r, content); err != nil {
		return err
	}
	switch kind {
	case frameBeat:
		// Only this goroutine adds a beat, so the newest one always finds room.
		select {
		case <-c.owed:
		default:
		}
		c.owed <- [beatSize]byte(content)
		select {
		case c.owes <- struct{}{}:
		default:
		}
	case frameEcho:
		c.prove(content)
	case frameLeave:
		return ErrShutDown
	default:
		return c.keep(content)
	}
	return nil
}

// isFrame reports whether a Conn sends frames of kind with size bytes of content.
func isFrame(kind byte, size uint32) bool {
	switch kind {
	case frameData:
		return size <= maxFrame
	case frameBeat, frameEcho:
		return size == beatSize
	case frameLeave:
		return size == 0
	default:
		return false
	}
}

func (c *Conn) prove(beat []byte) {
	at := time.Duration(binary.BigEndian.Uint64(beat))
	now := c.uptime()
	c.trips.add(now, now-at)
	c.proven.Store(int64(at))
	c.expiry.Reset(max(at+maxAge-now, 0))
	c.transit.Lock()
	defer c.transit.Unlock()
	c.transit.taken = binary.BigEndian.Uint64(beat[8:])
	c.transit.room.Broadcast()
}
