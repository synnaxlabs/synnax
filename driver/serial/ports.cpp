// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <memory>
#include <span>
#include <string>
#include <utility>

#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "driver/serial/native.h"
#include "driver/serial/port.h"
#include "driver/serial/ports.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"

namespace driver::serial {
namespace {
/// @brief Held is an open port and the claim of its device on the port, which ends when
/// the port closes.
class Held final : public transport::Transport {
    std::unique_ptr<common::Holders::Claim> claim;
    std::unique_ptr<transport::Transport> port;

public:
    Held(
        std::unique_ptr<common::Holders::Claim> claim,
        std::unique_ptr<transport::Transport> port
    ):
        claim(std::move(claim)), port(std::move(port)) {}

    std::pair<transport::Chunk, x::errors::Error>
    read(const x::telem::TimeSpan timeout) override {
        return this->port->read(timeout);
    }

    x::errors::Error write(
        const std::span<const std::uint8_t> data,
        const transport::FrameKind kind,
        const x::telem::TimeSpan timeout
    ) override {
        return this->port->write(data, kind, timeout);
    }
};

/// @returns the claim of dev on its port in devices, or transport::CONFIG_ERROR naming
/// the device that has the port open.
std::pair<std::unique_ptr<common::Holders::Claim>, x::errors::Error>
claim(const std::shared_ptr<common::Holders> &devices, const Device &dev) {
    auto [key, key_err] = native::identity(dev.props.path);
    if (key_err) return {nullptr, key_err};
    auto [taken, holder] = common::Holders::take(devices, key, dev.key, dev.name);
    if (holder.has_value())
        return {
            nullptr,
            x::errors::Error(
                transport::CONFIG_ERROR,
                "The device '" + *holder + "' has serial port " + dev.props.path +
                    " open. Two devices cannot share one port. Change the port of one "
                    "of them."
            ),
        };
    return {std::move(taken), x::errors::NIL};
}
}

std::pair<std::shared_ptr<transport::Connection>, x::errors::Error>
Ports::acquire(const Device &dev, const transport::Report &report) {
    return this->connections.acquire(
        dev.key,
        dev.props.to_json(),
        {.open = [devices = this->devices, dev]()
             -> std::pair<std::unique_ptr<transport::Transport>, x::errors::Error> {
             auto [taken, claim_err] = claim(devices, dev);
             if (claim_err) return {nullptr, claim_err};
             auto [port, open_err] = Port::open(dev.props);
             if (open_err) return {nullptr, open_err};
             return {
                 std::make_unique<Held>(std::move(taken), std::move(port)),
                 x::errors::NIL,
             };
         },
         .report = report}
    );
}

x::errors::Error Ports::test(const Device &dev) {
    if (const auto held = this->connections.open_settings(dev.key); held.has_value()) {
        const auto path = held->at("path").get<std::string>();
        const auto [key, err] = native::identity(dev.props.path);
        if (!err && native::identity(path).first == key) return x::errors::NIL;
    }
    // The claim ends before the open. A task of another device that starts during the
    // test then finds the port in use and opens it later, where a claim would stop it.
    if (auto err = claim(this->devices, dev).second) return err;
    return Port::open(dev.props).second;
}
}
