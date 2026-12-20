// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !linux && !darwin

package segment

import "io"

// vecRead holds nothing: no vectored read runs on this platform.
type vecRead struct{}

// reset does nothing.
func (*vecRead) reset() {}

// readVectored returns false: the caller reads block by block.
func (s *Committed) readVectored(*vecRead, io.ReaderAt, []byte, int64) bool {
	return false
}
