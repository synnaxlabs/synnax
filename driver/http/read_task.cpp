// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <charconv>
#include <cstdint>
#include <iterator>
#include <map>
#include <optional>
#include <set>
#include <span>
#include <utility>

#include "client/cpp/http/json.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/convert.h"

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
    for (const auto &ep: cfg.endpoints) {
        validate_request(ep, parser);
        for (const auto &h: ep.response_headers) {
            if (h.name.empty())
                parser.field_err(
                    "endpoints.response_headers.name",
                    "this field is required"
                );
            if (!h.channel.has_value())
                parser.field_err(
                    "endpoints.response_headers.channel",
                    "this field is required"
                );
        }
    }
    if (cfg.endpoints.empty())
        parser.field_err("endpoints", "at least one enabled endpoint is required");
    return {std::move(cfg), parser.error()};
}

namespace {
/// @brief Writer names the endpoint that writes a channel of a read task.
struct Writer {
    /// @brief position is the position of the endpoint in the task.
    std::size_t position;
    /// @brief endpoint is the name of the endpoint.
    std::string endpoint;
    /// @brief response is true when the channel holds a response value of the
    /// endpoint, and false when it holds a field of one of its messages.
    bool response;
};

/// @returns true when a channel of data type dt holds integers.
bool holds_integer(const x::telem::DataType &dt) {
    return dt.matches(
        std::vector{
            x::telem::INT8_T,
            x::telem::INT16_T,
            x::telem::INT32_T,
            x::telem::INT64_T,
            x::telem::UINT8_T,
            x::telem::UINT16_T,
            x::telem::UINT32_T,
            x::telem::UINT64_T,
        }
    );
}

/// @returns true when a channel of data type dt holds numbers.
bool holds_number(const x::telem::DataType &dt) {
    return holds_integer(dt) ||
           dt.matches(std::vector{x::telem::FLOAT32_T, x::telem::FLOAT64_T});
}

/// @returns true when a channel of data type dt can hold the value of a header: text,
/// a number, or a timestamp.
bool holds_header(const x::telem::DataType &dt) {
    return dt == x::telem::STRING_T || dt == x::telem::TIMESTAMP_T || holds_number(dt);
}

/// @brief builds the response channels of ep, the endpoint named name at position in
/// the task, from channels, and claims each of them and their index channels in
/// writers. Their first time group takes the position first_group.
/// @returns CONFIGURATION_ERROR when a channel does not exist, is an index channel,
/// cannot hold its value, or is a channel or shares an index channel that another
/// writer in writers writes.
std::pair<ResponseChannels, x::errors::Error> response_channels(
    const ::synnax::http::ReadEndpoint &ep,
    const std::size_t position,
    const std::string &name,
    const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
    std::map<synnax::channel::Key, Writer> &writers,
    const std::uint32_t first_group
) {
    ResponseChannels response{.first_group = first_group};
    const auto add = [&](const synnax::channel::Key key, const bool status)
        -> std::pair<synnax::channel::Channel, x::errors::Error> {
        const auto config_err = [&](const std::string &msg) {
            return std::pair{
                synnax::channel::Channel{},
                x::errors::Error(
                    driver::errors::CONFIGURATION_ERROR,
                    name + ": " + msg
                ),
            };
        };
        const auto it = channels.find(key);
        if (it == channels.end())
            return config_err("channel " + std::to_string(key) + " does not exist");
        const auto &ch = it->second;
        if (ch.is_index)
            return config_err(
                "channel " + ch.name +
                " is an index channel, so it cannot hold a response value"
            );
        if (status && !holds_number(ch.data_type))
            return config_err(
                "channel " + ch.name + " holds " + ch.data_type.name() +
                " values, so it cannot hold a status code. Pick a number channel."
            );
        if (!status && !holds_header(ch.data_type))
            return config_err(
                "channel " + ch.name + " holds " + ch.data_type.name() +
                " values, so it cannot hold a header value. Pick a string, number, or "
                "timestamp channel."
            );
        const auto by = [&](const Writer &w) {
            return w.position == position ? std::string("this endpoint") : w.endpoint;
        };
        const auto [other, claimed] = writers.try_emplace(
            key,
            Writer{.position = position, .endpoint = name, .response = true}
        );
        if (!claimed)
            return config_err(
                "channel " + ch.name + " is also written by " + by(other->second)
            );
        if (ch.is_virtual) return {ch, x::errors::NIL};
        if (const auto g = std::ranges::find(
                response.groups,
                ch.index,
                &ResponseChannels::Group::index
            );
            g != response.groups.end()) {
            g->channels.push_back(key);
            return {ch, x::errors::NIL};
        }
        if (ch.index != 0) {
            const auto [index_other, index_claimed] = writers.try_emplace(
                ch.index,
                Writer{.position = position, .endpoint = name, .response = true}
            );
            if (!index_claimed)
                return config_err(
                    "channel " + ch.name + " shares its index channel with the " +
                    (index_other->second.response ? "response" : "message") +
                    " channels of " + by(index_other->second) +
                    ". Pick a channel with another index."
                );
        }
        response.groups.push_back({.index = ch.index, .channels = {key}});
        return {ch, x::errors::NIL};
    };
    if (ep.status_channel.has_value()) {
        auto [ch, err] = add(*ep.status_channel, true);
        if (err) return {ResponseChannels{}, err};
        response.status = std::move(ch);
    }
    for (const auto &h: ep.response_headers) {
        auto [ch, err] = add(h.channel.value_or(0), false);
        if (err) return {ResponseChannels{}, err};
        response.headers.emplace_back(h.name, std::move(ch));
    }
    return {std::move(response), x::errors::NIL};
}
}

