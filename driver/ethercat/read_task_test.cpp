// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <bit>
#include <chrono>
#include <functional>
#include <optional>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/ethercat/coe/coe.h"
#include "driver/ethercat/ethercat.h"
#include "driver/ethercat/read_task.h"
#include "driver/ethercat/testutil/master.h"
#include "driver/ethercat/testutil/slave.h"
#include "driver/ethercat/testutil/task.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "engine/engine.h"

namespace driver::ethercat {
class EtherCATReadTest : public testutil::TaskFixture {
protected:
    /// @brief the factory of the latest configure_read.
    std::unique_ptr<Factory> factory;

    EtherCATReadTest(): TaskFixture(slave_properties(1, SLAVE_SERIAL)) {}

    /// @brief saves a slave with the model of saved_slave and serial at position on the
    /// bus of the master of saved_slave. Keys of no slave fill the positions before it.
    synnax::ethercat::slave::Slave save_slave(
        const uint16_t position,
        const uint32_t serial,
        const bool disabled = false
    ) const {
        synnax::ethercat::slave::Slave s{
            .rack = this->rack.key,
            .name = "EL3102",
            .serial = serial,
            .vendor_id = 0x1,
            .product_code = 0x2,
            .master = this->saved_slave.master,
            .disabled = disabled,
        };
        EXPECT_NIL(this->client->ethercat.slaves.create(s));
        auto order = ASSERT_NIL_P(this->client->ethercat.masters.retrieve(s.master))
                         .slaves;
        while (order.size() < position)
            order.push_back(x::uuid::create());
        order[position - 1] = s.key;
        auto keys = x::json::json::array();
        for (const auto &k: order)
            keys.push_back(k.to_string());
        EXPECT_NIL(this->client->ethercat.masters.dispatch(
            s.master,
            {synnax::ethercat::master::set({.path = {"slaves"}, .value = keys})}
        ));
        return s;
    }

    /// @brief sets the value at path on saved_slave.
    void set_saved(const std::string &path, const x::json::json &value) const {
        ASSERT_NIL(this->client->ethercat.slaves.dispatch(
            this->saved_slave.key,
            {synnax::ethercat::slave::set({.path = {path}, .value = value})}
        ));
    }

    /// @brief puts a slave with the model of saved_slave at position on the bus.
    void add_bus_slave(const uint16_t position, const uint32_t serial) const {
        this->mock_master->add_slave({
            .position = position,
            .vendor_id = 0x1,
            .product_code = 0x2,
            .serial = serial,
            .name = "EL3102",
        });
    }

    /// @brief returns the properties of a slave of the saved model on the bus.
    [[nodiscard]] static slave::Properties
    slave_properties(const uint16_t position, const uint32_t serial) {
        return {
            .position = position,
            .vendor_id = 0x1,
            .product_code = 0x2,
            .serial = serial,
            .name = "Test Module",
            .input_pdos = {
                {.pdo_index = 0x1A00,
                 .index = 0x6000,
                 .sub_index = 1,
                 .bit_length = 16,
                 .is_input = true,
                 .name = "status_word",
                 .data_type = x::telem::INT16_T},
                {.pdo_index = 0x1A00,
                 .index = 0x6000,
                 .sub_index = 2,
                 .bit_length = 32,
                 .is_input = true,
                 .name = "sensor_value",
                 .data_type = x::telem::INT32_T},
            },
        };
    }

    x::json::json create_base_config() {
        return {
            {"data_saving_disabled", true},
            {"sample_rate", 100},
            {"stream_rate", 10},
            {"channels", x::json::json::array()}
        };
    }

    /// @brief returns the base config with one input channel that reads the int16 at
    /// 0x6000:1 into a new data channel.
    x::json::json create_int16_config() {
        const auto data_ch = this->create_data_channel("analog", x::telem::INT16_T);
        auto cfg = this->create_base_config();
        cfg["channels"].push_back(
            this->create_input_channel_config(data_ch, 0x6000, 1, "int16")
        );
        return cfg;
    }

    x::json::json create_input_channel_config(
        const synnax::channel::Channel &channel,
        uint16_t index,
        uint8_t sub_index,
        const std::string &data_type,
        bool disabled = false
    ) const {
        return {
            {"type", "entry"},
            {"device", saved_slave.key.to_string()},
            {"index", index},
            {"sub_index", sub_index},
            {"data_type", data_type},
            {"channel", channel.key},
            {"disabled", disabled}
        };
    }

    x::json::json create_unresolved_input_channel_config(
        const synnax::channel::Channel &channel,
        const std::string &pdo_name
    ) const {
        return {
            {"type", "unresolved"},
            {"device", saved_slave.key.to_string()},
            {"pdo", pdo_name},
            {"channel", channel.key},
            {"disabled", false}
        };
    }

    /// @brief starts a source that reads the int16 entry at 0x6000:01 into a float64
    /// channel with the given scale.
    std::unique_ptr<ReadTaskSource> start_scaled_source(const x::json::json &scale) {
        const auto data_ch = create_data_channel("scaled", x::telem::FLOAT64_T);
        auto cfg = this->create_base_config();
        cfg["sample_rate"] = 10;
        cfg["stream_rate"] = 10;
        auto ch = create_input_channel_config(data_ch, 0x6000, 1, "int16");
        ch["scale"] = scale;
        cfg["channels"].push_back(ch);
        auto parser = x::json::Parser(cfg);
        ReadTaskConfig task_cfg(client, parser);
        EXPECT_NIL(parser.error());
        auto source = std::make_unique<ReadTaskSource>(engine, std::move(task_cfg));
        EXPECT_NIL(source->start("start_cmd", this->cancel));
        return source;
    }

    /// @brief saves a catalog for the slave that calibrates its int32 entry at
    /// 0x6000:02 with the gain at 0x8040:15 and the offset at 0x8040:14.
    void calibrate_slave() const {
        const x::json::json settings = {
            {"channels",
             {{{"entries",
                {{{"index", 0x6000},
                  {"sub_index", 2},
                  {"calibration",
                   {{"data_type", "int32"},
                    {"index", 0x8040},
                    {"gain_sub_index", 0x15},
                    {"offset_sub_index", 0x14},
                    {"divisor", 1}}}}}}}}},
        };
        this->set_saved(
            "settings",
            synnax::ethercat::slave::Settings::parse(x::json::Parser(settings))
                .to_json()
        );
    }

    /// @brief returns a config that reads the entry at 0x6000:02 into data_ch, with the
    /// calibration of the slave.
    x::json::json create_sensor_config(const synnax::channel::Channel &data_ch) {
        auto cfg = this->create_base_config();
        cfg["sample_rate"] = 10;
        cfg["stream_rate"] = 10;
        auto ch = this->create_input_channel_config(data_ch, 0x6000, 2, "int32");
        ch["calibrated"] = true;
        cfg["channels"].push_back(ch);
        return cfg;
    }

