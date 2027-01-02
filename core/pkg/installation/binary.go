// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"os"
	"runtime"
	"time"

	"github.com/synnaxlabs/synnax/pkg/installation/internal/held"
	"github.com/synnaxlabs/x/errors"
)

// MoveBinary moves the Core binary at from to the path to. Windows refuses that while
// the process of the binary still ends, and while a virus scanner reads the binary, so
// there MoveBinary tries for up to 5 seconds.
func MoveBinary(from, to string) error {
	return whenFree(func() error { return os.Rename(from, to) })
}

// RemoveBinary removes the Core binary at path, and does nothing when there is none. It
// waits as MoveBinary does.
func RemoveBinary(path string) error {
	err := whenFree(func() error { return os.Remove(path) })
	return errors.Skip(err, os.ErrNotExist)
}

func whenFree(op func() error) error {
	return held.Retry(held.Config{
		Held: func(err error) bool {
			return runtime.GOOS == "windows" && !errors.Is(err, os.ErrNotExist)
		},
		Retries:  50,
		Interval: 100 * time.Millisecond,
	}, op)
}
