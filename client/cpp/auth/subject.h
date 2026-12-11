// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "client/cpp/resource/id.h"

#include "core/pkg/transport/grpc/auth/auth.pb.h"

namespace synnax::auth {
/// @brief returns the resource ID that a gRPC subject names.
inline resource::ID subject_from_pb(const grpc::auth::Subject &pb) {
    return resource::ID{.type = pb.type(), .key = pb.key()};
}

/// @brief writes the resource ID into a gRPC subject.
inline void subject_to_pb(const resource::ID &id, grpc::auth::Subject *pb) {
    pb->set_type(id.type);
    pb->set_key(id.key);
}
}
