// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auth

import "github.com/synnaxlabs/freighter/grpc"

var _ grpc.SmallMessage = (*SessionCreateRequest)(nil)

// MessageSizeLimit implements grpc.SmallMessage. A login holds a name and a password, a
// key, or a code, and the Core reads it with no session.
func (*SessionCreateRequest) MessageSizeLimit() int { return 64 << 10 }
