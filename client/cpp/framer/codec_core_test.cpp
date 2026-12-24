// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <thread>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/framer/framer.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::framer {
/// @brief it should allow the caller to dynamically update the keys fo the codec.
TEST(CodecTests, DynamicCodecUpdate) {
    auto client = new_test_client();

    const auto stamp_ch = create_stored_channel(client, x::telem::TIMESTAMP_T);
    const auto data_ch = create_stored_channel(client);
    Codec codec(client.channels);

    codec.update(std::vector{stamp_ch.key});

    auto frame = x::telem::Frame(
        stamp_ch.key,
        x::telem::Series(x::telem::Timestamp(x::telem::SECOND))
    );

    std::vector<uint8_t> encoded;
    ASSERT_NIL(codec.encode(frame, encoded));
    auto decoded_frame = ASSERT_NIL_P(codec.decode(encoded));
    assert_frames_equal(frame, decoded_frame);

    codec.update(std::vector{data_ch.key});
    auto frame2 = x::telem::Frame(data_ch.key, x::telem::Series(1.0f));
    ASSERT_NIL(codec.encode(frame2, encoded));
    auto decoded_frame2 = ASSERT_NIL_P(codec.decode(encoded));
    assert_frames_equal(frame2, decoded_frame2);
}

/// @brief it should encode a channel in the data type that the update names, as a
/// codec that agrees on that type does.
TEST(CodecTests, UpdateWithNamedDataType) {
    auto client = new_test_client();
    const auto data_ch = create_stored_channel(client);
    Codec named(client.channels);
    ASSERT_NIL(named.update(
        std::vector{data_ch.key},
        nullptr,
        {{data_ch.key, x::telem::UINT32_T}}
    ));
    Codec agreed(std::vector{data_ch.key}, std::vector{x::telem::UINT32_T});
    const auto frame = x::telem::Frame(
        data_ch.key,
        x::telem::Series(std::vector<uint32_t>{7})
    );
    std::vector<uint8_t> got;
    std::vector<uint8_t> want;
    ASSERT_NIL(named.encode(frame, got));
    ASSERT_NIL(agreed.encode(frame, want));
    ASSERT_EQ(got, want);
}

/// @brief it should correctly encode/decode values when the codec are out of sync
TEST(CodecTests, UninitializedCodec) {
    auto client = new_test_client();
    Codec codec(client.channels);

    const auto stamp_ch = create_stored_channel(client, x::telem::TIMESTAMP_T);
    auto frame = x::telem::Frame(
        stamp_ch.key,
        x::telem::Series(x::telem::Timestamp(x::telem::SECOND))
    );

    std::vector<uint8_t> encoded;
    ASSERT_THROW(codec.encode(frame, encoded), std::runtime_error);
}

/// @brief it should correctly manage the lifecycle of codecs that are temporarily
/// out of sync by using historical states.
TEST(CodecTests, OutOfSyncCodecs) {
    auto client = new_test_client();
    const auto stamp_ch = create_stored_channel(client, x::telem::TIMESTAMP_T);
    const auto data_ch = create_stored_channel(client);

    Codec encoder(client.channels);
    Codec decoder(client.channels);

    // Initial state - both in sync
    ASSERT_NIL(encoder.update(std::vector{stamp_ch.key}));
    ASSERT_NIL(decoder.update(std::vector{stamp_ch.key}));

    auto frame = x::telem::Frame(
        stamp_ch.key,
        x::telem::Series(x::telem::Timestamp(x::telem::SECOND))
    );

    std::vector<uint8_t> encoded;
    ASSERT_NIL(encoder.encode(frame, encoded));
    auto decoded_frame = ASSERT_NIL_P(decoder.decode(encoded));
    assert_frames_equal(frame, decoded_frame);

    // Decoder updates but encoder doesn't - should still work with old format
    ASSERT_NIL(decoder.update(std::vector{data_ch.key}));
    ASSERT_NIL(encoder.encode(frame, encoded));
    auto decoded_frame2 = ASSERT_NIL_P(decoder.decode(encoded));
    assert_frames_equal(frame, decoded_frame2);

    // Encoder updates - old frame should now fail
    ASSERT_NIL(encoder.update(std::vector{data_ch.key}));
    ASSERT_OCCURRED_AS(encoder.encode(frame, encoded), x::errors::VALIDATION);

    // New frame with updated channel should work
    auto frame2 = x::telem::Frame(data_ch.key, x::telem::Series(1.0f));
    ASSERT_NIL(encoder.encode(frame2, encoded));
    auto decoded_frame3 = ASSERT_NIL_P(decoder.decode(encoded));
    assert_frames_equal(frame2, decoded_frame3);
}

/// @brief it should reject a frame encoded with channels older than the last frame
/// decoded.
TEST(CodecTests, RejectsFrameOlderThanLastDecoded) {
    auto client = new_test_client();
    const auto stamp_ch = create_stored_channel(client, x::telem::TIMESTAMP_T);
    const auto data_ch = create_stored_channel(client);
    Codec encoder(client.channels);
    Codec decoder(client.channels);
    ASSERT_NIL(encoder.update(std::vector{stamp_ch.key}));
    ASSERT_NIL(decoder.update(std::vector{stamp_ch.key}));
    const auto frame = x::telem::Frame(
        stamp_ch.key,
        x::telem::Series(x::telem::Timestamp(x::telem::SECOND))
    );
    std::vector<uint8_t> stale;
    ASSERT_NIL(encoder.encode(frame, stale));
    ASSERT_NIL(encoder.update(std::vector{stamp_ch.key, data_ch.key}));
    ASSERT_NIL(decoder.update(std::vector{stamp_ch.key, data_ch.key}));
    std::vector<uint8_t> encoded;
    ASSERT_NIL(encoder.encode(frame, encoded));
    ASSERT_NIL_P(decoder.decode(encoded));
    const auto [_, err] = decoder.decode(stale);
    ASSERT_OCCURRED_AS(err, x::errors::DECODE);
    ASSERT_EQ(err.data(), "remote sent invalid sequence number 1");
}

/// @brief it should decode frames while another thread updates the codec, as a streamer
/// does when set_channels runs beside read.
TEST(CodecTests, DecodeWhileUpdating) {
    auto client = new_test_client();
    const auto stamp_ch = create_stored_channel(client, x::telem::TIMESTAMP_T);
    const auto data_ch = create_stored_channel(client);
    Codec encoder(client.channels);
    Codec decoder(client.channels);
    ASSERT_NIL(encoder.update(std::vector{stamp_ch.key}));
    ASSERT_NIL(decoder.update(std::vector{stamp_ch.key}));
    const auto frame = x::telem::Frame(
        stamp_ch.key,
        x::telem::Series(x::telem::Timestamp(x::telem::SECOND))
    );
    std::vector<uint8_t> encoded;
    std::atomic updating = true;
    x::errors::Error update_err;
    std::thread updater([&] {
        for (int i = 0; i < 50 && !update_err; i++)
            update_err = decoder.update(std::vector{stamp_ch.key, data_ch.key});
        updating = false;
    });
    x::telem::Frame decoded;
    x::errors::Error decode_err;
    // Each pass decodes the next frame of the stream, since the first frame of a state
    // declares its types once.
    do {
        if (const auto err = encoder.encode(frame, encoded); err) {
            decode_err = err;
            break;
        }
        std::tie(decoded, decode_err) = decoder.decode(encoded);
    } while (updating && !decode_err);
    updater.join();
    ASSERT_NIL(update_err);
    ASSERT_NIL(decode_err);
    assert_frames_equal(frame, decoded);
}
}
