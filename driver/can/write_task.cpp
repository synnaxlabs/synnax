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
#include <thread>
#include <utility>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/tasks.h"
#include "driver/transport/transport.h"

namespace driver::can {
namespace {
/// @brief Sends is the transport of a write task, which sends each frame through the
/// session of its bus.
class Sends final : public transport::Transport {
    std::shared_ptr<Session> session;

public:
    explicit Sends(std::shared_ptr<Session> session): session(std::move(session)) {}

    std::pair<transport::Chunk, x::errors::Error>
    read(const x::telem::TimeSpan timeout) override {
        std::this_thread::sleep_for(timeout.chrono());
        return {{}, x::errors::NIL};
    }

    x::errors::Error write(
        const std::span<const std::uint8_t> data,
        transport::FrameKind /*kind*/,
        const x::telem::TimeSpan timeout
    ) override {
        const auto [f, err] = parse(data);
        if (err) return err;
        return this->session->send(f, timeout);
    }
};
}

transport::Opener
write_opener(std::shared_ptr<Sessions> sessions, synnax::can::bus::Bus bus) {
    return [sessions = std::move(sessions), bus = std::move(bus)]()
               -> std::pair<std::unique_ptr<transport::Transport>, x::errors::Error> {
        auto [session, err] = sessions->acquire(bus);
        if (err) return {nullptr, err};
        return {std::make_unique<Sends>(std::move(session)), x::errors::NIL};
    };
}
}
