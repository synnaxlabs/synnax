// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/common/factory.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/task/task.h"

namespace driver::common {
class MockTask final : public task::Task {
public:
    explicit MockTask() = default;

    void exec(synnax::task::Command &cmd, x::breaker::Breaker &) override {}
    void stop(bool will_reconfigure) override {}
    [[nodiscard]] std::string name() const override { return "mock_task"; }
};

class MockFactory {
public:
    std::pair<std::unique_ptr<task::Task>, x::errors::Error> configure_task(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &
    ) {
        this->cmd_keys.push_back(cmd_key);
        configured_tasks.push_back(task);
        if (should_fail) { return {nullptr, x::errors::Error("mock", "mock error")}; }
        return {std::make_unique<MockTask>(), x::errors::NIL};
    }

    std::vector<synnax::task::Task> configured_tasks;
    std::vector<std::string> cmd_keys;
    bool should_fail = false;
};

/// @brief TestFactory creates and configures the tasks of a factory on a rack of a
/// live Core.
class TestFactory : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    synnax::rack::Rack rack = ASSERT_NIL_P(this->client->racks.create("test_rack"));
    std::shared_ptr<driver::task::MockContext> ctx;
    MockFactory factory;

    /// @returns a task of type on the rack, which it does not create, with a unique
    /// name that starts with name.
    [[nodiscard]] synnax::task::Task task_of(
        const std::string &name,
        const std::string &type = SYNTHETIC_TASK_TYPE
    ) const {
        return {
            .rack = this->rack.key,
            .name = make_unique_channel_name(name),
            .type = type
        };
    }

    /// @brief creates a task on the rack with a unique name that starts with name.
    void create_task(const std::string &name) {
        auto task = this->task_of(name);
        ASSERT_NIL(this->rack.tasks.create(task));
    }

    /// @returns the tasks that configure_initial_factory_tasks configures for a task
    /// of type named name.
    std::vector<std::pair<synnax::task::Task, std::unique_ptr<task::Task>>>
    configure(const std::string &name, const std::string &type = SYNTHETIC_TASK_TYPE) {
        if (this->ctx == nullptr)
            this->ctx = std::make_shared<driver::task::MockContext>(
                this->client,
                ::driver::outbox::testutil::open(this->client->statuses)
            );
        this->cancel.start();
        auto tasks = configure_initial_factory_tasks(
            &this->factory,
            this->ctx,
            this->rack,
            name,
            type,
            "test_integration",
            this->cancel
        );
        this->cancel.stop();
        return tasks;
    }
};

/// @brief it should create a new task when type does not exist on rack.
TEST_F(TestFactory, TestCreateIfTypeNotExistsOnRack_NewTask) {
    auto task = this->task_of("test_task");
    auto created = ASSERT_NIL_P(create_if_type_not_exists_on_rack(this->rack, task));
    ASSERT_TRUE(created);
    ASSERT_FALSE(task.key.is_nil());
    ASSERT_EQ(task.rack, this->rack.key);
    ASSERT_TRUE(task.name.starts_with("test_task"));
    ASSERT_EQ(task.type, SYNTHETIC_TASK_TYPE);
}

/// @brief it should not create task when type already exists on rack.
TEST_F(TestFactory, TestCreateIfTypeNotExistsOnRack_ExistingTask) {
    this->create_task("existing_task");
    auto new_task = this->task_of("new_task");
    auto created = ASSERT_NIL_P(
        create_if_type_not_exists_on_rack(this->rack, new_task)
    );
    ASSERT_FALSE(created);
    ASSERT_TRUE(new_task.key.is_nil());
}

/// @brief it should not create a task when several tasks of the type exist on rack.
TEST_F(TestFactory, TestCreateIfTypeNotExistsOnRack_SeveralExisting) {
    this->create_task("first");
    this->create_task("second");
    auto new_task = this->task_of("new_task");
    auto created = ASSERT_NIL_P(
        create_if_type_not_exists_on_rack(this->rack, new_task)
    );
    ASSERT_FALSE(created);
    ASSERT_TRUE(new_task.key.is_nil());
}

