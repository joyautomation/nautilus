// The logixd agent's bearer token, when an agent wants one: asked for once,
// kept in SecretStorage by the agent's URL, handed to naut in its
// environment. The pure half; logixToken.ts binds it to VS Code.
//
// One rule holds everywhere: a token kept for URL U is only ever given to a
// naut that is also told NAUTILUS_LOGIXD_URL=U. The URL comes out of naut's
// own refusal, and nautilus.yaml (which a cloned repository writes) or an
// agent's reply could name any URL there; whichever it names, that token
// goes to the agent it was typed for and nowhere else.

export const TOKEN_ENV = "NAUTILUS_LOGIXD_TOKEN";
export const URL_ENV = "NAUTILUS_LOGIXD_URL";

/** The agent that refused, from what naut says (logix/logixd/client.go
 * unauthorized()); undefined when the text is not that refusal. Works on
 * stderr, a pull report's JSON and a deploy's error alike. */
export function refusedAgent(text: string): string | undefined {
  return /logixd: unauthorized: (https?:\/\/[^\s"\\]+) (?:refused the token|wants a token)/.exec(text)?.[1];
}

/** text with the token blanked: an agent may echo what it was sent. */
export function redact(text: string, token: string | undefined): string {
  return token ? text.split(token).join("***") : text;
}

export function tokenEnv(url: string, token: string): Record<string, string> {
  return { [URL_ENV]: url, [TOKEN_ENV]: token };
}

export interface TokenDeps {
  /** The extension's own environment: a token set there wins. */
  env: Record<string, string | undefined>;
  /** False in an untrusted workspace: nothing is read, asked or sent. */
  trusted: () => boolean;
  get: (url: string) => Promise<string | undefined>;
  save: (url: string, token: string) => Promise<void>;
  /** The password box; undefined when cancelled. */
  ask: (url: string, replacing: boolean) => Promise<string | undefined>;
}

function mayUse(d: TokenDeps): boolean {
  return !d.env[TOKEN_ENV] && d.trusted();
}

/**
 * Runs a naut command that reaches an agent. First as it is (no token
 * needed, no prompt); when the agent refuses, again with the token kept for
 * it, and when there is none or that is refused too, with one typed now.
 * A typed token is kept once the agent has taken it. Cancelling returns the
 * refused run, so its own message is what is shown. `env` is undefined or
 * what to add to the child's environment.
 */
export async function withAgentToken<T>(d: TokenDeps, run: (env: Record<string, string> | undefined) => Promise<T>, refused: (r: T) => string | undefined): Promise<T> {
  let result = await run(undefined);
  const url = refused(result);
  if (!url || !mayUse(d)) return result;
  const stored = await d.get(url);
  if (stored) {
    result = await run(tokenEnv(url, stored));
    if (!refused(result)) return result;
  }
  const typed = (await d.ask(url, !!stored))?.trim();
  if (!typed) return result;
  result = await run(tokenEnv(url, typed));
  if (!refused(result)) await d.save(url, typed);
  return result;
}

/** A `naut logix serve` this window started. */
export interface OwnServe {
  /** The token it was started with, "" for none. */
  token: string;
}

export interface ServeDeps extends TokenDeps {
  /** The serve this window started and whose terminal is still open. */
  own: () => OwnServe | undefined;
  /** Closes that terminal. */
  stop: () => void;
  /** Whether anything answers at the runtime URL. */
  answers: () => Promise<boolean>;
  /** Starts serve with env; false when no terminal was opened. */
  start: (env: Record<string, string>) => boolean;
  /** Says a serve nautilus did not start has to be stopped; true to go on. */
  askStopped: () => Promise<boolean>;
  wait: () => Promise<void>;
  /** The person gave up waiting: serve may have exited in its terminal,
   * which stays open and says nothing to us. */
  cancelled: () => boolean;
  fail: (message: string) => void;
}

/** Waits of half a second a serve gets to stop, and to answer: it browses
 * the controller before it listens, which may take minutes. */
export const STOP_WAITS = 60;
export const START_WAITS = 720;

async function until(d: ServeDeps, answering: boolean): Promise<boolean> {
  for (let i = 0; i < (answering ? START_WAITS : STOP_WAITS); i++) {
    if ((await d.answers()) === answering) return true;
    // Its terminal closed (or the wait was given up): it will not answer.
    if (d.cancelled() || (answering && !d.own())) return false;
    await d.wait();
  }
  return false;
}

/**
 * A deploy or plan refused by the agent: `naut logix serve` holds the token
 * it was started with, so it has to be started again with the right one.
 * True when a new serve answers and the command can run again from its
 * start; false leaves the refusal to be shown.
 */
export async function restartServeWithToken(d: ServeDeps, url: string): Promise<boolean> {
  if (!mayUse(d)) return false;
  let token = await d.get(url);
  // No token kept, or the running serve has the kept one and it was refused.
  if (!token || d.own()?.token === token) {
    const typed = (await d.ask(url, !!token))?.trim();
    if (!typed) return false;
    token = typed;
    // Kept now: only the next command says whether the agent takes it, and a
    // refusal there asks again.
    await d.save(url, token);
  }
  // Read now: the terminal may have closed while the box was open.
  if (d.own()) {
    d.stop();
    if (!(await until(d, false))) {
      if (!d.cancelled()) d.fail("nautilus: `naut logix serve` is still answering after its terminal was closed; stop it, then run the command again");
      return false;
    }
  } else {
    if (!(await d.askStopped())) return false;
    if (await d.answers()) {
      d.fail("nautilus: something still answers at nautilus.runtimeUrl; stop that `naut logix serve`, then run the command again");
      return false;
    }
  }
  if (!d.start(tokenEnv(url, token))) return false;
  if (!(await until(d, true))) {
    if (!d.cancelled()) d.fail("nautilus: `naut logix serve` did not answer; see its terminal");
    return false;
  }
  return true;
}
