// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { DigitalChannel } from "@/feature/ni/task/types";

export const getDigitalChannelDeviceKey = ({ line, port }: DigitalChannel) =>
  `${port}l${line}`;

/** Keys the line of a channel among the lines of every device in its task. */
export const getDigitalChannelTaskKey = (channel: DigitalChannel) =>
  `${channel.device}/${getDigitalChannelDeviceKey(channel)}`;