std::pair<Readers, x::errors::Error> build_readers(
    const synnax::Synnax &client,
    const std::vector<::synnax::http::ReadEndpoint> &endpoints
) {
    std::set<synnax::icd::Key> icd_keys;
    std::set<synnax::channel::Key> channel_keys;
    for (const auto &ep: endpoints) {
        if (ep.icd.has_value()) icd_keys.insert(*ep.icd);
        if (const auto status = ep.status_channel; status.has_value())
            channel_keys.insert(*status);
        for (const auto &rm: ep.messages)
            for (const auto &b: rm.bindings)
                if (b.channel != 0) channel_keys.insert(b.channel);
        for (const auto &h: ep.response_headers)
            if (h.channel.has_value()) channel_keys.insert(*h.channel);
    }
    auto [resources, retrieve_err] = driver::icd::retrieve(
        client,
        icd_keys,
        channel_keys
    );
    if (retrieve_err) return {Readers{}, retrieve_err};
    return build_readers(std::move(resources), endpoints);
}

std::pair<Readers, x::errors::Error> build_readers(
    driver::icd::Resources resources,
    const std::vector<::synnax::http::ReadEndpoint> &endpoints
) {
    Readers readers{.channels = std::move(resources.channels)};
    readers.endpoints.reserve(endpoints.size());
    readers.responses.reserve(endpoints.size());
    // Every endpoint writes into one frame, so no two may write one channel.
    std::map<synnax::channel::Key, Writer> writers;
    std::uint32_t groups = 0;
    for (std::size_t i = 0; i < endpoints.size(); i++) {
        const auto &ep = endpoints[i];
        const auto name = endpoint_name(ep.method, ep.path);
        const auto config_err = [&](const std::string &msg) {
            return std::pair{
                Readers{},
                x::errors::Error(driver::errors::CONFIGURATION_ERROR, name + msg),
            };
        };
        const bool writes_response = ep.status_channel.has_value() ||
                                     !ep.response_headers.empty();
        if (ep.messages.empty() && !writes_response)
            return config_err(
                " reads no messages. Open the task and pick a message or a response "
                "channel for it."
            );
        driver::icd::Reader reader;
        if (!ep.messages.empty()) {
            if (!ep.icd.has_value())
                return config_err(" reads messages but has no ICD");
            const auto ic = std::ranges::find(
                resources.icds,
                *ep.icd,
                &synnax::icd::ICD::key
            );
            if (ic == resources.icds.end())
                return config_err(": ICD " + ep.icd->to_string() + " does not exist");
            auto [r, err] = driver::icd::Reader::create(
                {{.ic = *ic, .reads = ep.messages}},
                readers.channels,
                resources.enumerations,
                groups
            );
            if (err) return {Readers{}, err.wrap(name)};
            reader = std::move(r);
            groups += static_cast<std::uint32_t>(reader.time_groups().size());
            auto keys = reader.channels();
            std::ranges::copy(reader.indexes(), std::back_inserter(keys));
            for (const auto key: keys) {
                const auto [other, claimed] = writers.try_emplace(
                    key,
                    Writer{.position = i, .endpoint = name, .response = false}
                );
                if (!claimed)
                    return {
                        Readers{},
                        x::errors::Error(
                            driver::errors::CONFIGURATION_ERROR,
                            other->second.endpoint + " and " + name +
                                " write to the same channel " + std::to_string(key)
                        ),
                    };
            }
        }
        auto [response, response_err] = response_channels(
            ep,
            i,
            name,
            readers.channels,
            writers,
            groups
        );
        if (response_err) return {Readers{}, response_err};
        groups += static_cast<std::uint32_t>(response.groups.size());
        readers.responses.push_back(std::move(response));
        readers.endpoints.push_back(std::move(reader));
    }
    return {std::move(readers), x::errors::NIL};
}

