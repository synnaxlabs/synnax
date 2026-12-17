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

/// @brief the longest time a read of the sink waits for a response, so the state
/// pipeline sees a stop soon.
const auto RESPONSE_WAIT = 100 * x::telem::MILLISECOND;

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

/// @returns the error of a sent request whose data names the request, or nil when the
/// endpoint accepted it.
x::errors::Error
send_error(const Request &req, const Response &resp, const x::errors::Error &req_err) {
    if (req_err) return {req_err, req.describe() + ": " + req_err.data()};
    const auto status_err = errors::from_status(resp.status_code);
    if (!status_err) return x::errors::NIL;
    auto msg = req.describe() + " returned " + std::to_string(resp.status_code);
    if (!resp.body.empty()) msg += ": " + resp.body_excerpt();
    return {status_err, msg};
}

/// @returns true when the sink may send a request again after its temporary failure:
/// its endpoint is idempotent, it never reached the wire, or the server said that it
/// did not act on it (408, 429, or 503).
bool resendable(const bool idempotent, const Response &resp) {
    if (idempotent || !resp.sent) return true;
    const auto code = resp.status_code;
    return code == 408 || code == 429 || code == 503;
}

/// @returns err with a note that the device may have run the command, which is not
/// safe to send twice.
x::errors::Error not_resent(const x::errors::Error &err) {
    return {
        err,
        common::error_sentence(err) +
            " The device may have run the command, and the endpoint is not idempotent."
    };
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
    std::vector<bool> idempotent,
    Responses responses,
    RetryConfig retry_cfg
):
    Sink(std::move(cmd_keys)),
    processor(std::move(processor)),
    requests(std::move(requests)),
    writers(std::move(writers)),
    idempotent(std::move(idempotent)),
    retry_cfg(retry_cfg),
    retries(this->writers.size()),
    responses(std::move(responses)),
    response_warnings(this->writers.size()) {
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
        r.dropped = x::errors::NIL;
    }
    this->held_err = x::errors::NIL;
    std::lock_guard resp_lock(this->resp_mu);
    this->response_frames.clear();
    std::ranges::fill(this->response_warnings, std::string());
    return x::errors::NIL;
}

synnax::framer::WriterConfig WriteTaskSink::writer_config() const {
    return {
        .channels = this->responses.channels,
        .mode = common::data_saving_writer_mode(false),
    };
}

x::errors::Error WriteTaskSink::read(
    x::breaker::Breaker &,
    x::telem::Frame &fr,
    pipeline::Authorities &
) {
    std::unique_lock lock(this->resp_mu);
    this->resp_cv.wait_for(lock, RESPONSE_WAIT.chrono(), [this] {
        return !this->response_frames.empty();
    });
    fr.clear();
    if (this->response_frames.empty()) return x::errors::NIL;
    fr = std::move(this->response_frames.front());
    this->response_frames.pop_front();
    return x::errors::NIL;
}

bool WriteTaskSink::read_response(
    const std::size_t i,
    const Request &req,
    const Response &resp
) {
    std::lock_guard lock(this->resp_mu);
    if (i >= this->responses.readers.size() || !this->responses.readers[i])
        return false;
    auto &reader = *this->responses.readers[i];
    x::telem::Frame fr;
    const auto [msg, err] = reader.read(
        std::span(
            reinterpret_cast<const std::uint8_t *>(resp.body.data()),
            resp.body.size()
        ),
        x::telem::Timestamp::midpoint(resp.time_range.start, resp.time_range.end),
        fr
    );
    std::vector<std::string> problems;
    const auto source = "the response from " + req.describe();
    if (err)
        problems.push_back(
            "Failed to read " + source + ": " + common::error_sentence(err)
        );
    else if (!msg.has_value())
        problems.push_back("The body of " + source + " matches no message.");
    else
        for (const auto &f: reader.failures())
            problems.push_back(
                "Failed to read " + source + ": " + common::error_sentence(f.error)
            );
    if (!fr.empty()) {
        this->response_frames.push_back(std::move(fr));
        this->resp_cv.notify_all();
    }
    auto warning = x::strings::join(problems, " ");
    if (warning == this->response_warnings[i]) return false;
    this->response_warnings[i] = std::move(warning);
    return true;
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
            " The task stopped sending the command. Check the device and whether it ran "
            "the command, then send the command again if it did not."
        );
    if (!waiting.empty())
        description.push_back(
            x::strings::join(waiting, " ") +
            " The task sends the command again until the device accepts it."
        );
    std::vector<std::string> unread;
    {
        std::lock_guard resp_lock(this->resp_mu);
        for (const auto &w: this->response_warnings)
            if (!w.empty()) unread.push_back(w);
    }
    if (!unread.empty())
        description.push_back(
            x::strings::join(unread, " ") +
            " The state channels of the endpoint keep their last values."
        );
    if (description.empty()) return {};
    std::string message = "Failed to read response";
    if (!waiting.empty()) message = "Retrying command";
    if (!dropped.empty()) message = "Dropped command";
    return {
        .message = std::move(message),
        .description = x::strings::join(description, " "),
    };
}

