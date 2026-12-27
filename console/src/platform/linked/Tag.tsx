// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Session } from "@/session";

/** Names the Core of the enclosing scope. Renders nothing while there is one Core. */
export const Tag = (): ReactElement | null => {
  const key = Session.Linked.useKey();
  if (Session.Linked.useOption() === "today") return null;
  return (
    <Text.Text level="small" color={9} className={CSS.B("core-tag")}>
      {Session.Linked.nameOf(key)}
    </Text.Text>
  );
};
