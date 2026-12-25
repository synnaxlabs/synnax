// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package update_test

import (
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

// connect makes the pipe of the management tool. It returns the end of the tool, an
// empty standard input for the command, and the ID for the flag. Each pipe has its own
// ID, because the specs execute in parallel.
func connect() (tool, stdin io.Reader, id string) {
	GinkgoHelper()
	id = fmt.Sprintf("%016x%016x", rand.Uint64(), rand.Uint64())
	handle := MustSucceed(windows.CreateNamedPipe(
		MustSucceed(windows.UTF16PtrFromString(`\\.\pipe\synnax-core-`+id)),
		windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS,
		1, 0, 4096, 0, nil,
	))
	return DeferClose(os.NewFile(uintptr(handle), id)), strings.NewReader(""), id
}
