import test from "node:test";
import assert from "node:assert/strict";
import { isChunkLoadError, tryRecoverStaleChunk } from "../src/chunkRecovery.ts";

function createMemoryStorage() {
  const data = new Map();
  return {
    getItem(key) {
      return data.has(key) ? data.get(key) : null;
    },
    setItem(key, value) {
      data.set(key, String(value));
    },
  };
}

test("isChunkLoadError detects Vite dynamic import failures", () => {
  assert.equal(
    isChunkLoadError(new TypeError("Failed to fetch dynamically imported module: https://avda.example/assets/SearchPage-CJ61BjCr.js")),
    true,
  );
  assert.equal(isChunkLoadError(new Error("Importing a module script failed.")), true);
  assert.equal(isChunkLoadError(new Error("NetworkError when attempting to fetch resource")), false);
  assert.equal(isChunkLoadError(null), false);
});

test("tryRecoverStaleChunk reloads once and prevents immediate reload loops", () => {
  const storage = createMemoryStorage();
  let reloads = 0;
  const reload = () => { reloads += 1; };

  assert.equal(tryRecoverStaleChunk({ target: "#/search", storage, reload, now: 1_000 }), true);
  assert.equal(reloads, 1);

  assert.equal(tryRecoverStaleChunk({ target: "#/search", storage, reload, now: 5_000 }), false);
  assert.equal(reloads, 1);

  assert.equal(tryRecoverStaleChunk({ target: "#/search", storage, reload, now: 70_000 }), true);
  assert.equal(reloads, 2);
});

test("tryRecoverStaleChunk skips auto-reload when unsaved work exists or storage is unavailable", () => {
  const storage = createMemoryStorage();
  let reloads = 0;
  const reload = () => { reloads += 1; };

  assert.equal(
    tryRecoverStaleChunk({ target: "#/settings/downloads", storage, reload, hasUnsavedWork: true, now: 1_000 }),
    false,
  );
  assert.equal(reloads, 0);

  const brokenStorage = {
    getItem() { throw new Error("SecurityError"); },
    setItem() { throw new Error("SecurityError"); },
  };
  assert.equal(tryRecoverStaleChunk({ target: "#/search", storage: brokenStorage, reload, now: 1_000 }), false);
  assert.equal(reloads, 0);
});