void WriteTaskSink::run_retries() {
    std::unique_lock lock(this->mu);
    while (!this->stopping) {
        Retry *due = nullptr;
        for (auto &r: this->retries)
            if (r.request && (due == nullptr || r.next < due->next)) due = &r;
        if (due == nullptr) {
            this->cv.wait(lock);
            continue;
        }
        if (Clock::now() < due->next) {
            this->cv.wait_until(lock, due->next);
            continue;
        }
        const auto req = due->request.value();
        const auto i = static_cast<std::size_t>(due - this->retries.data());
        const bool idempotent = this->idempotent[i];
        due->sending = true;
        lock.unlock();
        const auto [resp, req_err] = this->processor->execute(req);
        auto err = send_error(req, resp, req_err);
        if (!err && this->read_response(i, req, resp)) this->warning_changed();
        const bool resend = resendable(idempotent, resp);
        if (err.matches(errors::TEMPORARY_ERROR) && !resend) err = not_resent(err);
        lock.lock();
        due->sending = false;
        this->cv.notify_all();
        const bool fatal = err && !err.matches(errors::TEMPORARY_ERROR);
        // stop() forgets a retry that was sending, but flush() returns its error.
        if (!due->request && !fatal) continue;
        const auto now = Clock::now();
        if (err.matches(errors::TEMPORARY_ERROR) && resend &&
            now + due->wait.chrono() < due->deadline) {
            due->err = err;
            due->next = now + due->wait.chrono();
            due->wait = std::min(due->wait * 2, this->retry_cfg.max_wait);
            continue;
        }
        due->request.reset();
        if (fatal)
            this->held_err = err;
        else
            due->dropped = err;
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
    // Queue i holds the requests of endpoint i in sample order. Each round sends the
    // front of each queue, so an endpoint gets its commands in order. A failed request
    // drops the rest of its queue, so an endpoint never repeats or holds back another.
    std::vector<std::deque<Request>> queues(this->writers.size());
    std::vector<std::string> refused;
    std::vector<std::string> error_msgs;
    std::string first_error_type;
    for (std::size_t i = 0; i < this->writers.size(); i++) {
        const auto &base = this->requests[i];
        const auto result = this->writers[i].write(
            frame,
            [&](std::span<const std::uint8_t> payload) {
                auto &req = queues[i].emplace_back(base);
                req.body.assign(payload.begin(), payload.end());
                return x::errors::NIL;
            }
        );
        if (result.refused)
            refused.push_back(
                "Dropped a command for " + base.describe() + ": " +
                result.refused.data() + "."
            );
        if (result.error) {
            if (first_error_type.empty()) first_error_type = result.error.type();
            error_msgs.push_back(base.describe() + ": " + result.error.data());
        }
    }

    {
        std::lock_guard lock(this->mu);
        for (std::size_t i = 0; i < queues.size(); i++)
            if (!queues[i].empty()) this->retries[i].request.reset();
    }

    bool sent = false;
    std::vector<bool> accepted(queues.size(), false);
    std::vector<std::optional<std::pair<Request, x::errors::Error>>> failed(
        queues.size()
    );
    std::vector<x::errors::Error> dropped(queues.size());
    std::vector<Request> batch;
    std::vector<std::size_t> owners;
    while (true) {
        batch.clear();
        owners.clear();
        {
            // A retry that is on the wire would land after the newer command, so its
            // endpoint waits for it, and the other endpoints send.
            std::unique_lock lock(this->mu);
            this->cv.wait(lock, [&] {
                bool waiting = false;
                for (std::size_t i = 0; i < queues.size(); i++) {
                    if (queues[i].empty()) continue;
                    if (!this->retries[i].sending) return true;
                    waiting = true;
                }
                return !waiting;
            });
            for (std::size_t i = 0; i < queues.size(); i++)
                if (!queues[i].empty() && !this->retries[i].sending) {
                    batch.push_back(queues[i].front());
                    owners.push_back(i);
                }
        }
        if (batch.empty()) break;
        auto results = this->processor->execute(batch);
        for (std::size_t j = 0; j < results.size(); j++) {
            const auto i = owners[j];
            auto &queue = queues[i];
            auto &[resp, req_err] = results[j];
            const auto err = send_error(batch[j], resp, req_err);
            if (!err) {
                sent = true;
                accepted[i] = true;
                queue.pop_front();
                this->read_response(i, batch[j], resp);
                continue;
            }
            error_msgs.push_back(err.data());
            if (!err.matches(errors::TEMPORARY_ERROR)) {
                if (first_error_type.empty()) first_error_type = err.type();
                queue.clear();
                continue;
            }
            if (!resendable(this->idempotent[i], resp)) {
                dropped[i] = not_resent(err);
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
            if (accepted[i]) r.dropped = x::errors::NIL;
            if (dropped[i]) {
                r.dropped = dropped[i];
                continue;
            }
            auto &f = failed[i];
            if (!f.has_value()) continue;
            r.dropped = x::errors::NIL;
            r.request = std::move(f->first);
            r.err = f->second;
            r.next = now + this->retry_cfg.initial_wait.chrono();
            r.deadline = now + this->retry_cfg.window.chrono();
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

    auto [responses, responses_err] = build_responses(*ctx->client, cfg.endpoints);
    if (responses_err) return {common::ConfigureResult{}, responses_err};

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
        std::move(writers),
        idempotent_endpoints(cfg.endpoints),
        std::move(responses)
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

std::pair<Responses, x::errors::Error> create_responses(
    const driver::icd::Resources &resources,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints
) {
    const auto commands = command_keys(endpoints);
    Responses responses;
    // Every endpoint writes through one writer, so no two may read into one channel.
    std::map<synnax::channel::Key, std::string> owners;
    for (const auto &ep: endpoints) {
        if (ep.disabled) continue;
        auto &reader = responses.readers.emplace_back();
        if (ep.responses.empty()) continue;
        const auto name = endpoint_name(ep.method, ep.path);
        const auto ic = ep.icd.has_value() ? std::ranges::find(
                                                 resources.icds,
                                                 *ep.icd,
                                                 &synnax::icd::ICD::key
                                             )
                                           : resources.icds.end();
        if (ic == resources.icds.end())
            return {
                Responses{},
                x::errors::Error(
                    driver::errors::CONFIGURATION_ERROR,
                    name +
                        " reads its responses as messages of an ICD that does not exist"
                ),
            };
        auto [r, err] = driver::icd::Reader::create(
            {{.ic = *ic, .reads = ep.responses}},
            resources.channels,
            resources.enumerations
        );
        if (err) return {Responses{}, err.wrap(name)};
        for (const auto key: r.channels()) {
            if (commands.contains(key))
                return {
                    Responses{},
                    x::errors::Error(
                        driver::errors::CONFIGURATION_ERROR,
                        name + " reads its response into the command channel " +
                            std::to_string(key)
                    ),
                };
            const auto [other, claimed] = owners.try_emplace(key, name);
            if (!claimed)
                return {
                    Responses{},
                    x::errors::Error(
                        driver::errors::CONFIGURATION_ERROR,
                        other->second + " and " + name +
                            " read their responses into the same channel " +
                            std::to_string(key)
                    ),
                };
            responses.channels.push_back(key);
        }
        reader = std::move(r);
    }
    return {std::move(responses), x::errors::NIL};
}

std::pair<Responses, x::errors::Error> build_responses(
    const synnax::Synnax &client,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints
) {
    std::set<synnax::icd::Key> icd_keys;
    std::set<synnax::channel::Key> channel_keys;
    for (const auto &ep: endpoints) {
        if (ep.disabled || ep.responses.empty()) continue;
        if (ep.icd.has_value()) icd_keys.insert(*ep.icd);
        for (const auto &rm: ep.responses)
            for (const auto &b: rm.bindings)
                if (b.channel != 0) channel_keys.insert(b.channel);
    }
    if (icd_keys.empty()) return create_responses({}, endpoints);
    const auto [resources, retrieve_err] = driver::icd::retrieve(
        client,
        icd_keys,
        channel_keys
    );
    if (retrieve_err) return {Responses{}, retrieve_err};
    return create_responses(resources, endpoints);
}

std::vector<bool>
idempotent_endpoints(const std::vector<::synnax::http::WriteEndpoint> &endpoints) {
    std::vector<bool> idempotent;
    for (const auto &ep: endpoints)
        if (!ep.disabled)
            idempotent.push_back(
                ep.idempotent || is_idempotent(parse_method(ep.method).first)
            );
    return idempotent;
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
