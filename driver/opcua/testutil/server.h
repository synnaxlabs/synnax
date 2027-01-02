// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/* This work is licensed under a Creative Commons CCZero 1.0 Universal License.
 * See http://creativecommons.org/publicdomain/zero/1.0/ for more information. */

#pragma once

#include <array>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstddef>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "absl/log/log.h"
#include "open62541/plugin/accesscontrol_default.h"
#include "open62541/plugin/certificategroup_default.h"
#include "open62541/plugin/log_stdout.h"
#include "open62541/server.h"
#include "open62541/server_config_default.h"

#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/x509/x509.h"

#include "driver/opcua/certificate/certificate.h"
#include "driver/opcua/types/types.h"

namespace driver::opcua::testutil {
/// @brief the length of the TestDoubleArray node, which array mode tasks must match.
constexpr std::size_t DOUBLE_ARRAY_SIZE = 5;

struct TestNode {
    std::int32_t ns;
    std::string node_id;
    UA_DataType *data_type;
    UA_Variant initial_value{};
    std::string description;
    bool return_invalid_data = false;

    TestNode(
        std::int32_t ns,
        std::string node_id,
        UA_DataType *data_type,
        const UA_Variant &initial_value,
        std::string description,
        bool return_invalid_data = false
    ):
        ns(ns),
        node_id(std::move(node_id)),
        data_type(data_type),
        description(std::move(description)),
        return_invalid_data(return_invalid_data) {
        UA_Variant_init(&this->initial_value);
        UA_Variant_copy(&initial_value, &this->initial_value);
    }

    ~TestNode() { UA_Variant_clear(&initial_value); }

    TestNode(const TestNode &other):
        ns(other.ns),
        node_id(other.node_id),
        data_type(other.data_type),
        description(other.description),
        return_invalid_data(other.return_invalid_data) {
        UA_Variant_init(&initial_value);
        UA_Variant_copy(&other.initial_value, &initial_value);
    }

    TestNode &operator=(const TestNode &other) {
        if (this != &other) {
            ns = other.ns;
            node_id = other.node_id;
            data_type = other.data_type;
            description = other.description;
            return_invalid_data = other.return_invalid_data;
            UA_Variant_clear(&initial_value);
            UA_Variant_copy(&other.initial_value, &initial_value);
        }
        return *this;
    }

    TestNode(TestNode &&other) noexcept:
        ns(other.ns),
        node_id(std::move(other.node_id)),
        data_type(other.data_type),
        initial_value(other.initial_value),
        description(std::move(other.description)),
        return_invalid_data(other.return_invalid_data) {
        UA_Variant_init(&other.initial_value);
    }

    TestNode &operator=(TestNode &&other) noexcept {
        if (this != &other) {
            ns = other.ns;
            node_id = std::move(other.node_id);
            data_type = other.data_type;
            description = std::move(other.description);
            return_invalid_data = other.return_invalid_data;
            UA_Variant_clear(&initial_value);
            initial_value = other.initial_value;
            UA_Variant_init(&other.initial_value);
        }
        return *this;
    }
};

/// @brief a value of the Point structure type of the mock server.
struct Point {
    UA_Float x;
    UA_Float y;
};

/// @brief a value of the Motor structure type of the mock server.
struct Motor {
    UA_Double speed;
    UA_Boolean running;
    Point position;
};

/// @brief a value of the Sensor structure type of the mock server, whose member is an
/// array.
struct Sensor {
    std::size_t readings_size;
    UA_Double *readings;
};

/// @brief a value of the Hidden structure type of the mock server, which has no
/// DataType node.
struct Hidden {
    UA_Float x;
};

/// @brief a value of the Broken structure type of the mock server, whose member is a
/// Hidden.
struct Broken {
    Hidden inner;
};

/// @brief a value of the Machine structure type of the mock server.
struct Machine {
    Motor motor;
    std::size_t lines_size;
    void *lines;
};

/// @brief a value of the Line structure type of the mock server. A Line holds Machines
/// and a Machine holds Lines, so neither type builds.
struct Line {
    std::size_t machines_size;
    Machine *machines;
};

/// @brief the numeric IDs, in namespace 1, of the structure data types and of their
/// binary encodings. Opaque is a DataType node without a definition.
constexpr UA_UInt32 POINT_TYPE_ID = 4242;
constexpr UA_UInt32 POINT_ENCODING_ID = 4243;
constexpr UA_UInt32 MOTOR_TYPE_ID = 4244;
constexpr UA_UInt32 MOTOR_ENCODING_ID = 4245;
constexpr UA_UInt32 HIDDEN_TYPE_ID = 4246;
constexpr UA_UInt32 HIDDEN_ENCODING_ID = 4247;
constexpr UA_UInt32 BROKEN_TYPE_ID = 4248;
constexpr UA_UInt32 BROKEN_ENCODING_ID = 4249;
constexpr UA_UInt32 OPAQUE_TYPE_ID = 4250;
constexpr UA_UInt32 SENSOR_TYPE_ID = 4251;
constexpr UA_UInt32 SENSOR_ENCODING_ID = 4252;
constexpr UA_UInt32 MACHINE_TYPE_ID = 4253;
constexpr UA_UInt32 MACHINE_ENCODING_ID = 4254;
constexpr UA_UInt32 LINE_TYPE_ID = 4255;
constexpr UA_UInt32 LINE_ENCODING_ID = 4256;

/// @brief the open62541 descriptions of the structure types. Types point at the types
/// of their members, so the descriptions never move.
class StructureTypes {
    std::array<UA_DataTypeMember, 2> point_members{};
    std::array<UA_DataTypeMember, 3> motor_members{};
    std::array<UA_DataTypeMember, 1> hidden_members{};
    std::array<UA_DataTypeMember, 1> broken_members{};
    std::array<UA_DataTypeMember, 1> sensor_members{};
    std::array<UA_DataTypeMember, 2> machine_members{};
    std::array<UA_DataTypeMember, 1> line_members{};
    std::array<UA_DataType, 7> types{};

