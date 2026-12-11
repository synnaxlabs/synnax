// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@/channel";
import { framer } from "@/framer";

// These live apart from the package entry, which a bundler always runs. A read of a
// namespace member there would keep the whole module in every bundle.
export const Channel = channel.Channel;
export type Channel = channel.Channel;
export const isCalculated = channel.isCalculated;
export const Frame = framer.Frame;
export type Frame = framer.Frame;