    synnax::channel::Channel
    create_data_channel(const std::string &name, const x::telem::DataType &data_type) {
        return ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name(name),
            data_type,
            index_channel.key,
            false
        ));
    }

    /// @brief configures a read task of one int16 input channel through a factory over
    /// the mock master, starts it, runs check while it runs, and stops it.
    void run_int16_read(const std::function<void()> &check) {
        const auto data_ch = this->create_data_channel("analog", x::telem::INT16_T);
        auto cfg = this->create_base_config();
        cfg["channels"].push_back(
            this->create_input_channel_config(data_ch, 0x6000, 1, "int16")
        );
        auto read_task = this->configure_read(cfg);
        ASSERT_NE(read_task, nullptr);
        synnax::task::Command start{.type = "start"};
        read_task->exec(start, this->cancel);
        EXPECT_EQ(this->ctx->statuses.back().message, "Started task");
        check();
        synnax::task::Command stop{.type = "stop"};
        read_task->exec(stop, this->cancel);
    }

    /// @returns the read task that a factory on the mock master configures from cfg,
    /// or nullptr when the factory refuses it. The factory reads the Core through
    /// client, or through the fixture's client when client is nullptr.
    std::unique_ptr<task::Task> configure_read(
        const x::json::json &cfg,
        std::shared_ptr<synnax::Synnax> client = nullptr
    ) {
        auto manager = std::make_unique<testutil::Manager>();
        manager->configure(NETWORK_INTERFACE, this->mock_master);
        this->factory = std::make_unique<Factory>(
            std::move(manager),
            client != nullptr ? std::move(client) : this->client,
            this->rack.key
        );
        const synnax::task::Task task{
            .rack = this->rack.key,
            .name = "read",
            .type = READ_TASK_TYPE,
            .config = cfg,
        };
        return this->factory->configure_task(this->ctx, task, "", this->cancel).first;
    }
};

/// @brief it should parse a read channel bound to an entry address.
TEST_F(EtherCATReadTest, ParseConfigWithEntryChannel) {
    const auto data_ch = create_data_channel("analog", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(create_input_channel_config(data_ch, 0x6000, 1, "int16"));

    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, parser);
    ASSERT_NIL(parser.error());
    EXPECT_EQ(task_cfg.channels.size(), 1);
    EXPECT_EQ(task_cfg.slaves.network, "eth0");
    EXPECT_EQ(task_cfg.channels[0]->entry.index, 0x6000);
    EXPECT_EQ(task_cfg.channels[0]->entry.sub_index, 1);
    EXPECT_EQ(task_cfg.channels[0]->entry.bit_length, 16);
    EXPECT_EQ(task_cfg.channels[0]->entry.data_type, x::telem::INT16_T);
}

/// @brief it should report a read channel that does not exist in the Core.
TEST_F(EtherCATReadTest, ParseConfigWithInvalidChannel) {
    auto cfg = this->create_base_config();
    synnax::channel::Channel invalid_ch;
    invalid_ch.key = 99999;
    cfg["channels"].push_back(
        create_input_channel_config(invalid_ch, 0x6000, 1, "int16")
    );

    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels");
    EXPECT_EQ(errors[0]["message"], "channels matching keys 99999 not found.");
}

/// @brief it should report only the entry error of a read channel whose entry it cannot
/// find.
TEST_F(EtherCATReadTest, ParseConfigReportsAChannelWithNoEntry) {
    const auto ch = create_data_channel("ch", x::telem::INT16_T);
    auto cfg = this->create_base_config();
    cfg["channels"].push_back(create_unresolved_input_channel_config(ch, "Missing"));

    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.0.pdo");
    EXPECT_EQ(
        errors[0]["message"],
        "'Missing' matches no input entry on module Test Module. Pick an entry."
    );
}

