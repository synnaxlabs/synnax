// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/auth/Login.css";

import {
  type auth,
  AuthError,
  type connection,
  ExpiredTokenError,
  InvalidCredentialsError,
  InvalidTokenError,
  MissingCredentialsError,
  PasswordExistsError,
  RepeatedUsernameError,
  SessionEndedError,
  user,
  ValidationError,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import type { CSS as PCSS } from "@synnaxlabs/lyra/css";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Note } from "@synnaxlabs/lyra/note";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Credential, Synnax } from "@synnaxlabs/pluto";
import { deep, errors } from "@synnaxlabs/x";
import {
  type ReactElement,
  type RefObject,
  type SubmitEvent,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import * as z from "zod";

import { Shell } from "@/feature/shell";
import { Core } from "@/platform/core";
import { OIDC } from "@/platform/credential/oidc";
import { CSS } from "@/platform/css";
import { Shell as PlatformShell } from "@/platform/shell";
import { Session } from "@/session";

const path = deep.path<z.infer<typeof credentialsZ>>();

type Step = "cores" | "login";

const credentialsZ = z.object({
  username: z.string().min(1, "Username is required"),
  password: z.string().min(1, "Password is required"),
});

const USERNAME_INPUT_PROPS: Partial<Input.TextProps> = {
  autoFocus: true,
  size: "large",
};

const PASSWORD_INPUT_PROPS: Partial<Input.TextProps> = {
  type: "password",
  size: "large",
};

interface Notice {
  variant: "error" | "warning";
  message: string;
}

/**
 * Says why the Core refused a login, or undefined when no login failed. An ended
 * session is a warning, as no attempt of the user failed.
 */
const noticeOf = (status: connection.Status): Notice | undefined => {
  if (status.variant !== "error" || status.details.reason !== "auth") return undefined;
  const { error } = status.details;
  if (error == null || MissingCredentialsError.matches(error)) return undefined;
  if (InvalidCredentialsError.matches(error))
    return { variant: "error", message: "Incorrect username or password." };
  if (
    InvalidTokenError.matches(error) ||
    ExpiredTokenError.matches(error) ||
    SessionEndedError.matches(error)
  )
    return { variant: "warning", message: "Your session ended. Log in again." };
  return { variant: "error", message: error.message };
};

const fromCore = (error: unknown): boolean =>
  AuthError.matches(error) || ValidationError.matches(error);

// A redeem refused by the Core carries the Core's error, as itself or as its cause.
const refused = (error: unknown): boolean =>
  fromCore(error) || (error instanceof Error && fromCore(error.cause));

const refusalMessage = (error: unknown): string => {
  if (RepeatedUsernameError.matches(error))
    return "This username is taken. Choose another one.";
  if (PasswordExistsError.matches(error))
    return "This user already has a password. Log in with it instead.";
  return errors.fromUnknown(error).message;
};

const FAILURE_MESSAGES: Record<Core.Purpose, string> = {
  login: "Failed to log in",
  link: "Failed to link account",
  invite: "Failed to redeem invite code",
};

interface Fit {
  formRef: RefObject<HTMLDivElement | null>;
  contentRef: RefObject<HTMLDivElement | null>;
  /** The content's height in pixels. */
  height: number;
  /** Whether the content is taller than the form can grow. */
  scrolls: boolean;
  /** Whether a change of height animates. */
  animated: boolean;
}

/**
 * Measures the login content before each step paints, and again on each resize. The
 * first height applies at once, so the first frame has no scrollbar.
 */
const useFit = (step: Step): Fit => {
  const formRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState(0);
  const [scrolls, setScrolls] = useState(false);
  const [animated, setAnimated] = useState(false);
  useLayoutEffect(() => {
    const form = formRef.current;
    const content = contentRef.current;
    if (form == null || content == null) return;
    const measure = (): void => {
      const { paddingTop, paddingBottom, maxHeight } = getComputedStyle(form);
      const next = content.getBoundingClientRect().height;
      const padding = parseFloat(paddingTop) + parseFloat(paddingBottom);
      setHeight(next);
      setScrolls(next + padding > parseFloat(maxHeight));
    };
    measure();
    // the form resizes with the window, which moves its largest height
    const observer = new ResizeObserver(measure);
    observer.observe(content);
    observer.observe(form);
    return () => observer.disconnect();
  }, [step]);
  useEffect(() => {
    // the second frame, so the first one computes the first height without motion
    let frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(() => setAnimated(true));
    });
    return () => cancelAnimationFrame(frame);
  }, []);
  return { formRef, contentRef, height, scrolls, animated };
};

