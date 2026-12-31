// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/// <reference types="astro/client" />
/// <reference path="../.astro/types.d.ts" />

/** The docs version of the build, resolved at build time from `DOCS_VERSION`. */
declare const __DOCS_VERSION__: import("@/util/version").Version | null;

/** The routes of each older version's site by its origin, read at build time. */
declare const __DOCS_OLDER_ROUTES__: Record<string, string[]>;

declare namespace App {
  interface Locals {
    releases: import("@/util/releases").Releases;
  }
}
