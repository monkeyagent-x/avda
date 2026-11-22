import test from "node:test";
import assert from "node:assert/strict";
import {
  createJavDBRemovalSubmission,
  isAmbiguousJavDBRemovalError,
  javDBReconcileError,
  selectableJavDBLists,
} from "../src/javdb-removal.ts";

const result = (overrides = {}) => ({
  video_id: "Abc123",
  video_url: "https://javdb.com/v/Abc123",
  status: "authenticated",
  lists: [
    { id: "watch_later", name: "稍后处理", checked: true },
    { id: "done", name: "已完成", checked: false },
  ],
  ...overrides,
});

test("only checked lists from an exact authenticated JavDB response are selectable", () => {
  assert.deepEqual(selectableJavDBLists(result()), [
    { id: "watch_later", name: "稍后处理", checked: true },
  ]);
  assert.deepEqual(selectableJavDBLists(result({ status: "unexpected" })), []);
  assert.deepEqual(selectableJavDBLists(result({ video_url: "https://evil.example/v/Abc123" })), []);
  assert.deepEqual(selectableJavDBLists(result({ lists: [{ id: "done", name: "已完成", checked: false }] })), []);
});

test("malformed or duplicate list rows fail closed", () => {
  assert.deepEqual(selectableJavDBLists(result({ lists: [
    { id: "watch_later", name: "A", checked: true },
    { id: "watch_later", name: "B", checked: true },
  ] })), []);
  assert.deepEqual(selectableJavDBLists(result({ lists: [
    { id: "bad id", name: "A", checked: true },
  ] })), []);
});

test("removal request requires selected checked list and explicit identity confirmation", () => {
  assert.equal(createJavDBRemovalSubmission(result(), "watch_later", false), null);
  assert.equal(createJavDBRemovalSubmission(result(), "done", true), null);
  assert.deepEqual(createJavDBRemovalSubmission(result(), "watch_later", true), {
    video_url: "https://javdb.com/v/Abc123",
    list_id: "watch_later",
    identity_confirmed: true,
  });
});

test("ambiguous mutations require a read-only reconciliation and confirmation on still-checked", () => {
  assert.equal(isAmbiguousJavDBRemovalError("JAVDB_REMOVE_AMBIGUOUS: response was not verified"), true);
  assert.equal(isAmbiguousJavDBRemovalError("ordinary transient failure"), false);
  assert.equal(javDBReconcileError({ code: "javdb_retry_confirmation_required" }).confirmationRequired, true);
  assert.match(javDBReconcileError({ code: "request_failed" }).message, /不能确认移出结果/);
  assert.match(javDBReconcileError({ code: "unauthorized" }).message, /管理员凭证缺失或无效/);
  assert.match(javDBReconcileError({ code: "unauthorized" }).message, /任务状态未改变/);
});
