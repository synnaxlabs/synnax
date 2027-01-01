// Copyright 2027 Synnax Labs, Inc.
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
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/http/json.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/json/json.h"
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
/// endpoint accepted it and the whole answer came. A 4xx or 5xx status decides the
/// error, however the rest of the answer ended.
x::errors::Error
send_error(const Request &req, const Response &resp, const x::errors::Error &req_err) {
    // A lower status is none, a lost answer, or a redirect whose next request failed.
    if (req_err && resp.status_code < 400)
        return {req_err, req.describe() + ": " + req_err.data()};
    const auto status_err = errors::from_status(resp.status_code);
    if (!status_err) return x::errors::NIL;
    auto msg = req.describe() + " returned " + std::to_string(resp.status_code);
    if (!resp.body.empty()) msg += ": " + resp.body_excerpt();
    return {status_err, msg};
}

/// @returns true when the sink may send a request again after its temporary failure:
/// its endpoint is idempotent, it never reached the wire, or the server said that it
/// did not act on it (408, 425, 429, or 503).
bool resendable(const bool idempotent, const Response &resp) {
    if (idempotent || !resp.sent) return true;
    const auto code = resp.status_code;
    return code == 408 || code == 425 || code == 429 || code == 503;
}

/// @returns true when a 2xx status arrived, so the device took the request, even when
/// the rest of its answer was lost.
bool device_accepted(const Response &resp) {
    return !errors::from_status(resp.status_code);
}

/// @returns what the device answered to a sent request: the status code and the start
/// of the body, or the error of a request that got no response.
std::string
answer_of(const Request &req, const Response &resp, const x::errors::Error &req_err) {
    auto text = req.describe() + " ";
    if (req_err) return text + "failed: " + req_err.data();
    text += std::to_string(resp.status_code);
    if (!resp.body.empty()) text += " " + resp.body_excerpt();
    return text;
}