namespace {
/// @brief parses all of text as a number of the kind that a channel of data type dt
/// holds: an unsigned integer, a signed integer (a timestamp included), or a float, so
/// that an integer keeps each of its digits.
/// @returns a series that holds the number, or std::nullopt when text is not one.
template<typename T>
std::optional<x::telem::Series> parse_as(const std::string &text) {
    T value{};
    const auto *last = text.data() + text.size();
    const auto [end, ec] = std::from_chars(text.data(), last, value);
    if (ec != std::errc() || end != last) return std::nullopt;
    return x::telem::Series(value);
}

std::optional<x::telem::Series>
parse_number(const std::string &text, const x::telem::DataType &dt) {
    if (dt.matches(
            std::vector{
                x::telem::UINT8_T,
                x::telem::UINT16_T,
                x::telem::UINT32_T,
                x::telem::UINT64_T,
            }
        ))
        return parse_as<std::uint64_t>(text);
    if (holds_integer(dt) || dt == x::telem::TIMESTAMP_T)
        return parse_as<std::int64_t>(text);
    return parse_as<double>(text);
}

/// @brief writes the status code and the headers of resp to the response channels of
/// its endpoint in fr, with the midpoint of the request as the time of each group. A
/// value that does not convert to the data type of its channel, or a header that resp
/// does not hold, adds a warning, and its group takes no sample, since a frame holds
/// all of the channels of a group or none. A virtual channel is in no group.
void write_response(
    const ResponseChannels &response,
    const Response &resp,
    x::telem::Frame &fr,
    std::vector<std::string> &warnings
) {
    std::vector<std::pair<const synnax::channel::Channel *, x::telem::Series>> values;
    // The index of each group that takes no sample, or 0 for the group with none.
    std::set<synnax::channel::Key> skipped;
    const auto skip = [&](const synnax::channel::Channel &ch, std::string warning) {
        warnings.push_back(std::move(warning));
        if (!ch.is_virtual) skipped.insert(ch.index);
    };
    const auto add = [&](const synnax::channel::Channel &ch,
                         const x::telem::Series &s) {
        auto [converted, err] = x::telem::convert(s, ch.data_type);
        if (err)
            skip(
                ch,
                "Failed to convert the value for channel " + ch.name + ": " + err.data()
            );
        else
            values.emplace_back(&ch, std::move(converted));
    };
    if (response.status)
        add(*response.status,
            x::telem::Series(static_cast<std::int64_t>(resp.status_code)));
    for (const auto &[name, ch]: response.headers) {
        const auto it = resp.headers.find(name);
        if (it == resp.headers.end()) {
            skip(ch, "The response has no header " + name);
            continue;
        }
        const auto &text = it->second;
        if (ch.data_type.is_variable()) {
            add(ch, x::telem::Series(text));
            continue;
        }
        auto value = parse_number(text, ch.data_type);
        if (!value) {
            skip(
                ch,
                "Header " + name + " holds '" + excerpt(text) +
                    "', which is not a number for channel " + ch.name
            );
            continue;
        }
        add(ch, *value);
    }
    for (auto &[ch, s]: values)
        if (ch->is_virtual || !skipped.contains(ch->index))
            fr.emplace(ch->key, std::move(s));
    const auto ts = x::telem::Timestamp::midpoint(
        resp.time_range.start,
        resp.time_range.end
    );
    auto group = response.first_group;
    for (const auto &g: response.groups) {
        if (!skipped.contains(g.index)) fr.emplace_time(group, x::telem::Series(ts));
        group++;
    }
}
}