    static void set_member(
        UA_DataTypeMember &m,
        const char *name,
        const UA_DataType *type,
        const std::size_t padding
    ) {
        m.memberName = name;
        m.memberType = type;
        m.padding = static_cast<UA_Byte>(padding);
    }

    static void set_type(
        UA_DataType &t,
        const char *name,
        const UA_UInt32 id,
        const UA_UInt32 encoding_id,
        const std::size_t size,
        UA_DataTypeMember *members,
        const std::size_t members_size
    ) {
        t.typeName = name;
        t.typeId = UA_NODEID_NUMERIC(1, id);
        t.binaryEncodingId = UA_NODEID_NUMERIC(1, encoding_id);
        t.xmlEncodingId = UA_NODEID_NULL;
        t.memSize = static_cast<UA_UInt32>(size);
        t.typeKind = UA_DATATYPEKIND_STRUCTURE;
        t.pointerFree = true;
        t.overlayable = false;
        t.membersSize = static_cast<UA_UInt32>(members_size);
        t.members = members;
    }

public:
    /// @brief the list to set as the customDataTypes of a server.
    UA_DataTypeArray array{};

    /// @param running the name of the second member of Motor, which this borrows.
    /// @param y the name of the second member of Point, which this borrows.
    StructureTypes(const char *running, const char *y) {
        const auto *f = &UA_TYPES[UA_TYPES_FLOAT];
        set_member(this->point_members[0], "X", f, 0);
        set_member(
            this->point_members[1],
            y,
            f,
            offsetof(Point, y) - offsetof(Point, x) - sizeof(UA_Float)
        );
        set_type(
            this->types[0],
            "Point",
            POINT_TYPE_ID,
            POINT_ENCODING_ID,
            sizeof(Point),
            this->point_members.data(),
            this->point_members.size()
        );
        set_member(this->motor_members[0], "Speed", &UA_TYPES[UA_TYPES_DOUBLE], 0);
        set_member(
            this->motor_members[1],
            running,
            &UA_TYPES[UA_TYPES_BOOLEAN],
            offsetof(Motor, running) - offsetof(Motor, speed) - sizeof(UA_Double)
        );
        set_member(
            this->motor_members[2],
            "Position",
            &this->point(),
            offsetof(Motor, position) - offsetof(Motor, running) - sizeof(UA_Boolean)
        );
        set_type(
            this->types[1],
            "Motor",
            MOTOR_TYPE_ID,
            MOTOR_ENCODING_ID,
            sizeof(Motor),
            this->motor_members.data(),
            this->motor_members.size()
        );
        set_member(this->hidden_members[0], "X", f, 0);
        set_type(
            this->types[2],
            "Hidden",
            HIDDEN_TYPE_ID,
            HIDDEN_ENCODING_ID,
            sizeof(Hidden),
            this->hidden_members.data(),
            this->hidden_members.size()
        );
        set_member(this->broken_members[0], "Inner", &this->types[2], 0);
        set_type(
            this->types[3],
            "Broken",
            BROKEN_TYPE_ID,
            BROKEN_ENCODING_ID,
            sizeof(Broken),
            this->broken_members.data(),
            this->broken_members.size()
        );
        set_member(this->sensor_members[0], "Readings", &UA_TYPES[UA_TYPES_DOUBLE], 0);
        this->sensor_members[0].isArray = true;
        set_type(
            this->types[4],
            "Sensor",
            SENSOR_TYPE_ID,
            SENSOR_ENCODING_ID,
            sizeof(Sensor),
            this->sensor_members.data(),
            this->sensor_members.size()
        );
        this->types[4].pointerFree = false;
        set_member(this->machine_members[0], "Motor", &this->motor(), 0);
        set_member(
            this->machine_members[1],
            "Lines",
            &this->types[6],
            offsetof(Machine, lines_size) - sizeof(Motor)
        );
        this->machine_members[1].isArray = true;
        set_type(
            this->types[5],
            "Machine",
            MACHINE_TYPE_ID,
            MACHINE_ENCODING_ID,
            sizeof(Machine),
            this->machine_members.data(),
            this->machine_members.size()
        );
        this->types[5].pointerFree = false;
        set_member(this->line_members[0], "Machines", &this->types[5], 0);
        this->line_members[0].isArray = true;
        set_type(
            this->types[6],
            "Line",
            LINE_TYPE_ID,
            LINE_ENCODING_ID,
            sizeof(Line),
            this->line_members.data(),
            this->line_members.size()
        );
        this->types[6].pointerFree = false;
        this->array = {
            .next = nullptr,
            .typesSize = this->types.size(),
            .types = this->types.data(),
            .cleanup = false,
        };
    }

    StructureTypes(const StructureTypes &) = delete;
    StructureTypes &operator=(const StructureTypes &) = delete;
    StructureTypes(StructureTypes &&) = delete;
    StructureTypes &operator=(StructureTypes &&) = delete;
    ~StructureTypes() = default;

