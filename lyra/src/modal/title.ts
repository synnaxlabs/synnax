// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@/context";

/** The id that a {@link Header} gives its title, so the title names the modal. */
export const [TitleContext, useTitleID] = context.create<string | undefined>({
  defaultValue: undefined,
  displayName: "Modal.TitleContext",
});
