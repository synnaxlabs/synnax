// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <utility>

#include "client/cpp/serial/json.gen.h"
#include "client/cpp/serial/types.gen.h"

#include "driver/bus/factory.h"
#include "driver/serial/ports.h"
#include "driver/serial/serial.h"

namespace driver::serial {
std::unique_ptr<task::Factory> create_factory() {
    auto ports = std::make_shared<Ports>();
    return std::make_unique<bus::Factory<
        synnax::serial::ReadConfig,
        synnax::serial::WriteConfig,
        synnax::serial::Properties>>(bus::FactoryConfig<synnax::serial::Properties>{
        .name = INTEGRATION_NAME,
        .read_type = READ_TASK_TYPE,
        .write_type = WRITE_TASK_TYPE,
        .kind = INTEGRATION_NAME,
        .connect = [ports](const Device &dev, const transport::Report &report) {
            return ports->acquire(dev, report);
        },
    });
}
}
