// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Sanitized prototypes for LabVIEW's Import Shared Library wizard ONLY. The wizard's C
// parser cannot resolve `size_t` (it skips <stddef.h>) or the opaque `SynnaxClient`
// typedef, so it rejects the real headers. This header is ABI-identical to the exports
// in synnax.h, channel/channel.h, and framer/framer.h but spells every type the wizard
// understands: handles are void* (mapped to UPtr), `size_t` is uint64_t (8 bytes on the
// 64-bit-only target), SYNNAX_EXPORT is empty, and no comments sit inside parameter
// lists. Do not consume this from C/C++ — use synnax.h. Point the wizard at this file,
// then load the DLL.

#pragma once

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define SYNNAX_EXPORT

// Opaque handles as void* so the wizard maps them to UPtr instead of empty clusters.
// SynnaxError is a 644-byte struct (i32 code, char type[128], char message[512]);
// error- returning functions take a uint8_t* (Array Data Pointer) to it: allocate
// U8[644].
typedef void *SynnaxOptions;
typedef void *SynnaxClient;
typedef void *SynnaxWriterOptions;
typedef void *SynnaxWriter;
typedef void *SynnaxError;

SYNNAX_EXPORT uint32_t synnax_interface_version(void);

SYNNAX_EXPORT SynnaxOptions synnax_options_new(void);

SYNNAX_EXPORT void synnax_options_free(SynnaxOptions options);

SYNNAX_EXPORT int32_t
synnax_options_set_host(SynnaxOptions options, const char *host, uint8_t *err);

SYNNAX_EXPORT int32_t
synnax_options_set_port(SynnaxOptions options, int32_t port, uint8_t *err);

SYNNAX_EXPORT int32_t
synnax_options_set_username(SynnaxOptions options, const char *username, uint8_t *err);

SYNNAX_EXPORT int32_t
synnax_options_set_password(SynnaxOptions options, const char *password, uint8_t *err);

SYNNAX_EXPORT int32_t
synnax_options_set_api_key(SynnaxOptions options, const char *api_key, uint8_t *err);

SYNNAX_EXPORT int32_t
synnax_options_set_insecure(SynnaxOptions options, int32_t insecure, uint8_t *err);

SYNNAX_EXPORT int32_t
synnax_options_set_ca_cert(SynnaxOptions options, const char *ca_cert, uint8_t *err);

SYNNAX_EXPORT int32_t synnax_options_set_max_retries(
    SynnaxOptions options,
    uint32_t max_retries,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_options_set_clock_skew_threshold(
    SynnaxOptions options,
    int64_t clock_skew_threshold,
    uint8_t *err
);

SYNNAX_EXPORT int32_t
synnax_client_open(SynnaxOptions options, SynnaxClient *out_client, uint8_t *err);

SYNNAX_EXPORT void synnax_client_close(SynnaxClient client);

SYNNAX_EXPORT const char *synnax_client_version(void);

SYNNAX_EXPORT int32_t synnax_channel_retrieve_keys(
    SynnaxClient client,
    const char *names,
    uint64_t name_count,
    uint32_t *out_keys,
    uint32_t *out_index_keys,
    char *out_dtypes,
    uint64_t out_dtypes_size,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_channel_create(
    SynnaxClient client,
    const char *names,
    const char *data_types,
    const uint8_t *is_index,
    const uint32_t *index,
    const uint8_t *is_virtual,
    uint64_t count,
    uint32_t *out_keys,
    uint8_t *err
);

SYNNAX_EXPORT SynnaxWriterOptions synnax_writer_options_new(void);

SYNNAX_EXPORT void synnax_writer_options_free(SynnaxWriterOptions options);

SYNNAX_EXPORT int32_t synnax_writer_options_set_channels(
    SynnaxWriterOptions options,
    const uint32_t *channels,
    uint64_t channel_count,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_options_set_start(
    SynnaxWriterOptions options,
    int64_t start,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_options_set_authorities(
    SynnaxWriterOptions options,
    const uint8_t *authorities,
    uint64_t authority_count,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_options_set_subject_name(
    SynnaxWriterOptions options,
    const char *subject_name,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_options_set_subject_group(
    SynnaxWriterOptions options,
    uint32_t subject_group,
    uint8_t *err
);

SYNNAX_EXPORT int32_t
synnax_writer_options_set_mode(SynnaxWriterOptions options, int32_t mode, uint8_t *err);

SYNNAX_EXPORT int32_t synnax_writer_options_set_err_on_unauthorized(
    SynnaxWriterOptions options,
    int32_t err_on_unauthorized,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_options_set_auto_commit(
    SynnaxWriterOptions options,
    int32_t auto_commit,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_options_set_auto_index_persist_interval(
    SynnaxWriterOptions options,
    int64_t auto_index_persist_interval,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_options_set_time_groups(
    SynnaxWriterOptions options,
    const uint32_t *channels,
    const uint32_t *group_sizes,
    uint64_t group_count,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_options_set_time_of(
    SynnaxWriterOptions options,
    uint32_t time_of,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_options_set_arrival_timed(
    SynnaxWriterOptions options,
    int32_t arrival_timed,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_open(
    SynnaxClient client,
    SynnaxWriterOptions options,
    SynnaxWriter *out_writer,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_write(
    SynnaxWriter writer,
    uint32_t group,
    const int64_t *timestamps,
    const uint32_t *channels,
    uint64_t channel_count,
    const void *data,
    uint64_t data_size,
    uint64_t sample_count,
    const char *data_type,
    uint8_t *err
);

SYNNAX_EXPORT int32_t synnax_writer_write_strings(
    SynnaxWriter writer,
    uint32_t group,
    const int64_t *timestamps,
    const uint32_t *channels,
    uint64_t channel_count,
    const void *data,
    uint64_t data_size,
    uint64_t sample_count,
    uint8_t *err
);

SYNNAX_EXPORT int32_t
synnax_writer_commit(SynnaxWriter writer, int64_t *out_end_ts, uint8_t *err);

SYNNAX_EXPORT int32_t synnax_writer_close(SynnaxWriter writer, uint8_t *err);

#ifdef __cplusplus
}
#endif
