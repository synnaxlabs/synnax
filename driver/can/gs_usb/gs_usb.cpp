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
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <deque>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <span>
#include <string>
#include <thread>
#include <tuple>
#include <utility>
#include <variant>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/adapter.h"
#include "driver/can/frame.h"
#include "driver/can/gs_usb/gs_usb.h"
#include "driver/can/gs_usb/protocol.h"
#include "driver/can/gs_usb/usb.h"
#include "driver/can/port.h"
#include "driver/can/timing.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"

namespace driver::can::gs_usb {
namespace {
/// @brief QUEUE_SIZE is the number of frames that a channel holds between two reads of
/// its port: about 1 s of a full bus at 1 Mbit/s.
constexpr std::size_t QUEUE_SIZE = 8192;
/// @brief MAX_SENDS is the number of frames that a channel sends at once. The firmware
/// shares 64 buffers between the frames to send and the received ones.
constexpr std::size_t MAX_SENDS = 10;
/// @brief READ_TIMEOUT is the longest that the reader of an adapter waits before it
/// checks that it must stop.
const x::telem::TimeSpan READ_TIMEOUT = 20 * x::telem::MILLISECOND;
/// @brief DRAIN_TIMEOUT is the silence after which a stopped adapter holds no more
/// frames, and DRAIN_LIMIT the most transfers to wait through.
const x::telem::TimeSpan DRAIN_TIMEOUT = 5 * x::telem::MILLISECOND;
constexpr std::size_t DRAIN_LIMIT = 1024;
/// @brief STATE_PERIOD is the time between two polls of the state of a controller.
const x::telem::TimeSpan STATE_PERIOD = x::telem::SECOND;
/// @brief STATE_RETRY is the time from a failed poll to the next one. It is long,
/// because a poll that times out holds up the reads of its port.
const x::telem::TimeSpan STATE_RETRY = 10 * x::telem::SECOND;

/// @brief STARVED_LOG_PERIOD is the shortest time between two warnings that the Driver
/// did not read an adapter in time.
constexpr std::chrono::seconds STARVED_LOG_PERIOD{10};

/// @brief StarvedLog warns when the reads of the adapter at path came too late, at most
/// once in STARVED_LOG_PERIOD, and gives the final count when it ends.
class StarvedLog {
    const std::string &path;
    const transport::Clock &now;
    std::size_t count = 0;
    std::size_t logged = 0;
    std::optional<std::chrono::steady_clock::time_point> last;

    void warn() {
        LOG(WARNING) << "[can] the Driver did not read gs_usb adapter " << this->path
                     << " in time, so frames may be lost (count since it opened: "
                     << this->count << ")";
        this->logged = this->count;
    }

public:
    StarvedLog(const std::string &path, const transport::Clock &now):
        path(path), now(now) {}

    ~StarvedLog() {
        if (this->count > this->logged) this->warn();
    }

    StarvedLog(const StarvedLog &) = delete;
    StarvedLog &operator=(const StarvedLog &) = delete;

    void add() {
        this->count++;
        const auto at = this->now();
        if (this->last.has_value() && at - *this->last < STARVED_LOG_PERIOD) return;
        this->warn();
        this->last = at;
    }
};

/// @brief Channel is one CAN controller of an adapter, as its reader sees it.
struct Channel {
    /// @brief open is true while a port has the channel.
    bool open = false;
    /// @brief timestamps is true when the transfers of the channel hold a time.
    bool timestamps = false;
    std::vector<Filter> filters;
    std::deque<Frame> frames;
    std::size_t dropped = 0;
    std::size_t overruns = 0;
    std::size_t error_frames = 0;
    Health health;
    /// @brief time is the time of the last frame on the clock of the adapter, in
    /// microseconds, or nothing before the first one.
    std::optional<std::int64_t> time;
    /// @brief sends holds the frames that the adapter did not send back yet, by tag.
    std::map<std::uint32_t, Frame> sends;

