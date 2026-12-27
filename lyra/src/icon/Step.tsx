// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { wrapSVGIcon } from "@/icon/Icon";

/** One frame of a video ahead. */
export const StepForward = wrapSVGIcon(
  (props) => (
    <svg
      viewBox="0 0 24 24"
      xmlns="http://www.w3.org/2000/svg"
      fill="currentColor"
      {...props}
    >
      <path d="M4 5h3v14H4z" />
      <path d="M10 5v14l11-7z" />
    </svg>
  ),
  "step-forward",
);

/** One frame of a video back. */
export const StepBack = wrapSVGIcon(
  (props) => (
    <svg
      viewBox="0 0 24 24"
      xmlns="http://www.w3.org/2000/svg"
      fill="currentColor"
      {...props}
    >
      <path d="M20 5h-3v14h3z" />
      <path d="M14 5v14L3 12z" />
    </svg>
  ),
  "step-back",
);
