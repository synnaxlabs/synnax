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

var _ = Describe("Send", func() {
	const id = "0123456789abcdef0123456789abcdef"

	It("Should write the answer to the pipe, and give it no rights", func() {
		path := MustSucceed(windows.UTF16PtrFromString(`\\.\pipe\synnax-core-` + id))
		handle := MustSucceed(windows.CreateNamedPipe(
			path,
			windows.PIPE_ACCESS_INBOUND|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
			windows.PIPE_TYPE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS,
			1, 0, 4096, 0, nil,
		))
		pipe := DeferClose(os.NewFile(uintptr(handle), id))
		Expect(answer.Send(id, nil, errors.New("no license"))).To(Succeed())
		Expect(answer.Read(pipe)).To(MatchError("no license"))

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
	})

	DescribeTable("Should open nothing for an ID that can name another file",
		func(id string) {
			Expect(answer.Send(id, nil, nil)).To(MatchError(func(err error) bool {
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
		Expect(answer.Send("ffffffffffffffffffffffffffffffff", nil, nil)).
			To(MatchError(ContainSubstring("failed to open the pipe")))
	})
})
