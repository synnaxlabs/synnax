// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "client/cpp/task/task.h"
#include "x/cpp/control/control.h"

namespace driver::control::testutil {
/// @brief returns what a writer of the task that local names tells about its subject.
/// local_subject turns it back into local.
inline x::control::WriterSubject writer_subject(const x::control::Subject &local) {
    return {
        .name = local.name,
        .group = local.group,
        .source = x::control::Reference{
            .type = synnax::task::TYPE_RESOURCE_ID.type,
            .key = local.key,
        },
    };
}
}
