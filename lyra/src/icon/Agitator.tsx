// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { wrapSVGIcon } from "@/icon/Icon";

/** Agitator is a motor on a shaft that turns a two-blade impeller. */
export const Agitator = wrapSVGIcon(
  (props) => (
    <svg viewBox="0 0 24 24" fill="currentColor" {...props}>
      <path d="M8 1.25h8a1 1 0 0 1 1 1v4.25a1 1 0 0 1-1 1H8a1 1 0 0 1-1-1V2.25a1 1 0 0 1 1-1Z" />
      <path d="M10.75 7.5h2.5v9h-2.5Z" />
      <path d="M12 17C8.5 13.25 3.75 13 1.75 15.25C2.5 19 8 20.25 12 17Z M12 17C15.5 13.25 20.25 13 22.25 15.25C21.5 19 16 20.25 12 17Z" />
    </svg>
  ),
  "agitator",
);
