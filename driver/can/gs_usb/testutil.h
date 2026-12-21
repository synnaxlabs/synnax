// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <chrono>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <deque>
#include <functional>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/gs_usb/usb.h"
#include "driver/transport/errors.h"

namespace driver::can::gs_usb::testutil {
using Bytes = std::vector<std::uint8_t>;

/// @brief CANDLELIGHT is the features of candleLight firmware 2.0 on a CANable: listen
/// only, loop back, one shot, timestamps, identify, user ID, and padded packets.
constexpr std::uint32_t CANDLELIGHT = 0x000000FB;
/// @brief CAN_FD is the features of a firmware with CAN FD, bus errors, and the state
/// of the controller.
constexpr std::uint32_t CAN_FD = CANDLELIGHT | 1U << 8 | 1U << 10 | 1U << 12 | 1U << 13;

/// @returns numbers in the byte order of the adapter.
inline Bytes words(const std::vector<std::uint32_t> &numbers) {
    Bytes out;
    for (const auto n: numbers)
        for (const auto shift: {0U, 8U, 16U, 24U})
            out.push_back(static_cast<std::uint8_t>(n >> shift));
    return out;
}

/// @brief Control is a control request that the Driver sent.
struct Control {
    std::uint8_t request = 0;
    std::uint16_t value = 0;
    Bytes data;

    bool operator==(const Control &) const = default;
};

/// @brief Controller is the CAN controller of one channel of an Adapter.
struct Controller {
    bool started = false;
    /// @brief flags is the features that the Driver turned on.
    std::uint32_t flags = 0;
    Bytes timing;
    Bytes data_timing;
    /// @brief state is the answer to the request for the state: the number of the
    /// state, the receive errors, and the transmit errors.
    std::vector<std::uint32_t> state{0, 0, 0};
};

/// @brief Adapter is a USB adapter of a FakeHost. A spec sets its fields before it
/// gives the adapter to add, or in edit.
struct Adapter {
    std::string path = "usb1";
    std::optional<std::string> product = "candleLight USB to CAN adapter";
    std::optional<std::string> serial = "0042002F3033510D35323839";
    std::uint32_t features = CANDLELIGHT;
    std::vector<Controller> channels{1};

    /// @brief plugged is false once the adapter left the host.
    bool plugged = true;
    /// @brief held is true while a program has the device open.
    bool held = false;
    /// @brief opens is the number of times that the device opened.
    std::size_t opens = 0;
    /// @brief echoes is false while the controller takes no frame to send, as on a bus
    /// with no other node.
    bool echoes = true;
    /// @brief time is the clock of the adapter, in microseconds. Each frame takes
    /// 100 us.
    std::uint32_t time = 0;
    /// @brief error fails each read and write of the device while it is set.
    x::errors::Error error;
    /// @brief refused fails each control request in it.
    std::map<std::uint8_t, x::errors::Error> refused;

    /// @brief queue is the transfers that the host did not read yet.
    std::deque<Bytes> queue;
    /// @brief written is the transfers that the Driver sent.
    std::vector<Bytes> written;
    std::vector<Control> controls;
};

/// @returns the transfer of a received classic frame on channel, with no time.
inline Bytes received(
    const std::uint32_t word,
    const Bytes &data,
    const std::uint8_t channel = 0,
    const std::uint8_t flags = 0
) {
    auto out = words({0xFFFFFFFF, word});
    out.insert(out.end(), {static_cast<std::uint8_t>(data.size()), channel, flags, 0});
    out.insert(out.end(), data.begin(), data.end());
    out.resize(20);
    return out;
}

/// @brief FakeHost has adapters with gs_usb firmware whose channels are all on one CAN
/// bus. It is safe for concurrent use.
class FakeHost final : public Host {
    std::mutex mu;
    std::condition_variable changed;
    std::vector<std::shared_ptr<Adapter>> adapters;
    x::errors::Error list_error;
    std::function<void()> on_state;

    static x::errors::Error gone() {
        return x::errors::Error(
            transport::UNREACHABLE_ERROR,
            "A device which does not exist was specified."
        );
    }

