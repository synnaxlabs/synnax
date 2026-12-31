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
#include <cstddef>
#include <limits>
#include <map>
#include <memory>
#include <optional>
#include <set>
#include <string>
#include <tuple>
#include <utility>
#include <variant>
#include <vector>

#include "absl/log/log.h"
#include "open62541/client_highlevel.h"
#include "open62541/common.h"
#include "open62541/types.h"

#include "client/cpp/channel/channel.h"
#include "client/cpp/errors/errors.h"
#include "client/cpp/opcua/json.gen.h"
#include "client/cpp/synnax.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/loop/loop.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/claims.h"
#include "driver/common/input.h"
#include "driver/common/last_stored.h"
#include "driver/common/read_task.h"
#include "driver/errors/errors.h"
#include "driver/opcua/connection/connection.h"
#include "driver/opcua/device/device.h"
#include "driver/opcua/errors/errors.h"
#include "driver/opcua/structure/structure.h"
#include "driver/opcua/telem/telem.h"
#include "driver/opcua/types/types.h"

namespace driver::opcua {
/// @brief a node that the task reads, and the member of its value that it reads.
struct InputNode {
    /// @brief the OPC UA node id.
    types::NodeId id;
    /// @brief the member of the node's structure value to read, or empty to read the
    /// whole value.
    structure::Path field;

    /// @brief parses the node from the node_id of parser and from field, the field of
    /// parser.
    InputNode(x::json::Parser &parser, const std::string &field):
        id(types::NodeId::parse("node_id", parser)) {
        if (field.empty()) return;
        auto [path, err] = structure::parse(field);
        if (err) parser.field_err("field", err.data());
        this->field = std::move(path);
    }
};

struct InputChan {
    /// @brief the node that the channel reads.
    InputNode node;
    /// @brief the channel that the value of the node goes to.
    const synnax::channel::Key synnax_key;

    InputChan(const ::synnax::opcua::ReadChannel &parsed, x::json::Parser &parser):
        node(parser, parsed.field), synnax_key(parsed.channel) {
        if (this->synnax_key == 0)
            parser.field_err("channel", "channel must be specified");
    }
};

struct ReadTaskConfig : common::BaseReadTaskConfig {
    /// @brief the key of the OPC UA server to read from.
    const std::string device_key;
    /// @brief how the task samples each node.
    const ::synnax::opcua::Sampling sampling;
    /// @brief whether a bad value of a float channel writes NaN. Otherwise, a bad value
    /// skips the read for every stored channel.
    const bool nan_fill_enabled;
    /// @brief the enabled channels to read from the server.
    std::vector<std::unique_ptr<InputChan>> channels;
    /// @brief the input of each of channels, by position.
    std::vector<common::Input> inputs;
    /// @brief the number of samples to read on each iteration.
    const size_t samples_per_chan;
    /// @brief the node that gives the time of each read, or nothing when the Driver
    /// stamps it.
    std::optional<InputNode> time;
    /// @brief the name of the time node in warnings: its node name, else its node id.
    std::string time_name;

    ReadTaskConfig(ReadTaskConfig &&) noexcept = default;

    ReadTaskConfig(const ReadTaskConfig &) = delete;

    const ReadTaskConfig &operator=(const ReadTaskConfig &) = delete;

    explicit ReadTaskConfig(
        const std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &parser
    ):
        ReadTaskConfig(
            client,
            parser,
            parser.has("sampling")
                ? ::synnax::opcua::parse_sampling(parser.child("sampling"))
                : ::synnax::opcua::Sampling{::synnax::opcua::UnarySampling{}}
        ) {}

    /// @brief whether the task reads an array of samples from each node.
    [[nodiscard]] bool array() const {
        return std::holds_alternative<::synnax::opcua::ArraySampling>(this->sampling);
    }

    /// @returns the number of nodes that the task reads: the node of each channel, in
    /// order, then the time node.
    [[nodiscard]] std::size_t node_count() const {
        return this->channels.size() + (this->time.has_value() ? 1 : 0);
    }

    /// @returns node i of the nodes that the task reads.
    [[nodiscard]] const InputNode &node(const std::size_t i) const {
        if (i < this->channels.size()) return this->channels[i]->node;
        return this->time.value();
    }

    /// @returns the name of node i in warnings.
    [[nodiscard]] const std::string &node_name(const std::size_t i) const {
        if (i < this->channels.size()) return this->inputs[i].ch.name;
        return this->time_name;
    }

    /// @returns what a problem of node i is about, such as "Channel valve".
    [[nodiscard]] std::string subject(const std::size_t i) const {
        return (i < this->channels.size() ? "Channel " : "Node ") + this->node_name(i);
    }

