// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <fstream>
#include <iterator>
#include <string>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/update/statement.h"

namespace driver::update {
namespace {
const std::string FILE_NAME = "synnax-driver-v0.63.0-linux";

std::string read(const std::string &name) {
    std::ifstream file("driver/update/testdata/" + name, std::ios::binary);
    EXPECT_TRUE(file.good()) << name;
    return {std::istreambuf_iterator<char>(file), {}};
}

std::string read_key(const std::string &name) {
    auto key = read(name);
    if (key.ends_with('\n')) key.pop_back();
    return key;
}

/// @brief statements that the Core's own release.Sign made with throwaway keys.
class StatementTest : public testing::Test {
protected:
    Keys keys;
    std::string ed25519;
    std::string mldsa;
    Statement want;

    void SetUp() override {
        this->keys.ed25519["1"] = read_key("ed25519.pub");
        this->keys.mldsa["1"] = read_key("mldsa.pub");
        this->ed25519 = read(FILE_NAME + ".ed25519");
        this->mldsa = read(FILE_NAME + ".mldsa");
        this->want.file = FILE_NAME;
        this->want.version = "0.63.0";
        const auto path = std::filesystem::path(testing::TempDir()) / FILE_NAME;
        std::ofstream(path, std::ios::binary) << "driver";
        this->want.sha512 = ASSERT_NIL_P(sha512(path));
    }

    [[nodiscard]] x::errors::Error check() const {
        return verify(this->keys, this->ed25519, this->mldsa, this->want);
    }
};
}

/// @brief it should accept a file that both keys signed.
TEST_F(StatementTest, AcceptsBothSignatures) {
    ASSERT_NIL(this->check());
}

/// @brief it should find a valid statement below lines that it cannot read, so a later
/// release can add a key.
TEST_F(StatementTest, SkipsOtherLines) {
    this->mldsa = "\nnot a statement\na.b.c\r\n" + this->mldsa;
    ASSERT_NIL(this->check());
}

/// @brief it should refuse a file when one of the two signatures is missing.
TEST_F(StatementTest, RefusesOneSignature) {
    const auto text = this->mldsa;
    this->mldsa = "";
    ASSERT_OCCURRED_AS(this->check(), SIGNATURE_ERROR);
    this->mldsa = text;
    this->ed25519 = "";
    ASSERT_OCCURRED_AS(this->check(), SIGNATURE_ERROR);
}

/// @brief it should refuse an Ed25519 statement in place of an ML-DSA-87 one.
TEST_F(StatementTest, RefusesTheOtherAlgorithm) {
    this->mldsa = this->ed25519;
    ASSERT_OCCURRED_AS(this->check(), SIGNATURE_ERROR);
}

/// @brief it should refuse a signature that one changed character breaks.
TEST_F(StatementTest, RefusesChangedSignature) {
    auto &c = this->mldsa[this->mldsa.rfind('.') + 10];
    c = c == 'A' ? 'B' : 'A';
    ASSERT_OCCURRED_AS(this->check(), SIGNATURE_ERROR);
}

/// @brief it should refuse a statement that no trusted key signed.
TEST_F(StatementTest, RefusesUnknownKey) {
    this->keys.mldsa = {{"2", this->keys.mldsa["1"]}};
    ASSERT_OCCURRED_AS(this->check(), SIGNATURE_ERROR);
}

/// @brief it should refuse the statement of another file, release, or content, so an
/// old release cannot pass as a new one.
TEST_F(StatementTest, RefusesAnotherFile) {
    const auto signed_want = this->want;
    this->want.file = "synnax-driver-v0.63.0-nilinuxrt";
    ASSERT_OCCURRED_AS(this->check(), SIGNATURE_ERROR);
    this->want = signed_want;
    this->want.version = "0.63.1";
    ASSERT_OCCURRED_AS(this->check(), SIGNATURE_ERROR);
    this->want = signed_want;
    this->want.sha512[0] ^= 1;
    ASSERT_OCCURRED_AS(this->check(), SIGNATURE_ERROR);
}

/// @brief it should fail to hash a file that does not exist.
TEST(SHA512Test, FailsWithoutFile) {
    const auto [hash, err] = sha512(
        std::filesystem::path(testing::TempDir()) / "missing"
    );
    ASSERT_OCCURRED_AS(err, x::errors::UNEXPECTED);
    EXPECT_NE(err.data().find("cannot open the file"), std::string::npos);
    ASSERT_TRUE(hash.empty());
}
}
