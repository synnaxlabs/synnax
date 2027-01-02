// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/project/GlobalMark.css";

import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { type Member, useDocument } from "@/project/document";

export interface GlobalMarkProps {
  record: Member;
}

/**
 * Says "Global" at the end of a picker's item for a global record, when the document
 * around the picker is in a project. Every item is global in the picker of a global
 * document, so none says it there.
 */
export const GlobalMark = ({ record }: GlobalMarkProps): ReactElement | null => {
  const document = useDocument();
  if (document == null || record.project != null) return null;
  return (
    <Text.Text el="span" level="small" color={9} className={CSS.B("global-mark")}>
      Global
    </Text.Text>
  );
};
