// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";

/**
 * How long this Core has to say whether a new link connects. It gives up on the other
 * Core after 10 seconds, so a longer silence is its own.
 */
export const ANSWER_LIMIT = TimeSpan.seconds(20);