    [[nodiscard]] const UA_DataType &point() const { return this->types[0]; }
    [[nodiscard]] const UA_DataType &motor() const { return this->types[1]; }
    [[nodiscard]] const UA_DataType &broken() const { return this->types[3]; }
    [[nodiscard]] const UA_DataType &sensor() const { return this->types[4]; }
    [[nodiscard]] const UA_DataType &machine() const { return this->types[5]; }
    [[nodiscard]] const UA_DataType &line() const { return this->types[6]; }
};

/// @brief the ApplicationUri of the mock server, which its certificate must carry.
inline const std::string SERVER_APPLICATION_URI = "urn:open62541.server.application";

/// @brief makes a certificate for the mock server.
inline std::pair<certificate::Identity, x::errors::Error>
create_server_identity(const x::telem::TimeSpan validity = x::telem::DAY) {
    return certificate::create(
        SERVER_APPLICATION_URI,
        "Synnax Test Server",
        "localhost",
        validity
    );
}

struct ServerConfig {
    std::vector<TestNode> test_nodes;
    /// @brief the address that the server listens on. Empty listens on every
    /// interface, where each address family gets its own port when port is 0.
    std::string host = "127.0.0.1";
    /// @brief the port that the server listens on. 0 binds a free port, which the
    /// server keeps across restarts. A restart fails if another socket took the port
    /// while the server was down.
    std::uint16_t port = 0;
    std::uint16_t max_sessions = 0; // 0 = unlimited (open62541 default)
    /// @brief the certificate and key that the server presents. Without one, the
    /// server offers only the None security policy.
    std::optional<certificate::Identity> identity;
    /// @brief the client certificates that the server trusts. Empty trusts every
    /// client.
    std::vector<x::x509::Certificate> trusted_clients;
    /// @brief the namespace URIs that the server adds after its own, in order. The
    /// first gets index 2.
    std::vector<std::string> namespaces;
    /// @brief the most nodes that one Read request can name. 0 means no limit.
    std::uint32_t max_nodes_per_read = 0;
    /// @brief the most nodes that one Write request can name. 0 means no limit.
    std::uint32_t max_nodes_per_write = 0;
    /// @brief the most nodes that one Browse request can name. 0 means no limit.
    std::uint32_t max_nodes_per_browse = 0;
    /// @brief whether the server enforces its limits on the nodes in a request without
    /// reporting them.
    bool limits_hidden = false;
    /// @brief the most children that the server returns for a node before it returns a
    /// continuation point. 0 means no limit.
    std::uint32_t max_references_per_node = 0;
    /// @brief the number of Double variables V0, V1, ... in the NS=1;S=Generated
    /// folder. The folder also holds NS=1;S=Generated.Inner, a folder that holds the
    /// variable Deep and organizes the Generated folder again. The server adds the
    /// folders only when this or generated_folders is more than 0.
    std::uint32_t generated_variables = 0;
    /// @brief the number of empty folders F0, F1, ... in the NS=1;S=Generated folder.
    std::uint32_t generated_folders = 0;
    /// @brief the value of the NS=1;S=TestMotor node, of the Motor data type. The
    /// server adds the node only when it is set.
    std::optional<Motor> motor;
    /// @brief the name of the running member of the Motor data type.
    std::string motor_running_name = "Running";
    /// @brief the name of the y member of the Point data type.
    std::string point_y_name = "Y";
    /// @brief the value of the NS=1;S=TestBroken node, of the Broken data type, which
    /// does not build. The server adds the node, with its child NS=1;S=TestBrokenChild,
    /// only when it is set.
    std::optional<Broken> broken;
    /// @brief the readings of the NS=1;S=TestSensor node, of the Sensor data type. The
    /// server adds the node only when it is set.
    std::optional<std::vector<UA_Double>> sensor;
    /// @brief the usernames and passwords that the server accepts besides anonymous
    /// logins. The server accepts a password only on an encrypted channel.
    std::vector<std::pair<std::string, std::string>> users;
    /// @brief whether the server refuses anonymous logins.
    bool anonymous_disabled = false;

