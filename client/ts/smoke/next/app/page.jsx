// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/client";

import { Check } from "./check";

// A server component, which Next.js renders at build time.
export default function Page() {
  return (
    <main>
      <p id="server">{TimeSpan.seconds(90).toString()}</p>
      <Check />
    </main>
  );
}
