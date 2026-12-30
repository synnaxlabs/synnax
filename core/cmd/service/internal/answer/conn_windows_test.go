// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package answer_test

import (
	"encoding/binary"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/windows"
)

var _ = Describe("Conn", func() {
	// listen makes the pipe of the tool, which the command can open for access. Each
	// pipe has its own ID, because the specs execute in parallel.
	listen := func(access uint32) (id string, handle windows.Handle, pipe *os.File) {
		GinkgoHelper()
		id = fmt.Sprintf("%016x%016x", rand.Uint64(), rand.Uint64())
		path := MustSucceed(windows.UTF16PtrFromString(`\\.\pipe\synnax-core-` + id))
		handle = MustSucceed(windows.CreateNamedPipe(
			path,
			access|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
			windows.PIPE_TYPE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS,
			1, 0, 4096, 0, nil,
		))
		return id, handle, DeferClose(os.NewFile(uintptr(handle), id))
	}
	// expectNoRights checks that the tool cannot act as the user of the command.
	expectNoRights := func(handle windows.Handle) {
		GinkgoHelper()
		// Windows gives the rights of the client to the thread.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		impersonate := windows.NewLazySystemDLL("advapi32.dll").
			NewProc("ImpersonateNamedPipeClient")
		if result, _, err := impersonate.Call(uintptr(handle)); result == 0 {
			// Windows can also refuse to act as the client at all.
			Expect(err).To(MatchError(windows.ERROR_CANNOT_IMPERSONATE))
			return
		}
		defer func() { Expect(windows.RevertToSelf()).To(Succeed()) }()
		var token windows.Token
		Expect(windows.OpenThreadToken(
			windows.CurrentThread(), windows.TOKEN_QUERY, true, &token,
		)).To(MatchError(windows.ERROR_CANT_OPEN_ANONYMOUS))
		Expect(token).To(BeZero())
	}

	It("Should write the answer to a pipe that only reads, and give it no rights",
		func() {
			id, handle, pipe := listen(windows.PIPE_ACCESS_INBOUND)
			conn := MustSucceed(answer.Open(id, nil))
			Expect(conn.Answer(nil, errors.New("no license"))).To(Succeed())
			Expect(answer.Read(pipe)).To(MatchError("no license"))
			expectNoRights(handle)
		})

	It("Should write the data of the command after a success", func() {
		id, _, pipe := listen(windows.PIPE_ACCESS_INBOUND)
		conn := MustSucceed(answer.Open(id, nil))
		Expect(conn.Answer([]byte("one\ntwo\n"), nil)).To(Succeed())
		// Windows returns an error in place of the end when the command closed a pipe.
		data := make([]byte, len("ok 8\none\ntwo\n"))
		MustSucceed(io.ReadFull(pipe, data))
		Expect(string(data)).To(Equal("ok 8\none\ntwo\n"))
	})

	It("Should read a file, then write the answer, and give the pipe no rights",
		func() {
			id, handle, pipe := listen(windows.PIPE_ACCESS_DUPLEX)
			conn := MustSucceed(answer.Open(id, nil))
			sent := make(chan error, 1)
			go func() {
				// Windows returns this error when the command opened the pipe before.
				err := errors.Skip(
					windows.ConnectNamedPipe(handle, nil),
					windows.ERROR_PIPE_CONNECTED,
				)
				if err == nil {
					_, err = pipe.Write(append(
						binary.BigEndian.AppendUint64(nil, 4),
						"core"...,
					))
				}
				sent <- err
			}()
			Expect(io.ReadAll(answer.NewFile(conn))).To(Equal([]byte("core")))
			Eventually(sent).Should(Receive(BeNil()))
			Expect(conn.Answer(nil, nil)).To(Succeed())
			Expect(answer.Read(pipe)).To(Succeed())
			expectNoRights(handle)
		})

	It("Should fail when the tool closes the pipe before the end of the file", func() {
		id, handle, _ := listen(windows.PIPE_ACCESS_DUPLEX)
		conn := MustSucceed(answer.Open(id, nil))
		disconnected := make(chan error, 1)
		go func() {
			err := errors.Skip(
				windows.ConnectNamedPipe(handle, nil),
				windows.ERROR_PIPE_CONNECTED,
			)
			disconnected <- errors.Combine(err, windows.DisconnectNamedPipe(handle))
		}()
		_, err := io.ReadAll(answer.NewFile(conn))
		Expect(err).To(MatchError(ContainSubstring("did not send the whole file")))
		Eventually(disconnected).Should(Receive(BeNil()))
		Expect(conn.Answer(nil, err)).To(MatchError(windows.ERROR_PIPE_NOT_CONNECTED))
	})

	const id = "0123456789abcdef0123456789abcdef"
	DescribeTable("Should open nothing for an ID that can name another file",
		func(id string) {
			Expect(answer.Open(id, nil)).Error().To(MatchError(func(err error) bool {
				return errors.Is(err, validate.ErrValidation)
			}, "is a validation error"))
		},
		Entry("empty", ""),
		Entry("a path", `..\..\C:\Windows\system.ini`),
		Entry("too short", id[1:]),
		Entry("too long", id+"0"),
		Entry("capital letters", "0123456789ABCDEF0123456789ABCDEF"),
		Entry("a second line", id+"\n"),
	)

	It("Should return an error when there is no pipe", func() {
		conn := MustSucceed(answer.Open("ffffffffffffffffffffffffffffffff", nil))
		Expect(conn.Answer(nil, nil)).
			To(MatchError(ContainSubstring("failed to open the pipe")))
	})
})