type ProviderCore = Parameters<typeof Core.logInDesktop>[0];

const assertAddressKept = (core: ProviderCore, current?: ProviderCore): void => {
  if (
    current?.host !== core.host ||
    current.port !== core.port ||
    current.insecure !== core.insecure
  )
    throw new Error(
      "The Core was removed or its address changed during the login. Log in again.",
    );
};

/**
 * Finishes a provider redirect, before any guard chooses between the login surface and
 * a session the browser already holds. A login replaces the session. A link keeps it,
 * and waits for the client to link the account to the logged-in user. An invite
 * replaces the session once the Core accepts the code.
 */
export const useCompleteBrowserLogin = (): void => {
  const client = Synnax.use();
  const cores = Session.Core.useSelectMany();
  const selected = Session.Core.useSelectSelectedKey();
  const servingCore = Core.detectConnection();
  const dispatch = Session.useDispatch();
  const store = Session.useStore();
  const handleError = Status.useErrorHandler();
  const addStatus = Status.useAdder();
  const reportUnfinished = Core.useReportUnfinished();
  // a link waits here until the client connects
  const pendingLink = useRef<Core.CompletedLogin>(undefined);
  const link = Credential.OIDC.useLink();
  const refreshLinks = Credential.OIDC.useRefresh();
  useEffect(() => {
    const purpose = Core.pendingPurpose();
    const section = Core.pendingSection();
    if (section != null)
      dispatch(Session.Nav.selectSection({ page: "settings", section }));
    handleError(
      () => {
        let completed: Core.CompletedLogin | undefined;
        try {
          completed = Core.completeBrowserLogin();
        } catch (e) {
          reportUnfinished(
            e,
            purpose === "link" ? "Link not finished" : "Login not finished",
          );
          return;
        }
        if (completed == null) return;
        if (completed.purpose === "link") {
          if (completed.core !== selected)
            throw new Error(
              "The Console left the Core that started the link. Log in and try again.",
            );
          pendingLink.current = completed;
          return;
        }
        const saved = cores.find((c) => c.key === completed.core);
        const core = saved ?? servingCore;
        if (core == null) return;
        const { invite, credentials } = completed;
        const cleared = {
          username: "",
          password: "",
          oidc: undefined,
          token: undefined,
        };
        if (invite == null) {
          dispatch(Session.Core.set({ ...core, ...cleared, oidc: credentials }));
          dispatch(Session.Core.select(core.key));
          return;
        }
        handleError(async () => {
          const cookie = Core.servesPage(core, window.location.origin);
          const token = await Core.redeemInvite(core, invite, credentials, cookie);
          const current = Session.Core.selectState(store.getState(), core.key);
          // a serving Core has no record until this login makes one
          if (saved != null) assertAddressKept(saved, current);
          dispatch(
            Session.Core.set({
              ...(current ?? core),
              ...cleared,
              token: cookie ? undefined : token,
              lastLogin: Date.now(),
            }),
          );
          dispatch(Session.Core.select(core.key));
        }, FAILURE_MESSAGES.invite);
      },
      FAILURE_MESSAGES[purpose ?? "login"],
    );
  }, []);
  useEffect(() => {
    const pending = pendingLink.current;
    if (pending == null || client == null) return;
    pendingLink.current = undefined;
    handleError(async () => {
      // the session cookie is shared, so another tab can change the user mid-redirect
      await client.auth.sessions.retrieve();
      const subject = client.auth.subject;
      if (subject == null || subject.key !== pending.subject)
        throw new Error("Another user logged in during the link. Please try again.");
      const { provider } = pending.credentials;
      if (await link.updateAsync(pending.credentials)) {
        // the Settings card may have read the accounts before the link landed
        refreshLinks({ subject: user.resourceID(subject.key) });
        addStatus({
          variant: "success",
          name: provider,
          message: "Linked account",
        });
      }
    }, "Failed to link account");
  }, [client]);
};

