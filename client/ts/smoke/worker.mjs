// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Runs smoke.mjs in a dedicated web worker with the variables that worker.html sends,
// and posts true or the error.
self.addEventListener("message", ({ data }) => {
  globalThis.smokeEnv = data;
  import("./smoke.mjs").then(
    () => self.postMessage(true),
    (err) => self.postMessage(String(err?.stack ?? err)),
  );
});