/// @brief it should report a second read channel on an entry another channel already
/// uses.
TEST_F(EtherCATReadTest, ParseConfigRejectsTwoChannelsOnOneEntry) {
    const auto ch1 = create_data_channel("ch1", x::telem::INT16_T);
    const auto ch2 = create_data_channel("ch2", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(create_input_channel_config(ch1, 0x6000, 1, "int16"));
    cfg["channels"].push_back(create_input_channel_config(ch2, 0x6000, 1, "int16"));

    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.1.index");
    EXPECT_EQ(
        errors[0]["message"],
        "another channel already uses entry 0x6000:01 on module Test Module"
    );
}

/// @brief it should reject two entries that feed one Synnax channel.
TEST_F(EtherCATReadTest, ParseConfigRejectsTwoEntriesOnOneChannel) {
    const auto data_ch = create_data_channel("shared", x::telem::INT32_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(create_input_channel_config(data_ch, 0x6000, 1, "int16"));
    cfg["channels"].push_back(create_input_channel_config(data_ch, 0x6000, 2, "int32"));

    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.1.channel");
    EXPECT_EQ(errors[0]["message"], "another channel in the task reads into it");
}

/// @brief it should reject a read channel with no Synnax channel set.
TEST_F(EtherCATReadTest, ParseConfigRejectsUnsetChannel) {
    const auto data_ch = create_data_channel("ch", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(create_input_channel_config(data_ch, 0x6000, 1, "int16"));
    cfg["channels"][0].erase("channel");

    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.0.channel");
    EXPECT_EQ(errors[0]["message"], "channel must be specified");
}

/// @brief it should allow a disabled read channel on an entry another channel uses.
TEST_F(EtherCATReadTest, ParseConfigAllowsADisabledChannelOnAUsedEntry) {
    const auto ch1 = create_data_channel("ch1", x::telem::INT16_T);
    const auto ch2 = create_data_channel("ch2", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(create_input_channel_config(ch1, 0x6000, 1, "int16"));
    cfg["channels"].push_back(
        create_input_channel_config(ch2, 0x6000, 1, "int16", true)
    );

    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, parser);
    ASSERT_NIL(parser.error());
    EXPECT_EQ(task_cfg.channels.size(), 1);
}

/// @brief it should start when a disabled channel names a slave that is not on the
/// bus, and enable a channel whose config has no disabled field.
TEST_F(EtherCATReadTest, StartIgnoresTheSlaveOfADisabledChannel) {
    const auto enabled_ch = create_data_channel("enabled", x::telem::INT16_T);
    const auto disabled_ch = create_data_channel("disabled", x::telem::INT16_T);
    const auto absent = this->save_slave(5, 999);

    auto cfg = this->create_base_config();
    auto enabled = create_input_channel_config(enabled_ch, 0x6000, 1, "int16");
    enabled.erase("disabled");
    cfg["channels"].push_back(enabled);
    auto disabled = create_input_channel_config(disabled_ch, 0x6000, 1, "int16", true);
    disabled["device"] = absent.key.to_string();
    cfg["channels"].push_back(disabled);

    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(task_cfg.channels.size(), 1);
    EXPECT_EQ(task_cfg.channels[0]->synnax_key, enabled_ch.key);
    ReadTaskSource source(engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    ASSERT_NIL(source.stop());
}

/// @brief it should reject a scaled read channel whose Synnax channel is not a float
/// type.
TEST_F(EtherCATReadTest, ParseConfigRejectsAScaledIntegerChannel) {
    const auto data_ch = create_data_channel("analog", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    auto ch = create_input_channel_config(data_ch, 0x6000, 1, "int16");
    ch["scale"] = {{"type", "linear"}, {"slope", 2}, {"offset", 1}};
    cfg["channels"].push_back(ch);

    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels");
    EXPECT_EQ(
        errors[0]["message"],
        "channel " + data_ch.name +
            " is int16, but a scaled channel must be float32 or float64. Pick a float "
            "channel."
    );
}

/// @brief it should open the writer on the data channels and their index, and put
/// the data channels in one time group.
TEST_F(EtherCATReadTest, WriterConfigGroupsTheDataChannels) {
    auto ch1 = this->create_data_channel("ch1", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(create_input_channel_config(ch1, 0x6000, 1, "int16"));

    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, parser);
    ASSERT_NIL(parser.error());

    const auto writer_cfg = task_cfg.writer_config();
    EXPECT_EQ(
        writer_cfg.channels,
        (std::vector<synnax::channel::Key>{ch1.key, this->index_channel.key})
    );
    ASSERT_EQ(writer_cfg.time_groups.size(), 1);
    EXPECT_EQ(writer_cfg.time_groups[0], std::vector<synnax::channel::Key>{ch1.key});
}

/// @brief it should put the channels of two indexes in one time group, open on the
/// indexes in no group, and give each read one time.
TEST_F(EtherCATReadTest, ChannelsOfTwoIndexesShareOneGroup) {
    const auto other_index = ASSERT_NIL_P(
        this->client->channels
            .create(make_unique_channel_name("time"), x::telem::TIMESTAMP_T, 0, true)
    );
    const auto ch1 = this->create_data_channel("status", x::telem::INT16_T);
    const auto ch2 = ASSERT_NIL_P(this->client->channels.create(
        make_unique_channel_name("sensor"),
        x::telem::INT32_T,
        other_index.key
    ));
    auto cfg = this->create_base_config();
    cfg["channels"].push_back(create_input_channel_config(ch1, 0x6000, 1, "int16"));
    cfg["channels"].push_back(create_input_channel_config(ch2, 0x6000, 2, "int32"));
    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());

    const auto writer_cfg = task_cfg.writer_config();
    std::vector<synnax::channel::Key> keys{
        ch1.key,
        ch2.key,
        this->index_channel.key,
        other_index.key
    };
    std::ranges::sort(keys.begin() + 2, keys.end());
    EXPECT_EQ(writer_cfg.channels, keys);
    ASSERT_EQ(writer_cfg.time_groups.size(), 1);
    EXPECT_EQ(
        writer_cfg.time_groups[0],
        (std::vector<synnax::channel::Key>{ch1.key, ch2.key})
    );

    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker brk;
    brk.start();
    x::telem::Frame frame;
    ASSERT_NIL(source.read(brk, frame).error);
    ASSERT_EQ(frame.size(), 2);
    EXPECT_FALSE(frame.contains(this->index_channel.key));
    EXPECT_FALSE(frame.contains(other_index.key));
    ASSERT_NE(frame.times, nullptr);
    ASSERT_EQ(frame.times->size(), 1);
    EXPECT_EQ(frame.times->at(0).group, 0);
    EXPECT_EQ(frame.times->at(0).series.size(), frame.series->at(0).size());
    brk.stop();
    ASSERT_NIL(source.stop());
}

/// @brief it should leave a virtual channel out of the time group, and declare no
/// group for a task with only virtual channels.
TEST_F(EtherCATReadTest, VirtualChannelHasNoGroup) {
    const auto stored = this->create_data_channel("status", x::telem::INT16_T);
    const auto virt = ASSERT_NIL_P(this->client->channels.create(
        make_unique_channel_name("virtual"),
        x::telem::INT32_T,
        true
    ));
    auto cfg = this->create_base_config();
    cfg["channels"].push_back(create_input_channel_config(stored, 0x6000, 1, "int16"));
    cfg["channels"].push_back(create_input_channel_config(virt, 0x6000, 2, "int32"));
    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    const auto writer_cfg = task_cfg.writer_config();
    EXPECT_EQ(
        writer_cfg.channels,
        (std::vector<synnax::channel::Key>{
            stored.key,
            virt.key,
            this->index_channel.key
        })
    );
    ASSERT_EQ(writer_cfg.time_groups.size(), 1);
    EXPECT_EQ(writer_cfg.time_groups[0], std::vector<synnax::channel::Key>{stored.key});

    auto only_cfg = this->create_base_config();
    only_cfg["channels"].push_back(
        create_input_channel_config(virt, 0x6000, 2, "int32")
    );
    auto only_parser = x::json::Parser(only_cfg);
    ReadTaskConfig only(this->client, only_parser);
    ASSERT_NIL(only_parser.error());
    EXPECT_EQ(only.writer_config().channels, std::vector{virt.key});
    EXPECT_TRUE(only.writer_config().time_groups.empty());
    auto source = ReadTaskSource(this->engine, std::move(only));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker brk;
    brk.start();
    x::telem::Frame frame;
    ASSERT_NIL(source.read(brk, frame).error);
    ASSERT_EQ(frame.size(), 1);
    EXPECT_EQ(frame.times, nullptr);
    brk.stop();
    ASSERT_NIL(source.stop());
}

/// @brief it should report a read channel on a slave device that does not exist.
TEST_F(EtherCATReadTest, InvalidSlaveDevice) {
    auto data_ch = this->create_data_channel("analog", x::telem::INT16_T);

    x::json::json cfg = {
        {"data_saving_disabled", true},
        {"sample_rate", 100},
        {"stream_rate", 10},
        {"channels",
         {{{"type", "entry"},
           {"device", "6f1c2b9e-1d0a-4d6e-9c3b-2a7f4e8d5c01"},
           {"index", 0x6000},
           {"sub_index", 1},
           {"data_type", "int16"},
           {"channel", data_ch.key},
           {"disabled", false}}}}
    };
    auto second = cfg["channels"][0];
    second["sub_index"] = 2;
    auto second_ch = this->create_data_channel("analog", x::telem::INT16_T);
    second["channel"] = second_ch.key;
    cfg["channels"].push_back(second);

    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 2);
    EXPECT_EQ(errors[0]["path"], "channels.0.device");
    EXPECT_EQ(errors[1]["path"], "channels.1.device");
    EXPECT_EQ(
        errors[1]["message"],
        R"(Found no slave where key = "6f1c2b9e-1d0a-4d6e-9c3b-2a7f4e8d5c01")"
    );
}

/// @brief it should report a read channel that names no slave.
TEST_F(EtherCATReadTest, ChannelWithoutSlaveIsInvalid) {
    const auto data_ch = this->create_data_channel("analog", x::telem::INT16_T);
    x::json::json cfg = {
        {"data_saving_disabled", true},
        {"sample_rate", 100},
        {"stream_rate", 10},
        {"channels",
         {{{"type", "entry"},
           {"index", 0x6000},
           {"sub_index", 1},
           {"data_type", "int16"},
           {"channel", data_ch.key},
           {"disabled", false}}}}
    };
    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.0.device");
    EXPECT_EQ(errors[0]["message"], "device must be specified");
}

/// @brief it should reject each channel on a slave that is on another network than the
/// slaves before it.
TEST_F(EtherCATReadTest, SlaveOnAnotherNetworkIsInvalid) {
    const auto other = testutil::create_slave(
        *this->client,
        this->rack.key,
        "eth1",
        this->slave_properties(1, SLAVE_SERIAL)
    );
    auto cfg = this->create_int16_config();
    auto off_network = this->create_input_channel_config(
        this->create_data_channel("analog", x::telem::INT16_T),
        0x6000,
        1,
        "int16"
    );
    off_network["device"] = other.key.to_string();
    cfg["channels"].push_back(off_network);
    off_network["sub_index"] = 2;
    off_network["channel"] = this->create_data_channel("analog", x::telem::INT16_T).key;
    cfg["channels"].push_back(off_network);

    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 2);
    EXPECT_EQ(errors[0]["path"], "channels.1.device");
    EXPECT_EQ(errors[1]["path"], "channels.2.device");
    EXPECT_EQ(errors[1]["message"], "all modules must be on the same network");
}

/// @brief it should configure a task on a slave that its master does not list, fail
/// to start while the slave is off the bus, and start once the slave is back.
TEST_F(EtherCATReadTest, StartWaitsForASlaveOffTheBusOfItsMaster) {
    ASSERT_NIL(this->client->ethercat.masters.dispatch(
        this->saved_slave.master,
        {synnax::ethercat::master::set(
            {.path = {"slaves"}, .value = x::json::json::array()}
        )}
    ));
    auto cfg = this->create_int16_config();
    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    auto bus = std::make_shared<testutil::Master>();
    auto source = ReadTaskSource(
        std::make_shared<engine::Engine>(NETWORK_INTERFACE, bus),
        std::move(task_cfg)
    );
    const auto err = source.start("start_cmd", this->cancel);
    ASSERT_OCCURRED_AS(err, errors::TOPOLOGY_MISMATCH);
    EXPECT_EQ(err.data(), "Test Module (serial 12345) is not on the bus.");
    bus->add_slave(slave_properties(1, SLAVE_SERIAL));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    ASSERT_NIL(source.stop());
}

/// @brief it should report a channel on a slave with no serial number that its master
/// does not list, since only its position can find it on the bus.
TEST_F(EtherCATReadTest, ParseConfigRejectsASlaveWithNoSerialOffTheBusOfItsMaster) {
    const auto no_serial = testutil::create_slave(
        *this->client,
        this->rack.key,
        NETWORK_INTERFACE,
        slave_properties(1, 0)
    );
    ASSERT_NIL(this->client->ethercat.masters.dispatch(
        no_serial.master,
        {synnax::ethercat::master::set(
            {.path = {"slaves"}, .value = x::json::json::array()}
        )}
    ));
    auto cfg = this->create_int16_config();
    cfg["channels"][0]["device"] = no_serial.key.to_string();
    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.0.device");
    EXPECT_EQ(errors[0]["message"], "module Test Module is not on the bus of eth0");
}

/// @brief it should reject a task whose channels are all disabled.
TEST_F(EtherCATReadTest, ParseConfigRejectsATaskWithNoEnabledChannel) {
    const auto data_ch = this->create_data_channel("analog", x::telem::INT16_T);
    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        this->create_input_channel_config(data_ch, 0x6000, 1, "int16", true)
    );
    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels");
    EXPECT_EQ(errors[0]["message"], "task must have at least one enabled channel");
}

/// @brief it should bound the samples in one read across the enabled channels only.
TEST_F(EtherCATReadTest, ParseConfigBoundsTheReadSizeAcrossEnabledChannels) {
    const auto ch1 = this->create_data_channel("ch1", x::telem::INT16_T);
    const auto ch2 = this->create_data_channel("ch2", x::telem::INT32_T);
    auto cfg = this->create_base_config();
    cfg["sample_rate"] = 60'000'000;
    cfg["stream_rate"] = 1;
    cfg["channels"].push_back(
        this->create_input_channel_config(ch1, 0x6000, 1, "int16")
    );
    cfg["channels"].push_back(
        this->create_input_channel_config(ch2, 0x6000, 2, "int32")
    );

    auto over = x::json::Parser(cfg);
    ReadTaskConfig over_cfg(this->client, over);
    ASSERT_OCCURRED_AS(over.error(), x::errors::VALIDATION);
    const auto errors = over.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "sample_rate");

    cfg["channels"][1]["disabled"] = true;
    auto under = x::json::Parser(cfg);
    ReadTaskConfig under_cfg(this->client, under);
    ASSERT_NIL(under.error());
}