const startProviderLogin = async (
  core: ProviderCore,
  login: auth.OIDCLogin,
  invite: string | undefined,
  signal: AbortSignal,
): Promise<void> => {
  if (Session.Runtime.ENGINE === "tauri")
    await Core.logInDesktop(core, login, invite, signal);
  else if (invite == null) await Core.beginBrowserLogin(core.key, login);
  else await Core.beginBrowserInvite(core.key, login, invite);
};

interface ProvidersFailureProps {
  error: Error;
  pending: boolean;
  onRetry: () => void;
}

/** Says why the login providers did not load, and offers to read them again. */
const ProvidersFailure = ({
  error,
  pending,
  onRetry,
}: ProvidersFailureProps): ReactElement => (
  <Flex.Box y align="center" gap="small" full="x">
    <Text.Text level="h4" status="error">
      <Status.Indicator variant="error" />
      Failed to retrieve the login providers
    </Text.Text>
    <Text.Text level="p" color={9} style={{ textAlign: "center" }}>
      {error.message}
    </Text.Text>
    <Button.Button
      onClick={onRetry}
      status={pending ? "loading" : undefined}
      variant="outlined"
      size="large"
      full="x"
      justify="center"
    >
      <Icon.Refresh />
      Try again
    </Button.Button>
  </Flex.Box>
);

/**
 * Full-screen login surface. Serves both initial login and credential re-entry after
 * the active Core rejects auth. Each submit is a new login, with a new client.
 */