    /// @returns whether the time of each read times channel i. A virtual channel has no
    /// stored time.
    [[nodiscard]] bool timed(const std::size_t i) const {
        return !this->inputs[i].ch.is_virtual;
    }

    /// @returns whether the time of each read times any channel.
    [[nodiscard]] bool any_timed() const {
        return std::ranges::any_of(this->inputs, [](const auto &input) {
            return !input.ch.is_virtual;
        });
    }

private:
    ReadTaskConfig(
        const std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &parser,
        ::synnax::opcua::Sampling sampling
    ):
        common::BaseReadTaskConfig(
            parser,
            common::TimingConfig(),
            !std::holds_alternative<::synnax::opcua::ArraySampling>(sampling)
        ),
        device_key(parser.field<std::string>("device")),
        sampling(std::move(sampling)),
        nan_fill_enabled(parser.field<bool>("nan_fill_enabled", false)),
        // Array sampling never uses samples_per_chan and its stream rate may be zero.
        samples_per_chan(this->array() ? 0 : this->chan_samples_per_read()) {
        common::ChannelClaims claims;
        parser.iter("channels", [&](x::json::Parser &cp) {
            const auto parsed = ::synnax::opcua::ReadChannel::parse(cp);
            if (parsed.disabled) return;
            auto name = types::display_name(parsed);
            if (!parsed.field.empty()) name += " field " + parsed.field;
            if (parsed.channel != 0 &&
                !claims.claim(client->channels, cp, "channel", parsed.channel, name))
                return;
            if (this->array() && !parsed.field.empty())
                cp.field_err("field", "array sampling cannot read structure fields");
            channels.push_back(std::make_unique<InputChan>(parsed, cp));
            auto entry = cp.get_json();
            entry.erase("node_name");
            this->inputs.push_back({
                .scale = parsed.scale,
                .raw = parsed.raw,
                .settings = common::reading_settings(
                    std::move(entry),
                    this->device_key
                ),
            });
        });
        if (const auto t = parser.field<std::optional<::synnax::opcua::TimeNode>>(
                "time"
            );
            t.has_value()) {
            auto tp = parser.child("time");
            if (this->array() && !t->field.empty())
                tp.field_err("field", "array sampling cannot read structure fields");
            this->time.emplace(tp, t->field);
            this->time_name = t->node_name.empty() ? t->node_id : t->node_name;
        }
        if (this->channels.empty()) {
            parser.field_err("channels", "task must have at least one enabled channel");
            return;
        }
        check_read_size(parser, this->samples_per_chan, this->channels.size());
        if (const auto err = device::retrieve_connection(*client, this->device_key)
                                 .second) {
            parser.field_err("device", common::config_err_description(err));
            return;
        }
        std::vector<synnax::channel::Key> keys;
        keys.reserve(this->channels.size());
        for (const auto &ch: this->channels)
            keys.push_back(ch->synnax_key);
        auto [sy_channels, ch_err] = client->channels.retrieve(keys);
        if (ch_err) {
            parser.field_err(
                "channels",
                "failed to retrieve channels: " + ch_err.data()
            );
            return;
        }
        for (std::size_t i = 0; i < sy_channels.size(); i++)
            this->inputs[i].ch = std::move(sy_channels[i]);
        if (const auto scale_err = common::bind_inputs(
                client->channels,
                client->scales,
                this->inputs
            ))
            parser.field_err("channels", scale_err.data());
    }

public:
    /// @brief the config of the writer of the task, whose stored channels form one time
    /// group.
    [[nodiscard]] synnax::framer::WriterConfig writer_config() const {
        return common::one_group_writer_config(
            common::channels_of(this->inputs),
            common::data_saving_writer_mode(this->data_saving_disabled)
        );
    }

    static std::pair<ReadTaskConfig, x::errors::Error> parse(
        const std::shared_ptr<synnax::Synnax> &client,
        const synnax::task::Task &task
    ) {
        auto parser = x::json::Parser(task.config);
        return {ReadTaskConfig(client, parser), parser.error()};
    }
};

/// @brief the result of a channel whose namespace the server lacks.
inline const UA_DataValue UNKNOWN_NAMESPACE = [] {
    UA_DataValue value;
    UA_DataValue_init(&value);
    value.hasStatus = true;
    value.status = UA_STATUSCODE_BADNODEIDUNKNOWN;
    return value;
}();

/// @brief how long the time of the time node may stay at or before the last one
/// written before a read warns. The delay keeps a coarse time, such as whole seconds
/// read at 2 Hz, from raising a warning on each read.
inline const x::telem::TimeSpan STALL_WARNING_DELAY = x::telem::SECOND * 5;

/// @brief the problems with the values of one read, reported as one task warning.
class Quality {
    std::vector<std::string> problems;
    /// @brief the name of the time node when its time stopped increasing, else empty.
    std::string stalled;
    /// @brief names the integer channels of float values.
    std::set<std::string> truncated;
    bool bad = false;
    /// @brief how long the time node may drop samples before warning names it.
    x::telem::TimeSpan stall_delay;

public:
    explicit Quality(const x::telem::TimeSpan stall_delay): stall_delay(stall_delay) {}

