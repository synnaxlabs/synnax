// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package fs

import (
	"syscall"

	"github.com/synnaxlabs/x/errors"
)

// IsDiskFull reports whether err comes from a write to a disk with no space left.
func IsDiskFull(err error) bool { return errors.Is(err, syscall.ENOSPC) }