export const Login = (): ReactElement => {
  const status = Synnax.useConnectionStatus();
  // a refused redeem never reaches the client, so the form holds its reason
  const [redeemRefusal, setRedeemRefusal] = useState<string | null>(null);
  const servingCore = Core.detectConnection();
  const cores = Session.Core.useSelectMany();
  const activeKey = Session.Core.useSelectSelectedKey();
  const linked = Session.Link.useSelectInvite();
  const [selectedKey, setSelectedKey] = useState<string | undefined>(
    linked?.core ?? activeKey,
  );
  const selectedCore = Session.Core.useSelectState(selectedKey);
  const dispatch = Session.useDispatch();
  const store = Session.useStore();
  const [step, setStep] = useState<Step>(() =>
    servingCore != null || activeKey != null || linked != null ? "login" : "cores",
  );
  const target = servingCore ?? selectedCore;
  // leaving the form ends the attempt the status reports on
  const [left, setLeft] = useState(false);
  // A page that a Core serves reaches it through the browser, never the proxy.
  const proxyReason = Session.Core.proxyReasonOf(
    servingCore == null ? selectedCore?.cnsa2 : undefined,
  );
  const { password: passwordAccepted, oidc: oidcAccepted } =
    Core.useAcceptedMethods(target);
  const {
    providers: loadedProviders,
    error: providersError,
    pending: providersPending,
    retry: retryProviders,
  } = Core.useProviders(target, oidcAccepted);
  const loginNotice: Notice | undefined =
    redeemRefusal != null
      ? { variant: "error", message: redeemRefusal }
      : left
        ? undefined
        : noticeOf(status);
  const passwordFormRef = useRef<HTMLFormElement>(null);
  const {
    formRef,
    contentRef,
    height: contentHeight,
    scrolls,
    animated,
  } = useFit(step);
  const frameStyle: PCSS.VarProperties = {
    "--console-login-content-height": `${contentHeight}px`,
  };
  const providersRef = useRef<HTMLDivElement>(null);
  // a retry that succeeds unmounts the focused Try again button
  const retried = useRef(false);
  const handleRetry = (): void => {
    retried.current = true;
    retryProviders();
  };
  useEffect(() => {
    if (!retried.current || providersPending || providersError != null) return;
    retried.current = false;
    // a person who moved focus while the retry ran keeps it
    const active = document.activeElement;
    if (active != null && active !== document.body) return;
    const next = passwordAccepted
      ? passwordFormRef.current?.querySelector("input")
      : providersRef.current?.querySelector("button");
    next?.focus();
  }, [providersPending, providersError]);
  // with no password form, no login can start until the providers load
  const providersFailure =
    providersError != null && (loginNotice == null || !passwordAccepted) ? (
      <ProvidersFailure
        error={providersError}
        pending={providersPending}
        onRetry={handleRetry}
      />
    ) : undefined;
  const providersFailed = providersFailure != null;
  const notice = providersFailed ? undefined : loginNotice;
  const providers = loadedProviders ?? [];
  // a provider list that is still loading, or failed to load, says nothing yet
  const noLogin = !passwordAccepted && (!oidcAccepted || loadedProviders?.length === 0);
  const handleError = Status.useErrorHandler();
  const addStatus = Status.useAdder();
  const providersShown = providers.length > 0 && window.isSecureContext;
  // The field stays while the providers load, so a code typed meanwhile is kept. A
  // linked invite keeps its field, so the person can cancel it on any Core.
  const providersUsable =
    oidcAccepted &&
    window.isSecureContext &&
    providersError == null &&
    loadedProviders?.length !== 0;
  const inviteOffered = passwordAccepted || providersUsable || linked != null;
  const reportUnfinished = Core.useReportUnfinished();
  // A newer provider login replaces an older one, which then ends unreported. Leaving
  // the login surface ends one too, before it can save a token over an open session.
  const attempts = useRef(0);
  const unfinished = useRef<AbortController | null>(null);
  const endProviderLogin = (): void => {
    attempts.current++;
    unfinished.current?.abort();
    unfinished.current = null;
  };
  const [inviteRevealed, setInviteRevealed] = useState(linked != null);
  // a failed provider read can withdraw the offer of a revealed field
  const inviteShown = inviteOffered && inviteRevealed;
  const [inviteCode, setInviteCode] = useState(linked?.code ?? "");
  const [redeeming, setRedeeming] = useState(false);
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      endProviderLogin();
    };
  }, []);

  const handleProvider = (login: auth.OIDCLogin): void => {
    setRedeemRefusal(null);
    const core = servingCore ?? selectedCore;
    if (core == null) return;
    endProviderLogin();
    const attempt = attempts.current;
    const controller = new AbortController();
    unfinished.current = controller;
    const trimmed = inviteCode.trim();
    const invite = trimmed === "" ? undefined : trimmed;
    handleError(
      async () => {
        let failure: Error | undefined;
        try {
          await startProviderLogin(core, login, invite, controller.signal);
        } catch (e) {
          failure = errors.fromUnknown(e);
        }
        if (attempt !== attempts.current) return;
        if (failure != null) {
          reportUnfinished(failure, "Login not finished");
          return;
        }
        if (Session.Runtime.ENGINE !== "tauri") return;
        const current = Session.Core.selectState(store.getState(), core.key);
        // the token is saved under the address the login started with
        assertAddressKept(core, current);
        // a user who left the login surface has moved on
        if (!mounted.current) return;
        setLeft(false);
        dispatch(Session.Core.recordLogin({ key: core.key, at: Date.now() }));
        dispatch(Session.Link.clearInvite());
      },
      invite == null
        ? `Failed to log in with ${OIDC.display(login).label}`
        : FAILURE_MESSAGES.invite,
    );
  };

  const methods = Form.use<typeof credentialsZ>({
    schema: credentialsZ,
    values: { username: selectedCore?.username ?? "", password: "" },
  });

  const redeemWithPassword = (
    core: Core.ConnectionParams,
    invite: string,
    credentials: z.infer<typeof credentialsZ>,
  ): void => {
    // a provider login still waiting would otherwise finish over this one
    endProviderLogin();
    setRedeeming(true);
    handleError(async () => {
      const cookie = Core.servesPage(core, window.location.origin);
      let token: string;
      try {
        token = await Core.redeemInviteWithPassword(core, invite, credentials, cookie);
      } catch (e) {
        if (!mounted.current) return;
        setRedeeming(false);
        // the Core used up the invite, so only a password login is left
        if (Core.UnsavedSessionError.matches(e)) {
          setInviteRevealed(false);
          setInviteCode("");
          dispatch(Session.Link.clearInvite());
          addStatus({
            variant: "error",
            message: "Failed to save session",
            description: `Your username and password work now. Log in with them. ${errors.fromUnknown(e).message}`,
          });
          return;
        }
        if (!refused(e)) throw errors.fromUnknown(e);
        setRedeemRefusal(refusalMessage(e));
        return;
      }
      // a person who left the login surface has moved on
      if (!mounted.current) return;
      setRedeeming(false);
      const current = Session.Core.selectState(store.getState(), core.key);
      // a serving Core has no record until this login makes one
      if (servingCore == null) assertAddressKept(core, current);
      if (Session.Runtime.ENGINE === "tauri")
        dispatch(Session.Core.recordLogin({ key: core.key, at: Date.now() }));
      else {
        dispatch(
          Session.Core.set({
            ...(current ?? core),
            username: "",
            password: "",
            oidc: undefined,
            token: cookie ? undefined : token,
            lastLogin: Date.now(),
          }),
        );
        dispatch(Session.Core.select(core.key));
      }
      dispatch(Session.Link.clearInvite());
    }, FAILURE_MESSAGES.invite);
  };

  const trimmedInvite = inviteRevealed ? inviteCode.trim() : "";
  const submitDisabled = redeeming || (inviteRevealed && trimmedInvite === "");

  const handleSubmit = (e: SubmitEvent<HTMLFormElement>): void => {
    e.preventDefault();
    // a disabled submit button still submits its form
    if (submitDisabled) return;
    setRedeemRefusal(null);
    const coreToConnect = servingCore ?? selectedCore;
    if (!methods.validate() || coreToConnect == null) return;
    const credentials = methods.value();
    setLeft(false);
    if (inviteRevealed) {
      redeemWithPassword(coreToConnect, trimmedInvite, credentials);
      return;
    }
    const { key } = coreToConnect;
    dispatch(
      Session.Core.set({
        ...coreToConnect,
        ...credentials,
        oidc: undefined,
        lastLogin: Date.now(),
        token: undefined,
      }),
    );
    dispatch(Session.Core.select(key));
    dispatch(Session.Link.clearInvite());
  };

  const handleSelectedCoreChange = (key?: string) => {
    if (key == null) return;
    setRedeemRefusal(null);
    const next = cores.find((c) => c.key === key);
    if (next == null) return;
    methods.reset({ username: next.username ?? "", password: "" });
    endProviderLogin();
    setInviteRevealed(false);
    setInviteCode("");
    dispatch(Session.Link.clearInvite());
    setSelectedKey(key);
    setStep("login");
  };

  const handleCancelInvite = (): void => {
    setRedeemRefusal(null);
    endProviderLogin();
    setInviteRevealed(false);
    setInviteCode("");
    dispatch(Session.Link.clearInvite());
  };

  // An invite goes back to the login. The login goes back to the Core list, and ends a
  // provider login still waiting, so it cannot open a session the person left.
  const handleBack = (): void => {
    if (inviteShown) {
      handleCancelInvite();
      return;
    }
    endProviderLogin();
    setLeft(true);
    setStep("cores");
  };

  const note = (
    <Note.Note
      variant={proxyReason != null ? "error" : (notice?.variant ?? "error")}
      full="x"
      className={CSS.cls(
        CSS.BE("login", "error"),
        notice == null && proxyReason == null && CSS.M("ghost"),
      )}
    >
      <Text.Text level="small" flow>
        {proxyReason != null ? (
          <Core.ProxyReason parts={proxyReason} />
        ) : (
          (notice?.message ?? "\u00a0")
        )}
      </Text.Text>
    </Note.Note>
  );
  return (
    <Shell.Frame
      className={CSS.cls(
        CSS.B("login"),
        CSS.M(`step-${step}`),
        !animated && CSS.M("still"),
      )}
      style={frameStyle}
      connection={step === "login" ? target : undefined}
    >
      {step === "cores" ? (
        <Core.List
          className={CSS.BE("shell", "list")}
          value={undefined}
          onChange={handleSelectedCoreChange}
        />
      ) : (
        <Flex.Box
          ref={formRef}
          y
          className={CSS.cls(CSS.BE("login", "form"), scrolls && CSS.M("scrolls"))}
          grow
        >
          {/* a Core that serves the page has no Core list to go back to */}
          {(servingCore == null || inviteShown) && (
            <Button.Button
              variant="text"
              className={CSS.BE("login", "back")}
              disabled={redeeming}
              onClick={handleBack}
            >
              <Icon.Arrow.Left />
            </Button.Button>
          )}
          <Form.Form<typeof credentialsZ> {...methods}>
            <Flex.Box
              ref={contentRef}
              y
              align="center"
              gap="huge"
              className={CSS.BE("login", "content")}
            >
              <PlatformShell.Mark />
              <Flex.Box y align="center" gap="medium" full="x">
                {inviteShown && (
                  <Input.Item label="Invite code" full="x" padHelpText>
                    {linked == null ? (
                      <Input.Text
                        value={inviteCode}
                        onChange={setInviteCode}
                        size="large"
                        full="x"
                        autoFocus
                      />
                    ) : (
                      <Input.Text
                        value={linked.code}
                        onChange={() => {}}
                        size="large"
                        full="x"
                        area
                        readOnly
                        className={CSS.BE("login", "invite")}
                      />
                    )}
                  </Input.Item>
                )}
                {passwordAccepted ? (
                  // A form, so Enter in either field logs in.
                  <Flex.Box
                    el="form"
                    ref={passwordFormRef}
                    y
                    align="center"
                    gap="medium"
                    full="x"
                    onSubmit={handleSubmit}
                  >
                    {inviteRevealed && (
                      <Text.Text level="p" color={9}>
                        Choose a username and password
                      </Text.Text>
                    )}
                    <Flex.Box y full="x" empty>
                      <Form.TextField
                        path={path.username}
                        required={false}
                        inputProps={USERNAME_INPUT_PROPS}
                      />
                      <Form.TextField
                        path={path.password}
                        required={false}
                        inputProps={PASSWORD_INPUT_PROPS}
                      />
                    </Flex.Box>
                    <Button.Button
                      type="submit"
                      disabled={submitDisabled}
                      variant="filled"
                      size="large"
                      full="x"
                      justify="center"
                    >
                      {inviteRevealed ? "Redeem invite" : "Log in"}
                      <Icon.Arrow.Right />
                    </Button.Button>
                  </Flex.Box>
                ) : (
                  (providersFailure ??
                  (noLogin && (
                    <Flex.Box y align="center" gap="small">
                      <Text.Text level="h4" status="warning">
                        <Status.Indicator variant="warning" />
                        No way to log in
                      </Text.Text>
                      <Text.Text level="p" color={9} style={{ textAlign: "center" }}>
                        This Core accepts neither a password nor a provider login. Ask
                        an administrator to turn on password login or to add a provider.
                      </Text.Text>
                    </Flex.Box>
                  )))
                )}
                {passwordAccepted && providers.length > 0 && (
                  <Flex.Box x align="center" gap="small" full="x">
                    <Divider.Divider x grow />
                    <Text.Text level="small" color={8}>
                      or
                    </Text.Text>
                    <Divider.Divider x grow />
                  </Flex.Box>
                )}
                {providers.length > 0 && !window.isSecureContext && (
                  <Status.Summary
                    variant="warning"
                    message="Provider login needs HTTPS"
                    description="The browser can only log in through a provider on a page served over HTTPS. Open the Console over HTTPS, or use the desktop Console."
                  />
                )}
                {providersShown && (
                  <Flex.Box
                    ref={providersRef}
                    y
                    gap="small"
                    full="x"
                    className={CSS.BE("login", "providers")}
                  >
                    <Icon.Colored>
                      {providers.map((login) => {
                        const { label, icon } = OIDC.display(login);
                        return (
                          <Button.Button
                            key={login.provider}
                            onClick={() => handleProvider(login)}
                            disabled={redeeming}
                            variant="outlined"
                            size="large"
                            full="x"
                            justify="center"
                          >
                            {icon}
                            Log in with {label}
                          </Button.Button>
                        );
                      })}
                    </Icon.Colored>
                  </Flex.Box>
                )}
                {inviteOffered && !inviteRevealed && (
                  <Button.Button
                    variant="text"
                    size="large"
                    full="x"
                    justify="center"
                    onClick={() => setInviteRevealed(true)}
                  >
                    I have an invite code
                  </Button.Button>
                )}
                {passwordAccepted && providersFailure != null ? providersFailure : note}
              </Flex.Box>
            </Flex.Box>
          </Form.Form>
        </Flex.Box>
      )}
    </Shell.Frame>
  );
};