    /// @brief takes transfer, which the host received at now.
    void take(const Transfer &transfer, const x::telem::Timestamp now) {
        if (!this->open) return;
        if (transfer.overrun) this->overruns++;
        if (transfer.error.has_value()) {
            const auto &error = *transfer.error;
            if (error.overrun) this->overruns++;
            if (error.bus_error) this->error_frames++;
            if (error.state.has_value()) this->health.state = *error.state;
            if (error.errors.has_value()) this->health.errors = error.errors;
            return;
        }
        auto frame = transfer.frame;
        if (transfer.echo.has_value()) {
            const auto sent = this->sends.extract(*transfer.echo);
            if (sent.empty()) return;
            frame = sent.mapped();
        }
        frame.time = now;
        if (this->timestamps && transfer.at.has_value()) {
            const auto last = this->time.value_or(*transfer.at);
            this->time = last + static_cast<std::int32_t>(
                                    *transfer.at - static_cast<std::uint32_t>(last)
                                );
            frame.adapter_time = x::telem::Timestamp(0) +
                               *this->time * x::telem::MICROSECOND;
        }
        if (!selects(this->filters, frame)) return;
        if (this->frames.size() < QUEUE_SIZE)
            this->frames.push_back(frame);
        else
            this->dropped++;
    }
};

/// @brief Adapter is an open USB device. One thread reads its transfers into its
/// channels, until the device fails or the host lets go of it.
class Adapter {
    std::unique_ptr<Device> device;
    const transport::Clock now;
    std::atomic<bool> stopping = false;
    std::thread reader;
    /// @brief modes_mu keeps the start, the changes of mode of the channels, and the
    /// release apart, so that no channel starts after the release.
    std::mutex modes_mu;
    bool released = false;

    void listen() {
        std::array<std::uint8_t, MAX_TRANSFER> buffer{};
        StarvedLog starved(this->path, this->now);
        while (!this->stopping) {
            const auto [read, read_err] = this->device->read(buffer, READ_TIMEOUT);
            const auto received = x::telem::Timestamp::now();
            if (read_err) {
                this->fail(read_err);
                return;
            }
            if (read.starved) starved.add();
            const auto transfer = parse_transfer(std::span(buffer).first(read.size));
            if (!transfer.has_value()) continue;
            {
                std::lock_guard lock(this->mu);
                if (transfer->channel >= this->channels.size()) continue;
                this->channels[transfer->channel].take(*transfer, received);
            }
            this->changed.notify_all();
        }
    }

    /// @brief reads the transfers that the adapter holds, until it sends none for
    /// DRAIN_TIMEOUT.
    x::errors::Error drain() {
        std::array<std::uint8_t, MAX_TRANSFER> buffer{};
        for (std::size_t i = 0; i < DRAIN_LIMIT; i++) {
            const auto [read, err] = this->device->read(buffer, DRAIN_TIMEOUT);
            if (err) return err;
            if (read.size == 0) break;
        }
        return x::errors::NIL;
    }

    /// @brief keeps why as the reason that the device failed, and wakes the ports.
    void fail(const x::errors::Error &why) {
        {
            std::lock_guard lock(this->mu);
            if (!this->err) this->err = why;
        }
        this->changed.notify_all();
    }

    /// @brief takes every channel off the bus, stops the reader, and reads what the
    /// adapter still holds. candleLight firmware up to 2.1 sends no more transfers to
    /// the host after the host resets or disables the device while a transfer waits
    /// for a read, until the firmware restarts. So the host lets go of the device only
    /// after this.
    void release() {
        {
            std::lock_guard lock(this->modes_mu);
            if (std::exchange(this->released, true)) return;
            for (std::size_t i = 0; i < this->channels.size(); i++)
                std::ignore = this->device->send(
                    REQUEST_MODE,
                    static_cast<std::uint16_t>(i),
                    encode_reset()
                );
        }
        this->stopping = true;
        if (this->reader.joinable()) this->reader.join();
        std::ignore = this->drain();
    }

public:
    const std::string path;

    /// @brief mu guards channels and err, and changed tells when they change.
    std::mutex mu;
    std::condition_variable changed;
    std::vector<Channel> channels;
    /// @brief err is why the device failed. No later call on it works.
    x::errors::Error err;

