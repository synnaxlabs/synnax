// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Copies the license notice and the texts it names into the package in the current
// directory, at the paths the notice uses, so that `pnpm pack` puts them in the
// tarball. Each package that publishes to npm runs it as its `prepack` script.

import { cpSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const repo = join(dirname(fileURLToPath(import.meta.url)), "..");
for (const file of ["LICENSE", "licenses/BSL.txt", "licenses/APL.txt"])
  cpSync(join(repo, file), file);
