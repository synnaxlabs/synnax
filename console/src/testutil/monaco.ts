// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * How long a spec waits for Monaco. The first Monaco render of a page loads its whole
 * runtime, which takes about 10 s in WebKit on a CI runner.
 */
export const MONACO_TIMEOUT = 60_000;