/// @brief it should successfully configure initial factory tasks.
TEST_F(TestFactory, TestConfigureInitialFactoryTasks_Success) {
    const auto tasks = this->configure("test_task");
    ASSERT_EQ(tasks.size(), 1);
    ASSERT_EQ(tasks[0].first.name, "test_task");
    ASSERT_EQ(tasks[0].first.type, SYNTHETIC_TASK_TYPE);
    ASSERT_NE(tasks[0].second, nullptr);
    ASSERT_EQ(this->factory.configured_tasks.size(), 1);
    ASSERT_EQ(this->factory.cmd_keys, std::vector<std::string>{""});
}

/// @brief it should skip configuration when task type already exists.
TEST_F(TestFactory, TestConfigureInitialFactoryTasks_ExistingTask) {
    this->create_task("existing_task");
    const auto tasks = this->configure("new_task");
    ASSERT_TRUE(tasks.empty());
    ASSERT_TRUE(this->factory.configured_tasks.empty());
}

/// @brief it should return the created task with no instance when configuration fails.
TEST_F(TestFactory, TestConfigureInitialFactoryTasks_ConfigurationFailure) {
    this->factory.should_fail = true;
    const auto tasks = this->configure("test_task");
    ASSERT_EQ(tasks.size(), 1);
    EXPECT_EQ(tasks[0].first.name, "test_task");
    EXPECT_EQ(tasks[0].first.rack, this->rack.key);
    EXPECT_EQ(tasks[0].second, nullptr);
    ASSERT_EQ(this->factory.configured_tasks.size(), 1);
}

/// @brief it should configure multiple tasks of different types.
TEST_F(TestFactory, TestConfigureInitialFactoryTasks_MultipleConfigurations) {
    const auto tasks1 = this->configure("task1");
    ASSERT_EQ(tasks1.size(), 1);
    ASSERT_EQ(tasks1[0].first.name, "task1");
    ASSERT_EQ(tasks1[0].first.type, SYNTHETIC_TASK_TYPE);
    const auto tasks2 = this->configure("task2", ALT_SYNTHETIC_TASK_TYPE);
    ASSERT_EQ(tasks2.size(), 1);
    ASSERT_EQ(tasks2[0].first.name, "task2");
    ASSERT_EQ(tasks2[0].first.type, ALT_SYNTHETIC_TASK_TYPE);
    ASSERT_EQ(this->factory.configured_tasks.size(), 2);
}

/// @brief it should delete legacy task by type successfully.
TEST_F(TestFactory, TestDeleteLegacyTaskByType_Success) {
    this->create_task("legacy_task");
    ASSERT_NIL(
        delete_legacy_task_by_type(this->rack, SYNTHETIC_TASK_TYPE, "test_integration")
    );
    ASSERT_OCCURRED_AS_P(
        this->rack.tasks
            .retrieve(synnax::task::Where{.type = SYNTHETIC_TASK_TYPE}, x::filter::one),
        x::errors::NOT_FOUND
    );
}

/// @brief it should delete every legacy task of the type.
TEST_F(TestFactory, TestDeleteLegacyTaskByType_Several) {
    this->create_task("first");
    this->create_task("second");
    ASSERT_NIL(
        delete_legacy_task_by_type(this->rack, SYNTHETIC_TASK_TYPE, "test_integration")
    );
    const auto remaining = ASSERT_NIL_P(
        this->rack.tasks.retrieve(synnax::task::Where{.type = SYNTHETIC_TASK_TYPE})
    );
    ASSERT_TRUE(remaining.empty());
}

/// @brief it should handle non-existent legacy task type gracefully.
TEST_F(TestFactory, TestDeleteLegacyTaskByType_NonExistent) {
    ASSERT_NIL(
        delete_legacy_task_by_type(this->rack, "non_existent_type", "test_integration")
    );
}
}
