// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <deque>
#include <map>
#include <mutex>
#include <optional>
#include <set>
#include <span>
#include <string>
#include <unordered_map>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/http/json.gen.h"
#include "x/cpp/payload/types.gen.h"
#include "x/cpp/strings/strings.h"

#include "driver/common/common.h"
#include "driver/errors/errors.h"
#include "driver/http/device/device.h"
#include "driver/http/errors/errors.h"
#include "driver/http/write_task.h"
#include "driver/icd/retrieve.h"
#include "driver/icd/writer.h"

namespace driver::http {
namespace {
/// @brief the content type of a request body in each message format.
const std::unordered_map<std::string, std::string> CONTENT_TYPES = {
    {x::payload::FORMAT_JSON, "application/json"},
    {x::payload::FORMAT_TEXT, "text/plain"},
    {x::payload::FORMAT_BINARY, "application/octet-stream"},
};

/// @returns the command channels of the enabled endpoints.
std::set<synnax::channel::Key>
command_keys(const std::vector<::synnax::http::WriteEndpoint> &endpoints) {
    std::set<synnax::channel::Key> keys;
    for (const auto &ep: endpoints) {
        if (ep.disabled || !ep.message.has_value()) continue;
        for (const auto &b: ep.message->bindings)
            if (const auto *cb = std::get_if<synnax::icd::ChannelWriteBinding>(&b))
                keys.insert(cb->channel);
    }
    return keys;
}

/// @returns the method and URL of req, to name it in a status.
std::string describe(const Request &req) {
    return std::string(to_string(req.method)) + " " + req.url;
}

/// @returns the error of a sent request whose data names the request, or nil when the
/// endpoint accepted it.
x::errors::Error
send_error(const Request &req, const Response &resp, const x::errors::Error &req_err) {
    if (req_err) return {req_err, describe(req) + ": " + req_err.data()};
    const auto status_err = errors::from_status(resp.status_code);
    if (!status_err) return x::errors::NIL;
    auto msg = describe(req) + " returned " + std::to_string(resp.status_code);
    if (!resp.body.empty()) msg += ": " + resp.body_excerpt();
    return {status_err, msg};
}
}

std::pair<WriteTaskConfig, x::errors::Error>
WriteTaskConfig::parse(const synnax::task::Task &task) {
    auto parser = x::json::Parser(task.config);
    WriteTaskConfig cfg;
    static_cast<::synnax::http::WriteConfig &>(
        cfg
    ) = ::synnax::http::WriteConfig::parse(parser);
    if (!cfg.device) parser.field_err("device", "this field is required");
    for (const auto &ep: cfg.endpoints)
        validate_request(ep, parser);
    if (std::ranges::all_of(cfg.endpoints, &::synnax::http::WriteEndpoint::disabled))
        parser.field_err("endpoints", "at least one enabled endpoint is required");
    if (!parser.ok()) return {std::move(cfg), parser.error()};
    return {std::move(cfg), x::errors::NIL};
}

WriteTaskSink::WriteTaskSink(
    std::vector<synnax::channel::Key> cmd_keys,
    std::shared_ptr<Processor> processor,
    std::vector<Request> requests,
    std::vector<driver::icd::Writer> writers,
    RetryConfig retry_cfg
):
    Sink(std::move(cmd_keys)),
    processor(std::move(processor)),
    requests(std::move(requests)),
    writers(std::move(writers)),
    retry_cfg(retry_cfg),
    retries(this->writers.size()) {
    this->retry_thread = std::thread(&WriteTaskSink::run_retries, this);
}

WriteTaskSink::~WriteTaskSink() {
    {
        std::lock_guard lock(this->mu);
        this->stopping = true;
    }
    this->cv.notify_all();
    this->retry_thread.join();
}

x::errors::Error WriteTaskSink::start(const std::string &, x::breaker::Breaker &) {
    std::lock_guard lock(this->mu);
    for (auto &r: this->retries) {
        r.request.reset();
        r.waiting.clear();
        r.lost.clear();
        r.dropped = x::errors::NIL;
    }
    this->held_err = x::errors::NIL;
    return x::errors::NIL;
}

void WriteTaskSink::Retry::drop(const x::errors::Error &err) {
    this->request.reset();
    this->lost.merge(this->waiting);
    this->waiting.clear();
    this->dropped = err;
}

void WriteTaskSink::Retry::accept(driver::icd::Writer::Fields fields) {
    this->before = std::move(fields);
    this->ahead = false;
    this->waiting.clear();
}

void WriteTaskSink::Retry::replace(const synnax::channel::Key channel) {
    this->lost.erase(channel);
    if (this->lost.empty()) this->dropped = x::errors::NIL;
}

void WriteTaskSink::drop_retries(std::unique_lock<std::mutex> &lock) {
    for (auto &r: this->retries)
        r.request.reset();
    // A retry that is on the wire would land after the task stops.
    this->cv.wait(lock, [this] {
        return std::ranges::none_of(this->retries, &Retry::sending);
    });
}

x::errors::Error WriteTaskSink::flush() {
    std::unique_lock lock(this->mu);
    this->drop_retries(lock);
    return std::exchange(this->held_err, x::errors::NIL);
}

x::errors::Error WriteTaskSink::stop() {
    std::unique_lock lock(this->mu);
    this->drop_retries(lock);
    return x::errors::NIL;
}

common::Warning WriteTaskSink::held_warning() {
    std::lock_guard lock(this->mu);
    if (this->held_err)
        return {
            .message = "Failed to write commands",
            .description = common::error_sentence(this->held_err),
        };
    std::vector<std::string> dropped;
    std::vector<std::string> waiting;
    for (const auto &r: this->retries)
        if (r.dropped)
            dropped.push_back(common::error_sentence(r.dropped));
        else if (r.request)
            waiting.push_back(common::error_sentence(r.err));
    std::vector<std::string> description;
    if (!dropped.empty())
        description.push_back(
            x::strings::join(dropped, " ") +
            " The task stopped sending the command. Check the device, then send the "
            "command again."
        );
    if (!waiting.empty())
        description.push_back(
            x::strings::join(waiting, " ") +
            " The task sends the command again until the device accepts it."
        );
    if (description.empty()) return {};
    return {
        .message = dropped.empty() ? "Retrying command" : "Dropped command",
        .description = x::strings::join(description, " "),
    };
}

void WriteTaskSink::run_retries() {
    std::unique_lock lock(this->mu);
    while (!this->stopping) {
        Retry *due = nullptr;
        for (auto &r: this->retries)
            if (r.request && !r.paused && (due == nullptr || r.next < due->next))
                due = &r;
        if (due == nullptr) {
            this->cv.wait(lock);
            continue;
        }
        if (Clock::now() < due->next) {
            this->cv.wait_until(lock, due->next);
            continue;
        }
        const auto req = due->request.value();
        due->sending = true;
        lock.unlock();
        const auto [resp, req_err] = this->processor->execute(req);
        const auto err = send_error(req, resp, req_err);
        lock.lock();
        due->sending = false;
        if (!err) due->accept(std::move(due->fields));
        this->cv.notify_all();
        const bool fatal = err && !err.matches(errors::TEMPORARY_ERROR);
        // stop() forgets a retry that was sending, but flush() returns its error.
        if (!due->request && !fatal) continue;
        const auto now = Clock::now();
        if (err.matches(errors::TEMPORARY_ERROR) &&
            now + due->wait.chrono() < due->deadline) {
            due->err = err;
            due->next = now + due->wait.chrono();
            due->wait = std::min(due->wait * 2, this->retry_cfg.max_wait);
            continue;
        }
        if (err && !fatal)
            due->drop(err);
        else {
            due->request.reset();
            if (fatal) this->held_err = err;
        }
        lock.unlock();
        this->warning_changed();
        lock.lock();
    }
}

x::errors::Error WriteTaskSink::write(x::telem::Frame &frame) {
    {
        std::lock_guard lock(this->mu);
        if (this->held_err) return std::exchange(this->held_err, x::errors::NIL);
    }
    struct Message {
        Request request;
        driver::icd::Writer::Fields fields;
    };
    // Queue i holds the messages of endpoint i in sample order. Each round sends the
    // front of each queue, so an endpoint gets its commands in order. A failed request
    // drops the rest of its queue, so an endpoint never repeats or holds back another.
    std::vector<std::deque<Message>> queues(this->writers.size());
    std::vector<std::string> refused;
    std::vector<std::string> error_msgs;
    std::string first_error_type;
    const auto build = [&](const std::size_t i) {
        auto &r = this->retries[i];
        if (r.request && Clock::now() >= r.deadline) r.drop(r.err);
        if (!r.request) {
            // A field that still holds a dropped command would send it with the command
            // of another field.
            if (r.ahead) this->writers[i].restore(r.before);
            r.accept(this->writers[i].fields());
        }
        const auto &base = this->requests[i];
        const auto result = this->writers[i].write(
            frame,
            [&](std::span<const std::uint8_t> payload) {
                auto &m = queues[i].emplace_back(base, this->writers[i].fields());
                m.request.body.assign(payload.begin(), payload.end());
                return x::errors::NIL;
            }
        );
        if (!queues[i].empty()) r.request.reset();
        if (result.refused)
            refused.push_back(
                "Dropped a command for " + describe(base) + ": " +
                result.refused.data() + "."
            );
        if (result.error) {
            if (first_error_type.empty()) first_error_type = result.error.type();
            error_msgs.push_back(describe(base) + ": " + result.error.data());
        }
    };
    std::vector<bool> unbuilt(this->writers.size(), false);
    for (std::size_t i = 0; i < this->writers.size(); i++)
        for (const auto &[key, _]: frame)
            if (this->writers[i].binds(key)) unbuilt[i] = true;

    bool sent = false;
    std::vector<std::optional<driver::icd::Writer::Fields>> accepted(queues.size());
    std::vector<bool> rejected(queues.size(), false);
    std::vector<std::optional<std::pair<Message, x::errors::Error>>> failed(
        queues.size()
    );
    std::vector<Request> batch;
    std::vector<std::size_t> owners;
    while (true) {
        batch.clear();
        owners.clear();
        {
            // A retry that is on the wire would land after the newer command, and its
            // end decides which commands the newer message holds. So its endpoint waits
            // for it, and the other endpoints send.
            std::unique_lock lock(this->mu);
            for (std::size_t i = 0; i < queues.size(); i++)
                this->retries[i].paused = unbuilt[i];
            this->cv.wait(lock, [&] {
                bool waiting = false;
                for (std::size_t i = 0; i < queues.size(); i++) {
                    if (!unbuilt[i] && queues[i].empty()) continue;
                    if (!this->retries[i].sending) return true;
                    waiting = true;
                }
                return !waiting;
            });
            for (std::size_t i = 0; i < queues.size(); i++) {
                if (this->retries[i].sending) continue;
                if (unbuilt[i]) build(i);
                unbuilt[i] = false;
                if (queues[i].empty()) continue;
                batch.push_back(queues[i].front().request);
                owners.push_back(i);
            }
        }
        if (batch.empty() && std::ranges::contains(unbuilt, true)) continue;
        if (batch.empty()) break;
        auto results = this->processor->execute(batch);
        for (std::size_t j = 0; j < results.size(); j++) {
            const auto i = owners[j];
            auto &queue = queues[i];
            auto &[resp, req_err] = results[j];
            const auto err = send_error(batch[j], resp, req_err);
            if (!err) {
                sent = true;
                accepted[i] = std::move(queue.front().fields);
                queue.pop_front();
                continue;
            }
            error_msgs.push_back(err.data());
            rejected[i] = true;
            if (!err.matches(errors::TEMPORARY_ERROR)) {
                if (first_error_type.empty()) first_error_type = err.type();
                queue.clear();
                continue;
            }
            // The last request of the queue holds the latest command of each field.
            failed[i].emplace(std::move(queue.back()), err);
            queue.clear();
        }
    }
    if (sent) this->set_state();

    {
        std::lock_guard lock(this->mu);
        const auto now = Clock::now();
        for (std::size_t i = 0; i < queues.size(); i++) {
            auto &r = this->retries[i];
            if (!accepted[i] && !rejected[i]) continue;
            for (const auto &[key, _]: frame)
                r.replace(key);
            if (accepted[i]) r.accept(std::move(*accepted[i]));
            if (rejected[i]) r.ahead = true;
            auto &f = failed[i];
            if (!f) continue;
            for (const auto &[key, _]: frame)
                r.waiting.erase(key);
            const auto window_end = now + this->retry_cfg.window.chrono();
            r.deadline = r.waiting.empty() ? window_end
                                           : std::min(r.deadline, window_end);
            for (const auto &[key, _]: frame)
                if (this->writers[i].binds(key)) r.waiting.insert(key);
            r.request = std::move(f->first.request);
            r.fields = std::move(f->first.fields);
            r.err = f->second;
            r.next = now + this->retry_cfg.initial_wait.chrono();
            r.wait = this->retry_cfg.initial_wait * 2;
        }
    }
    this->cv.notify_all();

    if (!refused.empty())
        this->warn({
            .message = "Skipped invalid command",
            .description = x::strings::join(refused, " "),
        });

    if (first_error_type.empty()) return x::errors::NIL;
    return {first_error_type, x::strings::join(error_msgs, "; ")};
}

std::pair<common::ConfigureResult, x::errors::Error> configure_write(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const std::shared_ptr<Processor> &processor,
    const secret::Reader &reader
) {
    auto [cfg, parse_err] = WriteTaskConfig::parse(task);
    if (parse_err) return {common::ConfigureResult{}, parse_err};

    auto [writers, writers_err] = build_writers(*ctx->client, cfg.endpoints);
    if (writers_err) return {common::ConfigureResult{}, writers_err};

    auto [conn, conn_err] = device::retrieve_connection(
        *ctx->client,
        reader,
        cfg.device.value()
    );
    if (conn_err) return {common::ConfigureResult{}, conn_err};

    auto requests = build_requests(conn, cfg.endpoints, writers);
    const auto keys = command_keys(cfg.endpoints);
    auto sink = std::make_unique<WriteTaskSink>(
        std::vector(keys.begin(), keys.end()),
        processor,
        std::move(requests),
        std::move(writers)
    );

    auto write_task = std::make_unique<common::WriteTask>(
        task,
        ctx,
        x::breaker::Config{.name = task.name},
        std::move(sink)
    );

    return {
        common::ConfigureResult{
            .task = std::move(write_task),
            .auto_start = cfg.auto_start,
        },
        x::errors::NIL,
    };
}

std::pair<std::vector<driver::icd::Writer>, x::errors::Error> build_writers(
    const synnax::Synnax &client,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints
) {
    std::set<synnax::icd::Key> icd_keys;
    for (const auto &ep: endpoints)
        if (!ep.disabled && ep.icd.has_value()) icd_keys.insert(*ep.icd);
    const auto [resources, retrieve_err] = driver::icd::retrieve(
        client,
        icd_keys,
        command_keys(endpoints)
    );
    if (retrieve_err) return {std::vector<driver::icd::Writer>(), retrieve_err};
    std::vector<driver::icd::Writer> writers;
    writers.reserve(endpoints.size());
    for (const auto &ep: endpoints) {
        if (ep.disabled) continue;
        const auto name = endpoint_name(ep.method, ep.path);
        if (!ep.icd.has_value() || !ep.message.has_value())
            return {
                std::vector<driver::icd::Writer>(),
                x::errors::Error(
                    driver::errors::CONFIGURATION_ERROR,
                    name + " sends no message. Open the task and pick a message for it."
                ),
            };
        const auto ic = std::ranges::find(
            resources.icds,
            *ep.icd,
            &synnax::icd::ICD::key
        );
        if (ic == resources.icds.end())
            return {
                std::vector<driver::icd::Writer>(),
                x::errors::Error(
                    driver::errors::CONFIGURATION_ERROR,
                    name + ": ICD " + ep.icd->to_string() + " does not exist"
                ),
            };
        auto [writer, err] = driver::icd::Writer::create(
            *ep.message,
            *ic,
            resources.channels,
            resources.enumerations
        );
        if (err) return {std::vector<driver::icd::Writer>(), err.wrap(name)};
        writers.push_back(std::move(writer));
    }
    return {std::move(writers), x::errors::NIL};
}

std::vector<Request> build_requests(
    const device::ConnectionConfig &conn,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints,
    const std::vector<driver::icd::Writer> &writers
) {
    std::vector<Request> requests;
    requests.reserve(writers.size());
    for (const auto &ep: endpoints) {
        if (ep.disabled) continue;
        auto req_cfg = request_config(ep);
        req_cfg.request_content_type = CONTENT_TYPES.at(
            writers.at(requests.size()).format()
        );
        requests.push_back(device::build_request(conn, req_cfg));
    }
    return requests;
}
}