/// @brief it should write the cycle time of each sample as the time of the group, and
/// leave the index channel out of the frame.
TEST_F(EtherCATReadTest, SourceWritesTheSampleTimesAsTheGroupTime) {
    auto cfg = this->create_int16_config();
    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker brk;
    brk.start();
    x::telem::Frame frame;
    ASSERT_NIL(source.read(brk, frame).error);
    ASSERT_EQ(frame.size(), 1);
    EXPECT_FALSE(frame.contains(this->index_channel.key));
    ASSERT_NE(frame.times, nullptr);
    ASSERT_EQ(frame.times->size(), 1);
    const auto &times = frame.times->at(0).series;
    ASSERT_EQ(times.size(), 10);
    EXPECT_EQ(frame.series->at(0).size(), 10);
    for (size_t i = 1; i < times.size(); ++i)
        EXPECT_GT(times.at<int64_t>(i), times.at<int64_t>(i - 1));
    brk.stop();
    ASSERT_NIL(source.stop());
}

/// @brief it should start a task past the start timeout while another task brings the
/// slaves to OP.
TEST_F(EtherCATReadTest, SourceStartBehindAnotherStartWaitsWhileTheSlavesReachOP) {
    auto cfg = this->create_int16_config();
    engine::Config engine_cfg;
    engine_cfg.start_timeout = x::telem::MILLISECOND * 100;
    this->engine = std::make_shared<engine::Engine>(
        NETWORK_INTERFACE,
        this->mock_master,
        engine_cfg
    );
    const auto source = [&] {
        auto parser = x::json::Parser(cfg);
        ReadTaskConfig task_cfg(this->client, parser);
        EXPECT_NIL(parser.error());
        return std::make_unique<ReadTaskSource>(this->engine, std::move(task_cfg));
    };
    const auto first = source();
    const auto second = source();
    this->mock_master->hold_activate();
    std::thread starter([&] { ASSERT_NIL(first->start("first", this->cancel)); });
    this->mock_master->wait_until_activating();
    std::thread releaser([this] {
        std::this_thread::sleep_for(std::chrono::milliseconds(300));
        this->mock_master->release_activate();
    });
    const auto err = second->start("second", this->cancel);
    releaser.join();
    starter.join();
    ASSERT_NIL(err);
    ASSERT_NIL(second->stop());
    ASSERT_NIL(first->stop());
}

/// @brief it should reject a stream rate that does not divide the sample rate.
TEST_F(EtherCATReadTest, StreamRateThatDoesNotDivideSampleRateIsInvalid) {
    auto cfg = this->create_base_config();
    cfg["sample_rate"] = 10;
    cfg["stream_rate"] = 3;

    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(parser.errors->at(0)["path"], "stream_rate");
    EXPECT_EQ(
        parser.errors->at(0)["message"],
        "sample_rate must be divisible by stream_rate"
    );
}

/// @brief it should report samples that failed bus cycles dropped as a warning with a
/// message and a description.
TEST_F(EtherCATReadTest, SourceReportsDroppedSamplesAsAWarning) {
    auto cfg = this->create_int16_config();
    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));

    const auto receives = this->mock_master->call_count("receive");
    this->mock_master->inject_receive_error(
        x::errors::Error(errors::WORKING_COUNTER_ERROR, "expected 3, got 1")
    );
    ASSERT_EVENTUALLY_GE(this->mock_master->call_count("receive"), receives + 3);
    this->mock_master->clear_injected_errors();

    x::breaker::Breaker brk;
    brk.start();
    x::telem::Frame frame;
    const auto result = source.read(brk, frame);
    ASSERT_NIL(result.error);
    EXPECT_EQ(result.warning.message, "Dropped samples");
    EXPECT_EQ(result.warning.description, "Bus cycles failed: expected 3, got 1.");
    brk.stop();
    ASSERT_NIL(source.stop());
}

/// @brief it should warn for the whole run when the bus did not apply the startup
/// parameters of a slave that another program sets up.
TEST_F(EtherCATReadTest, SourceWarnsOfSkippedStartupSettings) {
    this->mock_master->set_settings(
        1,
        {{"mode", {{"shared", true}, {"shared_with", "DewesoftX"}}}}
    );
    const auto data_ch = this->create_data_channel("analog", x::telem::INT16_T);
    auto cfg = this->create_base_config();
    const auto ch = this->create_input_channel_config(data_ch, 0x6000, 1, "int16");
    cfg["channels"].push_back(ch);
    cfg["startup_parameters"] = {{
        {"device", ch["device"]},
        {"parameters",
         {{{"index", 0x8040},
           {"sub_index", 1},
           {"data_type", "uint16"},
           {"value", 6}}}},
    }};
    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));

    x::breaker::Breaker brk;
    brk.start();
    x::telem::Frame frame;
    const common::Warning expected{
        .message = "Skipped startup settings",
        .description = "Module 1 (Test Module) is set up for DewesoftX, so Synnax did "
                       "not apply its 1 startup setting. Remove it, or switch the "
                       "device to Synnax in Configure.",
    };
    for (int i = 0; i < 2; ++i) {
        const auto result = source.read(brk, frame);
        ASSERT_NIL(result.error);
        EXPECT_EQ(result.warning, expected);
    }
    brk.stop();
    ASSERT_NIL(source.stop());
}

