// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/modbus/testutil/slave.h"
#include "driver/modbus/write_task.h"

namespace driver::modbus {
namespace {
channel::OutputCoil coil(
    const synnax::channel::Key key,
    const std::uint16_t address,
    const std::string &name
) {
    auto p = x::json::Parser(
        x::json::json{{"type", "coil"}, {"address", address}, {"channel", key}}
    );
    channel::OutputCoil ch(::synnax::modbus::CoilWriteChannel::parse(p));
    ch.name = name;
    return ch;
}

channel::OutputHoldingRegister holding(
    const synnax::channel::Key key,
    const std::uint16_t address,
    const x::telem::DataType &dt,
    const std::string &name
) {
    auto p = x::json::Parser(
        x::json::json{
            {"type", "holding_register"},
            {"address", address},
            {"channel", key},
            {"data_type", dt.name()},
        }
    );
    const auto cfg = ::synnax::modbus::HoldingRegisterWriteChannel::parse(p);
    channel::OutputHoldingRegister ch(cfg, device::ConnectionConfig{});
    ch.name = name;
    return ch;
}

channel::OutputRegisterBit holding_bit(
    const synnax::channel::Key key,
    const std::uint16_t address,
    const std::uint8_t bit,
    const std::string &name
) {
    auto p = x::json::Parser(
        x::json::json{
            {"type", "holding_register_bit"},
            {"address", address},
            {"channel", key},
            {"bit", bit},
        }
    );
    channel::OutputRegisterBit ch(
        ::synnax::modbus::HoldingRegisterBitWriteChannel::parse(p)
    );
    ch.name = name;
    return ch;
}

/// @brief a sink that converts a frame to commands as a write task does.
class CommandSink final : public common::Sink {
public:
    explicit CommandSink(const std::vector<Output> &outputs): Sink(outputs) {}

    /// @returns the commands of fr.
    const Commands &commands(const x::telem::Frame &fr) { return this->convert(fr); }

