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
#include <array>
#include <chrono>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <deque>
#include <functional>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <ranges>
#include <string>
#include <utility>
#include <vector>

#include "driver/can/canlib/api.h"

namespace driver::can::canlib::testutil {
/// @brief STATUS_PARAM is a call with a value that CANlib does not take (canERR_PARAM).
constexpr Status STATUS_PARAM = -1;
/// @brief STATUS_NO_CARD is a call on an adapter that left the host (canERR_NOCARD).
constexpr Status STATUS_NO_CARD = -26;
/// @brief STATUS_NO_ACCESS is an open that another handle prevents (canERR_NO_ACCESS).
constexpr Status STATUS_NO_ACCESS = -31;
/// @brief LEAF is the capabilities of a Kvaser Leaf v3.
constexpr std::uint32_t LEAF = CAP_BUS_STATISTICS | CAP_CAN_FD | CAP_SILENT;

/// @brief Message is a message of a handle of CANlib.
struct Message {
    std::uint32_t id = 0;
    std::vector<std::uint8_t> data;
    std::uint32_t flags = MESSAGE_STANDARD;
    /// @brief time is the low 32 bits of the clock of the adapter, in microseconds.
    std::uint32_t time = 0;
};

/// @brief Channel is a channel of an adapter that a Fake has, and the state of its
/// controller. A spec sets its fields before it gives the channel to add, or in edit.
struct Channel {
    /// @brief ean is in the layout of ITEM_EAN. The one at first is 73-30130-01424-4.
    std::array<std::uint8_t, 8> ean{0x44, 0x42, 0x01, 0x30, 0x01, 0x33, 0x07, 0x00};
    std::uint64_t serial = 21728;
    std::uint32_t number = 0;
    std::string product = "Kvaser Leaf v3";
    std::uint32_t capabilities = LEAF;

    std::int32_t bitrate = 500'000;
    std::int32_t data_bitrate = 2'000'000;
    /// @brief timing is the segments before and after the sample point of the last data
    /// bitrate that a handle set without a preset.
    std::pair<std::uint32_t, std::uint32_t> timing;
    /// @brief rounded is the bitrate that the controller reaches when a handle sets
    /// one without a preset, or nothing to reach each one.
    std::optional<std::int32_t> rounded;
    std::uint32_t mode = MODE_NORMAL;
    /// @brief chip is the CHIP_ flags of the controller. A handle reads them only after
    /// it requests them.
    std::uint32_t chip = 0;
    std::uint32_t tx_errors = 0;
    std::uint32_t rx_errors = 0;
    /// @brief bus_load is in hundredths of a percent. A handle reads it only after it
    /// requests it.
    std::uint32_t bus_load = 0;
    /// @brief full is true when the send queue takes no frame.
    bool full = false;
    /// @brief exclusive is true when another program keeps every handle out.
    bool exclusive = false;
    /// @brief fd is true when the first handle that has the channel open uses CAN FD.
    bool fd = false;

    /// @brief sent holds the messages that handles sent.
    std::vector<Message> sent;
    /// @brief flushes counts the times that a handle dropped the frames to send.
    std::size_t flushes = 0;
    /// @brief starts counts the times that the channel went on the bus.
    std::size_t starts = 0;
};

/// @brief Fake is a CANlib whose channels a spec adds, changes, and removes. The
/// handles of one channel hear each other, as in CANlib, and a handle without init
/// access cannot set the bitrate or the mode. It is safe for concurrent use.
class Fake {
    struct Open {
        std::shared_ptr<Channel> channel;
        bool owner = false;
        bool fd = false;
        bool on_bus = false;
        /// @brief lost is true after the queue lost a message.
        bool lost = false;
        std::size_t capacity = 1024;
        std::uint32_t scale = 1000;
        std::deque<Message> queue;
        /// @brief filters holds the code and the mask for 11-bit identifiers, then the
        /// ones for 29-bit identifiers.
        std::array<std::pair<std::uint32_t, std::uint32_t>, 2> filters{};
        /// @brief chip is the flags that the adapter answered with.
        std::uint32_t chip = 0;
        std::optional<std::uint32_t> bus_load;
        /// @brief notify is the callback of the handle, with its context and its
        /// NOTIFY_ flags.
        Notify notify = nullptr;
        void *context = nullptr;
        std::uint32_t events = 0;
    };