/// @brief it should return an empty frame and a warning that names the slave while the
/// bus lost the only slave of the task.
TEST_F(EtherCATReadTest, SourceWarnsWithAnEmptyFrameWhileItsSlaveIsLost) {
    auto cfg = this->create_int16_config();
    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    this->mock_master->set_slave_lost(1, true);
    ASSERT_EVENTUALLY_TRUE(
        this->engine->health().size() == 1 && this->engine->health()[0].lost
    );
    this->mock_master->set_shortfall(1);

    x::breaker::Breaker brk;
    brk.start();
    x::defer::defer stop([&] { brk.stop(); });
    x::telem::Frame frame;
    common::ReadResult result;
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        (result = source.read(brk, frame), frame.empty()),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    ASSERT_NIL(result.error);
    EXPECT_EQ(result.warning.message, "Dropped samples");
    EXPECT_EQ(result.warning.description, "Lost contact with module 1 (Test Module).");
    brk.stop();
    ASSERT_NIL(source.stop());
}

/// @brief it should return no series when every bus cycle fails, so the pipeline
/// writes no empty frame before it backs off.
TEST_F(EtherCATReadTest, SourceClearsTheFrameWhenEveryCycleFails) {
    auto cfg = this->create_int16_config();
    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    this->mock_master->inject_receive_error(
        x::errors::Error(errors::WORKING_COUNTER_ERROR, "expected 3, got 1")
    );

    x::breaker::Breaker brk;
    brk.start();
    x::defer::defer stop([&] { brk.stop(); });
    x::telem::Frame frame;
    common::ReadResult result;
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        (result = source.read(brk, frame), static_cast<bool>(result.error)),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    EXPECT_TRUE(frame.empty());
    this->mock_master->clear_injected_errors();
    brk.stop();
    ASSERT_NIL(source.stop());
}

/// @brief it should skip the map scale check on a disabled channel.
TEST_F(EtherCATReadTest, ParseConfigSkipsTheMapScaleCheckOnADisabledChannel) {
    const auto valid_ch = create_data_channel("valid", x::telem::INT16_T);
    const auto disabled_ch = create_data_channel("disabled", x::telem::FLOAT64_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        create_input_channel_config(valid_ch, 0x6000, 1, "int16")
    );
    auto disabled = create_input_channel_config(disabled_ch, 0x6000, 2, "int32", true);
    disabled["scale"] = {
        {"type", "map"},
        {"pre_scaled_min", 4},
        {"pre_scaled_max", 4},
        {"scaled_min", 0},
        {"scaled_max", 10},
    };
    cfg["channels"].push_back(disabled);

    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(task_cfg.channels.size(), 1);
    EXPECT_EQ(task_cfg.channels[0]->synnax_key, valid_ch.key);
}

/// @brief it should apply a linear scale to each sample it reads.
TEST_F(EtherCATReadTest, SourceAppliesALinearScale) {
    const auto source = start_scaled_source(
        {{"type", "linear"}, {"slope", 2.5}, {"offset", -10}}
    );
    this->mock_master->set_input<int16_t>(0, -40);
    x::breaker::Breaker brk;
    brk.start();
    x::defer::defer stop([&] { brk.stop(); });
    ASSERT_EVENTUALLY_EQ(
        [&] {
            x::telem::Frame frame;
            source->read(brk, frame);
            if (frame.empty()) return 0.0;
            return frame.series->at(0).at<double>(0);
        }(),
        -110.0
    );
    brk.stop();
    ASSERT_NIL(source->stop());
}

/// @brief it should turn each raw sample into a physical value with the gain and offset
/// that the slave holds.
TEST_F(EtherCATReadTest, SourceAppliesTheCalibrationOfTheSlave) {
    this->calibrate_slave();
    this->mock_master->set_object(1, 0x8040, 0x15, std::bit_cast<uint32_t>(2.0F));
    this->mock_master->set_object(1, 0x8040, 0x14, std::bit_cast<uint32_t>(0.5F));
    const auto data_ch = this->create_data_channel("sensor", x::telem::FLOAT64_T);
    auto parser = x::json::Parser(this->create_sensor_config(data_ch));
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    this->mock_master->set_input<int32_t>(2, -100);
    x::breaker::Breaker brk;
    brk.start();
    x::defer::defer stop([&] { brk.stop(); });
    ASSERT_EVENTUALLY_EQ(
        [&] {
            x::telem::Frame frame;
            source.read(brk, frame);
            if (frame.empty()) return 0.0;
            return frame.series->at(0).at<double>(0);
        }(),
        -199.5
    );
    brk.stop();
    ASSERT_NIL(source.stop());
}

/// @brief it should apply the scale of a calibrated channel to the physical values.
TEST_F(EtherCATReadTest, SourceScalesACalibratedChannelAfterItsCalibration) {
    this->calibrate_slave();
    this->mock_master->set_object(1, 0x8040, 0x15, std::bit_cast<uint32_t>(2.0F));
    this->mock_master->set_object(1, 0x8040, 0x14, std::bit_cast<uint32_t>(0.5F));
    const auto data_ch = this->create_data_channel("sensor", x::telem::FLOAT64_T);
    auto cfg = this->create_sensor_config(data_ch);
    cfg["channels"][0]["scale"] = {{"type", "linear"}, {"slope", 10}, {"offset", 1}};
    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    this->mock_master->set_input<int32_t>(2, -100);
    x::breaker::Breaker brk;
    brk.start();
    x::defer::defer stop([&] { brk.stop(); });
    ASSERT_EVENTUALLY_EQ(
        [&] {
            x::telem::Frame frame;
            source.read(brk, frame);
            if (frame.empty()) return 0.0;
            return frame.series->at(0).at<double>(0);
        }(),
        -1994.0
    );
    brk.stop();
    ASSERT_NIL(source.stop());
}

/// @brief it should fail to start, naming the channel, when it cannot read the
/// calibration from the slave.
TEST_F(EtherCATReadTest, StartFailsWhenTheCalibrationCannotBeRead) {
    this->calibrate_slave();
    const auto data_ch = this->create_data_channel("sensor", x::telem::FLOAT32_T);
    auto parser = x::json::Parser(this->create_sensor_config(data_ch));
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    const auto err = source.start("start_cmd", this->cancel);
    ASSERT_OCCURRED_AS(err, coe::OBJECT_MISSING);
    EXPECT_EQ(
        err.data(),
        "Failed to read the calibration of channel " + data_ch.name +
            ": failed to read 0x8040:15: Object does not exist in the object "
            "dictionary."
    );
}

/// @brief it should reject a calibrated channel whose Synnax channel is not a float
/// channel.
TEST_F(EtherCATReadTest, ParseConfigRejectsACalibratedIntegerChannel) {
    this->calibrate_slave();
    const auto data_ch = this->create_data_channel("sensor", x::telem::INT32_T);
    const auto errors = this->config_errors<ReadTaskConfig>(
        this->create_sensor_config(data_ch)
    );
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels");
    EXPECT_EQ(
        errors[0]["message"],
        "channel " + data_ch.name +
            " is int32, but a calibrated channel must be float32 or float64. Pick a "
            "float channel."
    );
}

