// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <map>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"

#include "driver/can/backends.h"
#include "driver/can/can.h"
#include "driver/can/canlib/canlib.h"
#include "driver/can/gs_usb/gs_usb.h"
#include "driver/can/gs_usb/host.h"
#include "driver/can/port.h"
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
        std::map<std::string, std::shared_ptr<can::Backend>> backends;
        backends[synnax::can::bus::BACKEND_KVASER] = std::make_shared<
            can::canlib::Backend>();
        backends[synnax::can::bus::BACKEND_GS_USB] = std::make_shared<
            can::gs_usb::Backend>(can::gs_usb::create_host());
        return can::create_factory(
            std::make_shared<can::Backends>(
                std::move(backends),
                "Kvaser and gs_usb adapters"
            )
        );
    });
}
}