    struct State {
        /// @brief notifying is held while change runs callbacks, so that a handle that
        /// stops its callback waits for the call that runs, as CANlib on Linux does.
        /// Take it before mu.
        std::mutex notifying;
        std::mutex mu;
        std::condition_variable cv;
        std::vector<std::shared_ptr<Channel>> channels;
        std::map<Handle, Open> handles;
        Handle next = 0;
        /// @brief closed counts the calls on a handle that is not open.
        std::size_t closed = 0;
        Status enumerate = 0;
        std::map<std::uint32_t, Status> controls;

        [[nodiscard]] bool present(const std::shared_ptr<Channel> &c) const {
            return std::ranges::find(this->channels, c) != this->channels.end();
        }

        [[nodiscard]] bool on_bus(const std::shared_ptr<Channel> &c) const {
            return std::ranges::any_of(this->handles, [&c](const auto &h) {
                return h.second.channel == c && h.second.on_bus;
            });
        }

        /// @brief gives m to each handle of c that is on the bus, but not to sender.
        void deliver(
            const std::shared_ptr<Channel> &c,
            const Message &m,
            const std::optional<Handle> sender = std::nullopt
        ) {
            const bool extended = (m.flags & MESSAGE_EXTENDED) != 0;
            for (auto &[handle, h]: this->handles) {
                if (h.channel != c || !h.on_bus || handle == sender) continue;
                const auto &[code, mask] = h.filters.at(extended ? 1 : 0);
                if ((m.flags & MESSAGE_ERROR_FRAME) == 0 && ((code ^ m.id) & mask) != 0)
                    continue;
                if (h.queue.size() >= h.capacity) {
                    h.lost = true;
                    continue;
                }
                auto &got = h.queue.emplace_back(m);
                if (std::exchange(h.lost, false))
                    got.flags |= MESSAGE_SOFTWARE_OVERRUN | MESSAGE_HARDWARE_OVERRUN;
            }
            this->cv.notify_all();
        }
    };

    std::shared_ptr<State> state = std::make_shared<State>();

    /// @returns fn as a call on an open handle: it gets the handle under the lock, and
    /// runs only while the adapter of the handle is on the host.
    template<typename... Args, typename Fn>
    [[nodiscard]] std::function<Status(Handle, Args...)> on_handle(Fn fn) const {
        return [state = this->state, fn](const Handle handle, Args... args) -> Status {
            const std::lock_guard lock(state->mu);
            const auto it = state->handles.find(handle);
            if (it == state->handles.end()) {
                state->closed++;
                return STATUS_PARAM;
            }
            if (!state->present(it->second.channel)) return STATUS_NO_CARD;
            return fn(it->second, args...);
        };
    }

    static Status item(
        const State &state,
        const std::shared_ptr<Channel> &c,
        const int item,
        void *out
    ) {
        const auto put = [out](const auto &value) {
            std::memcpy(out, &value, sizeof(value));
            return 0;
        };
        switch (item) {
            case ITEM_CAPABILITIES:
                return put(c->capabilities);
            case ITEM_FLAGS:
                return put(
                    (state.on_bus(c) ? FLAG_ON_BUS : 0U) | (c->fd ? FLAG_CAN_FD : 0U)
                );
            case ITEM_NUMBER:
                return put(c->number);
            case ITEM_SERIAL:
                return put(c->serial);
            case ITEM_EAN:
                return put(c->ean);
            case ITEM_PRODUCT:
                std::memcpy(out, c->product.c_str(), c->product.size() + 1);
                return 0;
            default:
                return STATUS_PARAM;
        }
    }

