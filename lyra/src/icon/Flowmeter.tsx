// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { wrapSVGIcon } from "@/icon/Icon";

/** Flowmeter is a meter body on a pipe, with the flow arrow cut through it. */
export const Flowmeter = wrapSVGIcon(
  (props) => (
    <svg viewBox="0 0 24 24" fill="currentColor" {...props}>
      <path d="M0.75 9.75h4v4.5h-4Z M19.25 9.75h4v4.5h-4Z" />
      <path
        fillRule="evenodd"
        d="M12 4.25a7.75 7.75 0 1 1 0 15.5a7.75 7.75 0 1 1 0-15.5Z M7 10.6h5V7.5L17.25 12L12 16.5v-3.1H7Z"
      />
    </svg>
  ),
  "flowmeter",
);
