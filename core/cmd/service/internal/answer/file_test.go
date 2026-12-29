// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package answer_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"testing/iotest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// connection gives the bytes of a Reader, and records the last deadline.
type connection struct {
	io.Reader
	deadline time.Time
}

func (c *connection) SetReadDeadline(t time.Time) error {
	c.deadline = t
	return nil
}

var _ = Describe("NewFile", func() {
	// send returns what a program sends for a file with the given size and content.
	send := func(size uint64, content string) io.Reader {
		return bytes.NewReader(append(
			binary.BigEndian.AppendUint64(nil, size),
			content...,
		))
	}

	// read returns the error of a read of the whole file.
	read := func(src io.Reader) error {
		_, err := io.Copy(io.Discard, answer.NewFile(&connection{Reader: src}))
		return err
	}

	DescribeTable("Should read the content, and nothing after it",
		func(size int, content, want string) {
			// The bytes can arrive one by one.
			src := &connection{
				Reader: iotest.OneByteReader(send(uint64(size), content)),
			}
			Expect(io.ReadAll(answer.NewFile(src))).To(Equal([]byte(want)))
			Expect(src.deadline).To(BeTemporally(">", time.Now()))
		},
		Entry("a file", 4, "core", "core"),
		Entry("an empty file", 0, "", ""),
		Entry("bytes after the file", 4, "core and more", "core"),
	)

	DescribeTable("Should fail when the program stops early", func(src io.Reader) {
		Expect(read(src)).To(And(
			MatchError(io.ErrUnexpectedEOF),
			MatchError(ContainSubstring("did not send all of it")),
		))
	},
		Entry("no bytes", bytes.NewReader(nil)),
		Entry("a part of the size", bytes.NewReader([]byte{0, 0, 0})),
		Entry("a part of the content", send(5, "core")),
	)

	It("Should read nothing of a file that is too large", func() {
		content := send(1<<30+1, "core")
		Expect(errors.Is(read(content), validate.ErrValidation)).To(BeTrue())
		Expect(io.ReadAll(content)).To(Equal([]byte("core")))
	})

	It("Should return the error of the connection", func() {
		broken := errors.New("broken pipe")
		Expect(read(iotest.ErrReader(broken))).To(MatchError(broken))
	})
})

var _ = Describe("NewStream", func() {
	// connect returns the end of the tool and the end of the command.
	connect := func() (net.Conn, net.Conn) {
		tool, command := net.Pipe()
		return DeferClose(tool), DeferClose(command)
	}

	It("Should read bytes that come after a wait", func(ctx SpecContext) {
		tool, command := connect()
		stream := answer.NewStream(ctx, command, time.Minute)
		content := make([]byte, 8)
		done := make(chan error, 1)
		go func() {
			_, err := io.ReadFull(stream, content)
			done <- err
		}()
		// The wait is longer than the step between two looks at the context.
		Consistently(done, 1200*time.Millisecond).ShouldNot(Receive())
		Expect(tool.Write([]byte("data"))).To(Equal(4))
		Expect(tool.Write([]byte("base"))).To(Equal(4))
		Eventually(done).Should(Receive(BeNil()))
		Expect(content).To(BeEquivalentTo("database"))
	})

	It("Should fail when the first bytes take too long", func(ctx SpecContext) {
		_, command := connect()
		stream := answer.NewStream(ctx, command, 50*time.Millisecond)
		Expect(stream.Read(make([]byte, 1))).Error().To(And(
			MatchError(os.ErrDeadlineExceeded),
			MatchError(ContainSubstring("did not send all of it")),
		))
	})

	It("Should stop when its context ends", func(ctx SpecContext) {
		_, command := connect()
		ctx2, cancel := context.WithCancel(ctx)
		stream := answer.NewStream(ctx2, command, time.Hour)
		done := make(chan error, 1)
		go func() {
			_, err := stream.Read(make([]byte, 1))
			done <- err
		}()
		Consistently(done, 50*time.Millisecond).ShouldNot(Receive())
		cancel()
		Eventually(done, 5*time.Second).Should(Receive(MatchError(context.Canceled)))
	})

	It("Should fail at the end of the connection", func(ctx SpecContext) {
		stream := answer.NewStream(
			ctx,
			&connection{Reader: &bytes.Buffer{}},
			time.Minute,
		)
		Expect(stream.Read(make([]byte, 1))).Error().
			To(MatchError(io.ErrUnexpectedEOF))
	})

	It("Should return the error of the connection", func(ctx SpecContext) {
		broken := errors.New("broken pipe")
		stream := answer.NewStream(
			ctx,
			&connection{Reader: iotest.ErrReader(broken)},
			time.Minute,
		)
		Expect(stream.Read(make([]byte, 1))).Error().To(MatchError(broken))
	})
})