ReadTaskSource::ReadTaskSource(
    ReadTaskConfig cfg,
    std::shared_ptr<Processor> processor,
    device::RequestBuilder builder,
    Readers readers,
    const x::telem::TimeSpan stalled_warning_delay
):
    cfg(std::move(cfg)),
    processor(std::move(processor)),
    builder(std::move(builder)),
    readers(std::move(readers)),
    sample_clock(this->cfg.rate),
    stalled_warning_delay(stalled_warning_delay) {
    for (const auto &reader: this->readers.endpoints)
        std::ranges::copy(reader.channels(), std::back_inserter(this->keys));
    for (const auto &response: this->readers.responses) {
        if (response.status) this->keys.push_back(response.status->key);
        for (const auto &[_, ch]: response.headers)
            this->keys.push_back(ch.key);
    }
    for (std::size_t i = 0; i < this->readers.endpoints.size(); i++) {
        const auto &reader = this->readers.endpoints[i];
        std::ranges::copy(reader.indexes(), std::back_inserter(this->keys));
        std::ranges::move(reader.time_groups(), std::back_inserter(this->time_groups));
        for (const auto &g: this->readers.responses[i].groups) {
            if (g.index != 0) this->keys.push_back(g.index);
            this->time_groups.push_back(g.channels);
        }
    }
}

synnax::framer::WriterConfig ReadTaskSource::writer_config() const {
    return {
        .channels = this->keys,
        .mode = common::data_saving_writer_mode(this->cfg.data_saving_disabled),
        .time_groups = this->time_groups,
    };
}

