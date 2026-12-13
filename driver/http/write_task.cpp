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
#include <iterator>
#include <mutex>
#include <set>
#include <string>
#include <tuple>
#include <vector>

#include "client/cpp/http/json.gen.h"
#include "x/cpp/payload/types.gen.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/http/device/device.h"
#include "driver/http/errors/errors.h"
#include "driver/http/write_task.h"

namespace driver::http {
namespace {
/// @returns true if a and b are the same pointer, or one holds the other.
bool nested(const std::string &a, const std::string &b) {
    if (a.empty() || b.empty()) return false;
    const auto &[outer, inner] = a.size() <= b.size() ? std::tie(a, b) : std::tie(b, a);
    return inner == outer || (inner.starts_with(outer) && inner[outer.size()] == '/');
}

/// @brief parses an x::json::Type from its string form.
/// @param str the type string ("number", "string", "boolean").
/// @returns the parsed type paired with an error when the string is unknown.
std::pair<x::json::Type, x::errors::Error> parse_json_type(const std::string &str) {
    if (str == ::x::payload::JSON_TYPE_NUMBER)
        return {x::json::Type::Number, x::errors::NIL};
    if (str == ::x::payload::JSON_TYPE_STRING)
        return {x::json::Type::String, x::errors::NIL};
    if (str == ::x::payload::JSON_TYPE_BOOLEAN)
        return {x::json::Type::Boolean, x::errors::NIL};
    return {
        x::json::Type::Number,
        x::errors::Error(x::errors::VALIDATION, "unknown JSON type '" + str + "'"),
    };
}

/// @brief parses a GeneratorType from its string form.
/// @param str the generator string ("uuid", "timestamp").
/// @returns the parsed generator paired with an error when the string is unknown.
std::pair<GeneratorType, x::errors::Error> parse_generator(const std::string &str) {
    if (str == ::x::payload::GENERATOR_TYPE_UUID)
        return {GeneratorType::UUID, x::errors::NIL};
    if (str == ::x::payload::GENERATOR_TYPE_TIMESTAMP)
        return {GeneratorType::Timestamp, x::errors::NIL};
    return {
        GeneratorType::UUID,
        x::errors::Error(x::errors::VALIDATION, "unknown generator type '" + str + "'"),
    };
}

/// @returns the error of a sent request whose data names the request, or nil when the
/// endpoint accepted it.
x::errors::Error
send_error(const Request &req, const Response &resp, const x::errors::Error &req_err) {
    const auto name = std::string(to_string(req.method)) + " " + req.url;
    if (req_err) return {req_err, name + ": " + req_err.data};
    const auto status_err = errors::from_status(resp.status_code);
    if (!status_err) return x::errors::NIL;
    auto msg = name + " returned " + std::to_string(resp.status_code);
    if (!resp.body.empty()) msg += ": " + resp.body;
    return {status_err, msg};
}

/// @returns the text of err as a sentence: its data, or its type when it has no data,
/// ending in one period.
std::string sentence(const x::errors::Error &err) {
    auto text = err.data.empty() ? err.type : err.data;
    if (!text.empty() && text.back() != '.') text += '.';
    return text;
}
}

std::pair<WriteTaskConfig, x::errors::Error> WriteTaskConfig::parse(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task
) {
    auto parser = x::json::Parser(task.config);
    WriteTaskConfig cfg;
    static_cast<::synnax::http::WriteConfig &>(
        cfg
    ) = ::synnax::http::WriteConfig::parse(parser);
    if (cfg.device.empty()) parser.field_err("device", "this field is required");

    std::vector<std::string> all_pointers;

    bool some_enabled = false;
    for (const auto &ep: cfg.endpoints) {
        validate_request(ep, parser);

        all_pointers.clear();
        validate_pointer(ep.channel.pointer, parser, "endpoints.channel.pointer");
        all_pointers.push_back(ep.channel.pointer);
        if (auto [t, type_err] = parse_json_type(ep.channel.json_type); type_err)
            parser.field_err("endpoints.channel.json_type", type_err);
        if (ep.channel.channel == 0)
            parser.field_err("endpoints.channel.channel", "this field is required");
        if (ep.channel.time_format.has_value())
            if (auto [fmt, fmt_err] = x::json::parse_time_format(
                    *ep.channel.time_format
                );
                fmt_err)
                parser.field_err("endpoints.channel.time_format", fmt_err);
        std::set<double> values;
        for (const auto &entry: ep.channel.enum_values)
            if (!values.insert(entry.value).second)
                parser.field_err(
                    "endpoints.channel.enum_values.value",
                    "duplicate enum value " + x::json::json(entry.value).dump()
                );
        if (!ep.channel.enum_values.empty() &&
            ep.channel.json_type != ::x::payload::JSON_TYPE_STRING)
            parser.field_err(
                "endpoints.channel.enum_values",
                "enum values are only supported when json_type is 'string'"
            );

        for (const auto &field: ep.fields) {
            const std::string *pointer = nullptr;
            if (const auto *sf = std::get_if<::synnax::http::StaticWriteField>(&field))
                pointer = &sf->pointer;
            else if (
                const auto *gf = std::get_if<::synnax::http::GeneratedWriteField>(
                    &field
                )
            ) {
                pointer = &gf->pointer;
                if (auto [g, gen_err] = parse_generator(gf->generator); gen_err)
                    parser.field_err("endpoints.fields.generator", gen_err);
                if (gf->time_format.has_value())
                    if (auto [fmt, fmt_err] = x::json::parse_time_format(
                            *gf->time_format
                        );
                        fmt_err)
                        parser.field_err("endpoints.fields.time_format", fmt_err);
            }
            if (pointer == nullptr) continue;
            validate_pointer(*pointer, parser, "endpoints.fields.pointer");
            if (pointer->empty())
                parser.field_err(
                    "endpoints.fields.pointer",
                    "field pointer cannot be empty"
                );
            else if (std::ranges::any_of(all_pointers, [&](const auto &used) {
                         return nested(used, *pointer);
                     }))
                parser.field_err(
                    "endpoints.fields.pointer",
                    "pointer '" + *pointer + "' is already used or overlaps one"
                );
            else
                all_pointers.push_back(*pointer);
        }

        // Validate bare primitive: if channel pointer is root, no other fields.
        if (ep.channel.pointer.empty() && !ep.fields.empty())
            parser.field_err(
                "endpoints.channel",
                "bare primitive body (root pointer) cannot have additional "
                "fields"
            );

        if (!ep.disabled) {
            some_enabled = true;
            cfg.cmd_keys.push_back(ep.channel.channel);
        }
    }

    if (!some_enabled)
        parser.field_err("endpoints", "at least one enabled endpoint is required");

    if (!parser.ok()) return {std::move(cfg), parser.error()};

    auto [sy_channels, ch_err] = ctx->client->channels.retrieve(cfg.cmd_keys);
    if (ch_err) return {{}, ch_err};

    std::map<synnax::channel::Key, synnax::channel::Channel> ch_map;
    for (const auto &ch: sy_channels)
        ch_map[ch.key] = ch;

    for (const auto &ep: cfg.endpoints) {
        if (ep.disabled) continue;
        auto it = ch_map.find(ep.channel.channel);
        if (it == ch_map.end()) {
            parser.field_err(
                "endpoints",
                "channel " + std::to_string(ep.channel.channel) + " not found"
            );
            continue;
        }
        const auto &ch = it->second;
        cfg.cmd_names[ch.key] = ch.name;

        // Timestamp channels encode by time_format, not json_type.
        if (ch.data_type == x::telem::TIMESTAMP_T) continue;
        if (auto conv_err = x::json::check_from_sample_value(
                ch.data_type,
                parse_json_type(ep.channel.json_type).first
            );
            conv_err) {
            parser.field_err(
                "endpoints",
                "channel " + ch.name + " (type " + ch.data_type.name() +
                    ") cannot be converted to the specified JSON type"
            );
        }
    }

    if (!parser.ok()) return {std::move(cfg), parser.error()};

    return {std::move(cfg), x::errors::NIL};
}

WriteTaskSink::WriteTaskSink(
    WriteTaskConfig cfg,
    std::shared_ptr<Processor> processor,
    std::vector<Request> base_requests,
    RetryConfig retry_cfg
):
    Sink(cfg.cmd_keys),
    cfg(std::move(cfg)),
    processor(std::move(processor)),
    base_requests(std::move(base_requests)),
    retry_cfg(retry_cfg),
    retries(this->cfg.endpoints.size()) {
    this->endpoints.reserve(this->cfg.endpoints.size());
    for (size_t i = 0; i < this->cfg.endpoints.size(); i++) {
        const auto &ep = this->cfg.endpoints[i];
        Endpoint state;
        state.method = parse_method(ep.method).first;
        state.pointer = x::json::json::json_pointer(ep.channel.pointer);
        state.json_type = parse_json_type(ep.channel.json_type).first;
        if (ep.channel.time_format.has_value())
            if (auto [fmt, fmt_err] = x::json::parse_time_format(
                    *ep.channel.time_format
                );
                !fmt_err)
                state.time_format = fmt;
        for (const auto &entry: ep.channel.enum_values)
            state.enum_values.emplace_back(entry.value, entry.label);
        for (const auto &field: ep.fields)
            if (const auto *sf = std::get_if<::synnax::http::StaticWriteField>(
                    &field
                )) {
                StaticField state_field;
                state_field.pointer = x::json::json::json_pointer(sf->pointer);
                state_field.value = sf->value;
                state.static_fields.push_back(std::move(state_field));
            } else if (
                const auto *gf = std::get_if<::synnax::http::GeneratedWriteField>(
                    &field
                )
            ) {
                GeneratedField gen_field;
                gen_field.pointer = x::json::json::json_pointer(gf->pointer);
                gen_field.generator = parse_generator(gf->generator).first;
                if (gf->time_format.has_value())
                    if (auto [fmt, fmt_err] = x::json::parse_time_format(
                            *gf->time_format
                        );
                        !fmt_err)
                        gen_field.time_format = fmt;
                state.generated_fields.push_back(std::move(gen_field));
            }
        if (!ep.disabled) this->channel_to_endpoint[ep.channel.channel] = i;
        this->endpoints.push_back(std::move(state));
    }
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
    return x::errors::NIL;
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
            .description = sentence(this->held_err),
        };
    std::vector<std::string> dropped;
    std::vector<std::string> waiting;
    for (const auto &r: this->retries)
        if (r.dropped)
            dropped.push_back(sentence(r.dropped));
        else if (r.request)
            waiting.push_back(sentence(r.err));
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
        due->sending = true;
        lock.unlock();
        const auto [resp, req_err] = this->processor->execute(req);
        const auto err = send_error(req, resp, req_err);
        lock.lock();
        due->sending = false;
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

std::string
WriteTaskSink::build_body(const Endpoint &ep, const x::json::json &sample_val) {
    // Bare primitive: if channel pointer is root and no other fields, body IS the value
    // directly.
    if (ep.pointer.empty() && ep.static_fields.empty() && ep.generated_fields.empty())
        return sample_val.dump();

    x::json::json body;
    body[ep.pointer] = sample_val;

    for (const auto &sf: ep.static_fields)
        body[sf.pointer] = sf.value;

    const auto now = x::telem::TimeStamp::now();
    for (const auto &gf: ep.generated_fields) {
        if (gf.generator == GeneratorType::UUID)
            body[gf.pointer] = x::uuid::create().to_string();
        else
            body[gf.pointer] = x::json::from_timestamp(now, gf.time_format);
    }

    return body.dump();
}

x::errors::Error WriteTaskSink::write(x::telem::Frame &frame) {
    {
        std::lock_guard lock(this->mu);
        if (this->held_err) return std::exchange(this->held_err, x::errors::NIL);
    }
    struct PendingRequest {
        Request request;
        size_t ep_idx;
        synnax::channel::Key ch_key;
        x::telem::Series series;
        /// @brief the error of the last send, when it was temporary.
        x::errors::Error err;
    };

    std::vector<PendingRequest> pending;
    std::vector<std::string> skipped;
    for (const auto &[ch_key, series]: frame) {
        auto it = channel_to_endpoint.find(ch_key);
        if (it == channel_to_endpoint.end()) continue;
        const auto ep_idx = it->second;
        const auto &ep = this->endpoints[ep_idx];

        const auto sample_val = series.at(-1);

        x::json::json json_val;
        if (const auto *ts = std::get_if<x::telem::TimeStamp>(&sample_val)) {
            json_val = x::json::from_timestamp(*ts, ep.time_format);
        } else {
            const auto *enum_ptr = ep.enum_values.empty() ? nullptr : &ep.enum_values;
            auto [val, conv_err] = x::json::from_sample_value(
                sample_val,
                ep.json_type,
                enum_ptr
            );
            if (conv_err) {
                const auto reason = conv_err.data.empty()
                                      ? "the value has no JSON form for the field"
                                      : conv_err.data;
                skipped.push_back(
                    "Channel " + this->cfg.cmd_names.at(ch_key) + ": " + reason +
                    ". Did not send " + to_string(ep.method) + " " +
                    base_requests[ep_idx].url + ". Write a finite number."
                );
                continue;
            }
            json_val = std::move(val);
        }

        auto req = base_requests[ep_idx];
        req.body = build_body(ep, json_val);
        pending.push_back({
            .request = std::move(req),
            .ep_idx = ep_idx,
            .ch_key = ch_key,
            .series = series.shallow_copy(),
        });
    }

    {
        std::lock_guard lock(this->mu);
        for (const auto &p: pending)
            this->retries[p.ep_idx].request.reset();
    }

    std::vector<std::string> error_msgs;
    std::string first_error_type;
    std::vector<bool> accepted(this->endpoints.size(), false);
    std::vector<PendingRequest> failing;

    while (!pending.empty()) {
        std::vector<PendingRequest> sendable;
        std::vector<PendingRequest> deferred;
        {
            // A retry that is on the wire would land after the newer command, so its
            // endpoint waits for it, and the other endpoints send.
            std::unique_lock lock(this->mu);
            this->cv.wait(lock, [&] {
                return std::ranges::any_of(pending, [&](const auto &p) {
                    return !this->retries[p.ep_idx].sending;
                });
            });
            for (auto &p: pending)
                if (this->retries[p.ep_idx].sending)
                    deferred.push_back(std::move(p));
                else
                    sendable.push_back(std::move(p));
        }
        std::vector<Request> batch;
        batch.reserve(sendable.size());
        for (const auto &p: sendable)
            batch.push_back(p.request);
        auto results = processor->execute(batch);

        std::vector<PendingRequest> still_pending;
        bool made_progress = false;
        x::telem::Frame success_frame;

        for (size_t i = 0; i < results.size(); i++) {
            auto &p = sendable[i];
            auto &[resp, req_err] = results[i];
            const auto err = send_error(p.request, resp, req_err);

            if (!err) {
                made_progress = true;
                accepted[p.ep_idx] = true;
                success_frame.emplace(p.ch_key, p.series.shallow_copy());
                continue;
            }

            if (err.matches(errors::TEMPORARY_ERROR)) {
                p.err = err;
                still_pending.push_back(std::move(p));
            } else {
                made_progress = true;
                if (first_error_type.empty()) first_error_type = err.type;
                error_msgs.push_back(err.data);
            }
        }

        if (!success_frame.empty()) this->set_state(success_frame);
        if (!made_progress)
            std::ranges::move(still_pending, std::back_inserter(failing));
        else
            std::ranges::move(still_pending, std::back_inserter(deferred));
        pending = std::move(deferred);
    }

    {
        std::lock_guard lock(this->mu);
        for (size_t i = 0; i < accepted.size(); i++)
            if (accepted[i]) this->retries[i].dropped = x::errors::NIL;
        const auto now = Clock::now();
        for (auto &p: failing) {
            error_msgs.push_back(p.err.data);
            auto &r = this->retries[p.ep_idx];
            r.dropped = x::errors::NIL;
            r.request = std::move(p.request);
            r.err = p.err;
            r.next = now + this->retry_cfg.initial_wait.chrono();
            r.deadline = now + this->retry_cfg.window.chrono();
            r.wait = this->retry_cfg.initial_wait * 2;
        }
    }
    this->cv.notify_all();

    if (!skipped.empty())
        this->warn({
            .message = "Skipped invalid command",
            .description = x::strings::join(skipped, " "),
        });

    if (first_error_type.empty()) return x::errors::NIL;
    return {first_error_type, x::strings::join(error_msgs, "; ")};
}

std::pair<common::ConfigureResult, x::errors::Error> configure_write(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const std::shared_ptr<Processor> &processor
) {
    auto [cfg, parse_err] = WriteTaskConfig::parse(ctx, task);
    if (parse_err) return {common::ConfigureResult{}, parse_err};

    auto [conn, conn_err] = device::retrieve_connection(
        ctx->client->devices,
        cfg.device
    );
    if (conn_err) return {common::ConfigureResult{}, conn_err};

    std::vector<Request> base_requests;
    base_requests.reserve(cfg.endpoints.size());
    for (const auto &ep: cfg.endpoints) {
        auto req_cfg = request_config(ep);
        req_cfg.request_content_type = "application/json";
        base_requests.push_back(device::build_request(conn, req_cfg));
    }

    const bool auto_start = cfg.auto_start;
    auto sink = std::make_unique<WriteTaskSink>(
        std::move(cfg),
        processor,
        std::move(base_requests)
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
            .auto_start = auto_start,
        },
        x::errors::NIL,
    };
}
}