    static Status read(Open &h, std::int32_t *id, void *data, auto *...out) {
        if (h.queue.empty()) return STATUS_NO_MESSAGE;
        const auto m = std::move(h.queue.front());
        h.queue.pop_front();
        *id = static_cast<std::int32_t>(m.id);
        std::ranges::copy(m.data, static_cast<std::uint8_t *>(data));
        const std::array values{
            static_cast<std::uint32_t>(m.data.size()),
            m.flags,
            m.time / h.scale,
        };
        std::size_t i = 0;
        ((*out = values.at(i++)), ...);
        return 0;
    }

    void add_lifecycle(API &api) const {
        api.enumerate = [state = this->state](int *count) {
            const std::lock_guard lock(state->mu);
            *count = static_cast<int>(state->channels.size());
            return state->enumerate;
        };
        api.channel_data = [state = this->state](
                               const int number,
                               const int item,
                               void *out,
                               std::size_t
                           ) {
            const std::lock_guard lock(state->mu);
            if (std::cmp_greater_equal(number, state->channels.size()))
                return STATUS_NO_CARD;
            return Fake::item(*state, state->channels.at(number), item, out);
        };
        api.handle_data = this->on_handle<int, void *, std::size_t>(
            [state = this->state.get()](
                const Open &h,
                const int item,
                void *out,
                std::size_t
            ) { return Fake::item(*state, h.channel, item, out); }
        );
        api.open = [state = this->state](const int number, const int flags) -> Handle {
            const std::lock_guard lock(state->mu);
            if (std::cmp_greater_equal(number, state->channels.size()))
                return STATUS_NO_CARD;
            const auto &c = state->channels.at(number);
            const bool fd = (flags & OPEN_CAN_FD) != 0;
            bool open = false;
            bool held = false;
            for (const auto &h: std::views::values(state->handles)) {
                if (h.channel != c) continue;
                open = true;
                held = held || h.owner;
            }
            if (c->exclusive) return STATUS_NO_CHANNELS;
            if (held && (flags & OPEN_REQUIRE_INIT_ACCESS) != 0)
                return STATUS_NO_ACCESS;
            if (!open) c->fd = fd;
            state->handles[state->next] = {
                .channel = c,
                .owner = (flags & OPEN_NO_INIT_ACCESS) == 0,
                .fd = fd,
            };
            return state->next++;
        };
        // A handle closes after its adapter leaves the host too.
        api.close = [state = this->state](const Handle handle) {
            const std::lock_guard lock(state->mu);
            return state->handles.erase(handle) == 1 ? 0 : STATUS_PARAM;
        };
        // A handle reads an active controller after it goes on the bus.
        api.bus_on = this->on_handle<>([state = this->state.get()](Open &h) {
            if (!state->on_bus(h.channel)) {
                h.channel->chip = 0;
                h.channel->starts++;
            }
            h.on_bus = true;
            h.chip = 0;
            return 0;
        });
        api.bus_off = this->on_handle<>([](Open &h) {
            h.on_bus = false;
            return 0;
        });
        api.control = this->on_handle<std::uint32_t, void *, std::uint32_t>(
            [state = this->state.get()](
                Open &h,
                const std::uint32_t code,
                const void *value,
                std::uint32_t
            ) {
                if (const auto it = state->controls.find(code);
                    it != state->controls.end())
                    return it->second;
                std::uint32_t number = 0;
                if (value != nullptr) std::memcpy(&number, value, sizeof(number));
                if (code == CONTROL_FLUSH_SENDS) h.channel->flushes++;
                if (code == CONTROL_QUEUE_SIZE) h.capacity = number;
                if (code == CONTROL_TIMER_SCALE) h.scale = number;
                return 0;
            }
        );
    }

