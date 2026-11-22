import test from "node:test";
import assert from "node:assert/strict";
import {
  canonicalJavDBVideoURL,
  isExactJavDBVideoURL,
  javDBListLookupError,
} from "../src/javdb-video-lists.ts";

test("accepts only exact HTTPS JavDB video detail URLs", () => {
  assert.equal(isExactJavDBVideoURL("https://javdb.com/v/Abc123"), true);
  assert.equal(isExactJavDBVideoURL("HTTPS://JAVDB.COM:443/v/Abc123"), true);
  for (const value of [
    "https://javdb.com/search?q=Abc123",
    "https://javdb.com/v/Abc123?token=private",
    "https://javdb.com/v/Abc123#details",
    "http://javdb.com/v/Abc123",
    "https://www.javdb.com/v/Abc123",
    "https://javdb.com/V/Abc123",
    "https://user@javdb.com/v/Abc123",
    "https://javdb.com/v/Abc123/extra",
    "https://javdb.com/v/%41bc123",
    " https://javdb.com/v/Abc123",
  ]) {
    assert.equal(isExactJavDBVideoURL(value), false, value);
  }
});

test("accepts a canonical JavDB link only when it matches the returned ID", () => {
  assert.equal(canonicalJavDBVideoURL("Abc123", "https://javdb.com/v/Abc123"), "https://javdb.com/v/Abc123");
  assert.equal(canonicalJavDBVideoURL("../other", "https://javdb.com/v/../other"), null);
  assert.equal(canonicalJavDBVideoURL("Abc123", "https://evil.example/v/Abc123"), null);
});

test("maps API failures to safe copy without echoing the server message", () => {
  const privateMessage = "cookie=session-secret; upstream response body";
  const error = { message: privateMessage, status: 400, code: "invalid_javdb_video_url" };
  assert.match(javDBListLookupError(error), /链接格式/);
  assert.doesNotMatch(javDBListLookupError(error), /session-secret|upstream response/);

  const unknown = { message: privateMessage, status: 500, code: "internal_error" };
  assert.match(javDBListLookupError(unknown), /无法确认作品的收藏状态/);
  assert.doesNotMatch(javDBListLookupError(unknown), /session-secret|upstream response/);
});
