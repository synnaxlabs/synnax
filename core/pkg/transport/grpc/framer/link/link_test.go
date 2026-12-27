// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link_test

import (
	"io"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/framer/link"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type message struct {
	id   int
	sent time.Duration
	echo bool
	// arrived is the uptime of the receiver when the message arrives.
	arrived time.Duration
}

func (m message) GetSent() int64 { return int64(m.sent) }

func (m message) GetEcho() bool { return m.echo }

type received struct {
	id   int
	sent time.Duration
}

var _ = Describe("Receiver", func() {
	const (
		s        = time.Second
		ms       = time.Millisecond
		minDelay = time.Second
		maxHold  = 2 * time.Second
		maxHeld  = 100
	)
	var (
		messages chan message
		echoes   chan struct{}
		deadline chan time.Time
		// clockReads counts the reads of the uptime.
		clockReads *atomic.Int64
		receiver   *link.Receiver[message]
	)
	BeforeEach(func() {
		messages = make(chan message, 10*maxHeld)
		echoes = make(chan struct{}, 10)
		deadline = make(chan time.Time)
		// An echo request can still run when the next spec replaces the channels.
		messages, echoes, deadline := messages, echoes, deadline
		reads := &atomic.Int64{}
		clockReads = reads
		var now time.Duration
		receiver = MustSucceed(link.NewReceiver(link.Config[message]{
			Receive: func() (message, error) {
				m, ok := <-messages
				if !ok {
					return message{}, io.EOF
				}
				now = m.arrived
				return m, nil
			},
			RequestEcho: func() { echoes <- struct{}{} },
			Uptime: func() time.Duration {
				reads.Add(1)
				return now
			},
			After: func(d time.Duration) <-chan time.Time {
				Expect(d).To(Equal(maxHold))
				return deadline
			},
			MinDelay: minDelay,
			MaxHold:  maxHold,
			MaxHeld:  maxHeld,
		}))
	})
	// The clocks of the hosts differ by 1000 s, and a message takes 10 ms.
	const offset = 1000*s + 10*ms
	send := func(id int, sent, delay time.Duration) {
		messages <- message{id: id, sent: sent, arrived: sent + offset + delay}
	}
	expectNext := func(want ...received) {
		GinkgoHelper()
		for _, w := range want {
			m, sent := MustSucceed2(receiver.Receive())
			Expect(received{m.id, sent}).To(Equal(w))
		}
	}
	expectEnd := func() {
		GinkgoHelper()
		close(messages)
		Expect(receiver.Receive()).Error().To(MatchError(io.EOF))
	}

	It("Should refuse a config that misses fields", func() {
		Expect(link.NewReceiver(link.Config[message]{})).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("receive")),
			MatchError(ContainSubstring("request_echo")),
			MatchError(ContainSubstring("uptime")),
			MatchError(ContainSubstring("after")),
			MatchError(ContainSubstring("min_delay")),
			MatchError(ContainSubstring("max_hold")),
			MatchError(ContainSubstring("max_held")),
		))
	})

	It("Should ask for nothing while the messages are fast", func() {
		send(1, 1*s, 0)
		send(2, 2*s, minDelay-1)
		send(3, 3*s, 0)
		expectNext(
			received{1, 1*s + offset},
			received{2, 2*s + offset + minDelay - 1},
			received{3, 3*s + offset},
		)
		expectEnd()
		Expect(echoes).To(BeEmpty())
	})

	It("Should count the delay of messages that a hang held, with one echo", func() {
		send(1, 1*s, 0)
		// The link hangs from 2 s to 14 s.
		send(2, 2*s, 12*s)
		send(3, 8*s, 6*s)
		send(4, 13*s, 1*s)
		messages <- message{sent: 14 * s, echo: true, arrived: 14*s + offset}
		send(5, 15*s, 0)
		expectNext(
			received{1, 1*s + offset},
			received{2, 2*s + offset},
			received{3, 8*s + offset},
			received{4, 13*s + offset},
			received{5, 15*s + offset},
		)
		Eventually(echoes).Should(Receive())
		expectEnd()
		Consistently(echoes, 20*ms).ShouldNot(Receive())
	})

	It("Should count no delay when the clock of the sender stopped", func() {
		send(1, 1*s, 0)
		// The clock of the sender stops at 2 s for 12 s, so its messages look late.
		send(2, 2*s, 12*s)
		send(3, 2*s+5*ms, 12*s)
		messages <- message{sent: 2*s + 30*ms, echo: true, arrived: 14*s + 30*ms + offset}
		send(4, 3*s, 12*s)
		expectNext(
			received{1, 1*s + offset},
			received{2, 14*s + offset},
			received{3, 14*s + 5*ms + offset},
			received{4, 15*s + offset},
		)
		Eventually(echoes).Should(Receive())
		expectEnd()
		Consistently(echoes, 20*ms).ShouldNot(Receive())
	})

	It("Should count only what later messages prove when no echo comes", func() {
		send(1, 1*s, 0)
		send(2, 2*s, 12*s)
		send(3, 6*s, 8*s)
		expectNext(received{1, 1*s + offset})
		go func() {
			defer GinkgoRecover()
			Eventually(messages).Should(BeEmpty())
			deadline <- time.Time{}
		}()
		// The second message was 4 s before the third, and nothing is after that.
		expectNext(
			received{2, 10*s + offset},
			received{3, 14*s + offset},
		)

		By("Not asking again, nor holding, until the sender answers")
		send(4, 15*s, 0)
		send(5, 16*s, 12*s)
		expectNext(received{4, 15*s + offset}, received{5, 28*s + offset})
		Eventually(echoes).Should(Receive())
		Consistently(echoes, 20*ms).ShouldNot(Receive())
		messages <- message{sent: 29 * s, echo: true, arrived: 29*s + offset}
		send(6, 30*s, 12*s)
		messages <- message{sent: 42 * s, echo: true, arrived: 42*s + offset}
		expectNext(received{6, 30*s + offset})
		Eventually(echoes).Should(Receive())
	})

	It("Should ask for one echo when the clocks drift apart by 1 s", func() {
		// The clock of the sender loses 10 ms per second.
		const drift = 10 * ms
		for i := 1; i <= 150; i++ {
			send(i, time.Duration(i)*s, time.Duration(i)*drift)
			if i == 101 {
				messages <- message{
					sent:    time.Duration(i)*s + ms,
					echo:    true,
					arrived: time.Duration(i)*(s+drift) + ms + offset,
				}
			}
		}
		for i := 1; i <= 150; i++ {
			expectNext(received{i, time.Duration(i)*(s+drift) + offset})
		}
		Eventually(echoes).Should(Receive())
		expectEnd()
		Consistently(echoes, 20*ms).ShouldNot(Receive())
	})

	It("Should return the held messages before the end of the stream", func() {
		send(1, 1*s, 0)
		send(2, 2*s, 12*s)
		close(messages)
		expectNext(received{1, 1*s + offset}, received{2, 14*s + offset})
		for range 2 {
			Expect(receiver.Receive()).Error().To(MatchError(io.EOF))
		}
	})

	It(
		"Should count what the held messages prove when more come than it holds",
		func() {
			const (
				count = 3 * maxHeld
				gap   = 12 * s / count
				// The link hangs from 2 s to 14 s.
				end = 14*s + offset
			)
			send(0, 1*s, 0)
			for i := 1; i <= count; i++ {
				sent := 2*s + time.Duration(i)*gap
				send(i, sent, 14*s-sent)
			}
			messages <- message{sent: 14 * s, echo: true, arrived: end}
			send(count+1, 15*s, 0)
			expectNext(received{0, 1*s + offset})
			for i := 1; i <= count; i++ {
				sent := 2*s + time.Duration(i)*gap + offset
				if i+maxHeld-1 <= count {
					// The echo is not among the held messages yet.
					sent = end - (maxHeld-1)*gap
				}
				expectNext(received{i, sent})
			}
			expectNext(received{count + 1, 15*s + offset})
			Eventually(echoes).Should(Receive())
			expectEnd()
			Consistently(echoes, 20*ms).ShouldNot(Receive())
		},
	)

	It("Should ask nothing of a sender that does not tell when it sent", func() {
		messages <- message{id: 1, arrived: 1 * s}
		messages <- message{id: 2, arrived: 100 * s}
		expectNext(received{1, 0}, received{2, 0})
		expectEnd()
		Expect(echoes).To(BeEmpty())
		By("Not reading the clock, which takes 2 µs on Linux")
		Expect(clockReads.Load()).To(BeZero())
	})

	It(
		"Should keep the order of a message that does not tell when it was sent",
		func() {
			send(1, 1*s, 0)
			send(2, 2*s, 12*s)
			messages <- message{id: 3, arrived: 14 * s}
			messages <- message{sent: 14 * s, echo: true, arrived: 14*s + offset}
			expectNext(
				received{1, 1*s + offset}, received{2, 2*s + offset}, received{3, 0},
			)
		},
	)
})
