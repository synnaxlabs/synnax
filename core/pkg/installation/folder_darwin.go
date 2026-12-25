// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

// StateDir returns the state folder of the Core that runs as a service on this
// computer.
func StateDir() string { return "/Library/Application Support/synnax-core/state" }
