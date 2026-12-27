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
	"encoding/binary"
	"io"
	"testing/iotest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/x/errors"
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
			MatchError(ContainSubstring("did not send the whole file")),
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