    Adapter(
        std::unique_ptr<Device> device,
        std::string path,
        const std::size_t channels,
        transport::Clock now
    ):
        device(std::move(device)),
        now(std::move(now)),
        path(std::move(path)),
        channels(channels) {}

    ~Adapter() {
        this->device->on_remove_request(nullptr);
        this->release();
    }

    Adapter(const Adapter &) = delete;
    Adapter &operator=(const Adapter &) = delete;

    Device &usb() { return *this->device; }

    /// @brief takes every channel off the bus, as a program that stopped without it
    /// leaves them on, and starts the reader.
    x::errors::Error start() {
        this->device->on_remove_request([this](const x::errors::Error &why) {
            this->fail(why);
            this->release();
        });
        std::lock_guard lock(this->modes_mu);
        if (this->released) {
            std::lock_guard state(this->mu);
            return this->err;
        }
        for (std::size_t i = 0; i < this->channels.size(); i++)
            if (const auto reset_err = this->device->send(
                    REQUEST_MODE,
                    static_cast<std::uint16_t>(i),
                    encode_reset()
                ))
                return reset_err;
        // The adapter still holds frames from before.
        if (const auto drain_err = this->drain()) return drain_err;
        this->reader = std::thread([this] { this->listen(); });
        return x::errors::NIL;
    }

    /// @brief sends the mode data to channel index.
    /// @returns err once the device failed or the host let go of it.
    x::errors::Error
    mode(const std::uint16_t index, const std::vector<std::uint8_t> &data) {
        std::lock_guard lock(this->modes_mu);
        {
            std::lock_guard state(this->mu);
            if (this->err) return this->err;
        }
        return this->device->send(REQUEST_MODE, index, data);
    }
};

/// @returns transport::UNREACHABLE_ERROR when the host has no driver for device, the
/// one of adapter.
x::errors::Error
check_driver(const Listed &device, const synnax::can::bus::GsUSBAdapter &adapter) {
    if (!device.path.empty()) return x::errors::NIL;
    return x::errors::Error(
        transport::UNREACHABLE_ERROR,
        "The host has no WinUSB driver for " + describe(adapter) +
            ". Install the WinUSB driver for the adapter."
    );
}

/// @returns the number of channels of device.
std::pair<std::size_t, x::errors::Error> count_channels(Device &device) {
    constexpr std::uint16_t VALUE = 1;
    if (const auto err = device.send(REQUEST_HOST_FORMAT, VALUE, HOST_FORMAT))
        return {0, err};
    std::array<std::uint8_t, CONFIG_SIZE> config{};
    if (const auto err = device.receive(REQUEST_CONFIG, VALUE, config).second)
        return {0, err};
    return {parse_channels(config), x::errors::NIL};
}
}

class Adapters {
    /// @brief open_adapters holds the adapters that ports have open, by path.
    std::map<std::string, std::weak_ptr<Adapter>> open_adapters;

public:
    const std::shared_ptr<Host> host;
    const transport::Clock now;
    /// @brief mu keeps the open and the close of an adapter apart, since a device opens
    /// only once.
    std::mutex mu;

    Adapters(std::shared_ptr<Host> host, transport::Clock now):
        host(std::move(host)), now(std::move(now)) {}

    /// @returns the adapter at path if a port has it open, else nullptr.
    std::shared_ptr<Adapter> find(const std::string &path) {
        const auto it = this->open_adapters.find(path);
        return it == this->open_adapters.end() ? nullptr : it->second.lock();
    }

    /// @returns the adapter at path, which it opens if no port has it open.
    std::pair<std::shared_ptr<Adapter>, x::errors::Error>
    open(const std::string &path) {
        if (auto adapter = this->find(path); adapter != nullptr) {
            std::lock_guard lock(adapter->mu);
            return {adapter, adapter->err};
        }
        auto [device, err] = this->host->open(path);
        if (err) return {nullptr, err};
        const auto [channels, count_err] = count_channels(*device);
        if (count_err) return {nullptr, count_err};
        auto adapter = std::make_shared<Adapter>(
            std::move(device),
            path,
            channels,
            this->now
        );
        if (const auto start_err = adapter->start()) return {nullptr, start_err};
        this->open_adapters[path] = adapter;
        return {adapter, x::errors::NIL};
    }

