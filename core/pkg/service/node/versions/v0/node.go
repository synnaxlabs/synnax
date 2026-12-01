// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the version 0 format of a node key, which is the current format.
// Stored channel formats use it.
package v0

import "github.com/synnaxlabs/synnax/pkg/distribution/node"

// Key is a 12-bit unsigned integer that uniquely identifies a Node within a cluster.
type Key = node.Key