    /// @brief returns a configuration with a scalar test node for a boolean, a GUID,
    /// and each numeric type except Byte, plus a double array node.
    static ServerConfig create_default() {
        ServerConfig cfg;

        UA_Boolean bool_data = true;
        UA_UInt16 uint16_data = 42;
        UA_UInt32 uint32_data = 12345;
        UA_UInt64 uint64_data = 12345;
        UA_SByte int8_data = 42;
        UA_Int16 int16_data = 42;
        UA_Int32 int32_data = 12345;
        UA_Int64 int64_data = 12345;
        UA_Float float_data = 3.14159f;
        UA_Double double_data = 2.71828;
        UA_Guid guid_data = {
            0x12345678,
            0x1234,
            0x5678,
            {0x12, 0x34, 0x56, 0x78, 0x9A, 0xBC, 0xDE, 0xF0}
        };

        UA_Variant bool_val;
        UA_Variant_init(&bool_val);
        UA_Variant_setScalarCopy(&bool_val, &bool_data, &UA_TYPES[UA_TYPES_BOOLEAN]);

        UA_Variant uint16_val;
        UA_Variant_init(&uint16_val);
        UA_Variant_setScalarCopy(&uint16_val, &uint16_data, &UA_TYPES[UA_TYPES_UINT16]);

        UA_Variant uint32_val;
        UA_Variant_init(&uint32_val);
        UA_Variant_setScalarCopy(&uint32_val, &uint32_data, &UA_TYPES[UA_TYPES_UINT32]);

        UA_Variant uint64_val;
        UA_Variant_init(&uint64_val);
        UA_Variant_setScalarCopy(&uint64_val, &uint64_data, &UA_TYPES[UA_TYPES_UINT64]);

        // OPC UA has no Int8. SByte is the signed 8-bit type.
        UA_Variant int8_val;
        UA_Variant_init(&int8_val);
        UA_Variant_setScalarCopy(&int8_val, &int8_data, &UA_TYPES[UA_TYPES_SBYTE]);

        UA_Variant int16_val;
        UA_Variant_init(&int16_val);
        UA_Variant_setScalarCopy(&int16_val, &int16_data, &UA_TYPES[UA_TYPES_INT16]);

        UA_Variant int32_val;
        UA_Variant_init(&int32_val);
        UA_Variant_setScalarCopy(&int32_val, &int32_data, &UA_TYPES[UA_TYPES_INT32]);

        UA_Variant int64_val;
        UA_Variant_init(&int64_val);
        UA_Variant_setScalarCopy(&int64_val, &int64_data, &UA_TYPES[UA_TYPES_INT64]);

        UA_Variant float_val;
        UA_Variant_init(&float_val);
        UA_Variant_setScalarCopy(&float_val, &float_data, &UA_TYPES[UA_TYPES_FLOAT]);

        UA_Variant double_val;
        UA_Variant_init(&double_val);
        UA_Variant_setScalarCopy(&double_val, &double_data, &UA_TYPES[UA_TYPES_DOUBLE]);

        UA_Double double_array_data[DOUBLE_ARRAY_SIZE] = {1.0, 2.0, 3.0, 4.0, 5.0};
        UA_Variant double_array_val;
        UA_Variant_init(&double_array_val);
        UA_Variant_setArrayCopy(
            &double_array_val,
            double_array_data,
            DOUBLE_ARRAY_SIZE,
            &UA_TYPES[UA_TYPES_DOUBLE]
        );

        UA_Variant guid_val;
        UA_Variant_init(&guid_val);
        UA_Variant_setScalarCopy(&guid_val, &guid_data, &UA_TYPES[UA_TYPES_GUID]);

        cfg.test_nodes = {
            {1,
             "TestBoolean",
             &UA_TYPES[UA_TYPES_BOOLEAN],
             bool_val,
             "Test Boolean Node"},
            {1,
             "TestUInt16",
             &UA_TYPES[UA_TYPES_UINT16],
             uint16_val,
             "Test UInt16 Node"},
            {1,
             "TestUInt32",
             &UA_TYPES[UA_TYPES_UINT32],
             uint32_val,
             "Test UInt32 Node"},
            {1,
             "TestUInt64",
             &UA_TYPES[UA_TYPES_UINT64],
             uint64_val,
             "Test UInt64 Node"},
            {1, "TestInt8", &UA_TYPES[UA_TYPES_SBYTE], int8_val, "Test Int8 Node"},
            {1, "TestInt16", &UA_TYPES[UA_TYPES_INT16], int16_val, "Test Int16 Node"},
            {1, "TestInt32", &UA_TYPES[UA_TYPES_INT32], int32_val, "Test Int32 Node"},
            {1, "TestInt64", &UA_TYPES[UA_TYPES_INT64], int64_val, "Test Int64 Node"},
            {1, "TestFloat", &UA_TYPES[UA_TYPES_FLOAT], float_val, "Test Float Node"},
            {1,
             "TestDouble",
             &UA_TYPES[UA_TYPES_DOUBLE],
             double_val,
             "Test Double Node"},
            {1,
             "TestDoubleArray",
             &UA_TYPES[UA_TYPES_DOUBLE],
             double_array_val,
             "Test Double Array Node"},
            {1, "TestGuid", &UA_TYPES[UA_TYPES_GUID], guid_val, "Test GUID Node"},
        };

        // The TestNode constructor copies each variant, so clear the local copies.
        UA_Variant_clear(&bool_val);
        UA_Variant_clear(&uint16_val);
        UA_Variant_clear(&uint32_val);
        UA_Variant_clear(&uint64_val);
        UA_Variant_clear(&int8_val);
        UA_Variant_clear(&int16_val);
        UA_Variant_clear(&int32_val);
        UA_Variant_clear(&int64_val);
        UA_Variant_clear(&float_val);
        UA_Variant_clear(&double_val);
        UA_Variant_clear(&double_array_val);
        UA_Variant_clear(&guid_val);

        return cfg;
    }

    /// @brief returns a configuration whose nodes return invalid or null data, to test
    /// error handling.
    static ServerConfig create_with_invalid_data() {
        ServerConfig cfg;

        // Invalid boolean node - null type
        UA_Variant invalid_bool_val;
        UA_Variant_init(&invalid_bool_val);
        invalid_bool_val.type = nullptr;
        invalid_bool_val.data = nullptr;

        // Invalid float node - null data
        UA_Variant invalid_float_val;
        UA_Variant_init(&invalid_float_val);
        invalid_float_val.type = &UA_TYPES[UA_TYPES_FLOAT];
        invalid_float_val.data = nullptr;

        // Invalid double node - zero length array
        UA_Variant invalid_double_val;
        UA_Variant_init(&invalid_double_val);
        invalid_double_val.type = &UA_TYPES[UA_TYPES_DOUBLE];
        invalid_double_val.arrayLength = 0;
        // NOLINTNEXTLINE(cppcoreguidelines-pro-type-cstyle-cast): open62541 macro.
        invalid_double_val.data = UA_EMPTY_ARRAY_SENTINEL;

        cfg.test_nodes = {
            {1,
             "InvalidBoolean",
             nullptr,
             invalid_bool_val,
             "Test Invalid Boolean Node",
             true},
            {1,
             "InvalidFloat",
             &UA_TYPES[UA_TYPES_FLOAT],
             invalid_float_val,
             "Test Invalid Float Node",
             true},
            {1,
             "InvalidDouble",
             &UA_TYPES[UA_TYPES_DOUBLE],
             invalid_double_val,
             "Test Invalid Double Node",
             true},
        };
        return cfg;
    }
};

class Server {
public:
    ServerConfig cfg;
    std::atomic<bool> running{false};
    std::atomic<bool> ready{false};
    std::thread thread;
    /// @brief artificial delay injected before each server iterate cycle.
    /// Used in tests to simulate a slow server (e.g. network-unreachable PLC).
    /// Zero means no delay.
    std::atomic<x::telem::TimeSpan> probe_delay;
    /// @brief the secure channels open on the server as of its last iterate.
    std::atomic<size_t> channels{0};
    /// @brief the Sessions that the server created since it started.
    std::atomic<size_t> sessions_created{0};
    /// @brief the reads of the values of ServerConfig::test_nodes.
    std::atomic<size_t> reads{0};

    explicit Server(ServerConfig cfg): cfg(std::move(cfg)) {}

    /// @brief adds a namespace with nodes to the running server, as a server that loads
    /// a model while it runs does. Each node goes in the new namespace, whatever its
    /// ns. Blocks until the server adds them.
    void add_namespace(const std::string &uri, std::vector<TestNode> nodes) {
        std::unique_lock lock(this->added_mu);
        this->added.emplace_back(uri, std::move(nodes));
        this->added_cv.wait(lock, [this] {
            return this->added.empty() || !this->ready;
        });
    }

