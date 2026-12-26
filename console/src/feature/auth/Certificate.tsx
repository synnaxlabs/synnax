// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/auth/Certificate.css";

import { type connection, installation } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Trust } from "@/platform/trust";
import { Session } from "@/session";

export interface QuestionProps {
  core: Pick<Session.Core.Core, "key">;
  /** The SHA-256 of the CA certificate that the Core sent. */
  ca: string;
}

/** Asks a person to compare the code of the CA of a Core, and then trusts the CA. */
export const Question = ({ core, ca }: QuestionProps): ReactElement => {
  const dispatch = Session.useDispatch();
  const handleAccept = (): void => {
    dispatch(Session.Core.acceptCertificate({ key: core.key, ca }));
  };
  return (
    <>
      <Text.Text level="h5" weight={500}>
        Compare the certificate code
      </Text.Text>
      <Text.Text level="h3" color={11} className={CSS.BE("certificate", "code")}>
        {installation.certificateCode(ca)}
      </Text.Text>
      <Text.Text flow level="p" color={9} className={CSS.BE("certificate", "text")}>
        The Synnax Core window on the computer of the Core shows its code. On a computer
        with no such window, <Text.Code>synnax cert code</Text.Code> prints it.
      </Text.Text>
      <Button.Button
        variant="filled"
        size="large"
        full="x"
        justify="center"
        onClick={handleAccept}
      >
        The codes match
      </Button.Button>
      <Text.Text level="small" color={9} className={CSS.BE("certificate", "text")}>
        If the codes differ, do not continue: another computer may answer in place of
        the Core.
      </Text.Text>
    </>
  );
};

interface ProblemProps {
  core: Session.Core.Core;
  status: connection.ErrorStatus;
  pending: boolean;
  onRetry: () => void;
}

/** Says why the Console does not connect to a Core with the certificate that it has. */
const Problem = ({ core, status, pending, onRetry }: ProblemProps): ReactElement => {
  const openConnect = Core.useConnectModal();
  return (
    <>
      <Text.Text level="h5" status="error" className={CSS.BE("certificate", "text")}>
        <Status.Indicator variant="error" />
        {status.message}
      </Text.Text>
      <Text.Text level="p" color={9} className={CSS.BE("certificate", "text")}>
        {status.description}
      </Text.Text>
      <Button.Button
        variant="filled"
        size="large"
        full="x"
        justify="center"
        status={pending ? "loading" : undefined}
        onClick={onRetry}
      >
        <Icon.Refresh />
        Try again
      </Button.Button>
      <Button.Button
        variant="outlined"
        size="large"
        full="x"
        justify="center"
        onClick={() => openConnect({ coreKey: core.key })}
      >
        <Icon.Edit />
        Edit connection
      </Button.Button>
    </>
  );
};

export interface CertificateProps extends Trust.Read {
  core: Session.Core.Core;
}

/**
 * Stands in for the login of a Core that the Console does not trust yet, so no password
 * can be typed for it. Renders nothing for a trusted certificate.
 */
export const Certificate = ({
  core,
  certificate,
  pending,
  retry,
}: CertificateProps): ReactElement | null => {
  const status = Trust.statusOf(core, certificate);
  if (certificate == null || status == null) return null;
  return (
    <Flex.Box y align="center" gap="large" full="x" className={CSS.B("certificate")}>
      {certificate.state === "unknown" ? (
        <Question core={core} ca={certificate.ca} />
      ) : (
        <Problem core={core} status={status} pending={pending} onRetry={retry} />
      )}
    </Flex.Box>
  );
};