/// @brief it should read each channel from its own PDO entry.
TEST_F(EtherCATReadTest, SourceReadsMultipleChannelValues) {
    auto ch1 = this->create_data_channel("status", x::telem::INT16_T);
    auto ch2 = this->create_data_channel("sensor", x::telem::INT32_T);

    auto cfg = this->create_base_config();
    cfg["sample_rate"] = 10;
    cfg["stream_rate"] = 10;
    cfg["channels"].push_back(create_input_channel_config(ch1, 0x6000, 1, "int16"));
    cfg["channels"].push_back(create_input_channel_config(ch2, 0x6000, 2, "int32"));

    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());

    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));

    this->mock_master->set_input<int16_t>(0, static_cast<int16_t>(0xABCD));
    this->mock_master->set_input<int32_t>(2, 0x12345678);

    x::breaker::Breaker brk;
    brk.start();
    x::defer::defer stop([&] { brk.stop(); });

    int16_t status_value = 0;
    int32_t sensor_value = 0;
    ASSERT_EVENTUALLY_EQ(
        [&] {
            x::telem::Frame frame;
            source.read(brk, frame);
            if (frame.empty() || frame.series->size() < 2) return 0;
            status_value = frame.series->at(0).at<int16_t>(0);
            sensor_value = frame.series->at(1).at<int32_t>(0);
            if (status_value == static_cast<int16_t>(0xABCD) &&
                sensor_value == static_cast<int32_t>(0x12345678))
                return 1;
            return 0;
        }(),
        1
    );

    brk.stop();
    ASSERT_NIL(source.stop());
}

/// @brief it should retry a read task without a limit while every bus cycle fails,
/// because the bus recovers a lost device without a limit.
TEST_F(EtherCATReadTest, ReadTaskRetriesFailedCyclesWithoutALimit) {
    auto cfg = this->create_int16_config();
    auto read_task = this->configure_read(cfg);
    ASSERT_NE(read_task, nullptr);
    this->mock_master->inject_receive_error(
        x::errors::Error(errors::WORKING_COUNTER_ERROR, "expected 3, got 1")
    );
    synnax::task::Command start{.type = "start"};
    read_task->exec(start, this->cancel);
    x::defer::defer stop_task([&] { read_task->stop(false); });
    const auto find_warning = [this]() -> std::optional<synnax::task::Status> {
        for (const auto &status: this->ctx->snapshot())
            if (status.variant == synnax::status::VARIANT_WARNING) return status;
        return std::nullopt;
    };
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        find_warning().has_value(),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    synnax::task::Command stop{.type = "stop"};
    read_task->exec(stop, this->cancel);
    const auto warning = find_warning();
    ASSERT_TRUE(warning.has_value());
    EXPECT_EQ(warning.value().message, "Failed to read data");
    EXPECT_EQ(
        warning.value().description,
        "Every bus cycle failed: expected 3, got 1. Next retry 1/∞ in 1.0 s."
    );
}

/// @brief it should give a bus start three quarters of the task operation timeout, so
/// the start returns its own error before the operation times out.
TEST_F(EtherCATReadTest, FactoryGivesABusStartThreeQuartersOfTheOperationTimeout) {
    auto cfg = this->create_int16_config();
    auto manager = std::make_unique<testutil::Manager>();
    manager->configure(NETWORK_INTERFACE, this->mock_master);
    // One more try needs up to the 5 s longest retry wait, which fits in 6 s but not in
    // 4.5 s.
    Factory factory(
        std::move(manager),
        this->client,
        this->rack.key,
        nullptr,
        x::telem::SECOND * 6
    );
    const synnax::task::Task task{
        .rack = this->rack.key,
        .name = "read",
        .type = READ_TASK_TYPE,
        .config = cfg,
    };
    auto [read_task, ok] = factory.configure_task(this->ctx, task, "", this->cancel);
    ASSERT_TRUE(ok);
    ASSERT_NE(read_task, nullptr);
    this->mock_master->inject_activate_error(
        x::errors::Error(errors::ACTIVATION_ERROR, "activate failed")
    );
    synnax::task::Command start{.task = task.key, .type = "start", .key = "s1"};
    read_task->exec(start, this->cancel);
    EXPECT_EQ(this->mock_master->call_count("activate"), 1);
    read_task->stop(false);
}

/// @brief it should send only the steps that a fast start reached, each as a loading
/// status of the start command, and always its latest step before it answers the start.
TEST_F(EtherCATReadTest, FactoryStartSendsTheStepsItReachedThenStarted) {
    auto cfg = this->create_int16_config();
    auto manager = std::make_unique<testutil::Manager>();
    manager->configure(NETWORK_INTERFACE, this->mock_master);
    Factory factory(std::move(manager), this->client, this->rack.key);
    const synnax::task::Task task{
        .rack = this->rack.key,
        .name = "read",
        .type = READ_TASK_TYPE,
        .config = cfg,
    };
    auto [read_task, ok] = factory.configure_task(this->ctx, task, "", this->cancel);
    ASSERT_TRUE(ok);
    ASSERT_NE(read_task, nullptr);
    const auto before = this->ctx->snapshot().size();
    synnax::task::Command start{.task = task.key, .type = "start", .key = "start_cmd"};
    read_task->exec(start, this->cancel);
    const auto all = this->ctx->snapshot();
    const std::vector statuses(
        all.begin() + static_cast<std::ptrdiff_t>(before),
        all.end()
    );
    std::vector<std::string> messages;
    for (const auto &status: statuses) {
        messages.push_back(status.message);
        EXPECT_EQ(status.details.cmd, "start_cmd");
    }
    // Only the latest step waits to be sent, so the sender can skip the scan.
    const std::vector<std::string> every{
        "Scanning eth0",
        "Starting eth0",
        "Started task"
    };
    const std::vector<std::string> latest{"Starting eth0", "Started task"};
    ASSERT_TRUE(messages == every || messages == latest) << messages.size();
    const auto &step = statuses[statuses.size() - 2];
    EXPECT_EQ(step.description, "Bringing 1 module to OP.");
    EXPECT_EQ(step.variant, synnax::status::VARIANT_LOADING);
    EXPECT_EQ(step.name, "read");
    EXPECT_EQ(step.owner, synnax::task::resource_id(task.key));
    EXPECT_FALSE(step.details.running);
    synnax::task::Command stop{.task = task.key, .type = "stop"};
    read_task->exec(stop, this->cancel);
}

/// @brief a context whose step() waits for release(), as a write to a Core that does
/// not answer.
class StuckContext final : public task::Context {
    std::mutex mu;
    std::condition_variable cv;
    bool released = false;
    std::vector<synnax::task::Status> sent;
    std::shared_ptr<::driver::outbox::Outbox> calls;

public:
    StuckContext(
        const std::shared_ptr<synnax::Synnax> &client,
        std::shared_ptr<::driver::outbox::Outbox> outbox
    ):
        Context(client), calls(std::move(outbox)) {}

    std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error>
    outbox() override {
        return {this->calls, x::errors::NIL};
    }

    void set_status(synnax::task::Status &status) override {
        std::lock_guard lock(this->mu);
        this->sent.push_back(status);
    }

