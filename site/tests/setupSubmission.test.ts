import { test } from "node:test";
import assert from "node:assert/strict";
import {
  createSetupSubmitter,
  isKnownInitialized,
  requiresInitializationCheck,
  applySetupSuccess,
  type SetupInitializeInput,
} from "../src/lib/setupSubmission";

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const input: SetupInitializeInput = {
  email: "admin@example.com",
  password: "secret-password",
  language: "zh",
};

test("two immediate submits issue exactly one request", async () => {
  const pending = deferred<void>();
  const calls: SetupInitializeInput[] = [];
  const submitter = createSetupSubmitter((payload) => {
    calls.push(payload);
    return pending.promise;
  });

  const first = submitter.submit(input);
  const second = submitter.submit(input);

  assert.equal((await second).status, "ignored");
  assert.equal(calls.length, 1);

  pending.resolve();
  assert.equal((await first).status, "success");
  assert.equal(calls.length, 1);
});

test("a failed initialization allows the form to be retried", async () => {
  let calls = 0;
  const submitter = createSetupSubmitter(async () => {
    calls++;
    if (calls === 1) throw new Error("backend unavailable");
    return undefined;
  });

  assert.equal((await submitter.submit(input)).status, "error");
  assert.equal(submitter.isLocked(), false);
  assert.equal((await submitter.submit(input)).status, "success");
  assert.equal(calls, 2);
});

test("success locks the submission until the hook is recreated", async () => {
  let calls = 0;
  const submitter = createSetupSubmitter(async () => {
    calls++;
  });

  assert.equal((await submitter.submit(input)).status, "success");
  assert.equal(submitter.isLocked(), true);
  assert.equal((await submitter.submit(input)).status, "ignored");
  assert.equal(calls, 1);

  const freshSubmitter = createSetupSubmitter(async () => {
    calls++;
  });
  assert.equal((await freshSubmitter.submit(input)).status, "success");
  assert.equal(calls, 2);
});

test("success records initialized settings and the session marker before navigating", async () => {
  const events: string[] = [];
  const startedAt = Date.now();

  applySetupSuccess({
    language: "zh",
    setSettings: (settings) => {
      events.push(`settings:${settings.initialized}:${settings.defaultLanguage}`);
    },
    markSessionInitialized: () => {
      events.push("session:true");
    },
    navigate: (path, options) => {
      events.push(`navigate:${path}:${options.replace}`);
    },
  });

  assert.deepEqual(events, ["settings:true:zh", "session:true", "navigate:/login:true"]);
  assert.ok(Date.now() - startedAt < 300, "navigation must not wait for a network round trip");
});

test("a persisted initialized flag alone does not skip the server check", () => {
  // Regression: the flag lives in localStorage and survives a server-side
  // database reset, so a fresh tab must still ask the server.
  assert.equal(
    requiresInitializationCheck({ sessionInitialized: false, persistedInitialized: true }),
    true,
  );
  assert.equal(
    requiresInitializationCheck({ sessionInitialized: false, persistedInitialized: false }),
    true,
  );
});

test("setup completed in this session skips the extra server round trip", () => {
  assert.equal(
    requiresInitializationCheck({ sessionInitialized: true, persistedInitialized: false }),
    false,
  );
  assert.equal(
    requiresInitializationCheck({ sessionInitialized: true, persistedInitialized: true }),
    false,
  );
});

test("known initialized settings describe the profile, not the guard decision", () => {
  assert.equal(isKnownInitialized({ initialized: true }), true);
  assert.equal(isKnownInitialized({ initialized: false }), false);
  assert.equal(isKnownInitialized(null), false);
});
