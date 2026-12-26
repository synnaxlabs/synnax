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
	"io"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/unix"
)

// connect returns the end of a connection for the management tool. It returns the other
// end as the standard input of the command, as the control job gives it, and the ID for
// the flag.
func connect() (tool, stdin io.Reader, id string) {
	GinkgoHelper()
	ends := MustSucceed(unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0))
	return DeferClose(os.NewFile(uintptr(ends[1]), "tool")),
		DeferClose(os.NewFile(uintptr(ends[0]), "command")),
		"-"
}
