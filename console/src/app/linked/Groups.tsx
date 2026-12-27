// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type PropsWithChildren, type ReactElement, useState } from "react";

import { CSS } from "@/platform/css";
import { Session } from "@/session";

/** The part of a toolbar that shows one Core under a heading that names it. */
export const Group = ({ children }: PropsWithChildren): ReactElement => {
  const [open, onOpenChange] = useState(true);
  return (
    <Session.Linked.GroupContext value={{ open, onOpenChange }}>
      <div
        className={CSS.cls(
          CSS.BE("core-groups", "content"),
          !open && CSS.BEM("core-groups", "content", "closed"),
        )}
      >
        {children}
      </div>
    </Session.Linked.GroupContext>
  );
};
