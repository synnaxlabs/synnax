// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import cmdstart "github.com/synnaxlabs/synnax/cmd/start"

// Current returns nil, because launchd runs the Core with another command than start.
func Current() (*cmdstart.Service, error) { return nil, nil }