/// @returns the sentences that are not empty, joined into one text.
std::string join_sentences(std::vector<std::string> &sentences) {
    std::erase_if(sentences, [](const auto &sentence) { return sentence.empty(); });
    return x::strings::join(sentences, " ");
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

bool WriteTaskSink::skip_refused(
    std::deque<Message> &messages,
    std::set<synnax::channel::Key> &channels
) {
    auto held = channels;
    // The commands of the dropped messages, which the next message holds too.
    std::set<synnax::channel::Key> carried;
    for (; !messages.empty(); messages.pop_front()) {
        auto &newer = messages.front().channels;
        std::erase_if(held, [&](const auto channel) {
            return newer.contains(channel);
        });
        newer.merge(carried);
        if (held.empty()) return true;
        carried = std::move(newer);
    }
    channels.merge(carried);
    return false;
}

std::pair<WriteTaskConfig, x::errors::Error>
WriteTaskConfig::parse(const synnax::task::Task &task) {
    auto parser = x::json::Parser(task.config);
    WriteTaskConfig cfg;
    static_cast<::synnax::http::WriteConfig &>(
        cfg
    ) = ::synnax::http::WriteConfig::parse(parser);
    if (!cfg.device) parser.field_err("device", "this field is required");
    if (std::ranges::all_of(cfg.endpoints, &::synnax::http::WriteEndpoint::disabled))
        parser.field_err("endpoints", "at least one enabled endpoint is required");
    if (!parser.ok()) return {std::move(cfg), parser.error()};
    return {std::move(cfg), x::errors::NIL};
}

WriteTaskSink::WriteTaskSink(
    const std::vector<synnax::channel::Channel> &commands,
    std::shared_ptr<Processor> processor,
    device::RequestBuilder builder,
    std::vector<driver::icd::Writer> writers,
    std::vector<bool> idempotent,
    RetryConfig retry_cfg
):
    Sink(commands),
    processor(std::move(processor)),
    builder(std::move(builder)),
    retry_cfg(retry_cfg) {
    for (std::size_t i = 0; i < writers.size(); i++)
        this->endpoints.push_back({
            .writer = std::move(writers[i]),
            .idempotent = idempotent.at(i),
        });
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
    auto [requests, err] = this->builder();
    if (err) return err;
    std::unique_lock lock(this->mu);
    this->drop_retries(lock);
    for (std::size_t i = 0; i < this->endpoints.size(); i++) {
        this->endpoints[i].request = std::move(requests.at(i));
        this->endpoints[i].dropped.clear();
        this->endpoints[i].lost_answer = x::errors::NIL;
    }
    return x::errors::NIL;
}

void WriteTaskSink::Endpoint::drop() {
    auto &r = this->retry.value();
    this->dropped.merge(r.message.channels);
    this->drop_err = r.err;
    this->retry.reset();
}

void WriteTaskSink::drop_retries(std::unique_lock<std::mutex> &lock) {
    for (auto &e: this->endpoints)
        e.claimed = true;
    // A retry that is on the wire would land after the task stops.
    this->cv.wait(lock, [this] { return this->retrying == nullptr; });
    for (auto &e: this->endpoints) {
        e.retry.reset();
        e.claimed = false;
    }
}

x::errors::Error WriteTaskSink::flush() {
    std::unique_lock lock(this->mu);
    this->drop_retries(lock);
    return x::errors::NIL;
}

x::errors::Error WriteTaskSink::stop() {
    std::unique_lock lock(this->mu);
    this->drop_retries(lock);
    return x::errors::NIL;
}

common::Warning WriteTaskSink::held_warning() {
    std::lock_guard lock(this->mu);
    std::vector<std::string> dropped;
    std::set<synnax::channel::Key> channels;
    std::vector<std::string> waiting;
    std::vector<std::string> lost;
    for (const auto &e: this->endpoints) {
        if (e.lost_answer) lost.push_back(common::error_sentence(e.lost_answer));
        if (!e.dropped.empty()) {
            dropped.push_back(common::error_sentence(e.drop_err));
            channels.insert(e.dropped.begin(), e.dropped.end());
        } else if (e.retry)
            waiting.push_back(common::error_sentence(e.retry->err));
    }
    std::vector<std::string> description;
    std::string message = waiting.empty() ? "Could not read answer"
                                          : "Retrying command";
    if (!dropped.empty()) {
        std::vector<std::string> names;
        names.reserve(channels.size());
        for (const auto channel: channels)
            names.push_back(this->command_name(channel).value());
        const bool one = names.size() == 1;
        const std::string commands = one ? "command" : "commands";
        message = "Dropped " + commands;
        description.push_back(
            x::strings::join(dropped, " ") + " The task stopped sending the last " +
            commands + " on " + x::strings::join(names, ", ") +
            ". Check the device and whether it ran the " + commands +
            ", then send the " + commands + " again if it did not. Until you send " +
            (one ? "it" : "them") + " again, the next request of " +
            (one ? "the endpoint" : "each endpoint") + " sends the earlier " +
            commands + " on " + (one ? "this channel." : "these channels.") +
            " A field with no earlier command sends its default. With no default, the "
            "request waits for a new command of the field."
        );
    }
    if (!waiting.empty())
        description.push_back(
            x::strings::join(waiting, " ") +
            " The task sends the command again until the device accepts it."
        );
    if (!lost.empty())
        description.push_back(
            x::strings::join(lost, " ") +
            " The device accepted the command, so do not send it again."
        );
    if (description.empty()) return {};
    return {
        .message = std::move(message),
        .description = x::strings::join(description, " "),
    };
}

void WriteTaskSink::run_retries() {
    std::unique_lock lock(this->mu);
    while (!this->stopping) {
        Endpoint *due = nullptr;
        for (auto &e: this->endpoints)
            if (e.retry && !e.claimed &&
                (due == nullptr || e.retry->next < due->retry.value().next))
                due = &e;
        if (due == nullptr) {
            this->cv.wait(lock);
            continue;
        }
        if (const auto next = due->retry.value().next; Clock::now() < next) {
            this->cv.wait_until(lock, next);
            continue;
        }
        // Nothing else changes the retry until retrying is null again.
        auto &retry = due->retry.value();
        const auto req = retry.message.request;
        this->retrying = due;
        lock.unlock();
        const auto [resp, req_err] = this->processor->execute(req);
        auto err = send_error(req, resp, req_err);
        const bool resend = resendable(due->idempotent, resp);
        const bool lost = err && device_accepted(resp);
        if (err.matches(errors::TEMPORARY_ERROR) && !resend && !lost)
            err = not_resent(err);
        this->log_command(
            "retried a command; device answered: " + answer_of(req, resp, req_err)
        );
        lock.lock();
        this->retrying = nullptr;
        this->cv.notify_all();
        if (err && !lost) {
            retry.err = err;
            retry.next = Clock::now() + retry.wait.chrono();
            retry.wait = std::min(retry.wait * 2, this->retry_cfg.max_wait);
            if (err.matches(errors::TEMPORARY_ERROR) && resend &&
                retry.next < retry.deadline)
                continue;
            due->drop();
            this->log_command("dropped a command: " + err.message());
        } else {
            due->lost_answer = err;
            due->writer.restore(std::move(retry.message.fields));
            due->retry.reset();
        }
        lock.unlock();
        this->warning_changed();
        lock.lock();
    }
}

x::errors::Error WriteTaskSink::write(x::telem::Frame &frame) {
    std::unique_lock lock(this->mu);
    // The messages of an endpoint in sample order. Each round sends the front of each
    // queue, so an endpoint gets its commands in order. A message that fails with a
    // temporary error ends its queue, so an endpoint never repeats or holds back
    // another.
    struct Queue {
        Endpoint *endpoint;
        std::deque<Message> messages;
        /// @brief the fields of the writer after the last message that went through.
        driver::icd::Writer::Fields accepted;
    };
    std::deque<Queue> queues;
    std::vector<std::string> invalid;
    std::vector<std::string> replaced;
    // How many commands the refused messages in replaced held.
    std::size_t replaced_commands = 0;
    bool refused = false;
    const auto build = [&](Endpoint &e) {
        if (e.retry && Clock::now() >= e.retry->deadline) e.drop();
        auto &q = queues
                      .emplace_back(&e, std::deque<Message>(), e.writer.sent_fields());
        // A newer message also holds the commands that still wait.
        if (e.retry) e.writer.restore(std::move(e.retry->message.fields));
        const auto result = e.writer.write(
            frame,
            [&](std::span<const std::uint8_t> payload) {
                auto &m = q.messages.emplace_back(
                    e.request,
                    e.writer.fields(),
                    e.writer.commanded()
                );
                m.request.body.assign(payload.begin(), payload.end());
                for (const auto channel: m.channels)
                    e.dropped.erase(channel);
                return x::errors::NIL;
            }
        );
        if (e.retry && q.messages.empty()) {
            // Nothing replaces the retry, such as after an invalid command.
            e.retry->message.fields = e.writer.fields();
            e.writer.restore(std::move(q.accepted));
        }
        for (const auto &err: {result.refused, result.error})
            if (err)
                invalid.push_back(
                    "Dropped a command for " + e.request.describe() + ": " +
                    err.data() + "."
                );
        for (const auto channel: result.refused_channels)
            this->refuse(channel);
    };
    // A retry that is on the wire would land after the newer command, and its end
    // decides which commands the newer message holds. So its endpoint joins late.
    Endpoint *late = nullptr;
    for (auto &e: this->endpoints) {
        if (!e.writer.binds(frame)) continue;
        e.claimed = true;
        if (&e == this->retrying)
            late = &e;
        else
            build(e);
    }

    bool sent = false;
    std::vector<Request> batch;
    std::vector<Queue *> owners;
    while (true) {
        if (late != nullptr && late != this->retrying)
            build(*std::exchange(late, nullptr));
        batch.clear();
        owners.clear();
        for (auto &q: queues)
            if (!q.messages.empty()) {
                batch.push_back(q.messages.front().request);
                owners.push_back(&q);
            }
        if (batch.empty()) {
            if (late == nullptr) break;
            this->cv.wait(lock, [&] { return late != this->retrying; });
            continue;
        }
        lock.unlock();
        const auto results = this->processor->execute(batch);
        lock.lock();
        for (std::size_t j = 0; j < results.size(); j++) {
            auto &[e, messages, accepted] = *owners[j];
            const auto &[resp, req_err] = results[j];
            if (this->logging_answers())
                this->answer(answer_of(batch[j], resp, req_err));
            const auto err = send_error(batch[j], resp, req_err);
            if (device_accepted(resp)) {
                sent = true;
                e->lost_answer = err;
                accepted = std::move(messages.front().fields);
                messages.pop_front();
                e->retry.reset();
                continue;
            }
            if (!err.matches(errors::TEMPORARY_ERROR)) {
                auto channels = std::move(messages.front().channels);
                if (e->retry) channels.merge(e->retry->message.channels);
                e->retry.reset();
                messages.pop_front();
                if (skip_refused(messages, channels)) {
                    const auto count = channels.size();
                    replaced_commands += count;
                    replaced.push_back(
                        common::error_sentence(err) +
                        (count == 1
                             ? " The task dropped the command and sent the next one."
                             : " The task dropped the commands and sent the next ones.")
                    );
                    continue;
                }
                e->writer.restore(std::move(accepted));
                for (const auto channel: channels)
                    this->refuse(channel);
                e->dropped.merge(channels);
                e->drop_err = err;
                refused = true;
                continue;
            }
            e->writer.restore(std::move(accepted));
            if (!resendable(e->idempotent, resp)) {
                // The device may have run the message, and each later message repeats
                // its commands, so none of them goes out again.
                for (auto &m: messages)
                    e->dropped.merge(m.channels);
                if (e->retry) e->dropped.merge(e->retry->message.channels);
                e->drop_err = not_resent(err);
                e->retry.reset();
                messages.clear();
                continue;
            }
            const auto now = Clock::now();
            // The last message holds the latest command of each field.
            Retry retry{
                .message = std::move(messages.back()),
                .err = err,
                .next = now + this->retry_cfg.initial_wait.chrono(),
                .deadline = now + this->retry_cfg.window.chrono(),
                .wait = this->retry_cfg.initial_wait * 2,
            };
            messages.pop_back();
            auto &channels = retry.message.channels;
            for (auto &m: messages)
                channels.merge(m.channels);
            if (e->retry) {
                // A command that still waits keeps the end of its window.
                const auto newer = channels.size();
                channels.merge(e->retry->message.channels);
                if (channels.size() > newer) retry.deadline = e->retry->deadline;
            }
            e->retry = std::move(retry);
            messages.clear();
        }
    }
    for (auto &e: this->endpoints)
        e.claimed = false;
    lock.unlock();
    this->cv.notify_all();
    if (sent) this->set_state();

    // The next write without a warning shows held_warning() again.
    common::Warning warning;
    if (refused || !replaced.empty()) warning = this->held_warning();
    if (!replaced.empty()) {
        const bool one = replaced_commands == 1 &&
                         !warning.message.starts_with("Dropped ");
        warning.message = one ? "Dropped command" : "Dropped commands";
        replaced.push_back(std::move(warning.description));
        warning.description = join_sentences(replaced);
    }
    if (!invalid.empty()) {
        if (warning.empty()) warning.message = "Skipped invalid command";
        invalid.push_back(std::move(warning.description));
        warning.description = join_sentences(invalid);
    }
    if (!warning.empty()) this->warn(std::move(warning));
    return x::errors::NIL;
}

std::pair<common::ConfigureResult, x::errors::Error> configure_write(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const std::shared_ptr<Processor> &processor,
    const secret::Reader &reader
) {
    auto [cfg, parse_err] = WriteTaskConfig::parse(task);
    if (parse_err) return {common::ConfigureResult{}, parse_err};

    auto [built, writers_err] = build_writers(*ctx->client, cfg.endpoints);
    if (writers_err) return {common::ConfigureResult{}, writers_err};

    auto [server, server_err] = ctx->client->http.servers.retrieve(cfg.device.value());
    if (server_err) return {common::ConfigureResult{}, server_err};
    device::RequestBuilder builder = [server, reader, configs = built.requests]()
        -> std::pair<std::vector<Request>, x::errors::Error> {
        const auto [conn, err] = device::read_connection(server, reader);
        if (err) return {std::vector<Request>{}, err};
        return {device::build_requests(conn, configs), x::errors::NIL};
    };
    // A deploy with credentials that the Driver cannot read fails here, before it
    // replaces a running task.
    if (const auto err = builder().second) return {common::ConfigureResult{}, err};

    const RetryConfig retry_cfg;
    auto sink = std::make_unique<WriteTaskSink>(
        built.commands,
        processor,
        std::move(builder),
        std::move(built.writers),
        idempotent_endpoints(built.requests),
        retry_cfg
    );

    auto write_task = std::make_unique<common::WriteTask>(
        task,
        ctx,
        x::breaker::Config{.name = task.name},
        std::move(sink),
        retry_cfg.window
    );

    return {
        common::ConfigureResult{
            .task = std::move(write_task),
            .auto_start = cfg.auto_start,
        },
        x::errors::NIL,
    };
}

std::pair<Writers, x::errors::Error> build_writers(
    const synnax::Synnax &client,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints
) {
    std::set<synnax::icd::Key> icd_keys;
    for (const auto &ep: endpoints)
        if (!ep.disabled && ep.icd.has_value()) icd_keys.insert(*ep.icd);
    const auto keys = command_keys(endpoints);
    const auto [resources, retrieve_err] = driver::icd::retrieve(
        client,
        icd_keys,
        keys
    );
    if (retrieve_err) return {Writers(), retrieve_err};
    return build_writers(resources, endpoints);
}

std::pair<Writers, x::errors::Error> build_writers(
    const driver::icd::Resources &resources,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints
) {
    const auto refuse = [](const std::string &message) {
        return std::pair{
            Writers(),
            x::errors::Error(driver::errors::CONFIGURATION_ERROR, message),
        };
    };
    Writers built;
    built.writers.reserve(endpoints.size());
    built.requests.reserve(endpoints.size());
    for (const auto &ep: endpoints) {
        if (ep.disabled) continue;
        if (!ep.icd.has_value() || !ep.message.has_value())
            return refuse(
                "An endpoint sends no message. Open the task and pick a message for it."
            );
        const auto ic = std::ranges::find(
            resources.icds,
            *ep.icd,
            &synnax::icd::ICD::key
        );
        if (ic == resources.icds.end())
            return refuse(
                "The ICD " + ep.icd->to_string() + " of an endpoint does not exist"
            );
        const auto msg = std::ranges::find(
            ic->messages,
            ep.message->message,
            &synnax::icd::Message::key
        );
        if (msg == ic->messages.end())
            return refuse(
                "The ICD " + ic->name + " does not have the message of an endpoint"
            );
        auto [req, req_err] = request_config(*msg, ep.message->bindings);
        if (req_err) return {Writers(), req_err};
        auto [writer, err] = driver::icd::Writer::create(
            synnax::icd::WriteMessage{
                .message = msg->key,
                .bindings = std::move(req.payload),
            },
            *ic,
            resources.channels,
            resources.enumerations
        );
        if (err) return {Writers(), err.wrap(req.config.name())};
        built.writers.push_back(std::move(writer));
        built.requests.push_back(std::move(req.config));
    }
    built.commands = resources.channels_of(command_keys(endpoints));
    return {std::move(built), x::errors::NIL};
}

std::vector<bool> idempotent_endpoints(const std::vector<RequestConfig> &requests) {
    std::vector<bool> idempotent;
    idempotent.reserve(requests.size());
    for (const auto &req: requests)
        idempotent.push_back(req.idempotent || is_idempotent(req.method));
    return idempotent;
}
}