    /// @brief finds the adapter of props on the host, opens it if no port has it open,
    /// and checks that it has the interface of props. The caller holds mu.
    std::pair<std::shared_ptr<Adapter>, x::errors::Error>
    acquire(const synnax::can::bus::GsUSBAdapter &props) {
        auto [found, list_err] = this->host->list();
        if (list_err) return {nullptr, list_err};
        std::erase_if(found, [&props](const Listed &l) {
            return l.serial != props.serial;
        });
        if (const auto err = check_found(found.size(), props)) return {nullptr, err};
        if (const auto err = check_driver(found.front(), props)) return {nullptr, err};
        const auto &path = found.front().path;
        const auto [adapter, open_err] = this->open(path);
        if (open_err.matches(BUSY_ERROR)) return {nullptr, held(describe(props))};
        if (open_err) return {nullptr, this->failed(props, path, "open", open_err)};
        if (props.interface >= adapter->channels.size())
            return {nullptr, check_found(0, props)};
        return {adapter, x::errors::NIL};
    }

    /// @returns the number of channels of the adapter at path, or 1 when it does not
    /// tell, as while another program has it open.
    std::size_t count(const std::string &path) {
        if (const auto adapter = this->find(path); adapter != nullptr)
            return adapter->channels.size();
        const auto [device, err] = this->host->open(path);
        if (err) return 1;
        const auto [channels, count_err] = count_channels(*device);
        return count_err ? 1 : channels;
    }

    /// @brief reads what the interface of props on adapter can do.
    [[nodiscard]] std::pair<Limits, x::errors::Error>
    limits(Adapter &adapter, const synnax::can::bus::GsUSBAdapter &props) const {
        std::array<std::uint8_t, FD_LIMITS_SIZE> bytes{};
        const std::span all(bytes);
        auto err = adapter.usb()
                       .receive(
                           REQUEST_LIMITS,
                           props.interface,
                           all.first<LIMITS_SIZE>()
                       )
                       .second;
        if (!err && parse_limits(bytes).has(FEATURE_FD_LIMITS))
            err = adapter.usb().receive(REQUEST_FD_LIMITS, props.interface, all).second;
        if (err) return {{}, this->failed(props, adapter.path, "read its limits", err)};
        return {parse_limits(bytes), x::errors::NIL};
    }

    /// @returns an error of type with the text of err, after op failed on the channel
    /// of adapter at path, or MISSING_ERROR when the adapter left the host.
    [[nodiscard]] x::errors::Error failed(
        const synnax::can::bus::GsUSBAdapter &adapter,
        const std::string &path,
        const std::string &op,
        const x::errors::Error &err,
        const x::errors::Error &type = transport::UNREACHABLE_ERROR
    ) const {
        const auto [found, list_err] = this->host->list();
        if (!list_err && std::ranges::none_of(found, [&path](const Listed &l) {
                return l.path == path;
            }))
            return check_found(0, adapter);
        return x::errors::Error(
            type,
            "Interface " + describe(adapter) + ": failed to " + op + ": " + err.data()
        );
    }
};

namespace {
/// @brief Setup is the control requests that give a channel the settings of a bus.
struct Setup {
    /// @brief timings is the requests that set the bit timings of the bus.
    std::vector<std::pair<std::uint8_t, std::vector<std::uint8_t>>> timings;
    /// @brief flags is the features that the channel starts with.
    std::uint32_t flags = 0;
};

/// @returns the setup of bus on a channel with limits, or transport::CONFIG_ERROR when
/// the channel lacks a mode or a bitrate of bus.
/// @param name the name of the interface, as describe gives it.
std::pair<Setup, x::errors::Error> setup_of(
    const synnax::can::bus::Bus &bus,
    const Limits &limits,
    const std::string &name
) {
    if (const auto err = check_modes(
            bus,
            limits.has(FEATURE_FD),
            limits.has(FEATURE_LISTEN_ONLY)
        ))
        return {Setup{}, err};
    const auto nominal = bit_timing(
        limits.nominal,
        bus.bitrate,
        bus.fd.has_value() ? FD_SAMPLE_POINT : classic_sample_point(bus.bitrate)
    );
    if (!nominal.has_value())
        return {
            Setup{},
            x::errors::Error(
                transport::CONFIG_ERROR,
                "Interface " + name + " cannot run at " + std::to_string(bus.bitrate) +
                    " bit/s. Change the bitrate of the bus."
            ),
        };
    Setup setup{
        .timings = {{REQUEST_TIMING, encode_timing(*nominal)}},
        .flags = limits.features & (FEATURE_TIMESTAMPS | FEATURE_BUS_ERRORS),
    };
    if (bus.listen_only) setup.flags |= FEATURE_LISTEN_ONLY;
    if (bus.fd.has_value()) {
        const auto bitrate = bus.fd->data_bitrate;
        const auto data = bit_timing(limits.data, bitrate, FD_SAMPLE_POINT);
        if (!data.has_value())
            return {Setup{}, unreachable_data_bitrate(name, bitrate)};
        setup.timings.emplace_back(REQUEST_DATA_TIMING, encode_timing(*data));
        setup.flags |= FEATURE_FD;
    }
    return {std::move(setup), x::errors::NIL};
}

/// @brief ChannelPort is an open channel of an adapter.
class ChannelPort final : public can::Port {
    const std::shared_ptr<Adapters> adapters;
    std::shared_ptr<Adapter> adapter;
    const synnax::can::bus::GsUSBAdapter props;
    const std::string name;
    const transport::Clock now;
    Channel &channel;