    /// @brief adds the NS=1;S=TestMotor node with value to the running server, as a
    /// server that loads a model while it runs does. Blocks until the server adds it.
    void add_motor(const Motor &value) {
        std::unique_lock lock(this->added_mu);
        this->added_motor = value;
        this->added_cv.wait(lock, [this] {
            return !this->added_motor.has_value() || !this->ready;
        });
    }

    /// @brief pauses the server for duration. Returns once the server pauses, so a
    /// request sent after the call gets no reply until duration ends.
    void stall(const x::telem::TimeSpan &duration) {
        std::unique_lock lock(this->added_mu);
        this->requested_stall = duration;
        const auto stalled = [this] {
            return !this->requested_stall.has_value() || !this->ready;
        };
        // A cancel does nothing while the loop is not waiting, so repeat it.
        while (!stalled()) {
            this->cancel_loop();
            this->added_cv.wait_for(lock, std::chrono::milliseconds(1), stalled);
        }
    }

    /// @brief makes the server pause after it creates its next Session, so the client
    /// that opened it waits mid-connect. wait_paused blocks until the pause starts,
    /// and resume ends it.
    void pause_after_next_session() {
        std::lock_guard lock(this->added_mu);
        this->pause_requested = true;
    }

    /// @brief blocks until the pause that pause_after_next_session asked for starts,
    /// or for at most timeout.
    /// @returns true if the pause started.
    [[nodiscard]] bool
    wait_paused(const std::chrono::milliseconds timeout = std::chrono::seconds(5)) {
        std::unique_lock lock(this->added_mu);
        return this->added_cv.wait_for(lock, timeout, [this] {
            return this->paused || !this->ready;
        }) && this->paused;
    }

    /// @brief ends the pause that pause_after_next_session asked for.
    void resume() {
        {
            std::lock_guard lock(this->added_mu);
            this->pause_requested = false;
        }
        this->added_cv.notify_all();
    }

    void start() {
        running = true;
        exited = false;
        thread = std::thread(&Server::run, this);
    }

    /// @brief blocks until the server accepts connections or fails to start.
    /// @return true if the server is ready, false if it failed to start.
    [[nodiscard]] bool wait_until_ready() const {
        std::unique_lock lock(this->state_mu);
        this->state_cv.wait(lock, [this] { return this->ready || this->exited; });
        return this->ready;
    }

    /// @brief starts the server and blocks until it accepts connections or fails to
    /// start.
    /// @return true if the server is ready, false if it failed to start.
    [[nodiscard]] bool start_and_wait() {
        this->start();
        return this->wait_until_ready();
    }

    /// @brief returns the port that the server listens on. Valid after
    /// wait_until_ready.
    [[nodiscard]] std::uint16_t port() const {
        std::lock_guard lock(this->state_mu);
        return this->cfg.port;
    }

    /// @brief returns the opc.tcp URL of the server. Valid after wait_until_ready.
    [[nodiscard]] std::string endpoint() const {
        return "opc.tcp://" + this->cfg.host + ":" + std::to_string(this->port());
    }

    void stop() {
        running = false;
        // Each pass of the event loop, shutdown included, blocks for up to 500 ms
        // unless it is canceled.
        while (thread.joinable() && !exited.load()) {
            this->cancel_loop();
            std::this_thread::sleep_for(std::chrono::milliseconds(1));
        }
        if (thread.joinable()) thread.join();
        ready = false;
    }

    ~Server() {
        if (running) this->stop();
    }

private:
    std::mutex added_mu;
    std::condition_variable added_cv;
    std::vector<std::pair<std::string, std::vector<TestNode>>> added;
    std::optional<Motor> added_motor;
    std::optional<x::telem::TimeSpan> requested_stall;
    bool pause_requested = false;
    bool paused = false;

    /// @brief adds node to server. Each read of its value adds one to reads.
    void add_node(UA_Server *server, const TestNode &node) {
        UA_VariableAttributes attr = UA_VariableAttributes_default;

        attr.value = node.initial_value;
        if (node.data_type != nullptr) attr.dataType = node.data_type->typeId;
        auto length = static_cast<UA_UInt32>(node.initial_value.arrayLength);
        if (UA_Variant_isScalar(&node.initial_value))
            attr.valueRank = UA_VALUERANK_SCALAR;
        else if (node.initial_value.data != nullptr) {
            attr.valueRank = UA_VALUERANK_ONE_DIMENSION;
            attr.arrayDimensionsSize = 1;
            attr.arrayDimensions = &length;
        }

        attr.accessLevel = UA_ACCESSLEVELMASK_READ | UA_ACCESSLEVELMASK_WRITE;

        driver::opcua::types::LocalizedText description(
            "en-US",
            node.description.c_str()
        );
        driver::opcua::types::LocalizedText displayName("en-US", node.node_id.c_str());
        attr.description = description.get();
        attr.displayName = displayName.get();

        UA_NodeId raw_node_id = UA_NODEID_STRING_ALLOC(node.ns, node.node_id.c_str());
        LOG(INFO) << "Creating OPC UA node: "
                  << driver::opcua::types::NodeId::to_string(raw_node_id);

        driver::opcua::types::QualifiedName nodeName(node.ns, node.node_id.c_str());
        UA_NodeId parentNodeId = UA_NODEID_NUMERIC(0, UA_NS0ID_OBJECTSFOLDER);
        UA_NodeId parentReferenceNodeId = UA_NODEID_NUMERIC(0, UA_NS0ID_ORGANIZES);

        const auto status = UA_Server_addVariableNode(
            server,
            raw_node_id,
            parentNodeId,
            parentReferenceNodeId,
            nodeName.get(),
            UA_NODEID_NULL,
            attr,
            &this->reads,
            nullptr
        );
        if (status != UA_STATUSCODE_GOOD)
            LOG(ERROR) << "Mock OPC UA server failed to add node " << node.node_id
                       << ": " << UA_StatusCode_name(status);
        UA_ValueSourceNotifications notifications{};
        notifications.onRead = [](UA_Server *,
                                  const UA_NodeId *,
                                  void *,
                                  const UA_NodeId *,
                                  void *count,
                                  const UA_NumericRange *,
                                  const UA_DataValue *) {
            ++*static_cast<std::atomic<size_t> *>(count);
        };
        UA_Server_setVariableNode_internalValueSource(
            server,
            raw_node_id,
            nullptr,
            &notifications
        );
        UA_NodeId_clear(&raw_node_id);
    }