    void add_settings(API &api) const {
        static const std::map<std::int32_t, std::int32_t> PRESETS{
            {-9, 10'000},
            {-7, 50'000},
            {-5, 100'000},
            {-4, 125'000},
            {-3, 250'000},
            {-2, 500'000},
            {-1, 1'000'000},
        };
        static const std::map<std::int32_t, std::int32_t> FD_PRESETS{
            {-1000, 500'000},
            {-1001, 1'000'000},
            {-1002, 2'000'000},
            {-1003, 4'000'000},
            {-1005, 8'000'000},
        };
        using U = std::uint32_t;
        // A handle without init access gets 0, and changes nothing.
        api.set_bus_params = this->on_handle<std::int32_t, U, U, U, U, U>(
            [](const Open &h, const std::int32_t bitrate, U, U, U, U, U) {
                const auto &presets = h.fd ? FD_PRESETS : PRESETS;
                const auto preset = presets.find(bitrate);
                if (preset == presets.end()) return STATUS_PARAM;
                if (h.owner) h.channel->bitrate = preset->second;
                return 0;
            }
        );
        api.set_bitrate = this->on_handle<std::int32_t>([](const Open &h,
                                                           const std::int32_t bitrate) {
            if (bitrate < 1'000 || bitrate > 1'000'000) return STATUS_PARAM;
            if (h.owner) h.channel->bitrate = h.channel->rounded.value_or(bitrate);
            return 0;
        });
        api.set_bus_params_fd = this->on_handle<std::int32_t, U, U, U>(
            [](const Open &h,
               const std::int32_t bitrate,
               const U before,
               const U after,
               U) {
                const auto preset = FD_PRESETS.find(bitrate);
                if (!h.fd || (preset == FD_PRESETS.end() && before == 0))
                    return STATUS_PARAM;
                if (!h.owner) return 0;
                h.channel->data_bitrate = preset == FD_PRESETS.end() ? bitrate
                                                                     : preset->second;
                h.channel->timing = {before, after};
                return 0;
            }
        );
        api.get_bus_params = this->on_handle<std::int32_t *, U *, U *, U *, U *, U *>(
            [](const Open &h, std::int32_t *bitrate, auto *...) {
                *bitrate = h.channel->bitrate;
                return 0;
            }
        );
        api.get_bus_params_fd = this->on_handle<std::int32_t *, U *, U *, U *>(
            [](const Open &h, std::int32_t *bitrate, auto *...) {
                *bitrate = h.channel->data_bitrate;
                return 0;
            }
        );
        api.set_mode = this->on_handle<U>([](const Open &h, const U mode) {
            if (h.owner) h.channel->mode = mode;
            return 0;
        });
        api.get_mode = this->on_handle<U *>([](const Open &h, U *mode) {
            *mode = h.channel->mode;
            return 0;
        });
        api.set_filter = this->on_handle<U, U, int>(
            [](Open &h, const U code, const U mask, const int extended) {
                h.filters.at(extended) = {code, mask};
                return 0;
            }
        );
    }

    void add_traffic(API &api) const {
        using U = std::uint32_t;
        api.read = this->on_handle<std::int32_t *, void *, U *, U *, U *>(
            [](Open &h, std::int32_t *id, void *data, auto *...out) {
                return Fake::read(h, id, data, out...);
            }
        );
        api.read_wait = [state = this->state](
                            const Handle handle,
                            std::int32_t *id,
                            void *data,
                            U *length,
                            U *flags,
                            U *time,
                            const U timeout
                        ) -> Status {
            std::unique_lock lock(state->mu);
            const auto it = state->handles.find(handle);
            if (it == state->handles.end()) return STATUS_PARAM;
            auto &h = it->second;
            state->cv.wait_for(lock, std::chrono::milliseconds(timeout), [&state, &h] {
                return !h.queue.empty() || !state->present(h.channel);
            });
            if (!state->present(h.channel)) return STATUS_NO_CARD;
            return Fake::read(h, id, data, length, flags, time);
        };
        api.write = [state = this->state](
                        const Handle handle,
                        const std::int32_t id,
                        const void *data,
                        const U length,
                        const U flags
                    ) -> Status {
            const std::lock_guard lock(state->mu);
            const auto it = state->handles.find(handle);
            if (it == state->handles.end() || !it->second.on_bus) return STATUS_PARAM;
            const bool fd = (flags & MESSAGE_FD) != 0;
            if (fd && !it->second.fd) return STATUS_PARAM;
            const auto &c = it->second.channel;
            if (!state->present(c)) return STATUS_NO_CARD;
            if (c->full) return STATUS_QUEUE_FULL;
            if (fd && !c->fd) return 0;
            const auto *bytes = static_cast<const std::uint8_t *>(data);
            const Message m{
                .id = static_cast<U>(id),
                .data = {bytes, bytes + length},
                .flags = flags,
            };
            c->sent.push_back(m);
            state->deliver(c, m, handle);
            return 0;
        };
    }

    void add_health(API &api) const {
        using U = std::uint32_t;
        api.request_chip_status = this->on_handle<>([](Open &h) {
            h.chip = h.channel->chip;
            return 0;
        });
        api.read_status = this->on_handle<U *>([](const Open &h, U *flags) {
            *flags = h.chip;
            return 0;
        });
        api.read_error_counters = this->on_handle<U *, U *, U *>(
            [](const Open &h, U *tx, U *rx, U *overruns) {
                *tx = h.channel->tx_errors;
                *rx = h.channel->rx_errors;
                *overruns = 0;
                return 0;
            }
        );
        api.request_statistics = this->on_handle<>([](Open &h) {
            h.bus_load = h.channel->bus_load;
            return 0;
        });
        api.get_statistics = this->on_handle<Statistics *, std::size_t>(
            [](const Open &h, Statistics *out, std::size_t) {
                if (!h.bus_load.has_value()) return STATUS_PARAM;
                *out = {.bus_load = *h.bus_load};
                return 0;
            }
        );
        const auto notify = this->on_handle<Notify, void *, U>(
            [](Open &h, const Notify fn, void *context, const U events) {
                h.notify = fn;
                h.context = context;
                h.events = fn == nullptr ? 0 : events;
                return 0;
            }
        );
        api.set_notify = [state = this->state, notify](
                             const Handle handle,
                             const Notify fn,
                             void *context,
                             const U events
                         ) {
            const std::lock_guard lock(state->notifying);
            return notify(handle, fn, context, events);
        };
        api.error_text = [](const Status status, char *out, const U size) {
            const auto text = "CANlib text " + std::to_string(status);
            if (text.size() >= size) return STATUS_PARAM;
            std::memcpy(out, text.c_str(), text.size() + 1);
            return 0;
        };
    }

public:
    /// @returns the functions of this CANlib.
    [[nodiscard]] std::shared_ptr<API> api() const {
        auto api = std::make_shared<API>();
        this->add_lifecycle(*api);
        this->add_settings(*api);
        this->add_traffic(*api);
        this->add_health(*api);
        return api;
    }

    /// @brief plugs in c, whose CANlib number is at, or the last one when at is
    /// nothing.
    /// @returns c, to give to the other calls.
    std::shared_ptr<Channel>
    add(Channel c, const std::optional<std::size_t> at = std::nullopt) {
        auto channel = std::make_shared<Channel>(std::move(c));
        const std::lock_guard lock(this->state->mu);
        auto &channels = this->state->channels;
        channels.insert(
            channels.begin() +
                static_cast<std::ptrdiff_t>(at.value_or(channels.size())),
            channel
        );
        return channel;
    }

    /// @brief unplugs c. The next call on each of its handles fails.
    void remove(const std::shared_ptr<Channel> &c) const {
        {
            const std::lock_guard lock(this->state->mu);
            std::erase(this->state->channels, c);
        }
        this->state->cv.notify_all();
    }

    /// @brief changes c with fn, apart from the calls on its handles.
    void edit(
        const std::shared_ptr<Channel> &c,
        const std::function<void(Channel &)> &fn
    ) const {
        const std::lock_guard lock(this->state->mu);
        fn(*c);
    }

    /// @brief Call is a call of CANlib to the callback of a handle.
    struct Call {
        Handle handle = -1;
        Notify fn = nullptr;
        void *context = nullptr;

        void operator()() const {
            this->fn(this->handle, this->context, NOTIFY_STATUS);
        }
    };

private:
    /// @brief gives chip to each handle of c on the bus. Requires the mu of state.
    /// @returns the call to each handle that asked for NOTIFY_STATUS.
    [[nodiscard]] std::vector<Call>
    tell(const std::shared_ptr<Channel> &c, const std::uint32_t chip) const {
        std::vector<Call> calls;
        for (auto &[handle, h]: this->state->handles) {
            if (h.channel != c || !h.on_bus) continue;
            h.chip = chip;
            if ((h.events & NOTIFY_STATUS) != 0)
                calls.push_back(
                    {.handle = handle, .fn = h.notify, .context = h.context}
                );
        }
        return calls;
    }

public:
    /// @brief puts the controller of c in the state of the CHIP_ flags chip, as the
    /// adapter reports it on its own: each handle of c on the bus reads chip.
    /// @returns the call to each handle that asked for NOTIFY_STATUS, for the spec to
    /// make later, as CANlib on Windows can after the handle stops its callback.
    [[nodiscard]] std::vector<Call>
    late_change(const std::shared_ptr<Channel> &c, const std::uint32_t chip) const {
        const std::lock_guard lock(this->state->mu);
        c->chip = chip;
        return this->tell(c, chip);
    }

    /// @brief does late_change, then makes its calls on this thread.
    void change(const std::shared_ptr<Channel> &c, const std::uint32_t chip) const {
        const std::lock_guard calling(this->state->notifying);
        for (const auto &call: this->late_change(c, chip))
            call();
    }

    /// @brief makes the adapter report chip to each handle of c on the bus, and calls
    /// back, while the controller keeps its state, as a Leaf can after a bus-off. The
    /// next request for the state gives the state of the controller.
    void report(const std::shared_ptr<Channel> &c, const std::uint32_t chip) const {
        const std::lock_guard calling(this->state->notifying);
        std::vector<Call> calls;
        {
            const std::lock_guard lock(this->state->mu);
            calls = this->tell(c, chip);
        }
        for (const auto &call: calls)
            call();
    }

    /// @returns the number of calls on a handle that was not open.
    [[nodiscard]] std::size_t calls_on_closed() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->closed;
    }

    /// @returns whether a handle of c is on the bus.
    [[nodiscard]] bool on_bus(const std::shared_ptr<Channel> &c) const {
        const std::lock_guard lock(this->state->mu);
        return this->state->on_bus(c);
    }

    /// @returns c now.
    [[nodiscard]] Channel get(const std::shared_ptr<Channel> &c) const {
        const std::lock_guard lock(this->state->mu);
        return *c;
    }

    /// @brief puts m on the bus of c, as another node does.
    void receive(const std::shared_ptr<Channel> &c, const Message &m) const {
        const std::lock_guard lock(this->state->mu);
        this->state->deliver(c, m);
    }

    /// @returns the number of handles that are open.
    [[nodiscard]] std::size_t handles() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->handles.size();
    }

    /// @brief makes each later enumeration give status.
    void fail_enumerate(const Status status) const {
        const std::lock_guard lock(this->state->mu);
        this->state->enumerate = status;
    }

    /// @brief makes each later call that sets code on a handle give status.
    void fail_control(const std::uint32_t code, const Status status) const {
        const std::lock_guard lock(this->state->mu);
        this->state->controls[code] = status;
    }
};
}