    Setup setup;
    /// @brief polls is true when the adapter has REQUEST_STATE.
    bool polls = false;
    std::chrono::steady_clock::time_point next_poll;

    /// @brief tx_mu keeps a restart apart from a send.
    std::mutex tx_mu;
    /// @brief tag is the tag of the next frame to send. It repeats after more frames
    /// than an adapter holds, so a late echo from before a restart matches no frame. It
    /// has 8 bits, because the CAN FD controllers of some adapters hold no more.
    std::uint8_t tag = 0;
    std::vector<std::uint8_t> transfer;

    [[nodiscard]] x::errors::Error failed(
        const std::string &op,
        const x::errors::Error &err,
        const x::errors::Error &type = transport::UNREACHABLE_ERROR
    ) const {
        return this->adapters->failed(this->props, this->adapter->path, op, err, type);
    }

    [[nodiscard]] x::errors::Error
    send(const std::uint8_t request, const std::vector<std::uint8_t> &data) const {
        return this->adapter->usb().send(request, this->props.interface, data);
    }

    [[nodiscard]] x::errors::Error mode(const std::vector<std::uint8_t> &data) const {
        return this->adapter->mode(this->props.interface, data);
    }

    /// @brief puts the controller on the bus, with its error counters at zero.
    x::errors::Error start() {
        if (const auto err = this->mode(encode_reset()))
            return this->failed("stop its controller", err);
        for (const auto &[request, data]: this->setup.timings)
            if (const auto err = this->send(request, data))
                return this->failed("set its bitrate", err, transport::CONFIG_ERROR);
        {
            std::lock_guard lock(this->adapter->mu);
            this->channel.sends.clear();
            this->channel.health = {};
        }
        this->adapter->changed.notify_all();
        if (const auto err = this->mode(encode_start(this->setup.flags)))
            return this->failed("start its controller", err);
        return x::errors::NIL;
    }