    void step(synnax::task::Status &status, x::telem::TimeSpan) override {
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [this] { return this->released; });
        this->sent.push_back(status);
    }

    x::errors::Error resend_statuses() override { return x::errors::NIL; }

    void set_device_status(synnax::status::Status<x::json::json>) override {}

    x::errors::Error flush_device_statuses() override { return x::errors::NIL; }

    bool statuses_stale() override { return false; }

    std::optional<synnax::task::Status>
    latest_status(const synnax::task::Key &) override {
        return std::nullopt;
    }

    void release() {
        {
            std::lock_guard lock(this->mu);
            this->released = true;
        }
        this->cv.notify_all();
    }

    std::vector<synnax::task::Status> snapshot() {
        std::lock_guard lock(this->mu);
        return this->sent;
    }
};

/// @brief it should start the bus while the Core does not answer a step, and send the
/// latest step before the start returns.
TEST_F(EtherCATReadTest, StartDoesNotWaitOnTheCoreForAStep) {
    auto cfg = this->create_int16_config();
    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    const auto ctx = std::make_shared<StuckContext>(
        this->client,
        ::driver::outbox::testutil::open(this->client->statuses)
    );
    const synnax::task::Task task{.name = "read", .type = READ_TASK_TYPE};
    auto source = ReadTaskSource(
        this->engine,
        std::move(task_cfg),
        std::make_unique<StartSteps>(ctx, task)
    );
    x::errors::Error err;
    std::thread starter([&] { err = source.start("start_cmd", this->cancel); });
    x::defer::defer join([&] {
        ctx->release();
        if (starter.joinable()) starter.join();
    });
    ASSERT_EVENTUALLY_TRUE(this->engine->running());
    ctx->release();
    starter.join();
    ASSERT_NIL(err);
    const auto sent = ctx->snapshot();
    ASSERT_FALSE(sent.empty());
    EXPECT_EQ(sent.back().message, "Starting eth0");
    ASSERT_NIL(source.stop());
}

/// @brief it should send no status for a start that a stop ends while it waits for the
/// start of another task, so the stop answers it.
TEST_F(EtherCATReadTest, StopDuringAStartSendsNoStatusForTheStart) {
    auto cfg = this->create_int16_config();
    auto manager = std::make_unique<testutil::Manager>();
    manager->configure(NETWORK_INTERFACE, this->mock_master);
    Factory factory(std::move(manager), this->client, this->rack.key);
    const auto configure = [&](const std::string &name) {
        const synnax::task::Task task{
            .rack = this->rack.key,
            .name = name,
            .type = READ_TASK_TYPE,
            .config = cfg,
        };
        auto [tsk, ok] = factory.configure_task(this->ctx, task, "", this->cancel);
        EXPECT_TRUE(ok);
        return std::pair{task, std::move(tsk)};
    };
    auto [first, first_task] = configure("first");
    auto [second, second_task] = configure("second");
    this->mock_master->hold_activate();
    std::thread starter([&] {
        synnax::task::Command start{.task = first.key, .type = "start", .key = "a"};
        first_task->exec(start, this->cancel);
    });
    this->mock_master->wait_until_activating();
    x::breaker::Breaker canceled;
    synnax::task::Command start{.task = second.key, .type = "start", .key = "b"};
    second_task->exec(start, canceled);
    this->mock_master->release_activate();
    starter.join();
    for (const auto &status: this->ctx->snapshot()) {
        if (status.details.cmd == "b") {
            EXPECT_EQ(status.variant, synnax::status::VARIANT_LOADING)
                << status.message;
        }
    }
    synnax::task::Command stop{.task = first.key, .type = "stop"};
    first_task->exec(stop, this->cancel);
}

/// @brief it should apply the settings saved for each slave on the task's network when
/// the bus starts, including a setting saved after configure and a slave the task does
/// not read, and ignore a slave on another network.
TEST_F(EtherCATReadTest, StartAppliesSavedSlaveSettingsOnTheNetwork) {
    auto cfg = this->create_int16_config();
    auto read_task = this->configure_read(cfg);
    ASSERT_NE(read_task, nullptr);
    this->save_slave(2, 777, true);
    this->add_bus_slave(2, 777);
    auto off_network = this->slave_properties(1, SLAVE_SERIAL);
    const auto other = testutil::create_slave(
        *this->client,
        this->rack.key,
        "eth1",
        off_network
    );
    ASSERT_NIL(this->client->ethercat.slaves.dispatch(
        other.key,
        {synnax::ethercat::slave::set({.path = {"disabled"}, .value = true})}
    ));
    synnax::task::Command start{.type = "start"};
    read_task->exec(start, this->cancel);
    EXPECT_EQ(this->ctx->statuses.back().message, "Started task");
    EXPECT_TRUE(this->mock_master->config(1).enabled);
    EXPECT_FALSE(this->mock_master->config(2).enabled);
    synnax::task::Command stop{.type = "stop"};
    read_task->exec(stop, this->cancel);
}

/// @brief it should write the startup parameters of each slave to it, in order, when
/// the task starts the bus.
TEST_F(EtherCATReadTest, StartWritesTheStartupParameters) {
    const auto data_ch = this->create_data_channel("analog", x::telem::INT16_T);
    auto cfg = this->create_base_config();
    const auto ch = this->create_input_channel_config(data_ch, 0x6000, 1, "int16");
    cfg["channels"].push_back(ch);
    cfg["startup_parameters"] = {{
        {"device", ch["device"]},
        {"parameters",
         {
             {{"index", 0x8040},
              {"sub_index", 0x1C},
              {"data_type", "float32"},
              {"value", 5}},
             {{"index", 0x8040},
              {"sub_index", 1},
              {"data_type", "uint16"},
              {"value", 6}},
         }},
    }};
    auto read_task = this->configure_read(cfg);
    ASSERT_NE(read_task, nullptr);
    synnax::task::Command start{.type = "start"};
    read_task->exec(start, this->cancel);
    EXPECT_EQ(this->ctx->statuses.back().message, "Started task");
    const auto params = this->mock_master->config(1).startup_parameters;
    ASSERT_EQ(params.size(), 2);
    EXPECT_EQ(params[0].sub_index, 0x1C);
    EXPECT_EQ(params[0].data_type, x::telem::FLOAT32_T);
    EXPECT_EQ(params[0].value, 5);
    EXPECT_EQ(params[1].sub_index, 1);
    EXPECT_EQ(params[1].value, 6);
    synnax::task::Command stop{.type = "stop"};
    read_task->exec(stop, this->cancel);
}

/// @brief it should reject a startup parameter whose value does not fit its data type.
TEST_F(EtherCATReadTest, ParseConfigRejectsAParameterThatDoesNotFitItsType) {
    const auto data_ch = this->create_data_channel("analog", x::telem::INT16_T);
    auto cfg = this->create_base_config();
    const auto ch = this->create_input_channel_config(data_ch, 0x6000, 1, "int16");
    cfg["channels"].push_back(ch);
    cfg["startup_parameters"] = {{
        {"device", ch["device"]},
        {"parameters",
         {{{"index", 0x8040},
           {"sub_index", 1},
           {"data_type", "uint16"},
           {"value", -1}}}},
    }};
    const auto errors = this->config_errors<ReadTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "startup_parameters.0.parameters.0.value");
    EXPECT_EQ(errors[0]["message"], "must be a whole number from 0 to 65535");
}

/// @brief it should run a slave in the mode chosen on its saved slave when the bus
/// starts.
TEST_F(EtherCATReadTest, StartRunsTheModeChosenOnASavedSlave) {
    const dc::Choice choice{.index = 1, .assign_activate = 0x0700};
    this->set_saved("op_mode", choice.to_json());
    ASSERT_NO_FATAL_FAILURE(this->run_int16_read([&] {
        EXPECT_EQ(this->mock_master->config(1).op_mode, choice);
    }));
}