    /// @brief records a bad value, or a value that failed to convert.
    void add_bad(const std::string &problem) {
        this->bad = true;
        this->problems.push_back(problem);
    }

    /// @brief records an uncertain value.
    void add_uncertain(const std::string &problem) {
        this->problems.push_back(problem);
    }

    /// @brief records that ch drops the fraction of its value.
    void add_truncated(const synnax::channel::Channel &ch) {
        this->truncated.insert(common::typed_name(ch));
    }

    /// @brief records that the time node name gave no time to a reading.
    /// @param since how long ago the last time that it gave arrived.
    void add_drop(const std::string &name, const x::telem::TimeSpan since) {
        if (since >= this->stall_delay) this->stalled = name;
    }

    [[nodiscard]] common::Warning warning() const {
        auto sentences = this->problems;
        if (!this->stalled.empty())
            sentences.push_back(
                "The timestamps of " + this->stalled + " have not increased for " +
                this->stall_delay.to_string() +
                " or more, so the Driver drops their samples. Check that the device "
                "updates its clock."
            );
        if (!this->truncated.empty())
            sentences.push_back(
                "The Driver drops the fraction of each value in " +
                common::list_channels(this->truncated) +
                ". To keep it, use a float channel."
            );
        if (sentences.empty()) return {};
        std::string message = "Values lose their fraction";
        if (this->bad)
            message = "Received bad values";
        else if (!this->problems.empty())
            message = "Received uncertain values";
        else if (!this->stalled.empty())
            message = "Timestamps not increasing";
        return {
            .message = std::move(message),
            .description = x::strings::join(sentences, " "),
        };
    }
};

/// @returns NaN as a sample of the data type, or nothing if the data type holds no NaN.
inline std::optional<x::telem::SampleValue> nan(const x::telem::DataType &dt) {
    if (dt != x::telem::FLOAT32_T && dt != x::telem::FLOAT64_T) return std::nullopt;
    return dt.cast(std::numeric_limits<double>::quiet_NaN());
}

class BaseReadTaskSource : public common::Source {
protected:
    const ReadTaskConfig cfg;
    std::shared_ptr<synnax::Synnax> client;
    device::Connector connector;
    connection::Pool::Connection connection;
    /// @brief the error of the connection attempt at start, which the first read
    /// returns instead of connecting again.
    x::errors::Error start_err;
    /// @brief reads the nodes of cfg on the current connection. It borrows their node
    /// IDs.
    types::ReadRequestBuilder request_builder;
    /// @brief the place of the result of each node of cfg in a response to
    /// request_builder, or nothing when the server lacks the node's namespace. Equal
    /// nodes share a place.
    std::vector<std::optional<std::size_t>> positions;
    /// @brief the structure types of the field nodes, on the current connection.
    structure::Types types;
    /// @brief the member that each node of the config reads, or the error that keeps
    /// the node from reading it, on the current connection.
    std::vector<std::pair<structure::Field, x::errors::Error>> fields;
    /// @brief the place of the server's namespace array in a response to
    /// request_builder, which reads it while the server lacks the namespace of a
    /// channel.
    std::optional<std::size_t> namespace_position;
    /// @brief when read_types last ran.
    x::telem::Timestamp types_read;
    /// @brief the last time that the task took from the time node.
    struct LastTime {
        x::telem::Timestamp time;
        /// @brief when the read that gave time arrived, or when the task started for a
        /// time that the Core held.
        x::telem::Timestamp arrived;
    };
    std::optional<LastTime> last_time;
    /// @brief when the task started, until load_last_time succeeds.
    std::optional<x::telem::Timestamp> load_start;
    /// @brief ends load_last_time when the task stops.
    std::shared_ptr<freighter::Canceler> load_canceler;
    const x::telem::TimeSpan stall_warning_delay;

