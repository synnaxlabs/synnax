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
import type { PropsWithChildren, ReactElement, SubmitEvent } from "react";

export interface FieldsProps extends PropsWithChildren {
  /** onSubmit runs on Enter in a field, or on a click of a `type="submit"` button. */
  onSubmit: () => void;
  /** disabled skips onSubmit, as while the last submit is still loading. */
  disabled?: boolean;
}

/** Fields holds an auth page's fields and its submit button, so Enter submits. */
export const Fields = ({
  onSubmit,
  disabled = false,
  children,
}: FieldsProps): ReactElement => {
  const handleSubmit = (e: SubmitEvent<HTMLFormElement>): void => {
    e.preventDefault();
    if (!disabled) onSubmit();
  };
  return (
    <Flex.Box el="form" y gap="medium" onSubmit={handleSubmit}>
      {children}
    </Flex.Box>
  );
};

export interface SubmitProps extends PropsWithChildren {
  /** loading shows the button as busy while the submit runs. */
  loading: boolean;
  disabled?: boolean;
}

/** Submit is the full-width button that submits an auth page's {@link Fields}. */
export const Submit = ({ loading, disabled, children }: SubmitProps): ReactElement => (
  <Button.Button
    type="submit"
    variant="filled"
    size="large"
    full="x"
    justify="center"
    disabled={disabled}
    status={loading ? "loading" : undefined}
  >
    {children}
  </Button.Button>
);
