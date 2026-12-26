// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";

const STREAM_VALUE_TYPE = telem.streamChannelValue({ channel: 0 }).type;

/**
 * Serves each channel a value, so a value cell shows text. A cell with no text draws
 * nothing.
 */
export class ValueFactory implements telem.Factory {
  type = "remote";

  create(spec: telem.Spec): telem.Telem | null {
    if (spec.type !== STREAM_VALUE_TYPE) return null;
    return telemTest.source<number>(1);
  }
}
