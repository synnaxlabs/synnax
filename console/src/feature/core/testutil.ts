// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, getByLabelText } from "@testing-library/react";

/** Hovers the connection half of the rendered Core.Badge to open its tooltip. */
export const hoverCoreBadge = (container: HTMLElement): void => {
  fireEvent.pointerOver(getByLabelText(container, "Core menu"), {
    pointerType: "mouse",
  });
};

/** Clicks the connection half of the rendered Core.Badge to open the Core menu. */
export const clickCoreBadge = (container: HTMLElement): void => {
  fireEvent.click(getByLabelText(container, "Core menu"));
};

/** Clicks the avatar of the rendered Core.Badge to open the account menu. */
export const clickAccountBadge = (container: HTMLElement): void => {
  fireEvent.click(getByLabelText(container, "Account menu"));
};
