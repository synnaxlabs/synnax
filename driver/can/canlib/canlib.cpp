// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <initializer_list>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <ranges>
#include <string>
#include <thread>
#include <tuple>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/lib/lazy.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/adapter.h"
#include "driver/can/canlib/api.h"
#include "driver/can/canlib/canlib.h"
#include "driver/can/frame.h"
#include "driver/can/port.h"
#include "driver/can/timing.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"

namespace driver::can::canlib {
namespace {
/// @brief CLOSED is a handle that is not open.
constexpr Handle CLOSED = -1;

/// @brief BITRATES are the bitrates with a timing of CANlib on a classic channel.
const std::map<std::uint32_t, std::int32_t> BITRATES{
    {10'000, -9},
    {50'000, -7},
    {100'000, -5},
    {125'000, -4},
    {250'000, -3},
    {500'000, -2},
    {1'000'000, -1},
};

/// @brief FD_BITRATES are the bitrates with a timing of CANlib on a CAN FD channel, for
/// both phases, with the sample point at 80%.
const std::map<std::uint32_t, std::int32_t> FD_BITRATES{
    {500'000, -1000},
    {1'000'000, -1001},
    {2'000'000, -1002},
    {4'000'000, -1003},
    {8'000'000, -1005},
};

/// @brief DATA_LIMITS gives 8 to 40 quanta to a bit of the data phase, on the clock of
/// the Kvaser adapters with CAN FD.
constexpr TimingLimits DATA_LIMITS{
    .clock = 80'000'000,
    .before_min = 6,
    .before_max = 31,
    .after_max = 8,
    .jump_max = 8,
    .prescaler_max = 1'024,
};

/// @returns true when status says that an adapter does not have a function.
bool unsupported(const Status status) {
    return status == STATUS_NOT_SUPPORTED || status == STATUS_NOT_IMPLEMENTED;
}

/// @brief Acceptance is an acceptance filter of CANlib. It passes an identifier that
/// equals code in the bits of mask.
struct Acceptance {
    std::uint32_t code = 0;
    std::uint32_t mask = 0;
};

/// @returns the narrowest filter that passes each identifier that one of filters
/// selects, for 29-bit identifiers when extended is true and 11-bit ones otherwise. It
/// can pass more. With no filters, it passes one identifier.
Acceptance cover(const std::vector<Filter> &filters, const bool extended) {
    const auto bits = extended ? EXTENDED_MASK : STANDARD_MASK;
    std::optional<std::uint32_t> code;
    auto mask = bits;
    for (const auto &f: filters) {
        if ((f.mask & EXTENDED_FLAG) != 0 && ((f.id & EXTENDED_FLAG) != 0) != extended)
            continue;
        if (!code.has_value()) code = f.id;
        mask &= f.mask & ~(*code ^ f.id);
    }
    return {.code = code.value_or(bits) & mask, .mask = mask};
}

/// @returns the state of a controller with the CHIP_ flags flags.
ErrorState state_of(const std::uint32_t flags) {
    if ((flags & CHIP_BUS_OFF) != 0) return ErrorState::BUS_OFF;
    if ((flags & CHIP_ERROR_PASSIVE) != 0) return ErrorState::PASSIVE;
    if ((flags & CHIP_ERROR_WARNING) != 0) return ErrorState::WARNING;
    return ErrorState::ACTIVE;
}

/// @returns the EAN in bytes, in the layout of ITEM_EAN, as a label shows it.
std::string ean_of(const std::array<std::uint8_t, 8> &bytes) {
    std::string digits;
    for (const auto byte: std::views::reverse(bytes)) {
        digits += static_cast<char>('0' + (byte >> 4));
        digits += static_cast<char>('0' + (byte & 0xF));
    }
    // An EAN has 13 digits.
    digits.erase(0, 3);
    return digits.substr(0, 2) + "-" + digits.substr(2, 5) + "-" + digits.substr(7, 5) +
           "-" + digits.substr(12);
}

/// @brief Channel is a channel of CANlib, whose number holds until the next
/// enumeration.
struct Channel {
    int number = 0;
    synnax::can::bus::KvaserAdapter adapter;
    std::string product;
    std::uint32_t capabilities = 0;
};

/// @brief sets the value that code of CANlib controls on handle.
Status control(
    const API &api,
    const Handle handle,
    const std::uint32_t code,
    std::uint32_t value
) {
    return api.control(handle, code, &value, sizeof(value));
}

/// @brief Watches keeps the worst state of the controller that CANlib reports to each
/// watched handle between two takes. CANlib calls back on a thread of its own, and on
/// Windows it does not say that it waits for a call that runs when the callback stops.
/// So the context of each call is the Watches, which lives as long as the library, and
/// a call for a handle that is no longer watched does nothing.
class Watches {
    const API &api;
    std::mutex mu;
    std::map<Handle, ErrorState> seen;

    static void changed(const Handle handle, void *context, std::uint32_t) {
        static_cast<Watches *>(context)->hear(handle);
    }

    /// @brief keeps the state of the controller of handle while it is watched. Holds
    /// mu through the read, so that stop returns only after it.
    void hear(const Handle handle) {
        const std::lock_guard lock(this->mu);
        const auto it = this->seen.find(handle);
        if (it == this->seen.end()) return;
        std::uint32_t flags = 0;
        if (this->api.read_status(handle, &flags) < 0) return;
        it->second = std::max(it->second, state_of(flags));
    }

public:
    explicit Watches(const API &api): api(api) {}

    /// @brief makes CANlib call back at each change of the state of the controller of
    /// handle.
    /// @returns the Status of CANlib.
    Status start(const Handle handle) {
        {
            const std::lock_guard lock(this->mu);
            this->seen[handle] = ErrorState::ACTIVE;
        }
        return this->api.set_notify(handle, &Watches::changed, this, NOTIFY_STATUS);
    }

    /// @brief stops the calls for handle and forgets its state. A later call does not
    /// use handle, so the caller can close it.
    void stop(const Handle handle) {
        // Not under mu, which a call that runs holds: CANlib on Linux waits for it.
        this->api.set_notify(handle, nullptr, nullptr, 0);
        const std::lock_guard lock(this->mu);
        this->seen.erase(handle);
    }

    /// @returns the worst state that handle heard since the last take.
    ErrorState take(const Handle handle) {
        const std::lock_guard lock(this->mu);
        const auto it = this->seen.find(handle);
        if (it == this->seen.end()) return ErrorState::ACTIVE;
        return std::exchange(it->second, ErrorState::ACTIVE);
    }
};
}

/// @brief Host finds the channels of the Kvaser adapters on the host.
class Host {
    /// @returns channel number, or nothing when its adapter left the host.
    [[nodiscard]] std::optional<Channel> channel(const int number) const {
        std::array<std::uint8_t, 8> ean{};
        std::uint64_t serial = 0;
        std::uint32_t on_adapter = 0;
        std::uint32_t capabilities = 0;
        std::array<char, 256> product{};
        for (const auto &[item, out, size]:
             std::initializer_list<std::tuple<int, void *, std::size_t>>{
                 {ITEM_EAN, ean.data(), ean.size()},
                 {ITEM_SERIAL, &serial, sizeof(serial)},
                 {ITEM_NUMBER, &on_adapter, sizeof(on_adapter)},
                 {ITEM_CAPABILITIES, &capabilities, sizeof(capabilities)},
                 {ITEM_PRODUCT, product.data(), product.size() - 1},
             })
            if (this->api->channel_data(number, item, out, size) < 0)
                return std::nullopt;
        return Channel{
            .number = number,
            .adapter =
                {
                    .ean = ean_of(ean),
                    .serial = serial,
                    .interface = static_cast<std::uint8_t>(on_adapter),
                },
            .product = product.data(),
            .capabilities = capabilities,
        };
    }

public:
    const std::shared_ptr<API> api;
    /// @brief mu keeps the channel numbers while a caller uses them, because each
    /// enumeration can change them.
    std::mutex mu;
    /// @brief watches keeps the states that CANlib reports to the ports.
    Watches watches;

    explicit Host(std::shared_ptr<API> api): api(std::move(api)), watches(*this->api) {}

    /// @returns the text of CANlib for status.
    [[nodiscard]] std::string text(const Status status) const {
        std::array<char, 256> out{};
        if (this->api->error_text(status, out.data(), out.size() - 1) < 0 ||
            out[0] == '\0')
            return "CANlib error " + std::to_string(status);
        return out.data();
    }

    /// @brief lists the channels, in the order of CANlib. The caller holds mu.
    /// @returns transport::CRITICAL_ERROR when CANlib cannot list them.
    [[nodiscard]] std::pair<std::vector<Channel>, x::errors::Error> channels() const {
        int count = 0;
        if (const auto status = this->api->enumerate(&count); status < 0)
            return {
                {},
                x::errors::Error(
                    transport::CRITICAL_ERROR,
                    "Kvaser CANlib failed to list its channels: " + this->text(status)
                ),
            };
        std::vector<Channel> found;
        for (int i = 0; i < count; i++)
            if (auto c = this->channel(i); c.has_value()) found.push_back(*c);
        return {std::move(found), x::errors::NIL};
    }

    /// @brief finds the channel of adapter. The caller holds mu.
    /// @returns MISSING_ERROR when the host has no such channel, and
    /// transport::CONFIG_ERROR when it has more than one.
    [[nodiscard]] std::pair<Channel, x::errors::Error>
    find(const synnax::can::bus::KvaserAdapter &adapter) const {
        auto [found, err] = this->channels();
        if (err) return {{}, err};
        std::erase_if(found, [&adapter](const Channel &c) {
            return c.adapter.ean != adapter.ean || c.adapter.serial != adapter.serial ||
                   c.adapter.interface != adapter.interface;
        });
        if (const auto count_err = check_found(found.size(), adapter))
            return {{}, count_err};
        return {std::move(found.front()), x::errors::NIL};
    }
};

namespace {
/// @brief ChannelPort is an open channel of CANlib. One handle reads and another sends,
/// because CANlib gives the frames that a handle sends to the other handles of the
/// channel. A third handle hears each change of the state of the controller, because
/// an adapter can leave the bus and come back between two requests for its state. A
/// Kvaser adapter ends a bus-off by itself, so the port takes its handles off the bus
/// when it reads one, and the restart of the session puts them on again.
class ChannelPort final : public can::Port {
    const std::shared_ptr<Host> host;
    const API &api;
    const synnax::can::bus::KvaserAdapter adapter;
    const std::string name;
    const std::uint32_t capabilities;
    const transport::Clock now;

    /// @brief rx also sets the bitrate and the mode, unless another program does.
    Handle rx = CLOSED;
    bool owner = false;
    /// @brief tx_mu keeps a restart apart from a send.
    std::mutex tx_mu;
    Handle tx = CLOSED;
    /// @brief watch is the handle that the callback of CANlib reads, on a thread of
    /// CANlib. Other calls use it only while the callback is off.
    Handle watch = CLOSED;

    std::vector<Filter> filters;
    /// @brief time is the time of the last frame on the clock of the adapter, in
    /// microseconds. CANlib gives its low 32 bits.
    std::int64_t time = 0;
    Health health;
    std::chrono::steady_clock::time_point next_state;
    /// @brief confirm_at is when the port gives a better state that the adapter
    /// reported, after it asked the adapter for the state again. It is nothing while no
    /// better state waits.
    std::optional<std::chrono::steady_clock::time_point> confirm_at;
    std::chrono::steady_clock::time_point next_statistics;
    /// @brief measured is true once the adapter was asked for its statistics.
    bool measured = false;
    /// @brief parked is true while the port keeps the controller off the bus after a
    /// bus-off, until a restart.
    bool parked = false;

    /// @returns why the channel cannot use bitrate, which it runs at actual.
    [[nodiscard]] x::errors::Error mismatch(
        const std::string &bitrate,
        const std::uint32_t wanted,
        const std::int32_t actual
    ) const {
        const auto fix = " bit/s. Change the " + bitrate + " of the bus";
        if (this->owner)
            return x::errors::Error(
                transport::CONFIG_ERROR,
                "Interface " + this->name + " runs at " + std::to_string(actual) +
                    " bit/s when the Driver asks for " + std::to_string(wanted) + fix +
                    "."
            );
        return x::errors::Error(
            transport::CONFIG_ERROR,
            "Another program runs " + this->name + " at " + std::to_string(actual) +
                " bit/s, but the bus sets " + std::to_string(wanted) + fix +
                ", or close the other program."
        );
    }

    /// @brief sets the bitrates and the mode of bus.
    [[nodiscard]] x::errors::Error apply(const synnax::can::bus::Bus &bus) const {
        const auto refused = [this](const std::uint32_t bitrate, const Status status) {
            return this->failed(
                "set the bitrate to " + std::to_string(bitrate) + " bit/s",
                status,
                transport::CONFIG_ERROR
            );
        };
        const auto &presets = bus.fd.has_value() ? FD_BITRATES : BITRATES;
        const auto preset = presets.find(bus.bitrate);
        const auto start = preset == presets.end() ? presets.at(500'000)
                                                   : preset->second;
        auto status = this->api.set_bus_params(this->rx, start, 0, 0, 0, 0, 0);
        if (status >= 0 && preset == presets.end())
            status = this->api.set_bitrate(
                this->rx,
                static_cast<std::int32_t>(bus.bitrate)
            );
        if (status < 0) return refused(bus.bitrate, status);
        if (bus.fd.has_value()) {
            const auto bitrate = bus.fd->data_bitrate;
            if (const auto data = FD_BITRATES.find(bitrate); data != FD_BITRATES.end())
                status = this->api.set_bus_params_fd(this->rx, data->second, 0, 0, 0);
            else if (
                const auto t = bit_timing(DATA_LIMITS, bitrate, FD_SAMPLE_POINT);
                t.has_value()
            )
                status = this->api.set_bus_params_fd(
                    this->rx,
                    static_cast<std::int32_t>(bitrate),
                    t->before,
                    t->after,
                    t->jump
                );
            else
                return unreachable_data_bitrate(this->name, bitrate);
            if (status < 0) return refused(bitrate, status);
        }
        status = this->api.set_mode(
            this->rx,
            bus.listen_only ? MODE_SILENT : MODE_NORMAL
        );
        if (status < 0) return this->failed("set its mode", status);
        return x::errors::NIL;
    }

    /// @returns transport::CONFIG_ERROR when the channel does not run with the settings
    /// of bus.
    [[nodiscard]] x::errors::Error check(const synnax::can::bus::Bus &bus) const {
        std::int32_t bitrate = 0;
        std::uint32_t before = 0;
        std::uint32_t after = 0;
        std::uint32_t jump = 0;
        std::uint32_t samples = 0;
        std::uint32_t sync = 0;
        auto status = this->api.get_bus_params(
            this->rx,
            &bitrate,
            &before,
            &after,
            &jump,
            &samples,
            &sync
        );
        if (status < 0) return this->failed("read its bitrate", status);
        if (!reaches(bitrate, bus.bitrate))
            return this->mismatch("bitrate", bus.bitrate, bitrate);
        if (bus.fd.has_value()) {
            std::uint32_t flags = 0;
            status = this->api.handle_data(this->rx, ITEM_FLAGS, &flags, sizeof(flags));
            if (status < 0) return this->failed("read its flags", status);
            // CANlib still gives a data bitrate, and takes the frames that it loses.
            if ((flags & FLAG_CAN_FD) == 0)
                return x::errors::Error(
                    transport::CONFIG_ERROR,
                    "Another program has " + this->name +
                        " open without CAN FD, but the bus uses CAN FD. Turn off CAN "
                        "FD on the bus, or close the other program."
                );
            status = this->api
                         .get_bus_params_fd(this->rx, &bitrate, &before, &after, &jump);
            if (status < 0) return this->failed("read its data bitrate", status);
            if (!reaches(bitrate, bus.fd->data_bitrate))
                return this->mismatch("data bitrate", bus.fd->data_bitrate, bitrate);
        }
        std::uint32_t mode = 0;
        status = this->api.get_mode(this->rx, &mode);
        if (status < 0) return this->failed("read its mode", status);
        if (const bool silent = mode == MODE_SILENT; silent != bus.listen_only)
            return x::errors::Error(
                transport::CONFIG_ERROR,
                silent ? "Another program has " + this->name +
                             " open in listen-only mode, so the Driver cannot send or "
                             "acknowledge frames. Make the bus listen-only, or close "
                             "the other program."
                       : "Another program has " + this->name +
                             " open and acknowledges frames, but the bus is "
                             "listen-only. Turn off listen-only on the bus, or close "
                             "the other program."
            );
        return x::errors::NIL;
    }

    /// @brief adds the message of a read to batch.
    void take(
        const std::int32_t id,
        const std::array<std::uint8_t, MAX_FD_LENGTH> &data,
        const std::uint32_t length,
        const std::uint32_t flags,
        const std::uint32_t at,
        Batch &batch
    ) {
        // A full queue of the handle sets both flags.
        if ((flags & MESSAGE_SOFTWARE_OVERRUN) != 0)
            batch.dropped++;
        else if ((flags & MESSAGE_HARDWARE_OVERRUN) != 0)
            batch.overruns++;
        if ((flags & MESSAGE_ERROR_FRAME) != 0) {
            batch.error_frames++;
            return;
        }
        this->time += static_cast<std::int32_t>(
            at - static_cast<std::uint32_t>(this->time)
        );
        Frame f{
            .id = static_cast<std::uint32_t>(id),
            .extended = (flags & MESSAGE_EXTENDED) != 0,
            .fd = (flags & MESSAGE_FD) != 0,
            .bitrate_switched = (flags & MESSAGE_BITRATE_SWITCH) != 0,
            .remote = (flags & MESSAGE_REMOTE) != 0,
            .time = x::telem::Timestamp::now(),
            .adapter_time = x::telem::Timestamp(0) + this->time * x::telem::MICROSECOND,
        };
        const auto longest = f.fd ? MAX_FD_LENGTH : MAX_CLASSIC_LENGTH;
        f.length = static_cast<std::uint8_t>(std::min<std::size_t>(length, longest));
        std::copy_n(data.begin(), f.length, f.data.begin());
        if (selects(this->filters, f)) batch.frames.push_back(f);
    }

    /// @brief reads the messages of rx into batch.
    x::errors::Error fill(Batch &batch, const x::telem::TimeSpan timeout) {
        const auto wait = std::chrono::ceil<std::chrono::milliseconds>(
            timeout.chrono()
        );
        for (std::size_t i = 0; i < BATCH_SIZE; i++) {
            std::int32_t id = 0;
            std::array<std::uint8_t, MAX_FD_LENGTH> data{};
            std::uint32_t length = 0;
            std::uint32_t flags = 0;
            std::uint32_t at = 0;
            const auto status = i == 0 ? this->api.read_wait(
                                             this->rx,
                                             &id,
                                             data.data(),
                                             &length,
                                             &flags,
                                             &at,
                                             static_cast<std::uint32_t>(wait.count())
                                         )
                                       : this->api.read(
                                             this->rx,
                                             &id,
                                             data.data(),
                                             &length,
                                             &flags,
                                             &at
                                         );
            if (status == STATUS_NO_MESSAGE) return x::errors::NIL;
            if (status < 0) return this->failed("read a frame", status);
            this->take(id, data, length, flags, at, batch);
        }
        return x::errors::NIL;
    }

    /// @brief makes the port hear each change of the state of the controller.
    [[nodiscard]] x::errors::Error listen() {
        const auto status = this->host->watches.start(this->watch);
        if (status < 0 && !unsupported(status))
            return this->failed("watch its state", status);
        return x::errors::NIL;
    }

    /// @brief stops the port from hearing the state of the controller, and forgets the
    /// states that it heard.
    void unlisten() {
        if (this->watch >= 0) this->host->watches.stop(this->watch);
    }

    /// @brief takes each handle off the bus, so that the controller stays off it until
    /// a restart. Puts them on again when another program keeps the controller on the
    /// bus.
    [[nodiscard]] x::errors::Error park() {
        this->unlisten();
        std::lock_guard lock(this->tx_mu);
        for (const auto handle: {this->tx, this->rx, this->watch})
            if (const auto status = this->api.bus_off(handle); status < 0)
                return this->failed("take it off the bus", status);
        std::uint32_t flags = 0;
        const auto
            status = this->api.handle_data(this->rx, ITEM_FLAGS, &flags, sizeof(flags));
        if (status < 0 || (flags & FLAG_ON_BUS) == 0) {
            this->parked = true;
            return x::errors::NIL;
        }
        for (const auto handle: {this->rx, this->tx, this->watch})
            if (const auto on = this->api.bus_on(handle); on < 0)
                return this->failed("put it on the bus", on);
        return this->listen();
    }

    /// @brief sets the state of the controller to state, which the adapter reported at
    /// at. A better state waits until each answer for CONFIRM_WAIT gives it.
    [[nodiscard]] x::errors::Error
    settle(const ErrorState state, const std::chrono::steady_clock::time_point at) {
        if (state < this->health.state) {
            if (!this->confirm_at.has_value()) {
                this->confirm_at = at + CONFIRM_WAIT.chrono();
                this->next_state = at + CONFIRM_PERIOD.chrono();
                const auto status = this->api.request_chip_status(this->rx);
                if (status < 0 && !unsupported(status))
                    return this->failed("ask for its state", status);
                return x::errors::NIL;
            }
            if (at < *this->confirm_at) return x::errors::NIL;
        }
        this->health.state = state;
        this->confirm_at.reset();
        return x::errors::NIL;
    }

    /// @brief takes the health of the controller, and asks the adapter for the next
    /// one when it is due.
    x::errors::Error poll() {
        if (this->parked) return x::errors::NIL;
        const auto at = this->now();
        if (at >= this->next_state) {
            const auto period = this->confirm_at.has_value() ? CONFIRM_PERIOD
                                                             : STATE_PERIOD;
            this->next_state = at + period.chrono();
            const auto status = this->api.request_chip_status(this->rx);
            if (status < 0 && !unsupported(status))
                return this->failed("ask for its state", status);
        }
        std::uint32_t flags = 0;
        if (const auto status = this->api.read_status(this->rx, &flags); status < 0)
            return this->failed("read its state", status);
        const auto state = std::max(
            state_of(flags),
            this->host->watches.take(this->watch)
        );
        if (const auto err = this->settle(state, at)) return err;
        if (this->health.state == ErrorState::BUS_OFF) return this->park();
        if ((this->capabilities & CAP_ERROR_COUNTERS) != 0) {
            std::uint32_t sent = 0;
            std::uint32_t received = 0;
            std::uint32_t overruns = 0;
            const auto status = this->api.read_error_counters(
                this->rx,
                &sent,
                &received,
                &overruns
            );
            if (status < 0) return this->failed("read its error counters", status);
            this->health.errors = ErrorCounters{
                .tx = static_cast<std::uint16_t>(sent),
                .rx = static_cast<std::uint16_t>(received),
            };
        }
        if ((this->capabilities & CAP_BUS_STATISTICS) == 0 ||
            at < this->next_statistics)
            return x::errors::NIL;
        this->next_statistics = at + STATISTICS_PERIOD.chrono();
        if (this->measured) {
            Statistics s;
            const auto status = this->api.get_statistics(this->rx, &s, sizeof(s));
            if (status < 0) return this->failed("read its bus load", status);
            this->health.bus_load = static_cast<std::uint8_t>(
                std::min((s.bus_load + 50) / 100, 100U)
            );
        }
        if (const auto status = this->api.request_statistics(this->rx); status < 0)
            return this->failed("ask for its bus load", status);
        this->measured = true;
        return x::errors::NIL;
    }

public:
    ChannelPort(
        std::shared_ptr<Host> host,
        const Channel &channel,
        transport::Clock now
    ):
        host(std::move(host)),
        api(*this->host->api),
        adapter(channel.adapter),
        name(describe(channel.adapter)),
        capabilities(channel.capabilities),
        now(std::move(now)),
        next_state(this->now()),
        next_statistics(this->now()) {}

    ~ChannelPort() override { this->close(); }

    /// @returns an error of type with the text of CANlib for status, after the port
    /// failed to do op, or MISSING_ERROR when the adapter left the host.
    [[nodiscard]] x::errors::Error failed(
        const std::string &op,
        const Status status,
        const x::errors::Error &type = transport::UNREACHABLE_ERROR
    ) const {
        std::lock_guard lock(this->host->mu);
        if (auto [_, err] = this->host->find(this->adapter); err.matches(MISSING_ERROR))
            return err;
        return x::errors::Error(
            type,
            "Interface " + this->name + ": failed to " + op + ": " +
                this->host->text(status)
        );
    }

    /// @brief opens the handles on channel number of CANlib, for CAN FD when fd is
    /// true.
    /// @returns the Status of the first open that fails.
    Status open(const int number, const bool fd) {
        const int flags = OPEN_ACCEPT_VIRTUAL | (fd ? OPEN_CAN_FD : 0);
        this->rx = this->api.open(number, flags | OPEN_REQUIRE_INIT_ACCESS);
        this->owner = this->rx >= 0;
        if (!this->owner)
            this->rx = this->api.open(number, flags | OPEN_NO_INIT_ACCESS);
        if (this->rx < 0) return this->rx;
        this->tx = this->api.open(number, flags | OPEN_NO_INIT_ACCESS);
        if (this->tx < 0) return this->tx;
        this->watch = this->api.open(number, flags | OPEN_NO_INIT_ACCESS);
        return std::min(this->watch, 0);
    }

    /// @brief puts the handles on the bus with the settings of bus, and makes the port
    /// read the frames that match one of filters.
    x::errors::Error
    start(const synnax::can::bus::Bus &bus, const std::vector<Filter> &filters) {
        if (this->owner)
            if (const auto err = this->apply(bus)) return err;
        if (const auto err = this->check(bus)) return err;
        for (const auto &[handle, code, value]: {
                 std::tuple{this->rx, CONTROL_TIMER_SCALE, 1U},
                 std::tuple{this->rx, CONTROL_QUEUE_SIZE, QUEUE_SIZE},
                 std::tuple{this->rx, CONTROL_RESET_CLOCK, 0U},
                 std::tuple{this->tx, CONTROL_RESET_CLOCK, 0U},
                 std::tuple{this->watch, CONTROL_RESET_CLOCK, 0U},
             })
            if (const auto status = control(this->api, handle, code, value); status < 0)
                return this->failed("set up", status);
        this->filters = filters;
        for (const auto handle: {this->rx, this->tx, this->watch}) {
            if (const auto err = this->accept(
                    handle,
                    handle == this->rx ? filters : std::vector<Filter>{}
                ))
                return err;
            if (const auto status = this->api.bus_on(handle); status < 0)
                return this->failed("go on the bus", status);
        }
        return this->listen();
    }

    /// @brief makes CANlib give handle only the frames that can match one of filters.
    [[nodiscard]] x::errors::Error
    accept(const Handle handle, const std::vector<Filter> &filters) const {
        for (const bool extended: {false, true}) {
            const auto [code, mask] = cover(filters, extended);
            const auto status = this->api.set_filter(
                handle,
                code,
                mask,
                static_cast<int>(extended)
            );
            if (status < 0)
                return this->failed("set its filters", status, transport::CONFIG_ERROR);
        }
        return x::errors::NIL;
    }

    x::errors::Error read(Batch &batch, const x::telem::TimeSpan timeout) override {
        batch.frames.clear();
        batch.dropped = 0;
        batch.overruns = 0;
        batch.error_frames = 0;
        auto err = this->fill(batch, timeout);
        if (!err) err = this->poll();
        batch.health = this->health;
        return err;
    }

    x::errors::Error
    write(const Frame &frame, const x::telem::TimeSpan timeout) override {
        auto data = frame.data;
        std::uint32_t flags = frame.extended ? MESSAGE_EXTENDED : MESSAGE_STANDARD;
        if (frame.remote) flags |= MESSAGE_REMOTE;
        if (frame.fd) flags |= MESSAGE_FD;
        if (frame.bitrate_switched) flags |= MESSAGE_BITRATE_SWITCH;
        const auto deadline = std::chrono::steady_clock::now() + timeout.chrono();
        while (true) {
            Status status = 0;
            {
                std::lock_guard lock(this->tx_mu);
                status = this->api.write(
                    this->tx,
                    static_cast<std::int32_t>(frame.id),
                    data.data(),
                    frame.length,
                    flags
                );
            }
            if (status >= 0) return x::errors::NIL;
            if (status != STATUS_QUEUE_FULL)
                return this->failed("send a frame", status);
            if (std::chrono::steady_clock::now() >= deadline)
                return queue_full(this->name);
            std::this_thread::sleep_for(std::chrono::milliseconds(1));
        }
    }

    x::errors::Error set_filters(const std::vector<Filter> &filters) override {
        this->filters = filters;
        return this->accept(this->rx, filters);
    }

    x::errors::Error restart() override {
        this->unlisten();
        auto err = this->restart_controller();
        if (const auto listen_err = this->listen(); !err) err = listen_err;
        return err;
    }

    /// @brief takes each handle off the bus and puts it on again, while the callback
    /// is off.
    [[nodiscard]] x::errors::Error restart_controller() {
        std::lock_guard lock(this->tx_mu);
        // The controller starts again when its last handle goes on the bus again.
        for (const auto handle: {this->tx, this->rx, this->watch})
            if (const auto status = this->api.bus_off(handle); status < 0)
                return this->failed("restart", status, transport::CONFIG_ERROR);
        std::uint32_t flags = 0;
        auto status = this->api
                          .handle_data(this->rx, ITEM_FLAGS, &flags, sizeof(flags));
        const bool held = status >= 0 && (flags & FLAG_ON_BUS) != 0;
        if (status >= 0 && !held)
            status = this->api.control(this->tx, CONTROL_FLUSH_SENDS, nullptr, 0);
        for (const auto handle: {this->rx, this->tx, this->watch})
            if (const auto on = this->api.bus_on(handle); on < 0) status = on;
        this->parked = false;
        if (status < 0) return this->failed("restart", status, transport::CONFIG_ERROR);
        if (held)
            return x::errors::Error(
                transport::CONFIG_ERROR,
                "The Driver cannot restart it while another program has it open. Close "
                "the other program."
            );
        this->health = {};
        this->confirm_at.reset();
        this->measured = false;
        return x::errors::NIL;
    }

    void close() override {
        this->unlisten();
        for (auto *handle: {&this->watch, &this->tx, &this->rx}) {
            if (*handle < 0) continue;
            this->api.bus_off(*handle);
            this->api.close(*handle);
            *handle = CLOSED;
        }
    }
};
}

Backend::Backend(x::lib::Lazy<API>::Loader load, transport::Clock now):
    host(
        [load = std::move(load)]()
            -> std::pair<std::shared_ptr<Host>, x::errors::Error> {
            auto [api, err] = load();
            if (err)
                return {
                    nullptr,
                    x::errors::Error(transport::CRITICAL_ERROR, err.data())
                };
            return {std::make_shared<Host>(std::move(api)), x::errors::NIL};
        }
    ),
    now(std::move(now)) {}

Backend::~Backend() = default;

Listing Backend::list() {
    const auto failed = [](const x::errors::Error &err) {
        return Listing{
            .failures = {{.backend = synnax::can::bus::BACKEND_KVASER, .error = err}},
        };
    };
    const auto [host, err] = this->host.get();
    if (err) return failed(err);
    std::lock_guard lock(host->mu);
    const auto [channels, list_err] = host->channels();
    if (list_err) return failed(list_err);
    Listing found;
    for (const auto &c: channels) {
        Interface iface{.adapter = c.adapter};
        if (!c.product.empty()) iface.product = c.product;
        if (c.adapter.serial != 0) iface.serial = std::to_string(c.adapter.serial);
        found.interfaces.push_back(std::move(iface));
    }
    return found;
}

namespace {
/// @returns the error of check_modes for bus on channel.
x::errors::Error
check_channel(const synnax::can::bus::Bus &bus, const Channel &channel) {
    return check_modes(
        bus,
        (channel.capabilities & CAP_CAN_FD) != 0,
        (channel.capabilities & CAP_SILENT) != 0
    );
}
}

x::errors::Error Backend::verify(const synnax::can::bus::Bus &bus) {
    const auto *adapter = std::get_if<synnax::can::bus::KvaserAdapter>(&bus.adapter);
    if (adapter == nullptr) return wrong_backend(bus, "Kvaser adapters");
    const auto [host, err] = this->host.get();
    if (err) return err;
    std::lock_guard lock(host->mu);
    const auto [channel, find_err] = host->find(*adapter);
    return find_err ? find_err : check_channel(bus, channel);
}

std::pair<std::unique_ptr<Port>, x::errors::Error>
Backend::open(const synnax::can::bus::Bus &bus, const std::vector<Filter> &filters) {
    const auto *adapter = std::get_if<synnax::can::bus::KvaserAdapter>(&bus.adapter);
    if (adapter == nullptr) return {nullptr, wrong_backend(bus, "Kvaser adapters")};
    const auto [host, err] = this->host.get();
    if (err) return {nullptr, err};
    std::unique_ptr<ChannelPort> port;
    Status status = 0;
    {
        std::lock_guard lock(host->mu);
        const auto [channel, find_err] = host->find(*adapter);
        if (find_err) return {nullptr, find_err};
        if (const auto mode_err = check_channel(bus, channel))
            return {nullptr, mode_err};
        port = std::make_unique<ChannelPort>(host, channel, this->now);
        status = port->open(channel.number, bus.fd.has_value());
    }
    if (status < 0) {
        auto open_err = port->failed("open", status);
        if (status == STATUS_NO_CHANNELS && !open_err.matches(MISSING_ERROR))
            open_err = held(describe(*adapter));
        return {nullptr, open_err};
    }
    if (const auto start_err = port->start(bus, filters)) return {nullptr, start_err};
    return {std::move(port), x::errors::NIL};
}
}