    /// @brief reads the channels on conn from now on, with the namespace indexes of its
    /// server.
    /// @returns the error of reading the structure types, after which the source has no
    /// connection.
    x::errors::Error use(connection::Pool::Connection conn) {
        this->connection = std::move(conn);
        this->build_request();
        const auto err = this->read_types();
        if (err) this->connection = connection::Pool::Connection(nullptr, nullptr, "");
        return err;
    }

    void build_request() {
        this->request_builder = types::ReadRequestBuilder();
        this->positions.clear();
        const auto &namespaces = this->connection.server().namespaces;
        std::map<std::string, std::size_t> places;
        for (std::size_t i = 0; i < this->cfg.node_count(); ++i) {
            const auto id = this->cfg.node(i).id.resolve(namespaces);
            if (!id.has_value()) {
                this->positions.emplace_back(std::nullopt);
                continue;
            }
            const auto [it, added] = places.try_emplace(
                types::NodeId::to_string(id.value()),
                this->request_builder.size()
            );
            this->positions.emplace_back(it->second);
            if (added) this->request_builder.add_node(id.value(), UA_ATTRIBUTEID_VALUE);
        }
        this->namespace_position.reset();
        if (std::ranges::all_of(this->positions, [](const auto &p) {
                return p.has_value();
            }))
            return;
        this->namespace_position = this->request_builder.size();
        this->request_builder.add_node(
            UA_NODEID_NUMERIC(0, UA_NS0ID_SERVER_NAMESPACEARRAY),
            UA_ATTRIBUTEID_VALUE
        );
    }

    /// @brief reads request_builder. When the read finds a namespace that the
    /// connection lacked, builds the request again, reads the structure types again,
    /// and reads again.
    std::pair<types::ReadResponse, x::errors::Error> read_request() {
        if (auto err = this->retry_types()) return {types::ReadResponse(), err};
        auto [res, err] = this->connection.read(this->request_builder.build());
        if (err || !this->namespace_position.has_value()) return {std::move(res), err};
        auto [changed, ns_err] = this->connection.update_namespaces(
            res.get().results[this->namespace_position.value()]
        );
        if (ns_err || !changed) return {std::move(res), ns_err};
        this->build_request();
        if (auto types_err = this->read_types())
            return {types::ReadResponse(), types_err};
        return this->connection.read(this->request_builder.build());
    }

    /// @brief reads the structure types of the field nodes, and finds the member that
    /// each field node reads.
    /// @returns only an error that loses the connection. Each field node reports any
    /// other error when it reads.
    x::errors::Error read_types() {
        this->types_read = x::telem::Timestamp::now();
        this->types = structure::Types();
        this->fields.assign(this->cfg.node_count(), {});
        const auto &namespaces = this->connection.server().namespaces;
        types::ReadRequestBuilder req;
        // Field nodes on one node share its place in the request.
        std::map<std::size_t, std::size_t> places;
        for (std::size_t i = 0; i < this->cfg.node_count(); ++i) {
            const auto &node = this->cfg.node(i);
            const auto pos = this->positions[i];
            if (node.field.empty() || !pos.has_value() ||
                !places.try_emplace(pos.value(), req.size()).second)
                continue;
            req.add_node(node.id.resolve(namespaces).value(), UA_ATTRIBUTEID_DATATYPE);
        }
        if (req.empty()) return x::errors::NIL;
        auto [res, err] = this->connection.read(req.build());
        std::vector<std::optional<UA_NodeId>> data_types(req.size());
        std::vector<UA_NodeId> known;
        for (std::size_t k = 0; !err && k < data_types.size(); ++k)
            if (const auto &v = res.get().results[k].value;
                UA_Variant_hasScalarType(&v, &UA_TYPES[UA_TYPES_NODEID])) {
                data_types[k] = *static_cast<const UA_NodeId *>(v.data);
                known.push_back(data_types[k].value());
            }
        if (!err)
            std::tie(this->types, err) = structure::Types::read(
                this->connection,
                known
            );
        if (err.matches(errors::UNREACHABLE)) return err;
        for (std::size_t i = 0; i < this->cfg.node_count(); ++i) {
            const auto &node = this->cfg.node(i);
            const auto pos = this->positions[i];
            if (node.field.empty() || !pos.has_value()) continue;
            auto &field = this->fields[i];
            const auto &data_type = data_types[places.at(pos.value())];
            if (err)
                field.second = x::errors::Error(
                    err,
                    "failed to read the structure types: " + err.data()
                );
            else if (!data_type.has_value())
                field.second = x::errors::Error(
                    x::errors::VALIDATION,
                    "the server did not report the data type of the node"
                );
            else
                field = this->types.field(data_type.value(), node.field);
        }
        return x::errors::NIL;
    }

