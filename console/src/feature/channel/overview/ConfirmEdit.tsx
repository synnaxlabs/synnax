// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { Arc } from "@synnaxlabs/pluto";
import type { ReactElement, ReactNode } from "react";

import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";

const FAILED_NOTE =
  " Synnax could not find the automations, calculations, and tasks that change.";

export interface ConfirmEditProps {
  /** What the edit does to the samples and to the programs in general. */
  note: ReactNode;
  /** The line above the programs that the edit affects. */
  title: string;
  /** The edit to check. Null when it affects no program. */
  query: Arc.AffectedProgramsQuery | null;
  /** The label of the button that saves the edit. */
  label: string;
  saving: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}

/** What an edit of a channel changes, and the button that saves it. */
export const ConfirmEdit = ({
  note,
  title,
  query,
  label,
  saving,
  onConfirm,
  onCancel,
}: ConfirmEditProps): ReactElement => {
  const { data, variant } = Arc.useResultAffectedPrograms(query);
  const { programs = [], hidden = 0 } = data ?? {};
  const affected = programs.length > 0 || hidden > 0;
  return (
    <>
      <Text.Text level="small" color={9} className={CSS.BE("channel-overview", "note")}>
        {note}
        {variant === "error" && FAILED_NOTE}
        {affected && ` ${title}`}
      </Text.Text>
      {affected && (
        <div className={CSS.BE("channel-overview", "programs")}>
          <Channel.AffectedPrograms programs={programs} hidden={hidden} />
        </div>
      )}
      <Flex.Box x gap="small" className={CSS.BE("channel-overview", "confirm")}>
        <Button.Button variant="outlined" onClick={onCancel}>
          Cancel
        </Button.Button>
        <Button.Button
          variant="filled"
          disabled={saving || variant === "loading"}
          onClick={onConfirm}
        >
          {label}
        </Button.Button>
      </Flex.Box>
    </>
  );
};
