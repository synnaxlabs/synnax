// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "driver/can/can.h"
#include "driver/can/socketcan.h"
#include "driver/ni/ni.h"
#include "driver/rack/factories.h"

namespace driver::rack {
std::vector<std::string> platform_integrations() {
    return {ni::INTEGRATION_NAME, can::INTEGRATION_NAME};
}

void configure_ni(
    const Config &config,
    FactoryList &factories,
    const std::shared_ptr<x::thread::rt::Manager> &rt_manager
) {
    configure_integration(
        config,
        factories,
        ni::INTEGRATION_NAME,
        [&config, &rt_manager]() {
            return ni::Factory::create(rt_manager, config.timing);
        }
    );
}

void configure_can(const Config &config, FactoryList &factories) {
    configure_integration(config, factories, can::INTEGRATION_NAME, [] {
        return can::create_factory([](const synnax::can::bus::Bus &bus,
                                      const std::vector<can::Filter> &filters) {
            return can::socketcan::open(bus, filters);
        });
    });
}
}