    /// @brief reads the structure types again when a field node failed and
    /// connection::RETRY_INTERVAL has passed.
    /// @returns only an error that loses the connection.
    x::errors::Error retry_types() {
        const bool failing = std::ranges::any_of(this->fields, [](const auto &field) {
            return static_cast<bool>(field.second);
        });
        if (!failing ||
            x::telem::Timestamp::now() - this->types_read < connection::RETRY_INTERVAL)
            return x::errors::NIL;
        return this->read_types();
    }

    /// @returns the result of node i in res, a response to request_builder.
    [[nodiscard]] const UA_DataValue &
    result(const UA_ReadResponse &res, const std::size_t i) const {
        const auto pos = this->positions[i];
        if (!pos.has_value()) return UNKNOWN_NAMESPACE;
        return res.results[pos.value()];
    }

    /// @returns the text of a bad status of node i, which names the namespace when
    /// the server lacks it.
    [[nodiscard]] std::string
    bad_status(const std::size_t i, const UA_StatusCode status) const {
        const auto subject = this->cfg.subject(i);
        if (!this->positions[i].has_value())
            return subject + ": the server has no namespace " +
                   this->cfg.node(i).id.namespace_uri() + ".";
        return errors::value_status(subject, status);
    }

    x::errors::Error connect() {
        auto [conn, err] = this->connector.connect();
        if (err) return err;
        return this->use(std::move(conn));
    }

    /// @returns whether the channel of node i drops the fraction of value.
    [[nodiscard]] bool truncates(const std::size_t i, const UA_Variant &value) const {
        // The time node comes after the channels.
        if (i >= this->cfg.inputs.size()) return false;
        const auto from = telem::to_data_type(
            this->cfg.node(i).field.empty() ? value.type : &this->fields[i].first.type()
        );
        return from.has_value() &&
               x::telem::truncates(from.value(), this->cfg.inputs[i].read_type());
    }

    /// @returns the value of node i that convert gives from result, or nothing when
    /// the value is bad or fails to convert. Adds the problems of the value to q.
    template<typename T, typename Convert>
    std::optional<T> value(
        const std::size_t i,
        const UA_DataValue &result,
        Quality &q,
        const Convert &convert
    ) const {
        if (UA_StatusCode_isBad(result.status)) {
            q.add_bad(this->bad_status(i, result.status));
            return std::nullopt;
        }
        if (UA_StatusCode_isUncertain(result.status))
            q.add_uncertain(errors::value_status(this->cfg.subject(i), result.status));
        auto [v, err] = convert(result.value);
        if (err) {
            q.add_bad(this->cfg.subject(i) + ": " + err.data() + ".");
            return std::nullopt;
        }
        if (this->truncates(i, result.value)) q.add_truncated(this->cfg.inputs[i].ch);
        return std::move(v);
    }

    /// @returns the NaN that replaces a bad reading of channel i, or nothing when NaN
    /// fill is off or the channel's data type holds no NaN, which skips every timed
    /// channel, or the channel alone when it is not timed.
    [[nodiscard]] std::optional<x::telem::SampleValue> fill(const std::size_t i) const {
        const auto &input = this->cfg.inputs[i];
        if (!this->cfg.nan_fill_enabled || !nan(input.ch.data_type).has_value())
            return std::nullopt;
        return nan(input.read_type());
    }

    /// @brief sets the last time to the last one stored in any timed channel, once per
    /// start, when the time node times the reads. The Core rejects a time at or before
    /// it.
    /// @returns a temporary error while the Core is unavailable, so the task waits.
    x::errors::Error load_last_time() {
        if (!this->load_start.has_value()) return x::errors::NIL;
        std::vector<synnax::channel::Key> keys;
        if (this->cfg.time.has_value() && !this->cfg.data_saving_disabled)
            for (std::size_t i = 0; i < this->cfg.channels.size(); ++i)
                if (this->cfg.timed(i))
                    keys.push_back(this->cfg.channels[i]->synnax_key);
        if (keys.empty()) {
            this->load_start.reset();
            return x::errors::NIL;
        }
        const auto [time, err] = common::last_stored(
            this->client->telem,
            keys,
            this->load_canceler
        );
        if (err.matches(x::errors::CANCELLED))
            return driver::errors::NOMINAL_SHUTDOWN_ERROR;
        if (err) {
            const auto kind = synnax::errors::classify(err);
            const bool retry = kind == synnax::errors::Kind::TRANSIENT ||
                               kind == synnax::errors::Kind::INTERRUPTED;
            return x::errors::Error(
                retry ? driver::errors::TEMPORARY_HARDWARE_ERROR : err,
                "failed to read the last timestamp stored in the channels of the "
                "task: " +
                    err.data()
            );
        }
        if (time.has_value()) this->advance(time.value(), this->load_start.value());
        this->load_start.reset();
        return x::errors::NIL;
    }

