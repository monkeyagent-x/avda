import test from "node:test";
import assert from "node:assert/strict";
import { buildBatchApplySelection, isBatchItemApplyEligible, parseBatchSummary } from "../src/batchRescrape.ts";

test("only succeeded batch items without blockers and with plan_version are eligible for apply", () => {
  const items = [
    { target_path: "Actor A/IPX-535", status: "succeeded", plan_version: "a".repeat(64), blockers: [] },
    { target_path: "Actor B/NOPE-001", status: "failed", plan_version: "", blockers: [] },
    { target_path: "Actor C/ABF-017", status: "needs_review", plan_version: "b".repeat(64), blockers: ["duplicate video"] },
    { target_path: "Actor D/SSIS-001", status: "running", plan_version: "", blockers: [] },
  ];

  assert.deepEqual(items.map(isBatchItemApplyEligible), [true, false, false, false]);
  const selected = buildBatchApplySelection(items, {
    "Actor A/IPX-535": true,
    "Actor B/NOPE-001": true,
    "Actor C/ABF-017": true,
  });
  assert.deepEqual(selected, [{ target_path: "Actor A/IPX-535", plan_version: "a".repeat(64) }]);
});

test("parseBatchSummary validates numeric total and preserves counts", () => {
  assert.equal(parseBatchSummary(null), null);
  assert.equal(parseBatchSummary({}), null);
  assert.deepEqual(
    parseBatchSummary({ total: 3, pending: 0, running: 0, succeeded: 1, needs_review: 1, failed: 1, skipped: 0 }),
    { total: 3, pending: 0, running: 0, succeeded: 1, needs_review: 1, failed: 1, skipped: 0 },
  );
});
