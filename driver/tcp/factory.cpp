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

#include "client/cpp/tcp/json.gen.h"
#include "client/cpp/tcp/types.gen.h"

#include "driver/bus/factory.h"
#include "driver/tcp/client.h"
#include "driver/tcp/tcp.h"
#include "driver/transport/transport.h"

namespace driver::tcp {
std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>
open(const synnax::tcp::Properties &props) {
    auto [client, err] = Client::connect(props.host, props.port, CONNECT_TIMEOUT);
    return {std::move(client), err};
}

std::unique_ptr<task::Factory> create_factory() {
    auto devices = std::make_shared<Devices>(open);
    return std::make_unique<bus::Factory<
        synnax::tcp::ReadConfig,
        synnax::tcp::WriteConfig,
        synnax::tcp::Properties>>(bus::FactoryConfig<synnax::tcp::Properties>{
        .name = INTEGRATION_NAME,
        .read_type = READ_TASK_TYPE,
        .write_type = WRITE_TASK_TYPE,
        .kind = "TCP",
        .connect = [devices](const Device &dev, const transport::Report &report) {
            return devices->acquire(dev, report);
        },
    });
}
}