    /// @brief takes time, which arrived at arrival, as the next time.
    /// @returns false when time is at or before the last one, which the Core rejects.
    bool advance(const x::telem::Timestamp time, const x::telem::Timestamp arrival) {
        if (this->last_time.has_value() && time <= this->last_time->time) return false;
        this->last_time = LastTime{.time = time, .arrived = arrival};
        return true;
    }

    /// @brief adds to q that the time node gave no time to a reading that arrived at
    /// arrival.
    void add_drop(const x::telem::Timestamp arrival, Quality &q) const {
        q.add_drop(this->cfg.time_name, arrival - this->last_time.value().arrived);
    }

    /// @brief reads the value of every channel. Connects first when the task has no
    /// connection, and drops a connection that is lost so the next read connects again.
    /// When the read fails after the client certificate changed, connects again with
    /// the new certificate and reads again.
    std::pair<types::ReadResponse, x::errors::Error> read_values() {
        if (!this->connection) {
            if (this->start_err)
                return {
                    types::ReadResponse(),
                    std::exchange(this->start_err, x::errors::NIL)
                };
            if (auto err = this->connect()) return {types::ReadResponse(), err};
        }
        auto [res, err] = this->read_request();
        if (!err) return {std::move(res), x::errors::NIL};
        auto [next, refresh_err] = this->connector.refresh(this->connection);
        if (next) {
            err = this->use(std::move(next));
            if (!err) std::tie(res, err) = this->read_request();
        }
        if (refresh_err) err = refresh_err;
        if (err.matches(errors::UNREACHABLE))
            this->connection = connection::Pool::Connection(nullptr, nullptr, "");
        return {std::move(res), err};
    }

    BaseReadTaskSource(
        std::shared_ptr<synnax::Synnax> client,
        std::shared_ptr<connection::Pool> pool,
        std::shared_ptr<secret::Reader> reader,
        ReadTaskConfig cfg,
        const x::telem::TimeSpan stall_warning_delay
    ):
        cfg(std::move(cfg)),
        client(std::move(client)),
        connector(
            this->client,
            std::move(pool),
            std::move(reader),
            this->cfg.device_key,
            "[opc.read] "
        ),
        connection(nullptr, nullptr, ""),
        stall_warning_delay(stall_warning_delay) {}

public:
    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override {
        return this->cfg.writer_config();
    }

    /// @brief retrieves the server again, so a changed trusted server certificate takes
    /// effect on restart. A server that is off or refuses Sessions does not stop the
    /// start, since the reads connect again.
    x::errors::Error start(const std::string &, x::breaker::Breaker &) override {
        this->last_time.reset();
        this->load_start = x::telem::Timestamp::now();
        this->load_canceler = std::make_shared<freighter::Canceler>();
        auto [c, err] = this->connector.start();
        if (!err) err = this->use(std::move(c));
        if (err.matches(driver::errors::TEMPORARY_HARDWARE_ERROR)) {
            this->start_err = err;
            return x::errors::NIL;
        }
        return err;
    }

    void interrupt() override { this->load_canceler->cancel(); }

    x::errors::Error stop() override {
        this->connection = connection::Pool::Connection(nullptr, nullptr, "");
        this->start_err = x::errors::NIL;
        return x::errors::NIL;
    }
};

/// @returns the samples of s at positions.
inline x::telem::Series
samples_at(const x::telem::Series &s, const std::vector<int> &positions) {
    x::telem::Series out(s.data_type(), positions.size());
    for (const auto i: positions)
        out.write(s.sample(i));
    return out;
}

class ArrayReadTaskSource final : public BaseReadTaskSource {
    /// @brief the number of samples each read returns per node.
    const std::size_t array_size;
    /// @brief regulates the rate blocks of samples are read at.
    x::loop::Timer timer;
    /// @brief where the next block may start at the earliest: the end of the previous
    /// block, or the start of the run.
    x::telem::Timestamp prev_end = x::telem::Timestamp(0);

public:
    /// @param stall_warning_delay how long the time of the time node may stay at or
    /// before the last one written before a read warns.
    ArrayReadTaskSource(
        std::shared_ptr<synnax::Synnax> client,
        std::shared_ptr<connection::Pool> pool,
        std::shared_ptr<secret::Reader> reader,
        ReadTaskConfig cfg,
        const x::telem::TimeSpan stall_warning_delay = STALL_WARNING_DELAY
    ):
        BaseReadTaskSource(
            std::move(client),
            std::move(pool),
            std::move(reader),
            std::move(cfg),
            stall_warning_delay
        ),
        array_size(std::get<::synnax::opcua::ArraySampling>(this->cfg.sampling).size),
        timer(this->cfg.sample_rate / this->array_size) {}