std::vector<synnax::channel::Channel> ReadTaskSource::channels() const {
    std::vector<synnax::channel::Channel> chs;
    chs.reserve(this->readers.channels.size());
    for (const auto &[_, ch]: this->readers.channels)
        chs.push_back(ch);
    return chs;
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

    const auto tick_start = x::telem::Timestamp::now();
    auto results = this->processor->execute(this->requests);
    const auto tick = x::telem::Timestamp::now() - tick_start;

    fr.reserve(this->keys.size());

    std::vector<std::string> warnings;
    std::size_t skipped = 0;
    std::size_t failed = 0;
    std::size_t rejected = 0;
    std::size_t unreachable = 0;
    std::size_t unsupported = 0;

    for (std::size_t i = 0; i < this->requests.size(); i++) {
        const auto &[resp, req_err] = results[i];
        const auto &req = this->requests[i];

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

        const auto &response = this->readers.responses[i];
        if (!response.empty()) write_response(response, resp, fr, warnings);

        if (auto status_err = errors::from_status(resp.status_code); status_err) {
            rejected++;
            if (status_err.matches(errors::UNSUPPORTED_ERROR)) unsupported++;
            auto msg = req.describe() + " returned " + std::to_string(resp.status_code);
            if (!resp.body.empty()) msg += ": " + resp.body_excerpt();
            warnings.push_back(msg);
            continue;
        }

        const auto &ep = this->cfg.endpoints[i];
        if (ep.messages.empty()) continue;
        auto &reader = this->readers.endpoints[i];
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
                "Failed to read the response from " + ep.path + ": " + read_err.data()
            );
            continue;
        }
        if (!msg.has_value()) {
            warnings.push_back("The response from " + ep.path + " matches no message");
            continue;
        }
        for (const auto &f: reader.failures())
            if (f.missing)
                warnings.push_back(
                    "Field " + f.field + " not found in response from " + ep.path
                );
            else if (f.channel == 0)
                warnings.push_back(
                    "Failed to convert " + f.field + ": " + f.error.data()
                );
            else
                warnings.push_back(
                    "Failed to convert " + f.field + " for channel " +
                    this->readers.channels.at(f.channel).name + ": " + f.error.data()
                );
        if (const auto stall = reader.stall_warning(this->stalled_warning_delay);
            !stall.empty())
            warnings.push_back(stall + " (" + ep.path + ")");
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
    // An error, not a warning, so the pipeline breaker backs off from a device that
    // rejects every request. Always temporary: a 401 during a token refresh or a 404
    // while a device reboots must not stop the task. The frame keeps the samples of the
    // response channels, which the pipeline writes before it backs off.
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

std::vector<Request> build_requests(
    const device::ConnectionConfig &conn,
    const std::vector<::synnax::http::ReadEndpoint> &endpoints
) {
    std::vector<Request> requests;
    requests.reserve(endpoints.size());
    for (const auto &ep: endpoints) {
        auto req_cfg = request_config(ep);
        const std::string body = has_request_body(req_cfg.method) ? ep.body : "";
        if (!body.empty()) req_cfg.request_content_type = "application/json";
        auto req = device::build_request(conn, req_cfg);
        req.body = body;
        for (const auto &h: ep.response_headers)
            req.response_headers.push_back(h.name);
        // Every poll sends the same request.
        req.idempotent = true;
        requests.push_back(std::move(req));
    }
    return requests;
}

std::pair<common::ConfigureResult, x::errors::Error> configure_read(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const std::shared_ptr<Processor> &processor,
    const secret::Reader &reader
) {
    auto [cfg, parse_err] = ReadTaskConfig::parse(task);
    if (parse_err) return {common::ConfigureResult{}, parse_err};

    auto [server, server_err] = ctx->client->http.servers.retrieve(cfg.device.value());
    if (server_err) return {common::ConfigureResult{}, server_err};
    device::RequestBuilder builder = [server, reader, endpoints = cfg.endpoints]()
        -> std::pair<std::vector<Request>, x::errors::Error> {
        const auto [conn, err] = device::read_connection(server, reader);
        if (err) return {std::vector<Request>{}, err};
        return {build_requests(conn, endpoints), x::errors::NIL};
    };
    // A deploy with credentials that the Driver cannot read fails here, before it
    // replaces a running task.
    if (const auto err = builder().second) return {common::ConfigureResult{}, err};

    auto [readers, readers_err] = build_readers(*ctx->client, cfg.endpoints);
    if (readers_err) return {common::ConfigureResult{}, readers_err};

    const bool auto_start = cfg.auto_start;
    auto source = std::make_unique<ReadTaskSource>(
        std::move(cfg),
        processor,
        std::move(builder),
        std::move(readers)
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
