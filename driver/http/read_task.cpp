// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <iterator>
#include <map>
#include <optional>
#include <ranges>
#include <set>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/http/json.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/json/json.h"
#include "x/cpp/strings/strings.h"

#include "driver/errors/errors.h"
#include "driver/http/device/device.h"
#include "driver/http/errors/errors.h"
#include "driver/http/read_task.h"

namespace driver::http {
std::pair<ReadTaskConfig, x::errors::Error>
ReadTaskConfig::parse(const synnax::task::Task &task) {
    auto parser = x::json::Parser(task.config);
    ReadTaskConfig cfg;
    static_cast<::synnax::http::ReadConfig &>(cfg) = ::synnax::http::ReadConfig::parse(
        parser
    );
    if (!cfg.device) parser.field_err("device", "this field is required");
    std::erase_if(cfg.endpoints, [](const auto &ep) { return ep.disabled; });
    if (cfg.endpoints.empty())
        parser.field_err("endpoints", "at least one enabled endpoint is required");
    return {std::move(cfg), parser.error()};
}

std::pair<ReadRequest, x::errors::Error> read_request(
    const synnax::icd::ICD &ic,
    const synnax::icd::Message &msg,
    const std::vector<synnax::icd::WriteBinding> &bindings,
    const codec::Enumerations &enumerations
) {
    auto [req, req_err] = request_config(msg, bindings);
    if (req_err) return {ReadRequest{}, req_err};
    ReadRequest out{.config = std::move(req.config)};
    if (out.config.request_content_type.empty())
        return {std::move(out), x::errors::NIL};
    const auto name = out.config.name();
    auto [body, body_err] = driver::icd::Request::create(
        synnax::icd::WriteMessage{
            .message = msg.key,
            .bindings = std::move(req.payload)
        },
        ic,
        enumerations
    );
    if (body_err) return {ReadRequest{}, body_err.wrap(name)};
    std::vector<std::uint8_t> payload;
    if (const auto err = body.encode(payload)) return {ReadRequest{}, err.wrap(name)};
    if (payload.empty())
        out.config.request_content_type.clear();
    else
        out.body = std::move(body);
    return {std::move(out), x::errors::NIL};
}

std::vector<RequestConfig> request_configs(const Endpoints &endpoints) {
    std::vector<RequestConfig> configs;
    configs.reserve(endpoints.requests.size());
    for (const auto &req: endpoints.requests)
        configs.push_back(req.config);
    return configs;
}

std::pair<Endpoints, x::errors::Error> build_endpoints(
    const synnax::Synnax &client,
    const std::vector<::synnax::http::ReadEndpoint> &endpoints
) {
    std::set<synnax::icd::Key> icd_keys;
    std::set<synnax::channel::Key> channel_keys;
    for (const auto &ep: endpoints) {
        if (ep.icd.has_value()) icd_keys.insert(*ep.icd);
        for (const auto &rm: ep.messages)
            for (const auto &b: rm.bindings)
                if (b.channel != 0) channel_keys.insert(b.channel);
    }
    auto [resources, retrieve_err] = driver::icd::retrieve(
        client,
        icd_keys,
        channel_keys
    );
    if (retrieve_err) return {Endpoints{}, retrieve_err};
    auto [out, err] = build_endpoints(resources, endpoints);
    if (err) return {Endpoints{}, err};
    err = common::bind_inputs(
        client.channels,
        client.scales,
        out.inputs | std::views::values
    );
    if (err) return {Endpoints{}, err};
    return {std::move(out), x::errors::NIL};
}

std::pair<Endpoints, x::errors::Error> build_endpoints(
    const driver::icd::Resources &resources,
    const std::vector<::synnax::http::ReadEndpoint> &endpoints
) {
    const auto refuse = [](const std::string &message) {
        return std::pair{
            Endpoints{},
            x::errors::Error(driver::errors::CONFIGURATION_ERROR, message),
        };
    };
    Endpoints out;
    for (auto &input: resources.inputs_of(endpoints))
        out.inputs.emplace(input.ch.key, std::move(input));
    out.readers.reserve(endpoints.size());
    out.requests.reserve(endpoints.size());
    // Every endpoint writes into one frame, so no two may write one channel.
    std::map<synnax::channel::Key, std::string> writers;
    std::uint32_t groups = 0;
    for (const auto &ep: endpoints) {
        if (!ep.icd.has_value() || !ep.request.has_value())
            return refuse(
                "An endpoint sends no request. Open the task and pick a request for it."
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
            ep.request->message,
            &synnax::icd::Message::key
        );
        if (msg == ic->messages.end())
            return refuse(
                "The ICD " + ic->name + " does not have the request of an endpoint"
            );
        auto [req, req_err] = read_request(
            *ic,
            *msg,
            ep.request->bindings,
            resources.enumerations
        );
        if (req_err) return {Endpoints{}, req_err};
        const auto request = driver::icd::settings_of(*ic, *ep.request);
        for (const auto &rm: ep.messages)
            for (const auto &b: rm.bindings)
                if (const auto in = out.inputs.find(b.channel); in != out.inputs.end())
                    in->second.settings["request"] = request;
        const auto name = req.config.name();
        if (ep.messages.empty())
            return refuse(
                name + " reads no messages. Open the task and pick a message for it."
            );
        auto [reader, err] = driver::icd::Reader::create(
            {{.ic = *ic, .reads = ep.messages}},
            resources.channels,
            resources.enumerations,
            groups
        );
        if (err) return {Endpoints{}, err.wrap(name)};
        for (const auto key: reader.channels()) {
            const auto [other, claimed] = writers.try_emplace(key, name);
            if (!claimed)
                return refuse(
                    other->second + " and " + name + " write to the same channel " +
                    std::to_string(key)
                );
        }
        groups += static_cast<std::uint32_t>(reader.time_groups().size());
        out.readers.push_back(std::move(reader));
        out.requests.push_back(std::move(req));
    }
    return {std::move(out), x::errors::NIL};
}

ReadTaskSource::ReadTaskSource(
    ReadTaskConfig cfg,
    std::shared_ptr<Processor> processor,
    device::RequestBuilder builder,
    Endpoints endpoints,
    const x::telem::TimeSpan stalled_warning_delay
):
    cfg(std::move(cfg)),
    processor(std::move(processor)),
    builder(std::move(builder)),
    endpoints(std::move(endpoints)),
    sample_clock(this->cfg.rate),
    stalled_warning_delay(stalled_warning_delay) {
    const auto device = this->cfg.device.value().to_string();
    for (auto &input: this->endpoints.inputs | std::views::values)
        input.settings["device"] = device;
    for (const auto &reader: this->endpoints.readers) {
        std::ranges::copy(reader.channels(), std::back_inserter(this->keys));
        std::ranges::move(reader.time_groups(), std::back_inserter(this->time_groups));
    }
}

synnax::framer::WriterConfig ReadTaskSource::writer_config() const {
    return {
        .channels = this->keys,
        .mode = common::data_saving_writer_mode(this->cfg.data_saving_disabled),
        .time_groups = this->time_groups,
    };
}

std::vector<common::Input> ReadTaskSource::inputs() const {
    const auto inputs = this->endpoints.inputs | std::views::values;
    return {inputs.begin(), inputs.end()};
}

x::errors::Error ReadTaskSource::start(const std::string &, x::breaker::Breaker &) {
    auto [built, err] = this->builder();
    if (!err) this->requests = std::move(built);
    return err;
}

common::ReadResult
ReadTaskSource::read(x::breaker::Breaker &breaker, x::telem::Frame &fr) {
    common::ReadResult res;
    this->sample_clock.wait(breaker);

    for (std::size_t i = 0; i < this->requests.size(); i++) {
        auto &body = this->endpoints.requests[i].body;
        if (!body.has_value()) continue;
        if (const auto err = body->encode(this->payload)) {
            res.error = err.wrap(this->requests[i].describe());
            return res;
        }
        this->requests[i].body.assign(this->payload.begin(), this->payload.end());
    }

    const auto tick_start = x::telem::Timestamp::now();
    auto results = this->processor->execute(this->requests);
    const auto tick = x::telem::Timestamp::now() - tick_start;

    fr.reserve(this->keys.size());

    std::vector<std::string> warnings;
    std::optional<Hold> hold;
    std::size_t skipped = 0;
    std::size_t failed = 0;
    std::size_t rejected = 0;
    std::size_t unreachable = 0;
    std::size_t unsupported = 0;

    for (std::size_t i = 0; i < this->requests.size(); i++) {
        const auto &[resp, req_err] = results[i];
        const auto &req = this->requests[i];

        if (resp.hold.has_value()) {
            hold = resp.hold;
            continue;
        }
        if (req_err.matches(errors::UNREACHABLE_ERROR)) unreachable++;
        if (req_err.matches(errors::SKIPPED_ERROR)) {
            skipped++;
            continue;
        }

        if (req_err) {
            failed++;
            warnings.push_back(req.describe() + " failed: " + req_err.data());
            continue;
        }

        if (auto status_err = errors::from_status(resp.status_code); status_err) {
            rejected++;
            if (status_err.matches(errors::UNSUPPORTED_ERROR)) unsupported++;
            auto msg = req.describe() + " returned " + std::to_string(resp.status_code);
            if (!resp.body.empty()) msg += ": " + resp.body_excerpt();
            warnings.push_back(msg);
            continue;
        }

        const auto &path = this->endpoints.requests[i].config.path;
        auto &reader = this->endpoints.readers[i];
        const auto [msg, read_err] = reader.read(
            std::span(
                reinterpret_cast<const std::uint8_t *>(resp.body.data()),
                resp.body.size()
            ),
            x::telem::Timestamp::midpoint(resp.time_range.start, resp.time_range.end),
            fr,
            1,
            this->cfg.nan_fill_enabled
        );
        if (read_err) {
            warnings.push_back(
                "Failed to read the response from " + path + ": " + read_err.data()
            );
            continue;
        }
        if (!msg.has_value()) {
            warnings.push_back("The response from " + path + " matches no message");
            continue;
        }
        for (const auto &f: reader.failures())
            if (f.missing)
                warnings.push_back(
                    "Field " + f.field + " not found in response from " + path
                );
            else if (f.channel == 0)
                warnings.push_back(
                    "Failed to convert " + f.field + ": " + f.error.data()
                );
            else
                warnings.push_back(
                    "Failed to convert " + f.field + " for channel " +
                    this->endpoints.inputs.at(f.channel).ch.name + ": " + f.error.data()
                );
        if (const auto stall = reader.stall_warning(this->stalled_warning_delay);
            !stall.empty())
            warnings.push_back(stall + " (" + path + ")");
    }
    if (skipped > 0)
        warnings.push_back(
            "The device was unreachable, so the Driver did not send " +
            std::to_string(skipped) + " requests"
        );
    // A 501 or a 505 comes back on every tick, so its endpoint can never work.
    if (unsupported > 0) {
        fr.clear();
        res.error = x::errors::Error(
            errors::UNSUPPORTED_ERROR,
            x::strings::join(warnings, "; ")
        );
        return res;
    }
    // A warning, not an error, so that the backoff of the pipeline breaker adds no wait
    // to the one that the server asked for.
    if (hold.has_value()) {
        auto description = hold->description;
        if (!warnings.empty()) description += " " + x::strings::join(warnings, "; ");
        if (!description.ends_with('.')) description += '.';
        res.warning = {
            .message = "Waiting for server",
            .description = std::move(description),
        };
        return res;
    }
    // An error, not a warning, so the pipeline breaker backs off from a device that
    // rejects every request. Always temporary: a 401 during a token refresh or a 404
    // while a device reboots must not stop the task.
    if (const auto failures = skipped + failed + rejected;
        failures == this->requests.size()) {
        res.error = x::errors::Error(
            unreachable == failures ? errors::UNREACHABLE_ERROR
                                    : errors::TEMPORARY_ERROR,
            x::strings::join(warnings, "; ")
        );
        return res;
    }
    std::string overrun;
    if (failed == 0 && skipped == 0 && !this->requests.empty() &&
        this->requests.size() > this->requests.front().max_concurrent_requests &&
        tick > this->cfg.rate.period())
        overrun = "Polling " + std::to_string(this->requests.size()) + " endpoints " +
                  std::to_string(this->requests.front().max_concurrent_requests) +
                  " at a time takes longer than the " +
                  this->cfg.rate.period().to_string() +
                  " read period. Lower the rate or raise the max concurrent "
                  "requests of the server.";

    if (!warnings.empty()) {
        if (!overrun.empty()) warnings.push_back(overrun);
        res.warning = {
            .message = "Failed to read some data",
            .description = x::strings::join(warnings, "; "),
        };
    } else if (!overrun.empty())
        res.warning = {.message = "Falling behind poll rate", .description = overrun};
    return res;
}

std::pair<common::ConfigureResult, x::errors::Error> configure_read(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const std::shared_ptr<Processor> &processor,
    const secret::Reader &reader
) {
    auto [cfg, parse_err] = ReadTaskConfig::parse(task);
    if (parse_err) return {common::ConfigureResult{}, parse_err};

    auto [endpoints, endpoints_err] = build_endpoints(*ctx->client, cfg.endpoints);
    if (endpoints_err) return {common::ConfigureResult{}, endpoints_err};

    auto [server, server_err] = ctx->client->http.servers.retrieve(cfg.device.value());
    if (server_err) return {common::ConfigureResult{}, server_err};
    device::RequestBuilder builder =
        [server, reader, configs = request_configs(endpoints)]()
        -> std::pair<std::vector<Request>, x::errors::Error> {
        const auto [conn, err] = device::read_connection(server, reader);
        if (err) return {std::vector<Request>{}, err};
        return {device::build_requests(conn, configs), x::errors::NIL};
    };
    // A deploy with credentials that the Driver cannot read fails here, before it
    // replaces a running task.
    if (const auto err = builder().second) return {common::ConfigureResult{}, err};

    const bool auto_start = cfg.auto_start;
    auto source = std::make_unique<ReadTaskSource>(
        std::move(cfg),
        processor,
        std::move(builder),
        std::move(endpoints)
    );

    // About one day of backoff before the task stops.
    auto breaker_cfg = x::breaker::Config{
        .name = task.name,
        .max_retries = 761,
        .max_interval = 2 * x::telem::MINUTE,
    };

    auto read_task = std::make_unique<common::ReadTask>(
        task,
        ctx,
        breaker_cfg,
        std::move(source)
    );

    return {
        common::ConfigureResult{
            .task = std::move(read_task),
            .auto_start = auto_start,
        },
        x::errors::NIL,
    };
}
}
