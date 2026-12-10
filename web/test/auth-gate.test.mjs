import test from "node:test";
import assert from "node:assert/strict";
import { isAuthGateRequired, shouldShowAuthGate } from "../src/authGateState.ts";

test("setup_required=true always forces AuthGate even if backend reports authenticated=true or authRequired=false", () => {
  const legacyEmptyStatus = {
    auth_required: false,
    setup_required: true,
    has_users: false,
    authenticated: true,
  };
  assert.equal(isAuthGateRequired(legacyEmptyStatus), true);
  assert.equal(shouldShowAuthGate(legacyEmptyStatus, false), true);
});

test("after setup completes, authenticated session enters app", () => {
  const initializedStatus = {
    auth_required: true,
    setup_required: false,
    has_users: true,
    authenticated: true,
  };
  assert.equal(isAuthGateRequired(initializedStatus), false);
  assert.equal(shouldShowAuthGate(initializedStatus, false), false);
});

test("unauthenticated session after setup shows AuthGate", () => {
  const loggedOutStatus = {
    auth_required: true,
    setup_required: false,
    has_users: true,
    authenticated: false,
  };
  assert.equal(isAuthGateRequired(loggedOutStatus), true);
  assert.equal(shouldShowAuthGate(loggedOutStatus, true), true);
});
