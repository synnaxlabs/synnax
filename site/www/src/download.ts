// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** Picks the installer for the visitor's computer. */
export const DOWNLOAD_URL = "https://docs.synnaxlabs.com/releases/desktop/download";

const params = Object.entries({
  subject: "Synnax Desktop download",
  body: `Open this link on your Mac or Windows computer:\n${DOWNLOAD_URL}`,
});

/** Starts an email with the download link, for phones, which cannot run Desktop. */
export const EMAIL_DOWNLOAD_URL = `mailto:?${params
  .map(([key, value]) => `${key}=${encodeURIComponent(value)}`)
  .join("&")}`;
