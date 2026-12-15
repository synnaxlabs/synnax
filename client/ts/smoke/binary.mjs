// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Loads pages in a browser binary with no automation protocol: Playwright drives only
// its own Firefox build, and it does not support a Chrome this old.

import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

const TIMEOUT = 60_000;

const CHROME_ARGS = [
  "--headless=new",
  "--no-first-run",
  // Ubuntu 24.04 blocks the user namespaces that the sandbox of a downloaded Chrome
  // needs.
  "--no-sandbox",
];

// The pinned Firefox must not update itself or open a welcome page.
const FIREFOX_PREFS = `
user_pref("app.update.disabledForTesting", true);
user_pref("browser.aboutwelcome.enabled", false);
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
`;

// Runs in the page before its modules, and posts the result of the page to /report.
const report = (env) => {
  globalThis.smokeEnv = env;
  const post = (error) =>
    fetch("/report", {
      method: "POST",
      body: JSON.stringify({ error, userAgent: navigator.userAgent }),
    });
  const text = (err) => `${err} ${err?.stack ?? ""}`;
  // A script that does not load fires an error event that only a capture listener gets.
  addEventListener(
    "error",
    (e) => post(e.message ? text(e.error ?? e.message) : `No ${e.target.src}`),
    true,
  );
  addEventListener("unhandledrejection", (e) => post(text(e.reason)));
  const poll = setInterval(() => {
    if (!globalThis.smoked) return;
    clearInterval(poll);
    post(null);
  }, 100);
};

/** Adds the report script to the page. */
export const addReport = (html, env) => {
  const doctype = /<!doctype html>/i;
  if (!doctype.test(html)) throw new Error("The page has no doctype");
  const script = `<script>(${report})(${JSON.stringify(env)})</script>`;
  return html.replace(doctype, (match) => match + script);
};

/**
 * Opens the URL in the binary and waits for the page's report. Throws when the page
 * fails, when no report comes, or when the user agent does not hold the product, such
 * as "Firefox/127".
 */
export const checkPage = async (product, binary, url, nextReport) => {
  const profile = await mkdtemp(join(tmpdir(), "smoke-profile-"));
  let args = [...CHROME_ARGS, `--user-data-dir=${profile}`, url];
  if (product.startsWith("Firefox/")) {
    await writeFile(join(profile, "user.js"), FIREFOX_PREFS);
    args = ["--headless", "--no-remote", "--profile", profile, url];
  }
  // The browser leads its own process group, so the kill also stops its children.
  const browser = spawn(binary, args, {
    detached: true,
    stdio: ["ignore", "ignore", "pipe"],
  });
  let log = "";
  browser.stderr.on("data", (chunk) => (log += chunk));
  const exit = once(browser, "exit");
  let timer;
  try {
    const { error, userAgent } = await Promise.race([
      nextReport,
      exit.then(([code, signal]) => {
        throw new Error(`${product} exited with ${code ?? signal}:\n${log}`);
      }),
      new Promise((_, reject) => {
        timer = setTimeout(
          () => reject(new Error(`${product} sent no report for ${url}:\n${log}`)),
          TIMEOUT,
        );
      }),
    ]);
    if (!userAgent.includes(`${product}.`))
      throw new Error(`The browser is ${userAgent}, not ${product}`);
    if (error != null) throw new Error(`${product} failed on ${url}: ${error}`);
  } finally {
    clearTimeout(timer);
    const running = browser.exitCode == null && browser.signalCode == null;
    if (running && browser.pid != null) {
      try {
        process.kill(-browser.pid, "SIGKILL");
      } catch (err) {
        // The group can exit between the check and the kill.
        if (err.code !== "ESRCH") throw err;
      }
      await exit;
    }
    await rm(profile, { recursive: true, force: true, maxRetries: 5 });
  }
};
