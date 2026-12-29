// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package store

import (
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/x/errors"
)

// ErrDBClosed is the error of a call on a closed DB.
var ErrDBClosed = resource.NewClosedError("cesium.db")

// ErrRemoveFailed marks an error of the error handler: a removal of the files of a
// deleted channel failed, and the next Open removes them.
var ErrRemoveFailed = errors.New("failed to remove the files of a deleted channel")