    /// @brief asks the adapter for the state of its controller when it is due. The
    /// adapter can lose the error frame of a change on a full bus.
    /// @returns transport::UNREACHABLE_ERROR when the controller is no longer started,
    /// as after the host slept.
    x::errors::Error poll() {
        const auto at = this->now();
        if (!this->polls || at < this->next_poll) return x::errors::NIL;
        this->next_poll = at + STATE_PERIOD.chrono();
        ErrorState before{};
        {
            std::lock_guard lock(this->adapter->mu);
            before = this->channel.health.state;
        }
        std::array<std::uint8_t, STATE_SIZE> bytes{};
        const auto err = this->adapter->usb()
                             .receive(REQUEST_STATE, this->props.interface, bytes)
                             .second;
        std::lock_guard lock(this->adapter->mu);
        if (err) {
            // Only the state is lost. The reader of the adapter finds one that failed.
            this->next_poll = this->now() + STATE_RETRY.chrono();
            this->channel.health.errors.reset();
            return x::errors::NIL;
        }
        const auto state = parse_state(bytes);
        if (!state.error.has_value())
            return x::errors::Error(
                transport::UNREACHABLE_ERROR,
                "The controller of " + this->name + " stopped."
            );
        this->channel.health.errors = state.counters;
        // An error frame that came during the poll is newer.
        if (this->channel.health.state == before)
            this->channel.health.state = *state.error;
        return x::errors::NIL;
    }

public:
    ChannelPort(
        std::shared_ptr<Adapters> adapters,
        std::shared_ptr<Adapter> adapter,
        synnax::can::bus::GsUSBAdapter props,
        transport::Clock now
    ):
        adapters(std::move(adapters)),
        adapter(std::move(adapter)),
        props(std::move(props)),
        name(describe(this->props)),
        now(std::move(now)),
        channel(this->adapter->channels[this->props.interface]),
        next_poll(this->now() + STATE_PERIOD.chrono()) {}

    ~ChannelPort() override { this->close(); }

    /// @brief puts the channel on the bus with the settings of bus.
    x::errors::Error start(const synnax::can::bus::Bus &bus) {
        const auto [limits, limits_err] = this->adapters->limits(
            *this->adapter,
            this->props
        );
        if (limits_err) return limits_err;
        auto [wanted, err] = setup_of(bus, limits, this->name);
        if (err) return err;
        this->setup = std::move(wanted);
        this->polls = limits.has(FEATURE_STATE);
        {
            std::lock_guard lock(this->adapter->mu);
            this->channel.timestamps = limits.has(FEATURE_TIMESTAMPS);
        }
        return this->start();
    }

    x::errors::Error read(Batch &batch, const x::telem::TimeSpan timeout) override {
        batch.frames.clear();
        x::errors::Error err;
        {
            std::unique_lock lock(this->adapter->mu);
            this->adapter->changed.wait_for(lock, timeout.chrono(), [this] {
                return !this->channel.frames.empty() || this->adapter->err;
            });
        }
        const auto poll_err = this->poll();
        {
            std::lock_guard lock(this->adapter->mu);
            auto &frames = this->channel.frames;
            const auto end = frames.begin() + static_cast<std::ptrdiff_t>(
                                                  std::min(frames.size(), BATCH_SIZE)
                                              );
            batch.frames.assign(frames.begin(), end);
            frames.erase(frames.begin(), end);
            batch.dropped = std::exchange(this->channel.dropped, 0);
            batch.overruns = std::exchange(this->channel.overruns, 0);
            batch.error_frames = std::exchange(this->channel.error_frames, 0);
            batch.health = this->channel.health;
            if (frames.empty()) err = this->adapter->err;
        }
        if (err) return this->failed("read a frame", err);
        return poll_err;
    }

    x::errors::Error
    write(const Frame &frame, const x::telem::TimeSpan timeout) override {
        const auto deadline = std::chrono::steady_clock::now() + timeout.chrono();
        x::errors::Error adapter_err;
        {
            std::unique_lock lock(this->adapter->mu);
            if (!this->adapter->changed.wait_until(lock, deadline, [this] {
                    return this->channel.sends.size() < MAX_SENDS || this->adapter->err;
                }))
                return queue_full(this->name);
            adapter_err = this->adapter->err;
        }
        if (adapter_err) return this->failed("send a frame", adapter_err);
        std::unique_lock tx(this->tx_mu);
        const auto sent = this->tag++;
        {
            std::lock_guard lock(this->adapter->mu);
            this->channel.sends.insert_or_assign(sent, frame);
        }
        encode_transfer(frame, this->props.interface, sent, this->transfer);
        const auto err = this->adapter->usb().write(this->transfer, timeout);
        if (!err) return x::errors::NIL;
        {
            std::lock_guard lock(this->adapter->mu);
            this->channel.sends.erase(sent);
        }
        tx.unlock();
        return this->failed("send a frame", err);
    }