/// @brief it should pass the startup parameters saved on a slave to the master when
/// the bus starts.
TEST_F(EtherCATReadTest, StartPassesTheStartupParametersOfASavedSlave) {
    this->set_saved(
        "startup_parameters",
        {{{"index", 0x8000},
          {"sub_index", 0x15},
          {"data_type", "uint16"},
          {"value", 3}}}
    );
    ASSERT_NO_FATAL_FAILURE(this->run_int16_read([&] {
        EXPECT_EQ(
            this->mock_master->config(1).startup_parameters,
            (std::vector<slave::StartupParameter>{{
                .index = 0x8000,
                .sub_index = 0x15,
                .data_type = x::telem::UINT16_T,
                .value = 3,
            }})
        );
    }));
}

/// @brief it should drop the settings of a deleted slave at the next bus start.
TEST_F(EtherCATReadTest, StartDropsTheSettingsOfADeletedSlave) {
    const auto saved = this->save_slave(2, 777, true);
    this->add_bus_slave(2, 777);
    auto cfg = this->create_int16_config();
    auto read_task = this->configure_read(cfg);
    ASSERT_NE(read_task, nullptr);
    synnax::task::Command start{.type = "start"};
    synnax::task::Command stop{.type = "stop"};
    read_task->exec(start, this->cancel);
    ASSERT_FALSE(this->mock_master->config(2).enabled);
    read_task->exec(stop, this->cancel);
    ASSERT_NIL(this->client->ethercat.slaves.del({saved.key}));
    read_task->exec(start, this->cancel);
    EXPECT_EQ(this->ctx->statuses.back().message, "Started task");
    EXPECT_TRUE(this->mock_master->config(2).enabled);
    read_task->exec(stop, this->cancel);
}

/// @brief it should fail to start, naming the network, when the Driver cannot read the
/// slave settings from the Core.
TEST_F(EtherCATReadTest, StartFailsWhenTheSlaveSettingsCannotBeRead) {
    auto client_cfg = test_client_config();
    client_cfg.password = "not-the-password";
    auto unauthorized = std::make_shared<synnax::Synnax>(client_cfg);
    auto cfg = this->create_int16_config();
    auto read_task = this->configure_read(cfg, std::move(unauthorized));
    ASSERT_NE(read_task, nullptr);
    synnax::task::Command start{.type = "start"};
    read_task->exec(start, this->cancel);
    const auto &status = this->ctx->statuses.back();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to start task");
    EXPECT_EQ(
        status.description,
        "The Driver could not read the module settings for eth0 from the Core: invalid "
        "credentials: auth error"
    );
}

/// @brief it should start a slave with its own saved settings when a saved slave with
/// no serial number at its position has other settings.
TEST_F(EtherCATReadTest, StartGivesASlaveItsOwnSettings) {
    this->save_slave(2, 0, true);
    this->save_slave(3, 54321);
    this->add_bus_slave(2, 54321);
    ASSERT_NO_FATAL_FAILURE(this->run_int16_read([&] {
        EXPECT_TRUE(this->mock_master->config(2).enabled);
    }));
}

/// @brief it should start a moved slave with its saved settings when another slave is
/// on the bus at its saved position.
TEST_F(EtherCATReadTest, StartGivesAMovedSlaveItsSettingsWhenAnotherHoldsItsPosition) {
    this->save_slave(2, 11111, true);
    this->save_slave(3, 54321);
    this->add_bus_slave(2, 54321);
    this->add_bus_slave(4, 11111);
    ASSERT_NO_FATAL_FAILURE(this->run_int16_read([&] {
        EXPECT_TRUE(this->mock_master->config(2).enabled);
        EXPECT_FALSE(this->mock_master->config(4).enabled);
    }));
}

/// @brief it should return an empty frame when the breaker is stopped.
TEST_F(EtherCATReadTest, SourceReturnsEmptyFrameWhenBreakerStopped) {
    auto data_ch = this->create_data_channel("analog", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(create_input_channel_config(data_ch, 0x6000, 1, "int16"));

    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());

    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));

    x::breaker::Breaker brk;

    x::telem::Frame frame;
    auto result = source.read(brk, frame);
    ASSERT_NIL(result.error);
    EXPECT_TRUE(frame.empty());

    ASSERT_NIL(source.stop());
}

/// @brief it should read a slave with its serial number at the position where it is on
/// the bus, not at its saved position.
TEST_F(EtherCATReadTest, SourceReadsASlaveThatMoved) {
    this->mock_master->replace_slave(1, slave_properties(1, 999));
    this->mock_master->add_slave(slave_properties(2, SLAVE_SERIAL));
    const auto source = start_scaled_source(
        {{"type", "linear"}, {"slope", 1}, {"offset", 0}}
    );
    this->mock_master->set_input<int16_t>(0, 11);
    this->mock_master->set_input<int16_t>(6, 22);
    x::breaker::Breaker brk;
    brk.start();
    x::defer::defer stop([&] { brk.stop(); });
    ASSERT_EVENTUALLY_EQ(
        [&] {
            x::telem::Frame frame;
            source->read(brk, frame);
            if (frame.empty()) return 0.0;
            return frame.series->at(0).at<double>(0);
        }(),
        22.0
    );
    brk.stop();
    ASSERT_NIL(source->stop());
}

/// @brief it should write the startup parameters of a slave with its serial number at
/// the position where it is on the bus.
TEST_F(EtherCATReadTest, StartWritesTheStartupParametersOfASlaveThatMoved) {
    this->mock_master->replace_slave(1, slave_properties(1, 999));
    this->mock_master->add_slave(slave_properties(2, SLAVE_SERIAL));
    const auto data_ch = this->create_data_channel("analog", x::telem::INT16_T);
    auto cfg = this->create_base_config();
    const auto ch = this->create_input_channel_config(data_ch, 0x6000, 1, "int16");
    cfg["channels"].push_back(ch);
    cfg["startup_parameters"] = {{
        {"device", ch["device"]},
        {"parameters",
         {{{"index", 0x8040},
           {"sub_index", 1},
           {"data_type", "uint16"},
           {"value", 6}}}},
    }};
    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    auto source = ReadTaskSource(this->engine, std::move(task_cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    EXPECT_TRUE(this->mock_master->config(1).startup_parameters.empty());
    const auto params = this->mock_master->config(2).startup_parameters;
    ASSERT_EQ(params.size(), 1);
    EXPECT_EQ(params[0].value, 6);
    ASSERT_NIL(source.stop());
}

/// @brief it should refuse to start when a slave on the bus is not the device that
/// the task names.
TEST_F(EtherCATReadTest, SourceStartFailsOnTopologyMismatch) {
    auto data_ch = this->create_data_channel("analog", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(create_input_channel_config(data_ch, 0x6000, 1, "int16"));

    auto parser = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());

    auto mismatched_master = std::make_shared<testutil::Master>();
    mismatched_master->add_slave(
        slave::Properties{
            .position = 1,
            .vendor_id = 0x99,
            .product_code = 0x2,
            .serial = SLAVE_SERIAL,
            .name = "Test Module",
        }
    );
    auto mismatched_engine = std::make_shared<engine::Engine>(
        NETWORK_INTERFACE,
        mismatched_master
    );

    auto source = ReadTaskSource(mismatched_engine, std::move(task_cfg));
    const auto err = source.start("start_cmd", this->cancel);
    ASSERT_OCCURRED_AS(err, errors::TOPOLOGY_MISMATCH);
    EXPECT_EQ(err.data(), "Test Module (serial 12345) is not on the bus.");
}

}
