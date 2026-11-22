import test from "node:test";
import assert from "node:assert/strict";
import { hasAmbiguousNotionCreate, retryRequestOptions } from "../src/retry.ts";

const ambiguousSteps = [
  {
    name: "notion_upsert",
    status: "failed",
    error: "Notion 创建结果不确定，已停止自动重试",
  },
];

test("ambiguous Notion retry asks for explicit absence confirmation", () => {
  let prompt = "";
  const options = retryRequestOptions(ambiguousSteps, (message) => {
    prompt = message;
    return true;
  });

  assert.equal(hasAmbiguousNotionCreate(ambiguousSteps), true);
  assert.match(prompt, /已按编号核对、确认当前不存在该记录/);
  assert.deepEqual(options, {
    method: "POST",
    body: JSON.stringify({ confirm_notion_create_absent: true }),
  });
});

test("declining ambiguous Notion confirmation sends no retry request", () => {
  let promptCount = 0;
  const options = retryRequestOptions(ambiguousSteps, () => {
    promptCount++;
    return false;
  });

  assert.equal(promptCount, 1);
  assert.equal(options, null);
});

test("ordinary retry stays bodyless and does not prompt", () => {
  let promptCount = 0;
  const options = retryRequestOptions(
    [{ name: "jellyfin_verify", status: "failed", error: "path not found" }],
    () => {
      promptCount++;
      return true;
    },
  );

  assert.equal(hasAmbiguousNotionCreate([{ name: "notion_upsert", status: "failed", error: "Notion 服务暂时不可用" }]), false);
  assert.equal(promptCount, 0);
  assert.deepEqual(options, { method: "POST" });
});
