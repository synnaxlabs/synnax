// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement, SVGProps } from "react";

import { wrapSVGIcon } from "@/icon/Icon";

interface OffProps extends SVGProps<SVGSVGElement> {
  /** The edge and the hatching of the frozen part. */
  d: string;
}

// The Tabler freeze glyphs in the form of Tabler's off icons, which it lacks.
const Off = ({ d, ...props }: OffProps): ReactElement => (
  <svg
    viewBox="0 0 24 24"
    xmlns="http://www.w3.org/2000/svg"
    fill="none"
    stroke="currentColor"
    strokeWidth={2}
    strokeLinecap="round"
    strokeLinejoin="round"
    {...props}
  >
    <path d="M7 3h12a2 2 0 0 1 2 2v12m-.585 3.413a1.994 1.994 0 0 1 -1.415 .587h-14a2 2 0 0 1 -2 -2v-14c0 -.55 .223 -1.05 .583 -1.412" />
    <path d={d} />
    <path d="M3 3l18 18" />
  </svg>
);

export const FreezeRowOff = wrapSVGIcon(
  (props) => <Off {...props} d="M3 9h6m4 0h8M20 3.5l-5.5 5.5" />,
  "freeze-row-off",
);

export const FreezeColOff = wrapSVGIcon(
  (props) => <Off {...props} d="M9 3v2m0 4v12M9 15l-5 5M7.5 11l-4.5 4.5" />,
  "freeze-col-off",
);