    /// @brief gives transfer to the host, with the time of a when controller has
    /// timestamps. The caller holds mu.
    static void give(Adapter &a, const Controller &controller, Bytes transfer) {
        if ((controller.flags & 1U << 4) != 0) {
            const auto time = words({a.time});
            transfer.insert(transfer.end(), time.begin(), time.end());
        }
        a.queue.push_back(std::move(transfer));
    }

    /// @brief puts the frame of transfer on the bus, and echoes it to a. The caller
    /// holds mu.
    void carry(const std::shared_ptr<Adapter> &a, const Bytes &transfer) {
        auto &sender = a->channels.at(transfer[9]);
        if (!sender.started || !a->echoes) return;
        a->time += 100;
        give(*a, sender, transfer);
        auto copy = transfer;
        std::fill_n(copy.begin(), 4, 0xFF);
        for (const auto &other: this->adapters)
            for (std::size_t i = 0; i < other->channels.size(); i++) {
                const auto &c = other->channels[i];
                if (&c == &sender || !c.started || !other->plugged ||
                    c.timing != sender.timing || c.data_timing != sender.data_timing)
                    continue;
                copy[9] = static_cast<std::uint8_t>(i);
                if (other != a) other->time += 100;
                give(*other, c, copy);
            }
    }

    /// @brief FakeDevice is the open device of an Adapter.
    class FakeDevice final : public Device {
        FakeHost &host;
        const std::shared_ptr<Adapter> adapter;

        /// @returns why the adapter does not take request. The caller holds mu.
        [[nodiscard]] x::errors::Error check(const std::uint8_t request) const {
            if (!this->adapter->plugged) return gone();
            const auto it = this->adapter->refused.find(request);
            return it == this->adapter->refused.end() ? x::errors::NIL : it->second;
        }

    public:
        FakeDevice(FakeHost &host, std::shared_ptr<Adapter> adapter):
            host(host), adapter(std::move(adapter)) {}

        ~FakeDevice() override {
            const std::lock_guard lock(this->host.mu);
            this->adapter->held = false;
        }

        x::errors::Error send(
            const std::uint8_t request,
            const std::uint16_t value,
            const std::span<const std::uint8_t> data
        ) override {
            const std::lock_guard lock(this->host.mu);
            if (auto err = this->check(request)) return err;
            const Bytes bytes(data.begin(), data.end());
            this->adapter->controls.push_back({request, value, bytes});
            if (request == 0) return x::errors::NIL;
            auto &c = this->adapter->channels.at(value);
            if (request == 1) c.timing = bytes;
            if (request == 10) c.data_timing = bytes;
            if (request == 2) {
                c.started = bytes.at(0) == 1;
                c.flags = bytes.at(4) | bytes.at(5) << 8;
            }
            return x::errors::NIL;
        }

        std::pair<std::size_t, x::errors::Error> receive(
            const std::uint8_t request,
            const std::uint16_t value,
            const std::span<std::uint8_t> out
        ) override {
            std::function<void()> hook;
            Bytes answer;
            {
                const std::lock_guard lock(this->host.mu);
                if (auto err = this->check(request)) return {0, err};
                const auto &a = *this->adapter;
                if (request == 5)
                    answer = {
                        0,
                        0,
                        0,
                        static_cast<std::uint8_t>(a.channels.size() - 1),
                        2,
                        0,
                        0,
                        0,
                        1,
                        0,
                        0,
                        0,
                    };
                if (request == 4)
                    answer = words(
                        {a.features, 48'000'000, 1, 16, 1, 8, 4, 1, 1024, 1}
                    );
                if (request == 11)
                    answer = words(
                        {a.features,
                         80'000'000,
                         2,
                         256,
                         2,
                         128,
                         128,
                         1,
                         512,
                         1,
                         1,
                         32,
                         1,
                         16,
                         16,
                         1,
                         32,
                         1}
                    );
                if (request == 14) {
                    answer = words(a.channels.at(value).state);
                    hook = this->host.on_state;
                }
            }
            if (hook) hook();
            std::ranges::copy(answer, out.begin());
            return {answer.size(), x::errors::NIL};
        }