    x::errors::Error write(x::telem::Frame &) override { return x::errors::NIL; }
};

/// @brief writes the commands of fr to dev with writer, each converted to the data type
/// of its output.
/// @returns the error that stopped the write, and the requests that the unit refused.
std::pair<Refusals, x::errors::Error> write_refusable(
    Writer &writer,
    const std::shared_ptr<device::Device> &dev,
    const x::telem::Frame &fr
) {
    CommandSink sink(writer.outputs());
    Refusals refused;
    auto err = writer.write(dev, sink.commands(fr), refused);
    return {std::move(refused), std::move(err)};
}

/// @brief writes as write_refusable does, and expects the unit to refuse no request.
x::errors::Error write_frame(
    Writer &writer,
    const std::shared_ptr<device::Device> &dev,
    const x::telem::Frame &fr
) {
    auto [refused, err] = write_refusable(writer, dev, fr);
    EXPECT_EQ(refused.text, "");
    return err;
}

testutil::SlaveConfig coils_on() {
    testutil::SlaveConfig cfg;
    cfg.port = 0;
    for (int i = 0; i < 10; i++)
        cfg.coils[i] = 1;
    return cfg;
}
}

/// @brief it should write only the commanded coil and leave the coils between the
/// task's channels untouched, even after the device changes them.
TEST(CoilWriter, LeavesGapsUntouched) {
    testutil::Slave slave(coils_on());
    ASSERT_NIL(slave.start());
    auto dev = ASSERT_NIL_P(device::Manager().acquire({"127.0.0.1", slave.port()}));
    CoilWriter writer({coil(1, 3, "a"), coil(2, 7, "b")});

    x::telem::Frame first(1);
    first.emplace(1, x::telem::Series(static_cast<uint8_t>(0)));
    ASSERT_NIL(write_frame(writer, dev, first));
    slave.set_coil(5, 0);
    x::telem::Frame second(1);
    second.emplace(2, x::telem::Series(static_cast<uint8_t>(0)));
    ASSERT_NIL(write_frame(writer, dev, second));

    EXPECT_EQ(slave.get_coil(3), 0);
    EXPECT_EQ(slave.get_coil(4), 1);
    EXPECT_EQ(slave.get_coil(5), 0);
    EXPECT_EQ(slave.get_coil(6), 1);
    EXPECT_EQ(slave.get_coil(7), 0);
    EXPECT_EQ(slave.requests(MODBUS_FC_READ_COILS), 0);
    EXPECT_EQ(slave.requests(MODBUS_FC_WRITE_MULTIPLE_COILS), 2);
    slave.stop();
}

/// @brief it should write coils on a device that rejects reading coils.
TEST(CoilWriter, WritesWithoutReadingCoils) {
    auto cfg = coils_on();
    cfg.reject_function_codes = {MODBUS_FC_READ_COILS};
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    auto dev = ASSERT_NIL_P(device::Manager().acquire({"127.0.0.1", slave.port()}));
    CoilWriter writer({coil(1, 2, "a"), coil(2, 8, "b")});

    x::telem::Frame fr(1);
    fr.emplace(1, x::telem::Series(static_cast<uint8_t>(0)));
    ASSERT_NIL(write_frame(writer, dev, fr));
    EXPECT_EQ(slave.get_coil(2), 0);
    EXPECT_EQ(slave.get_coil(5), 1);
    slave.stop();
}

/// @brief it should turn a coil on for any non-zero command of any data type.
TEST(CoilWriter, NonZeroCommandOfAnyType) {
    testutil::SlaveConfig cfg;
    cfg.port = 0;
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    auto dev = ASSERT_NIL_P(device::Manager().acquire({"127.0.0.1", slave.port()}));
    CoilWriter writer({coil(1, 0, "a")});

    x::telem::Frame on(1);
    on.emplace(1, x::telem::Series(1.0f));
    ASSERT_NIL(write_frame(writer, dev, on));
    EXPECT_EQ(slave.get_coil(0), 1);

    x::telem::Frame off(1);
    off.emplace(1, x::telem::Series(0.0));
    ASSERT_NIL(write_frame(writer, dev, off));
    EXPECT_EQ(slave.get_coil(0), 0);

    x::telem::Frame wide(1);
    wide.emplace(1, x::telem::Series(static_cast<uint16_t>(256)));
    ASSERT_NIL(write_frame(writer, dev, wide));
    EXPECT_EQ(slave.get_coil(0), 1);
    slave.stop();
}

/// @brief it should write adjacent coils in one request and coils with a gap in
/// separate requests.
TEST(CoilWriter, MergesAdjacentCoils) {
    testutil::SlaveConfig cfg;
    cfg.port = 0;
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    auto dev = ASSERT_NIL_P(device::Manager().acquire({"127.0.0.1", slave.port()}));
    CoilWriter writer({coil(1, 3, "a"), coil(2, 4, "b"), coil(3, 6, "c")});

    x::telem::Frame fr(3);
    fr.emplace(1, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(2, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(3, x::telem::Series(static_cast<uint8_t>(1)));
    ASSERT_NIL(write_frame(writer, dev, fr));
    EXPECT_EQ(slave.get_coil(3), 1);
    EXPECT_EQ(slave.get_coil(4), 1);
    EXPECT_EQ(slave.get_coil(5), 0);
    EXPECT_EQ(slave.get_coil(6), 1);
    EXPECT_EQ(slave.requests(MODBUS_FC_WRITE_MULTIPLE_COILS), 2);
    slave.stop();
}

/// @brief it should split adjacent coils into requests of at most the device's
/// maximum.
TEST(CoilWriter, SplitsAtMaxWriteBits) {
    testutil::SlaveConfig cfg;
    cfg.port = 0;
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    auto dev = ASSERT_NIL_P(device::Manager().acquire({"127.0.0.1", slave.port()}));
    device::RequestConfig requests;
    requests.max_write_bits = 2;
    CoilWriter writer({coil(1, 0, "a"), coil(2, 1, "b"), coil(3, 2, "c")}, requests);

    x::telem::Frame fr(3);
    fr.emplace(1, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(2, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(3, x::telem::Series(static_cast<uint8_t>(1)));
    ASSERT_NIL(write_frame(writer, dev, fr));
    EXPECT_EQ(slave.get_coil(2), 1);
    EXPECT_EQ(slave.requests(MODBUS_FC_WRITE_MULTIPLE_COILS), 2);
    slave.stop();
}

/// @brief it should split adjacent registers into requests of at most the device's
/// maximum.
TEST(RegisterWriter, SplitsAtMaxWriteRegisters) {
    testutil::SlaveConfig cfg;
    cfg.port = 0;
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    auto dev = ASSERT_NIL_P(device::Manager().acquire({"127.0.0.1", slave.port()}));
    device::RequestConfig requests;
    requests.max_write_registers = 2;
    RegisterWriter writer(
        {holding(1, 0, x::telem::UINT16_T, "a"),
         holding(2, 1, x::telem::UINT16_T, "b"),
         holding(3, 2, x::telem::UINT16_T, "c")},
        requests
    );

    x::telem::Frame fr(3);
    fr.emplace(1, x::telem::Series(static_cast<uint16_t>(1)));
    fr.emplace(2, x::telem::Series(static_cast<uint16_t>(2)));
    fr.emplace(3, x::telem::Series(static_cast<uint16_t>(3)));
    ASSERT_NIL(write_frame(writer, dev, fr));
    EXPECT_EQ(slave.get_holding_register(2), 3);
    EXPECT_EQ(slave.requests(MODBUS_FC_WRITE_MULTIPLE_REGISTERS), 2);
    slave.stop();
}

/// @brief it should write adjacent registers in one request and leave the gap between
/// channels untouched.
TEST(RegisterWriter, MergesAdjacentRegisters) {
    testutil::SlaveConfig cfg;
    cfg.port = 0;
    cfg.holding_registers[5] = static_cast<uint16_t>(999);
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    auto dev = ASSERT_NIL_P(device::Manager().acquire({"127.0.0.1", slave.port()}));
    RegisterWriter writer(
        {holding(1, 0, x::telem::FLOAT32_T, "a"),
         holding(2, 2, x::telem::UINT16_T, "b"),
         holding(3, 6, x::telem::UINT16_T, "c")}
    );

    x::telem::Frame fr(3);
    fr.emplace(1, x::telem::Series(1.5f));
    fr.emplace(2, x::telem::Series(static_cast<uint16_t>(42)));
    fr.emplace(3, x::telem::Series(static_cast<uint16_t>(7)));
    ASSERT_NIL(write_frame(writer, dev, fr));

    uint16_t words[2] = {slave.get_holding_register(0), slave.get_holding_register(1)};
    const auto value = ASSERT_NIL_P(
        util::parse_register_value(words, x::telem::FLOAT32_T, false, false)
    );
    EXPECT_FLOAT_EQ(std::get<float>(value), 1.5f);
    EXPECT_EQ(slave.get_holding_register(2), 42);
    EXPECT_EQ(slave.get_holding_register(5), 999);
    EXPECT_EQ(slave.get_holding_register(6), 7);
    EXPECT_EQ(slave.requests(MODBUS_FC_READ_HOLDING_REGISTERS), 0);
    EXPECT_EQ(slave.requests(MODBUS_FC_WRITE_MULTIPLE_REGISTERS), 2);
    slave.stop();
}

/// @brief it should return a critical error that names the channel and addresses of a
/// write the server rejects.
TEST(RegisterWriter, IllegalAddressNamesChannel) {
    testutil::SlaveConfig cfg;
    cfg.port = 0;
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    auto dev = ASSERT_NIL_P(device::Manager().acquire({"127.0.0.1", slave.port()}));
    RegisterWriter writer({holding(1, 500, x::telem::UINT16_T, "setpoint")});

    x::telem::Frame fr(1);
    fr.emplace(1, x::telem::Series(static_cast<uint16_t>(1)));
    const auto err = write_frame(writer, dev, fr);
    ASSERT_OCCURRED_AS(err, device::CRITICAL_ERROR);
    EXPECT_EQ(err.data(), "setpoint (holding registers 500): Illegal data address");
    slave.stop();
}

/// @brief it should write the other registers when the unit refuses one, and name the
/// refused one.
TEST(RegisterWriter, RefusedRegisterKeepsOthers) {
    testutil::SlaveConfig cfg;
    cfg.port = 1796;
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    device::ConnectionConfig conn{"127.0.0.1", 1796};
    conn.retries = 0;
    auto dev = ASSERT_NIL_P(device::Manager().acquire(conn));
    RegisterWriter writer(
        {holding(1, 0, x::telem::UINT16_T, "speed"),
         holding(2, 5, x::telem::UINT16_T, "valve")}
    );

    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(static_cast<uint16_t>(1)));
    fr.emplace(2, x::telem::Series(static_cast<uint16_t>(2)));
    slave.answer_next(
        MODBUS_TCP_SLAVE,
        {MODBUS_TCP_SLAVE,
         MODBUS_FC_WRITE_MULTIPLE_REGISTERS | 0x80,
         MODBUS_EXCEPTION_SLAVE_OR_SERVER_FAILURE}
    );
    const auto refused = ASSERT_NIL_P(write_refusable(writer, dev, fr));
    EXPECT_EQ(
        refused.text,
        "speed (holding registers 0): Slave device or server failure."
    );
    EXPECT_EQ(refused.channels, std::vector<synnax::channel::Key>{1});
    EXPECT_EQ(slave.get_holding_register(5), 2);
    slave.stop();
}

/// @brief it should find the channel whose addresses overlap a new one.
TEST(FindOverlap, MultiRegisterChannels) {
    const std::vector chs{
        holding(1, 0, x::telem::FLOAT64_T, "a"),
        holding(2, 10, x::telem::UINT16_T, "b"),
    };
    EXPECT_EQ(find_overlap(chs, holding(3, 3, x::telem::UINT16_T, "c")), chs.data());
    EXPECT_EQ(find_overlap(chs, holding(3, 9, x::telem::INT32_T, "c")), &chs[1]);
    EXPECT_EQ(find_overlap(chs, holding(3, 4, x::telem::INT32_T, "c")), nullptr);
    EXPECT_EQ(find_overlap(chs, holding(3, 11, x::telem::UINT16_T, "c")), nullptr);
}

/// @brief it should set and clear the commanded bits of a register in one write and
/// keep the bits the device set since the last command.
TEST(RegisterBitWriter, KeepsOtherBits) {
    testutil::SlaveConfig cfg;
    cfg.port = 0;
    cfg.holding_registers[3] = static_cast<uint16_t>(0b0000'0000'1111'0000);
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    auto dev = ASSERT_NIL_P(device::Manager().acquire({"127.0.0.1", slave.port()}));
    RegisterBitWriter writer(
        {holding_bit(1, 3, 0, "set"), holding_bit(2, 3, 4, "clear")}
    );

    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(2, x::telem::Series(static_cast<uint8_t>(0)));
    ASSERT_NIL(write_frame(writer, dev, fr));
    EXPECT_EQ(slave.get_holding_register(3), 0b0000'0000'1110'0001);
    EXPECT_EQ(slave.requests(MODBUS_FC_READ_HOLDING_REGISTERS), 1);
    EXPECT_EQ(slave.requests(MODBUS_FC_WRITE_MULTIPLE_REGISTERS), 1);

    slave.set_holding_register(3, 0b1000'0000'0000'0001);
    x::telem::Frame second(1);
    second.emplace(2, x::telem::Series(1.0f));
    ASSERT_NIL(write_frame(writer, dev, second));
    EXPECT_EQ(slave.get_holding_register(3), 0b1000'0000'0001'0001);
    slave.stop();
}

/// @brief it should write the bits of the other registers when the unit refuses the
/// mask write of one, and name the refused channel.
TEST(RegisterBitWriter, RefusedMaskWriteKeepsOthers) {
    testutil::SlaveConfig cfg;
    cfg.port = 1798;
    cfg.holding_registers[9] = static_cast<uint16_t>(0);
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    device::ConnectionConfig conn{"127.0.0.1", 1798};
    conn.retries = 0;
    device::RequestConfig requests;
    requests.mask_write_supported = true;
    auto dev = ASSERT_NIL_P(device::Manager().acquire(conn, requests));
    RegisterBitWriter writer(
        {holding_bit(1, 2, 0, "pump"), holding_bit(2, 9, 4, "valve")}
    );

    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(2, x::telem::Series(static_cast<uint8_t>(1)));
    slave.answer_next(
        MODBUS_TCP_SLAVE,
        {MODBUS_TCP_SLAVE,
         MODBUS_FC_MASK_WRITE_REGISTER | 0x80,
         MODBUS_EXCEPTION_SLAVE_OR_SERVER_FAILURE}
    );
    const auto refused = ASSERT_NIL_P(write_refusable(writer, dev, fr));
    EXPECT_EQ(
        refused.text,
        "pump (holding registers 2): Slave device or server failure."
    );
    EXPECT_EQ(refused.channels, std::vector<synnax::channel::Key>{1});
    EXPECT_EQ(slave.get_holding_register(9), 0b1'0000);
    slave.stop();
}

/// @brief it should write each register with a commanded bit separately and leave
/// registers without a command untouched.
TEST(RegisterBitWriter, OneWritePerRegister) {
    testutil::SlaveConfig cfg;
    cfg.port = 0;
    cfg.holding_registers[1] = static_cast<uint16_t>(0);
    cfg.holding_registers[2] = static_cast<uint16_t>(0xFFFF);
    cfg.holding_registers[9] = static_cast<uint16_t>(0);
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    auto dev = ASSERT_NIL_P(device::Manager().acquire({"127.0.0.1", slave.port()}));
    RegisterBitWriter writer(
        {holding_bit(1, 9, 15, "c"),
         holding_bit(2, 1, 2, "a"),
         holding_bit(3, 2, 2, "b")}
    );

    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(2, x::telem::Series(static_cast<uint8_t>(1)));
    ASSERT_NIL(write_frame(writer, dev, fr));
    EXPECT_EQ(slave.get_holding_register(1), 0b100);
    EXPECT_EQ(slave.get_holding_register(2), 0xFFFF);
    EXPECT_EQ(slave.get_holding_register(9), 0x8000);
    EXPECT_EQ(slave.requests(MODBUS_FC_WRITE_MULTIPLE_REGISTERS), 2);
    slave.stop();
}

/// @brief it should return a critical error that names the channel when the server
/// rejects the read of the register.
TEST(RegisterBitWriter, IllegalAddressNamesChannel) {
    testutil::SlaveConfig cfg;
    cfg.port = 0;
    testutil::Slave slave(cfg);
    ASSERT_NIL(slave.start());
    auto dev = ASSERT_NIL_P(device::Manager().acquire({"127.0.0.1", slave.port()}));
    RegisterBitWriter writer({holding_bit(1, 500, 3, "alarm")});

    x::telem::Frame fr(1);
    fr.emplace(1, x::telem::Series(static_cast<uint8_t>(1)));
    const auto err = write_frame(writer, dev, fr);
    ASSERT_OCCURRED_AS(err, device::CRITICAL_ERROR);
    EXPECT_EQ(err.data(), "alarm (holding registers 500): Illegal data address");
    slave.stop();
}

/// @brief it should find a register value that covers the register of a bit.
TEST(FindOverlap, BitInsideValue) {
    const std::vector chs{holding(1, 0, x::telem::FLOAT32_T, "a")};
    EXPECT_EQ(find_overlap(chs, holding_bit(2, 1, 7, "b")), chs.data());
    EXPECT_EQ(find_overlap(chs, holding_bit(2, 2, 7, "b")), nullptr);
}
}