    /// @brief adds a folder with the browse name name under parent.
    static void add_folder(
        UA_Server *server,
        const std::string &id,
        const std::string &name,
        const UA_NodeId &parent
    ) {
        UA_ObjectAttributes attr = UA_ObjectAttributes_default;
        attr.displayName = UA_LOCALIZEDTEXT(
            const_cast<char *>("en-US"),
            const_cast<char *>(name.c_str())
        );
        UA_Server_addObjectNode(
            server,
            UA_NODEID_STRING(1, const_cast<char *>(id.c_str())),
            parent,
            UA_NS0ID(ORGANIZES),
            UA_QUALIFIEDNAME(1, const_cast<char *>(name.c_str())),
            UA_NS0ID(FOLDERTYPE),
            attr,
            nullptr,
            nullptr
        );
    }

    /// @brief adds a Double variable with the browse name name under parent.
    static void add_double(
        UA_Server *server,
        const std::string &id,
        const std::string &name,
        const UA_NodeId &parent
    ) {
        UA_VariableAttributes attr = UA_VariableAttributes_default;
        UA_Double value = 1.0;
        UA_Variant_setScalar(&attr.value, &value, &UA_TYPES[UA_TYPES_DOUBLE]);
        attr.dataType = UA_TYPES[UA_TYPES_DOUBLE].typeId;
        attr.valueRank = UA_VALUERANK_SCALAR;
        attr.accessLevel = UA_ACCESSLEVELMASK_READ;
        UA_Server_addVariableNode(
            server,
            UA_NODEID_STRING(1, const_cast<char *>(id.c_str())),
            parent,
            UA_NS0ID(HASCOMPONENT),
            UA_QUALIFIEDNAME(1, const_cast<char *>(name.c_str())),
            UA_NODEID_NULL,
            attr,
            nullptr,
            nullptr
        );
    }

    /// @brief adds the folders that ServerConfig::generated_variables and
    /// ServerConfig::generated_folders describe.
    static void add_generated(
        UA_Server *server,
        const std::uint32_t variables,
        const std::uint32_t folders
    ) {
        const auto generated = UA_NODEID_STRING(1, const_cast<char *>("Generated"));
        const auto inner = UA_NODEID_STRING(1, const_cast<char *>("Generated.Inner"));
        add_folder(server, "Generated", "Generated", UA_NS0ID(OBJECTSFOLDER));
        for (std::uint32_t i = 0; i < variables; ++i) {
            const auto name = "V" + std::to_string(i);
            add_double(server, "Generated." + name, name, generated);
        }
        for (std::uint32_t i = 0; i < folders; ++i) {
            const auto name = "F" + std::to_string(i);
            add_folder(server, "Generated." + name, name, generated);
        }
        add_folder(server, "Generated.Inner", "Inner", generated);
        add_double(server, "Generated.Inner.Deep", "Deep", inner);
        UA_ExpandedNodeId target = UA_EXPANDEDNODEID_NULL;
        target.nodeId = generated;
        UA_Server_addReference(server, inner, UA_NS0ID(ORGANIZES), target, true);
    }

    /// @brief adds what add_namespace and add_motor asked for.
    void add_requested(UA_Server *server, const UA_DataType &motor_type) {
        std::lock_guard lock(this->added_mu);
        for (auto &[uri, nodes]: this->added) {
            const auto ns = UA_Server_addNamespace(server, uri.c_str());
            for (auto &node: nodes) {
                node.ns = ns;
                add_node(server, node);
            }
        }
        this->added.clear();
        if (this->added_motor.has_value()) {
            add_motor_node(server, motor_type, *this->added_motor);
            this->added_motor.reset();
        }
        this->added_cv.notify_all();
    }

    void pause_if_requested(const size_t sessions_before) {
        std::unique_lock lock(this->added_mu);
        if (!this->pause_requested || this->sessions_created == sessions_before) return;
        this->paused = true;
        this->added_cv.notify_all();
        // stop does not notify, so check running again each millisecond.
        const auto resumed = [this] {
            return !this->pause_requested || !this->running;
        };
        while (!resumed())
            this->added_cv.wait_for(lock, std::chrono::milliseconds(1), resumed);
        this->paused = false;
    }

    void stall_requested() {
        std::unique_lock lock(this->added_mu);
        if (!this->requested_stall.has_value()) return;
        const auto duration = *this->requested_stall;
        this->requested_stall.reset();
        lock.unlock();
        this->added_cv.notify_all();
        std::this_thread::sleep_for(duration.chrono());
    }

    static void
    add_motor_node(UA_Server *server, const UA_DataType &type, Motor &value) {
        UA_VariableAttributes attr = UA_VariableAttributes_default;
        attr.dataType = type.typeId;
        attr.valueRank = UA_VALUERANK_SCALAR;
        attr.accessLevel = UA_ACCESSLEVELMASK_READ;
        attr.displayName = UA_LOCALIZEDTEXT(
            const_cast<char *>("en-US"),
            const_cast<char *>("TestMotor")
        );
        UA_Variant_setScalar(&attr.value, &value, &type);
        UA_Server_addVariableNode(
            server,
            UA_NODEID_STRING(1, const_cast<char *>("TestMotor")),
            UA_NS0ID(OBJECTSFOLDER),
            UA_NS0ID(ORGANIZES),
            UA_QUALIFIEDNAME(1, const_cast<char *>("TestMotor")),
            UA_NODEID_NULL,
            attr,
            nullptr,
            nullptr
        );
    }