        std::pair<std::size_t, x::errors::Error>
        read(std::span<std::uint8_t> out, const x::telem::TimeSpan timeout) override {
            std::unique_lock lock(this->host.mu);
            auto &a = *this->adapter;
            this->host.changed.wait_for(lock, timeout.chrono(), [&a] {
                return !a.queue.empty() || !a.plugged || a.error;
            });
            if (a.queue.empty()) {
                if (!a.plugged) return {0, gone()};
                return {0, a.error};
            }
            const auto transfer = std::move(a.queue.front());
            a.queue.pop_front();
            std::ranges::copy(transfer, out.begin());
            return {transfer.size(), x::errors::NIL};
        }

        x::errors::Error write(
            const std::span<const std::uint8_t> transfer,
            x::telem::TimeSpan /*timeout*/
        ) override {
            {
                const std::lock_guard lock(this->host.mu);
                if (!this->adapter->plugged) return gone();
                if (this->adapter->error) return this->adapter->error;
                const Bytes bytes(transfer.begin(), transfer.end());
                this->adapter->written.push_back(bytes);
                this->host.carry(this->adapter, bytes);
            }
            this->host.changed.notify_all();
            return x::errors::NIL;
        }
    };

public:
    /// @brief plugs in adapter.
    std::shared_ptr<Adapter> add(Adapter adapter) {
        const std::lock_guard lock(this->mu);
        return this->adapters.emplace_back(
            std::make_shared<Adapter>(std::move(adapter))
        );
    }

    /// @brief changes adapter with change.
    void edit(
        const std::shared_ptr<Adapter> &adapter,
        const std::function<void(Adapter &)> &change
    ) {
        {
            const std::lock_guard lock(this->mu);
            change(*adapter);
        }
        this->changed.notify_all();
    }

    /// @brief makes adapter give transfer to the host.
    void push(const std::shared_ptr<Adapter> &adapter, const Bytes &transfer) {
        this->edit(adapter, [&transfer](Adapter &a) { a.queue.push_back(transfer); });
    }

    /// @returns a copy of adapter as it is now.
    Adapter get(const std::shared_ptr<Adapter> &adapter) {
        const std::lock_guard lock(this->mu);
        return *adapter;
    }

    /// @brief unplugs adapter.
    void remove(const std::shared_ptr<Adapter> &adapter) {
        this->edit(adapter, [](Adapter &a) { a.plugged = false; });
        const std::lock_guard lock(this->mu);
        std::erase(this->adapters, adapter);
    }

    /// @brief makes each later list fail with err, or succeed when err is NIL.
    void fail_list(const x::errors::Error &err) {
        const std::lock_guard lock(this->mu);
        this->list_error = err;
    }

    /// @brief calls hook after each read of the state of a controller, before the
    /// Driver gets it.
    void set_on_state(std::function<void()> hook) {
        const std::lock_guard lock(this->mu);
        this->on_state = std::move(hook);
    }

    std::pair<std::vector<Listed>, x::errors::Error> list() override {
        const std::lock_guard lock(this->mu);
        if (this->list_error) return {{}, this->list_error};
        std::vector<Listed> found;
        found.reserve(this->adapters.size());
        for (const auto &a: this->adapters)
            found.push_back(
                {.path = a->path, .product = a->product, .serial = a->serial}
            );
        return {found, x::errors::NIL};
    }

    std::pair<std::unique_ptr<Device>, x::errors::Error>
    open(const std::string &path) override {
        const std::lock_guard lock(this->mu);
        const auto it = std::ranges::find_if(this->adapters, [&path](const auto &a) {
            return a->path == path;
        });
        if (it == this->adapters.end()) return {nullptr, gone()};
        if ((*it)->held)
            return {nullptr, x::errors::Error(BUSY_ERROR, "Access is denied.")};
        (*it)->held = true;
        (*it)->opens++;
        return {std::make_unique<FakeDevice>(*this, *it), x::errors::NIL};
    }
};
}
