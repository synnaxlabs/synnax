// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "driver/pipeline/acquisition.h"
#include "driver/pipeline/control.h"
#include "driver/task/task.h"
#include "streamer.h"
#include "writer.h"

namespace synnax {
class Synnax;
}

namespace driver::bypass::pipeline {
/// @returns a ReadStored that reads, with an iterator of client, the stored series of
/// the channel that holds time. Its range starts at time and ends at the end of that
/// series. A series that starts after time does not hold it.
ReadStored read_stored(const std::shared_ptr<synnax::Synnax> &client);

/// @returns a ReadTimes that reads, with iterators of client, the times of the samples
/// that the Core stores on each channel of bounds, within its range.
ReadTimes read_times(const std::shared_ptr<synnax::Synnax> &client);

/// @brief creates the writer factory of the task with the key task. warn shows Core
/// delivery warnings on the task status.
std::shared_ptr<::driver::pipeline::WriterFactory> create_writer_factory(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Key &task,
    Warn warn = nullptr
);

/// @brief creates the streamer factory of the task with the given name.
std::shared_ptr<::driver::pipeline::StreamerFactory> create_streamer_factory(
    const std::shared_ptr<task::Context> &ctx,
    const std::string &name
);
}