    static void add_sensor_node(
        UA_Server *server,
        const UA_DataType &type,
        std::vector<UA_Double> &readings
    ) {
        Sensor value{.readings_size = readings.size(), .readings = readings.data()};
        UA_VariableAttributes attr = UA_VariableAttributes_default;
        attr.dataType = type.typeId;
        attr.valueRank = UA_VALUERANK_SCALAR;
        attr.accessLevel = UA_ACCESSLEVELMASK_READ;
        attr.displayName = UA_LOCALIZEDTEXT(
            const_cast<char *>("en-US"),
            const_cast<char *>("TestSensor")
        );
        UA_Variant_setScalar(&attr.value, &value, &type);
        UA_Server_addVariableNode(
            server,
            UA_NODEID_STRING(1, const_cast<char *>("TestSensor")),
            UA_NS0ID(OBJECTSFOLDER),
            UA_NS0ID(ORGANIZES),
            UA_QUALIFIEDNAME(1, const_cast<char *>("TestSensor")),
            UA_NODEID_NULL,
            attr,
            nullptr,
            nullptr
        );
    }

    static void
    add_broken_node(UA_Server *server, const UA_DataType &type, Broken &value) {
        UA_VariableAttributes attr = UA_VariableAttributes_default;
        attr.dataType = type.typeId;
        attr.valueRank = UA_VALUERANK_SCALAR;
        attr.accessLevel = UA_ACCESSLEVELMASK_READ;
        attr.displayName = UA_LOCALIZEDTEXT(
            const_cast<char *>("en-US"),
            const_cast<char *>("TestBroken")
        );
        UA_Variant_setScalar(&attr.value, &value, &type);
        const auto id = UA_NODEID_STRING(1, const_cast<char *>("TestBroken"));
        UA_Server_addVariableNode(
            server,
            id,
            UA_NS0ID(OBJECTSFOLDER),
            UA_NS0ID(ORGANIZES),
            UA_QUALIFIEDNAME(1, const_cast<char *>("TestBroken")),
            UA_NODEID_NULL,
            attr,
            nullptr,
            nullptr
        );
        UA_VariableAttributes child = UA_VariableAttributes_default;
        UA_Double child_value = 0;
        UA_Variant_setScalar(&child.value, &child_value, &UA_TYPES[UA_TYPES_DOUBLE]);
        child.dataType = UA_TYPES[UA_TYPES_DOUBLE].typeId;
        child.displayName = UA_LOCALIZEDTEXT(
            const_cast<char *>("en-US"),
            const_cast<char *>("TestBrokenChild")
        );
        UA_Server_addVariableNode(
            server,
            UA_NODEID_STRING(1, const_cast<char *>("TestBrokenChild")),
            id,
            UA_NS0ID(HASCOMPONENT),
            UA_QUALIFIEDNAME(1, const_cast<char *>("TestBrokenChild")),
            UA_NODEID_NULL,
            child,
            nullptr,
            nullptr
        );
    }

public:
    void run() {
        serve();
        {
            std::lock_guard lock(this->state_mu);
            exited = true;
        }
        this->state_cv.notify_all();
    }

private:
    std::atomic<bool> exited{false};
    /// @brief guards the ready and exited transitions that wait_until_ready waits on.
    mutable std::mutex state_mu;
    mutable std::condition_variable state_cv;
    /// @brief guards loop, which stop() cancels from another thread.
    std::mutex loop_mu;
    /// @brief the running server's event loop, or nullptr when there is none.
    UA_EventLoop *loop = nullptr;

    /// @brief returns the port of the first discovery URL with a port, which is the
    /// port the server bound.
    static std::uint16_t bound_port(const UA_ServerConfig &config) {
        const auto &desc = config.applicationDescription;
        for (size_t i = 0; i < desc.discoveryUrlsSize; ++i) {
            UA_String host = UA_STRING_NULL;
            UA_UInt16 port = 0;
            UA_String path = UA_STRING_NULL;
            if (UA_parseEndpointUrl(&desc.discoveryUrls[i], &host, &port, &path) ==
                    UA_STATUSCODE_GOOD &&
                port != 0)
                return port;
        }
        return 0;
    }

    void cancel_loop() {
        std::lock_guard lock(this->loop_mu);
        if (this->loop != nullptr) this->loop->cancel(this->loop);
    }