    /// @brief re-arms the block timer, so the first read after a restart waits a full
    /// block.
    x::errors::Error
    start(const std::string &cmd_key, x::breaker::Breaker &cancel) override {
        this->timer = x::loop::Timer(this->cfg.sample_rate / this->array_size);
        this->prev_end = x::telem::Timestamp::now();
        return BaseReadTaskSource::start(cmd_key, cancel);
    }

    [[nodiscard]] std::vector<common::Input> inputs() const override {
        return this->cfg.inputs;
    }

    common::ReadResult
    read(x::breaker::Breaker &breaker, ::x::telem::Frame &fr) override {
        common::ReadResult res;
        if (res.error = this->load_last_time(); res.error) return res;
        this->timer.wait(breaker);
        auto [ua_res, read_err] = this->read_values();
        const auto end = x::telem::Timestamp::now();
        if (res.error = read_err; res.error) return res;
        fr.clear();
        Quality quality(this->stall_warning_delay);
        const auto n = this->cfg.channels.size();
        std::vector<std::optional<x::telem::Series>> values;
        values.reserve(n);
        // Whether the block gives the timed channels no samples.
        bool skipped = false;
        const auto &results = ua_res.get();
        const auto read_array = [&](const std::size_t i, const x::telem::DataType &dt) {
            return this->value<x::telem::Series>(
                i,
                this->result(results, i),
                quality,
                [&](const UA_Variant &v) {
                    x::telem::Series s(dt, this->array_size);
                    auto err = telem::ua_array_write_to_series(
                                   s,
                                   &v,
                                   this->array_size,
                                   this->cfg.node_name(i)
                    )
                                   .second;
                    return std::pair{std::move(s), err};
                }
            );
        };
        for (std::size_t i = 0; i < n; ++i) {
            const auto read_type = this->cfg.inputs[i].read_type();
            auto series = read_array(i, read_type);
            if (!series.has_value())
                if (const auto fill = this->fill(i); fill.has_value()) {
                    series.emplace(read_type, this->array_size);
                    for (std::size_t j = 0; j < this->array_size; ++j)
                        series->write(*fill);
                }
            if (!series.has_value() && this->cfg.timed(i)) skipped = true;
            values.push_back(std::move(series));
        }
        std::optional<x::telem::Series> times;
        if (this->cfg.time.has_value()) {
            times = read_array(n, x::telem::TIMESTAMP_T);
            if (!times.has_value()) skipped = true;
        }
        if (times.has_value() && !skipped && this->cfg.any_timed()) {
            std::vector<int> positions;
            for (int j = 0; std::cmp_less(j, this->array_size); ++j)
                if (this->advance(times->at<x::telem::Timestamp>(j), end))
                    positions.push_back(j);
            if (positions.empty()) {
                skipped = true;
                this->add_drop(end, quality);
            } else if (positions.size() < this->array_size) {
                times = samples_at(*times, positions);
                for (std::size_t i = 0; i < n; ++i)
                    if (this->cfg.timed(i))
                        values[i] = samples_at(values[i].value(), positions);
            }
        }
        for (std::size_t i = 0; i < n; ++i)
            if (values[i].has_value() && !(skipped && this->cfg.timed(i)))
                fr.emplace(
                    this->cfg.channels[i]->synnax_key,
                    std::move(values[i].value())
                );
        // The array holds the samples taken at the sample rate up to the read, so a
        // late read does not compress them. A block never starts before the previous
        // block's end or the start of the run, so stamps stay in order.
        const auto start = std::max(
            this->prev_end,
            end - this->cfg.sample_rate.period() * this->array_size
        );
        if (!skipped && this->cfg.any_timed())
            fr.emplace_time(
                0,
                times.has_value()
                    ? std::move(*times)
                    : x::telem::Series::linspace(start, end, this->array_size)
            );
        this->prev_end = end;
        res.warning = quality.warning();
        return res;
    }
};

class UnaryReadTaskSource final : public BaseReadTaskSource {
    /// @brief regulates the rate individual samples are read at.
    x::loop::Timer timer;
    /// @brief the samples of each channel in the current read.
    std::vector<std::vector<x::telem::SampleValue>> samples;
    /// @brief the time of each sample of the timed channels in the current read.
    std::vector<x::telem::Timestamp> stamps;

