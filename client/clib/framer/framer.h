// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Writer functions for the Synnax C-ABI library (synnax_clib). Mirrors the framer
// package of the TypeScript, Python, and C++ clients. Part of the public surface,
// pulled in via the synnax.h umbrella.

#pragma once

// NOLINTBEGIN(modernize-deprecated-headers): C callers include this header.
#include <stddef.h>
#include <stdint.h>
// NOLINTEND(modernize-deprecated-headers)

#include "client/clib/export.h"
#include "client/clib/types.h"

#ifdef __cplusplus
extern "C" {
#endif

/// @brief whether a writer persists its data, streams it, or both. The values match
/// the WriterMode enum of the other clients.
typedef enum {
    /// @brief persist and stream.
    SYNNAX_WRITER_MODE_DEFAULT = 0,
    SYNNAX_WRITER_MODE_PERSIST_STREAM = 1,
    SYNNAX_WRITER_MODE_PERSIST = 2,
    SYNNAX_WRITER_MODE_STREAM = 3,
} SynnaxWriterMode;

/// @brief allocates options for synnax_writer_open with every option at its default:
/// no channels, no start, absolute authority on every channel, an empty subject name,
/// SYNNAX_WRITER_MODE_DEFAULT, auto commit on, an auto index persist interval of 1 s,
/// no time groups, no time_of channel, and arrival timing off.
/// @returns the options, or NULL when the allocation fails. Free them with
/// synnax_writer_options_free.
SYNNAX_EXPORT SynnaxWriterOptions *synnax_writer_options_new(void);

/// @brief frees writer options. Safe on NULL.
SYNNAX_EXPORT void synnax_writer_options_free(SynnaxWriterOptions *options);

/// @brief sets the keys of the channels to write to. The setter copies channels. NULL
/// with a nonzero count is a validation error.
SYNNAX_EXPORT int32_t synnax_writer_options_set_channels(
    SynnaxWriterOptions *options,
    const uint32_t *channels,
    size_t channel_count,
    SynnaxError *err
);

/// @brief sets the timestamp, in nanoseconds since the Unix epoch, where the time range
/// that the writer claims begins. 0 claims no time until the first write.
SYNNAX_EXPORT int32_t synnax_writer_options_set_start(
    SynnaxWriterOptions *options,
    int64_t start,
    SynnaxError *err
);

/// @brief sets the control authority of each channel. A count of 0 gives absolute
/// authority on every channel, a count of 1 sets one authority for every channel, and
/// otherwise the count must equal the channel count. The setter copies authorities.
/// NULL with a nonzero count is a validation error.
SYNNAX_EXPORT int32_t synnax_writer_options_set_authorities(
    SynnaxWriterOptions *options,
    const uint8_t *authorities,
    size_t authority_count,
    SynnaxError *err
);

/// @brief sets the name that identifies the writer in control transfers. NULL clears
/// it. The setter copies subject_name.
SYNNAX_EXPORT int32_t synnax_writer_options_set_subject_name(
    SynnaxWriterOptions *options,
    const char *subject_name,
    SynnaxError *err
);

/// @brief sets the group of the writer. A streamer that excludes the group does not get
/// the frames of the writer. 0, the default, is no group.
SYNNAX_EXPORT int32_t synnax_writer_options_set_subject_group(
    SynnaxWriterOptions *options,
    uint32_t subject_group,
    SynnaxError *err
);

/// @brief sets the mode of the writer to a SynnaxWriterMode. A value outside
/// SynnaxWriterMode is a validation error.
SYNNAX_EXPORT int32_t synnax_writer_options_set_mode(
    SynnaxWriterOptions *options,
    int32_t mode,
    SynnaxError *err
);

/// @brief sets whether the open fails when another writer controls one of the channels:
/// 0 opens and drops the writes to those channels, and any other value fails the open.
SYNNAX_EXPORT int32_t synnax_writer_options_set_err_on_unauthorized(
    SynnaxWriterOptions *options,
    int32_t err_on_unauthorized,
    SynnaxError *err
);

/// @brief sets whether the writer commits each write, on by default: 0 waits for
/// synnax_writer_commit, and any other value commits each write.
SYNNAX_EXPORT int32_t synnax_writer_options_set_auto_commit(
    SynnaxWriterOptions *options,
    int32_t auto_commit,
    SynnaxError *err
);

/// @brief sets the interval, in nanoseconds, at which an auto commit writer makes its
/// commits durable, 1 s by default. -1 makes every auto commit durable.
SYNNAX_EXPORT int32_t synnax_writer_options_set_auto_index_persist_interval(
    SynnaxWriterOptions *options,
    int64_t auto_index_persist_interval,
    SynnaxError *err
);

/// @brief sets the time groups: each group holds channels that take one time, and a
/// write names a group by its position, from 0. channels holds the keys of every group
/// in order, and group_sizes the number of keys in each group, so group i takes the
/// next group_sizes[i] keys. The call replaces the groups that the options hold, and a
/// group_count of 0 clears them. The setter copies both arrays. A NULL array that the
/// counts need is a validation error.
SYNNAX_EXPORT int32_t synnax_writer_options_set_time_groups(
    SynnaxWriterOptions *options,
    const uint32_t *channels,
    const uint32_t *group_sizes,
    size_t group_count,
    SynnaxError *err
);

/// @brief sets the channel whose stored timestamps the channels of the writer take. 0
/// names no channel, the default. The channels of the writer are then time group 0, and
/// each write holds timestamps of stored samples of time_of. The Core refuses a write
/// with a timestamp at which time_of has no stored sample.
SYNNAX_EXPORT int32_t synnax_writer_options_set_time_of(
    SynnaxWriterOptions *options,
    uint32_t time_of,
    SynnaxError *err
);

/// @brief sets whether the Core stamps each write when it arrives: 0 takes the time
/// from each write, and any other value makes the Core refuse a write that holds time.
SYNNAX_EXPORT int32_t synnax_writer_options_set_arrival_timed(
    SynnaxWriterOptions *options,
    int32_t arrival_timed,
    SynnaxError *err
);

/// @brief opens a writer. The caller keeps options and may free them after the call.
/// Each open gives the writer a new subject key.
/// @param client the client to write through. NULL is a validation error.
/// @param options the options of the writer. NULL is a validation error.
/// @param out_writer receives the writer on success. Free it with synnax_writer_close.
/// @param err receives the error on failure. May be NULL.
/// @returns SYNNAX_CODE_OK on success, or the code of the error.
SYNNAX_EXPORT int32_t synnax_writer_open(
    const SynnaxClient *client,
    const SynnaxWriterOptions *options,
    SynnaxWriter **out_writer,
    SynnaxError *err
);

/// @brief writes sample_count samples to each of channel_count channels (channel-major,
/// data_type is a DataType name). When timestamps is not NULL, it holds sample_count
/// timestamps, the time of time group group: a position of a group added with
/// synnax_writer_options_set_time_groups, or 0 for a writer with
/// synnax_writer_options_set_time_of. NULL timestamps writes no time, and group is then
/// unused. data must hold exactly channel_count*sample_count*density bytes, validated
/// against data_size. Fixed-width types only; use synnax_writer_write_strings for the
/// string type.
SYNNAX_EXPORT int32_t synnax_writer_write(
    SynnaxWriter *writer,
    uint32_t group,
    const int64_t *timestamps,
    const uint32_t *channels,
    size_t channel_count,
    const void *data,
    size_t data_size,
    size_t sample_count,
    const char *data_type,
    SynnaxError *err
);

/// @brief writes sample_count string samples to each of channel_count channels. data is
/// a uint32-LE length-prefixed buffer of channel_count*sample_count strings
/// of byte length data_size; every read is bounds-checked against data_size. group and
/// timestamps work as in synnax_writer_write.
SYNNAX_EXPORT int32_t synnax_writer_write_strings(
    SynnaxWriter *writer,
    uint32_t group,
    const int64_t *timestamps,
    const uint32_t *channels,
    size_t channel_count,
    const void *data,
    size_t data_size,
    size_t sample_count,
    SynnaxError *err
);

/// @brief commits pending writes, writing the committed end timestamp (ns) to
/// out_end_ts when non-NULL. Returns once every commit of the writer is on the disk of
/// the Core. With auto commit on, call it only to wait for the disk.
SYNNAX_EXPORT int32_t
synnax_writer_commit(SynnaxWriter *writer, int64_t *out_end_ts, SynnaxError *err);

/// @brief closes and frees the writer in one call, returning any error accumulated
/// during writing. Samples that no commit stored are lost, with no error. Safe on NULL.
/// The handle is dead afterward.
SYNNAX_EXPORT int32_t synnax_writer_close(SynnaxWriter *writer, SynnaxError *err);

#ifdef __cplusplus
}
#endif