    void serve() {
        UA_ServerConfig initial{};
        // Info logs push test output past the Bazel limit, which hides failures.
        initial.logging = UA_Log_Stdout_new(UA_LOGLEVEL_WARNING);
        if (const auto status = UA_ServerConfig_setDefault(&initial);
            status != UA_STATUSCODE_GOOD) {
            LOG(WARNING) << "Mock OPC UA server failed to configure: "
                         << UA_StatusCode_name(status);
            UA_ServerConfig_clear(&initial);
            return;
        }
        UA_Server *server = UA_Server_newWithConfig(&initial);
        auto *server_config = UA_Server_getConfig(server);
        if (cfg.identity.has_value()) {
            const auto bytes = [](const std::string &data) {
                return UA_ByteString{
                    data.size(),
                    reinterpret_cast<UA_Byte *>(const_cast<char *>(data.data()))
                };
            };
            std::vector<UA_ByteString> trust_list;
            trust_list.reserve(cfg.trusted_clients.size());
            for (const auto &c: cfg.trusted_clients)
                trust_list.push_back(bytes(c.der()));
            const auto cert = bytes(cfg.identity->certificate.der());
            const auto key = bytes(cfg.identity->private_key);
            const auto status = UA_ServerConfig_setDefaultWithSecurityPolicies(
                server_config,
                cfg.port,
                &cert,
                &key,
                trust_list.data(),
                trust_list.size(),
                nullptr,
                0,
                nullptr,
                0
            );
            if (status != UA_STATUSCODE_GOOD) {
                LOG(WARNING) << "Mock OPC UA server failed to configure security: "
                             << UA_StatusCode_name(status);
                UA_Server_delete(server);
                return;
            }
            if (cfg.trusted_clients.empty()) {
                UA_CertificateGroup_AcceptAll(&server_config->secureChannelPKI);
                UA_CertificateGroup_AcceptAll(&server_config->sessionPKI);
            }
        } else {
            UA_ServerConfig_setMinimal(server_config, cfg.port, nullptr);
            auto &uri = server_config->applicationDescription.applicationUri;
            UA_String_clear(&uri);
            uri = UA_STRING_ALLOC(SERVER_APPLICATION_URI.c_str());
        }
        const auto url = "opc.tcp://" + cfg.host + ":" + std::to_string(cfg.port);
        UA_Array_delete(
            server_config->serverUrls,
            server_config->serverUrlsSize,
            &UA_TYPES[UA_TYPES_STRING]
        );
        server_config->serverUrls = UA_String_new();
        *server_config->serverUrls = UA_STRING_ALLOC(url.c_str());
        server_config->serverUrlsSize = 1;
        server_config->maxSessionTimeout = 3600000;
        if (cfg.max_sessions > 0) server_config->maxSessions = cfg.max_sessions;
        server_config->maxNodesPerRead = cfg.max_nodes_per_read;
        server_config->maxNodesPerWrite = cfg.max_nodes_per_write;
        server_config->maxNodesPerBrowse = cfg.max_nodes_per_browse;
        server_config->maxReferencesPerNode = cfg.max_references_per_node;
        if (cfg.limits_hidden)
            UA_Server_deleteNode(
                server,
                UA_NS0ID(SERVER_SERVERCAPABILITIES_OPERATIONLIMITS),
                true
            );
        for (const auto &uri: cfg.namespaces)
            UA_Server_addNamespace(server, uri.c_str());
        const StructureTypes structures(
            cfg.motor_running_name.c_str(),
            cfg.point_y_name.c_str()
        );
        server_config->customDataTypes = const_cast<UA_DataTypeArray *>(
            &structures.array
        );
        const std::array<std::pair<UA_NodeId, const char *>, 7> data_types{{
            {structures.point().typeId, "Point"},
            {structures.motor().typeId, "Motor"},
            {structures.broken().typeId, "Broken"},
            {structures.sensor().typeId, "Sensor"},
            {structures.machine().typeId, "Machine"},
            {structures.line().typeId, "Line"},
            {UA_NODEID_NUMERIC(1, OPAQUE_TYPE_ID), "Opaque"},
        }};
        for (const auto &[id, name]: data_types) {
            UA_DataTypeAttributes attr = UA_DataTypeAttributes_default;
            attr.displayName = UA_LOCALIZEDTEXT(
                const_cast<char *>("en-US"),
                const_cast<char *>(name)
            );
            UA_Server_addDataTypeNode(
                server,
                id,
                UA_NS0ID(STRUCTURE),
                UA_NS0ID(HASSUBTYPE),
                UA_QUALIFIEDNAME(1, const_cast<char *>(name)),
                attr,
                nullptr,
                nullptr
            );
        }
        if (cfg.motor.has_value())
            add_motor_node(server, structures.motor(), *cfg.motor);
        if (cfg.broken.has_value())
            add_broken_node(server, structures.broken(), *cfg.broken);
        if (cfg.sensor.has_value())
            add_sensor_node(server, structures.sensor(), *cfg.sensor);
        if (!cfg.users.empty() || cfg.anonymous_disabled) {
            std::vector<UA_UsernamePasswordLogin> logins;
            logins.reserve(cfg.users.size());
            for (const auto &[username, password]: cfg.users)
                logins.push_back({
                    .username = UA_STRING(const_cast<char *>(username.c_str())),
                    .password = UA_STRING(const_cast<char *>(password.c_str())),
                });
            UA_AccessControl_default(
                server_config,
                !cfg.anonymous_disabled,
                nullptr,
                logins.size(),
                logins.data()
            );
        }

        for (const auto &node: cfg.test_nodes)
            add_node(server, node);

        if (cfg.generated_variables > 0 || cfg.generated_folders > 0)
            add_generated(server, cfg.generated_variables, cfg.generated_folders);

        UA_StatusCode status = UA_Server_run_startup(server);
        if (status != UA_STATUSCODE_GOOD) {
            LOG(WARNING) << "Mock OPC UA server stopped with status: "
                         << UA_StatusCode_name(status);
            UA_Server_delete(server);
            return;
        }

        const auto port = bound_port(*server_config);
        if (port == 0) {
            LOG(WARNING) << "Mock OPC UA server did not bind a port";
            UA_Server_run_shutdown(server);
            UA_Server_delete(server);
            return;
        }
        {
            std::lock_guard lock(loop_mu);
            loop = server_config->eventLoop;
        }
        {
            std::lock_guard lock(this->state_mu);
            this->cfg.port = port;
            ready = true;
        }
        this->state_cv.notify_all();

        while (running.load()) {
            if (const auto delay = probe_delay.load(); delay.nanoseconds() > 0)
                std::this_thread::sleep_for(
                    std::chrono::nanoseconds(delay.nanoseconds())
                );
            UA_Server_run_iterate(server, true);
            this->add_requested(server, structures.motor());
            this->stall_requested();
            const auto stats = UA_Server_getStatistics(server);
            this->channels = stats.scs.currentChannelCount;
            const size_t sessions_before = this->sessions_created;
            this->sessions_created = stats.ss.cumulatedSessionCount;
            this->pause_if_requested(sessions_before);
        }

        ready = false;
        {
            std::lock_guard lock(this->added_mu);
            this->added.clear();
            this->added_motor.reset();
            this->requested_stall.reset();
            this->pause_requested = false;
        }
        this->added_cv.notify_all();
        UA_Server_run_shutdown(server);
        {
            std::lock_guard lock(loop_mu);
            loop = nullptr;
        }
        UA_Server_delete(server);
    }
};
}