    /// @brief adds the value of each channel read at ts. Skips every timed channel when
    /// one of them has a bad value, or when the time is bad or did not increase.
    void collect(const UA_ReadResponse &res, const x::telem::Timestamp ts, Quality &q) {
        const auto n = this->cfg.channels.size();
        std::vector<std::optional<x::telem::SampleValue>> values;
        values.reserve(n);
        // Whether the reading gives the timed channels no sample.
        bool skipped = false;
        // The structure at each place in res, decoded once for every field node on it.
        std::vector<std::optional<std::pair<types::Variant, x::errors::Error>>>
            structures;
        const auto read_sample = [&](const std::size_t i,
                                     const x::telem::DataType &dt) {
            const auto &node = this->cfg.node(i);
            return this->value<x::telem::SampleValue>(
                i,
                this->result(res, i),
                q,
                [&](const UA_Variant &v)
                    -> std::pair<x::telem::SampleValue, x::errors::Error> {
                    if (node.field.empty()) return telem::to_sample(v, dt);
                    const auto &[field, field_err] = this->fields[i];
                    if (field_err) return {{}, field_err};
                    if (structures.empty()) structures.resize(res.resultsSize);
                    auto &decoded = structures[this->positions[i].value()];
                    if (!decoded.has_value()) decoded = this->types.decode(v);
                    if (decoded->second) return {{}, decoded->second};
                    return structure::Types::sample(decoded->first.get(), field, dt);
                }
            );
        };
        for (std::size_t i = 0; i < n; ++i) {
            auto sample = read_sample(i, this->cfg.inputs[i].read_type());
            if (!sample.has_value()) sample = this->fill(i);
            if (!sample.has_value() && this->cfg.timed(i)) skipped = true;
            values.push_back(std::move(sample));
        }
        auto time = ts;
        if (this->cfg.time.has_value()) {
            const auto sample = read_sample(n, x::telem::TIMESTAMP_T);
            if (!sample.has_value())
                skipped = true;
            else if (!skipped && this->cfg.any_timed()) {
                time = x::telem::cast<x::telem::Timestamp>(sample.value());
                if (!this->advance(time, ts)) {
                    skipped = true;
                    this->add_drop(ts, q);
                }
            }
        }
        for (std::size_t i = 0; i < n; ++i)
            if (values[i].has_value() && !(skipped && this->cfg.timed(i)))
                this->samples[i].push_back(std::move(values[i].value()));
        if (!skipped && this->cfg.any_timed()) this->stamps.push_back(time);
    }

public:
    /// @param stall_warning_delay how long the time of the time node may stay at or
    /// before the last one written before a read warns.
    UnaryReadTaskSource(
        std::shared_ptr<synnax::Synnax> client,
        std::shared_ptr<connection::Pool> pool,
        std::shared_ptr<secret::Reader> reader,
        ReadTaskConfig cfg,
        const x::telem::TimeSpan stall_warning_delay = STALL_WARNING_DELAY
    ):
        BaseReadTaskSource(
            std::move(client),
            std::move(pool),
            std::move(reader),
            std::move(cfg),
            stall_warning_delay
        ),
        timer(this->cfg.sample_rate),
        samples(this->cfg.channels.size()) {}

    common::ReadResult
    read(x::breaker::Breaker &breaker, ::x::telem::Frame &fr) override {
        common::ReadResult res;
        if (res.error = this->load_last_time(); res.error) return res;
        for (auto &s: this->samples)
            s.clear();
        this->stamps.clear();
        Quality quality(this->stall_warning_delay);
        const auto written = this->last_time;
        for (std::size_t i = 0; i < this->cfg.samples_per_chan; i++) {
            const auto start = ::x::telem::Timestamp::now();
            auto [ua_res, read_err] = this->read_values();
            if (res.error = read_err; res.error) {
                // The task writes no sample of a read that fails.
                this->last_time = written;
                return res;
            }
            const auto end = ::x::telem::Timestamp::now();
            this->collect(ua_res, ::x::telem::Timestamp::midpoint(start, end), quality);
            this->timer.wait(breaker);
        }
        fr.clear();
        for (std::size_t i = 0; i < this->samples.size(); ++i)
            if (!this->samples[i].empty())
                fr.emplace(
                    this->cfg.channels[i]->synnax_key,
                    telem::to_series(this->cfg.inputs[i].read_type(), this->samples[i])
                );
        if (!this->stamps.empty()) fr.emplace_time(0, x::telem::Series(this->stamps));
        res.warning = quality.warning();
        return res;
    }

    [[nodiscard]] std::vector<common::Input> inputs() const override {
        return this->cfg.inputs;
    }
};
}
