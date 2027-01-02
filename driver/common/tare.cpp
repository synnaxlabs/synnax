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
#include <cmath>
#include <tuple>
#include <utility>

#include "absl/log/log.h"
#include "openssl/evp.h"

#include "client/cpp/synnax.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/curve/json.gen.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/tare.h"
#include "driver/errors/errors.h"

namespace driver::common {
namespace {
/// @brief what the answer to a command that failed says.
const std::string TARE_FAILURE = "Failed to tare";
const std::string CLEAR_FAILURE = "Failed to clear the tare";

template<typename T>
std::optional<double> finite_avg(const std::vector<T> &values) {
    double sum = 0;
    size_t count = 0;
    for (const T v: values) {
        if (!std::isfinite(v)) continue;
        sum += v;
        count++;
    }
    if (count == 0) return std::nullopt;
    return sum / static_cast<double>(count);
}

/// @returns the average of the finite samples of series, or nullopt when it has none.
std::optional<double> finite_avg(const x::telem::Series &series) {
    if (series.empty()) return std::nullopt;
    const auto &dt = series.data_type();
    if (dt == x::telem::FLOAT64_T) return finite_avg(series.values<double>());
    if (dt == x::telem::FLOAT32_T) return finite_avg(series.values<float>());
    return series.avg<double>();
}

bool is_float(const x::telem::DataType &dt) {
    return dt == x::telem::FLOAT64_T || dt == x::telem::FLOAT32_T;
}

/// @brief subtracts offset from each sample of series. An integer sample becomes the
/// closest value that its type holds, so an unsigned one does not wrap.
/// @param series holds numbers.
void subtract(x::telem::Series &series, const double offset) {
    const auto dt = series.data_type();
    if (is_float(dt)) {
        series.sub_inplace(offset);
        return;
    }
    const auto values = x::telem::convert(series, x::telem::FLOAT64_T).first;
    values.map_inplace([offset](const double v) { return std::round(v - offset); });
    series = x::telem::saturate(values, dt).first;
}
}

std::string hash(const Input &in) {
    x::json::json all{{"settings", in.settings}};
    if (in.curve.has_value()) all["curve"] = x::curve::to_json(*in.curve);
    const auto text = all.dump();
    std::array<unsigned char, EVP_MAX_MD_SIZE> digest{};
    EVP_Digest(text.data(), text.size(), digest.data(), nullptr, EVP_sha256(), nullptr);
    // As long as the config hash of a task.
    constexpr size_t BYTES = 8;
    constexpr const char *DIGITS = "0123456789abcdef";
    std::string out;
    out.reserve(BYTES * 2);
    for (size_t i = 0; i < BYTES; i++) {
        out.push_back(DIGITS[digest[i] >> 4]);
        out.push_back(DIGITS[digest[i] & 0x0F]);
    }
    return out;
}

Tare::Tare(
    std::shared_ptr<task::Context> ctx,
    const std::vector<Input> &inputs,
    StatusHandler &state,
    const std::chrono::steady_clock::duration max_wait
):
    ctx(std::move(ctx)), state(state), max_wait(max_wait) {
    for (const auto &in: inputs)
        if (in.ch.data_type.is_number())
            this->channels.emplace(
                in.ch.key,
                Tareable{
                    .name = synnax::channel::display_name(in.ch),
                    .input = hash(in),
                    .is_float = is_float(in.ch.data_type),
                }
            );
    this->load(this->state.task.tares);
}

Tare::~Tare() {
    {
        std::lock_guard lock(this->mu);
        this->closing = true;
    }
    this->cv.notify_all();
    if (this->writer.joinable()) this->writer.join();
}

std::pair<std::vector<synnax::channel::Key>, x::errors::Error>
Tare::parse_keys(const x::json::json::object_t &args) const {
    x::json::Parser parser(args);
    auto keys = parser.field<std::vector<synnax::channel::Key>>(
        "keys",
        std::vector<synnax::channel::Key>{}
    );
    if (parser.error()) return {{}, parser.error()};
    for (const auto &key: keys) {
        if (this->channels.contains(key)) continue;
        parser.field_err(
            "keys",
            "Channel " + std::to_string(key) + " is not a configured channel to tare."
        );
        return {{}, parser.error()};
    }
    return {std::move(keys), x::errors::NIL};
}

void Tare::load(const std::vector<synnax::task::Tare> &stored) {
    this->offsets.clear();
    this->lost.clear();
    this->stale.clear();
    for (const auto &t: stored) {
        const auto ch = this->channels.find(t.channel);
        if (ch != this->channels.end() && ch->second.input == t.input) {
            this->offsets[t.channel] = t.offset;
            continue;
        }
        this->stale.push_back(t.channel);
        if (ch != this->channels.end()) this->lost.insert(ch->second.name);
    }
}

void Tare::push(Request req) {
    req.deadline = std::chrono::steady_clock::now() + this->max_wait;
    this->requests.push_back(std::move(req));
    if (!this->writer.joinable()) this->writer = std::thread(&Tare::write, this);
    this->cv.notify_all();
}

void Tare::tare(const std::string &cmd_key, const x::json::json::object_t &args) {
    auto [keys, err] = this->parse_keys(args);
    if (!err && keys.empty()) {
        for (const auto &[key, ch]: this->channels)
            if (ch.is_float) keys.push_back(key);
        if (keys.empty())
            err = x::errors::Error(
                errors::CONFIGURATION_ERROR,
                "The task has no float channels. Name each channel to tare."
            );
    }
    if (err) {
        this->state.answer(cmd_key, err, TARE_FAILURE);
        return;
    }
    {
        std::lock_guard lock(this->mu);
        if (this->running) {
            this->push({
                .cmd_key = cmd_key,
                .failure = TARE_FAILURE,
                .waiting = {keys.begin(), keys.end()},
            });
            return;
        }
    }
    this->state.answer(
        cmd_key,
        x::errors::Error(
            errors::CONFIGURATION_ERROR,
            "The task is not running, so its channels have no values. Start the task, "
            "then tare again."
        ),
        TARE_FAILURE
    );
}

void Tare::clear(const std::string &cmd_key, const x::json::json::object_t &args) {
    auto [keys, err] = this->parse_keys(args);
    if (err) {
        this->state.answer(cmd_key, err, CLEAR_FAILURE);
        return;
    }
    if (keys.empty())
        for (const auto &[key, _]: this->channels)
            keys.push_back(key);
    std::lock_guard lock(this->mu);
    // An earlier tare that is not stored yet must not come back after the clear.
    for (auto &req: this->requests)
        for (const auto &key: keys) {
            req.waiting.erase(key);
            std::erase_if(req.measured, [&](const auto &t) {
                return t.channel == key;
            });
        }
    this->push({.cmd_key = cmd_key, .failure = CLEAR_FAILURE, .cleared = keys});
}

std::set<std::string> Tare::stop_waiting(Request &req) {
    std::set<std::string> names;
    for (const auto &key: std::exchange(req.waiting, {}))
        names.insert(this->channels.at(key).name);
    if (names.empty() || std::exchange(req.answered, true)) return {};
    return names;
}

void Tare::wait(std::unique_lock<std::mutex> &lock) {
    std::optional<std::chrono::steady_clock::time_point> next;
    for (const auto &req: this->requests)
        if (!req.waiting.empty())
            next = std::min(next.value_or(req.deadline), req.deadline);
    if (!next.has_value()) {
        this->cv.wait(lock);
        return;
    }
    if (this->cv.wait_until(lock, *next) == std::cv_status::no_timeout) return;
    std::vector<Answer> answers;
    for (auto &req: this->requests) {
        if (req.deadline > *next) continue;
        const auto names = this->stop_waiting(req);
        if (names.empty()) continue;
        answers.push_back(
            {req.cmd_key,
             x::errors::Error(
                 errors::HARDWARE_ERROR,
                 "No value came from " + list_channels(names) +
                     " in time. Check that the device sends values, then tare again."
             )}
        );
    }
    lock.unlock();
    for (const auto &[cmd_key, err]: answers)
        this->state.answer(cmd_key, err, TARE_FAILURE);
    lock.lock();
}

void Tare::write() {
    std::unique_lock lock(this->mu);
    while (!this->closing) {
        const auto req = std::ranges::find_if(this->requests, &Request::ready);
        if (req == this->requests.end()) {
            this->wait(lock);
            continue;
        }
        const auto tares = std::exchange(req->measured, {});
        const auto cleared = std::exchange(req->cleared, {});
        x::errors::Error err;
        if (!tares.empty() || !cleared.empty()) {
            const auto deadline = req->deadline + MAX_TARE_STORE;
            lock.unlock();
            err = this->send(tares, cleared, deadline);
            lock.lock();
        }
        if (!err) {
            for (const auto &t: tares) {
                this->offsets[t.channel] = t.offset;
                this->lost.erase(this->channels.at(t.channel).name);
            }
            for (const auto &key: cleared)
                this->offsets.erase(key);
            // A channel can get its value during the call.
            if (!req->waiting.empty() || !req->measured.empty()) continue;
        }
        const auto done = std::move(*req);
        this->requests.erase(req);
        lock.unlock();
        if (!tares.empty()) this->show_warning();
        if (done.cmd_key.empty()) {
            // The next deploy tries again. Until then, the hash keeps a stale tare from
            // applying.
            if (err)
                LOG(WARNING) << this->state.task.name
                             << ": failed to remove the tares of changed inputs: "
                             << err;
        } else if (!done.answered)
            this->state.answer(done.cmd_key, err, done.failure);
        lock.lock();
    }
}

x::errors::Error Tare::send(
    const std::vector<synnax::task::Tare> &tares,
    const std::vector<synnax::channel::Key> &cleared,
    const std::chrono::steady_clock::time_point deadline
) const {
    using std::chrono::system_clock;
    const auto left = deadline - std::chrono::steady_clock::now();
    const auto err = this->ctx->client->tasks.tare(
        this->state.task.key,
        tares,
        cleared,
        system_clock::now() + std::chrono::duration_cast<system_clock::duration>(left)
    );
    // The connection can fail after the Core made the change.
    if (!err.matches(
            {freighter::TIMEOUT,
             freighter::INTERRUPTED,
             freighter::UNREACHABLE,
             freighter::TRANSPORT,
             freighter::CANCELLED}
        ))
        return err;
    return x::errors::Error(
        err.type(),
        "The Core did not answer, so the change may or may not be saved. Try again once "
        "the Core answers."
    );
}

void Tare::installed(const bool replaced) {
    synnax::task::Task stored;
    x::errors::Error err;
    if (replaced)
        std::tie(stored, err) = this->ctx->client->tasks.retrieve(this->state.task.key);
    std::lock_guard lock(this->mu);
    if (replaced) {
        this->read_err = err;
        if (!err) this->load(stored.tares);
    }
    if (!this->stale.empty()) this->push({.cleared = std::exchange(this->stale, {})});
}

void Tare::show_warning() {
    Warning warning;
    {
        std::lock_guard lock(this->mu);
        if (this->read_err)
            warning = {
                .message = "Failed to read the tares",
                .description =
                    "A tare or a clear from during the deploy may not apply. "
                    "Check the tares of the task, and tare again if one is "
                    "wrong. The Core answered: " +
                    this->read_err.data(),
            };
        else if (!this->lost.empty())
            warning = {
                .message = "Tare cleared",
                .description = "The settings or the scale of " +
                               list_channels(this->lost) +
                               " changed, so the old tare no longer applies. Tare "
                               "again if you need it.",
            };
    }
    this->state.set_background_warning(Background::Tare, warning);
}

void Tare::begin_run() {
    {
        std::lock_guard lock(this->mu);
        this->running = true;
    }
    this->show_warning();
}

void Tare::end_run() {
    std::vector<Answer> answers;
    {
        std::lock_guard lock(this->mu);
        if (!std::exchange(this->running, false)) return;
        this->lost.clear();
        this->read_err = x::errors::NIL;
        for (auto &req: this->requests) {
            const auto names = this->stop_waiting(req);
            if (names.empty()) continue;
            answers.push_back(
                {req.cmd_key,
                 x::errors::Error(
                     errors::NOMINAL_SHUTDOWN_ERROR,
                     "The task stopped before " + list_channels(names) +
                         " had a value to tare. Start the task, then tare again."
                 )}
            );
        }
    }
    this->cv.notify_all();
    for (const auto &[cmd_key, err]: answers)
        this->state.answer(cmd_key, err, TARE_FAILURE);
}

void Tare::transform(const x::telem::Frame &fr) {
    std::lock_guard lock(this->mu);
    bool measured = false;
    for (auto &req: this->requests) {
        if (req.waiting.empty() || req.deadline <= std::chrono::steady_clock::now())
            continue;
        for (const auto &[key, series]: fr) {
            if (!req.waiting.contains(key)) continue;
            const auto avg = finite_avg(series);
            if (!avg.has_value()) continue;
            req.waiting.erase(key);
            req.measured.push_back({
                .channel = key,
                .offset = *avg,
                .input = this->channels.at(key).input,
                .time = x::telem::Timestamp::now(),
            });
            measured = true;
        }
    }
    if (measured) this->cv.notify_all();
    if (this->offsets.empty()) return;
    for (std::size_t i = 0; i < fr.size(); i++)
        if (const auto offset = this->offsets.find(fr.channels->at(i));
            offset != this->offsets.end())
            subtract(fr.series->at(i), offset->second);
}
}