    x::errors::Error set_filters(const std::vector<Filter> &filters) override {
        std::lock_guard lock(this->adapter->mu);
        this->channel.filters = filters;
        return x::errors::NIL;
    }

    x::errors::Error restart() override {
        std::lock_guard lock(this->tx_mu);
        const auto err = this->start();
        if (!err || err.matches(MISSING_ERROR)) return err;
        return x::errors::Error(transport::CONFIG_ERROR, err.data());
    }

    void close() override {
        if (this->adapter == nullptr) return;
        std::lock_guard lock(this->adapters->mu);
        // An adapter that left the host has no controller to stop.
        std::ignore = this->mode(encode_reset());
        {
            std::lock_guard state(this->adapter->mu);
            this->channel = {};
        }
        this->adapter.reset();
    }
};
}

Backend::Backend(std::shared_ptr<Host> host, transport::Clock now):
    adapters(std::make_shared<Adapters>(std::move(host), now)), now(std::move(now)) {}

Listing Backend::list() {
    Listing all;
    const auto failed = [&all](const x::errors::Error &err) {
        all.failures.push_back(
            {.backend = synnax::can::bus::BACKEND_GS_USB, .error = err}
        );
    };
    std::lock_guard lock(this->adapters->mu);
    const auto [found, err] = this->adapters->host->list();
    if (err) failed(err);
    for (const auto &device: found) {
        if (!device.serial.has_value()) {
            failed(
                x::errors::Error(
                    transport::CONFIG_ERROR,
                    device.product.value_or("A gs_usb adapter") +
                        " has no USB serial number, so a bus cannot use it."
                )
            );
            continue;
        }
        synnax::can::bus::GsUSBAdapter adapter{.serial = *device.serial};
        if (const auto driver_err = check_driver(device, adapter)) {
            failed(driver_err);
            continue;
        }
        const auto channels = this->adapters->count(device.path);
        for (std::size_t i = 0; i < channels; i++) {
            adapter.interface = static_cast<std::uint8_t>(i);
            all.interfaces.push_back({
                .adapter = adapter,
                .product = device.product,
                .serial = device.serial,
            });
        }
    }
    return all;
}

x::errors::Error Backend::verify(const synnax::can::bus::Bus &bus) {
    const auto *props = std::get_if<synnax::can::bus::GsUSBAdapter>(&bus.adapter);
    if (props == nullptr) return wrong_backend(bus, "gs_usb adapters");
    std::lock_guard lock(this->adapters->mu);
    const auto [adapter, err] = this->adapters->acquire(*props);
    if (err) return err;
    const auto [limits, limits_err] = this->adapters->limits(*adapter, *props);
    if (limits_err) return limits_err;
    return setup_of(bus, limits, describe(*props)).second;
}

std::pair<std::unique_ptr<Port>, x::errors::Error>
Backend::open(const synnax::can::bus::Bus &bus, const std::vector<Filter> &filters) {
    const auto *props = std::get_if<synnax::can::bus::GsUSBAdapter>(&bus.adapter);
    if (props == nullptr) return {nullptr, wrong_backend(bus, "gs_usb adapters")};
    std::unique_ptr<ChannelPort> port;
    {
        std::lock_guard lock(this->adapters->mu);
        const auto [adapter, err] = this->adapters->acquire(*props);
        if (err) return {nullptr, err};
        std::lock_guard state(adapter->mu);
        auto &channel = adapter->channels[props->interface];
        if (channel.open)
            return {
                nullptr,
                x::errors::Error(
                    transport::CRITICAL_ERROR,
                    "The Driver already has " + describe(*props) + " open."
                ),
            };
        channel.open = true;
        channel.filters = filters;
        port = std::make_unique<ChannelPort>(
            this->adapters,
            adapter,
            *props,
            this->now
        );
    }
    if (const auto err = port->start(bus)) return {nullptr, err};
    return {std::move(port), x::errors::NIL};
}
}
