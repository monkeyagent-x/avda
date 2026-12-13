import test from "node:test";
import assert from "node:assert/strict";
import {
  isStrmMedia,
  normalizeWorkbenchTab,
  resolveWorkStage,
  stripLeadingIdentity,
  summarizeLocalEntries,
} from "../src/workbenchHelpers.ts";

test("resolveWorkStage distinguishes library, import, and external contexts", () => {
  assert.equal(resolveWorkStage({ root: "library", path: "多人共演/MIZD-527/MIZD-527.strm" }), "library");
  assert.equal(resolveWorkStage({ root: "import", path: "MIZD-527/MIZD-527.mp4" }), "import");
  assert.equal(resolveWorkStage({ root: "import:0", path: "MIZD-527.mkv" }), "import");
  assert.equal(resolveWorkStage({ root: undefined, path: undefined }), "external");
  assert.equal(resolveWorkStage({ root: "library", path: "" }), "external");
});

test("isStrmMedia detects .strm files even when pathKind is video", () => {
  assert.equal(isStrmMedia("多人共演/MIZD-527/MIZD-527.strm", "video"), true);
  assert.equal(isStrmMedia("MIZD-527.STRM", undefined), true);
  assert.equal(isStrmMedia("MIZD-527.mp4", "strm"), true);
  assert.equal(isStrmMedia("MIZD-527.mp4", "video"), false);
});

test("stripLeadingIdentity removes duplicate leading number prefix from title", () => {
  assert.equal(
    stripLeadingIdentity("MIZD-527 この美脚で射精させてください。", "MIZD-527"),
    "この美脚で射精させてください。",
  );
  assert.equal(
    stripLeadingIdentity("[mizd-527] - Sample Title", "MIZD-527"),
    "Sample Title",
  );
  assert.equal(
    stripLeadingIdentity("MIZD-527", "MIZD-527"),
    "MIZD-527",
  );
  assert.equal(
    stripLeadingIdentity("Other Title", "MIZD-527"),
    "Other Title",
  );
});

test("normalizeWorkbenchTab keeps subtitle as a first-class tab", () => {
  assert.equal(normalizeWorkbenchTab("subtitle"), "subtitle");
  assert.equal(normalizeWorkbenchTab("files"), "files");
  assert.equal(normalizeWorkbenchTab("metadata"), "metadata");
  assert.equal(normalizeWorkbenchTab("operations"), "operations");
  assert.equal(normalizeWorkbenchTab("overview"), "overview");
  assert.equal(normalizeWorkbenchTab(undefined, "op_123"), "operations");
});

test("summarizeLocalEntries counts strm, nfo, images, and subtitles accurately", () => {
  const summary = summarizeLocalEntries([
    { name: "MIZD-527.strm", path: "多人共演/MIZD-527/MIZD-527.strm", kind: "video", size: 123, mod_time: "", previewable: false },
    { name: "MIZD-527.nfo", path: "多人共演/MIZD-527/MIZD-527.nfo", kind: "nfo", size: 4200, mod_time: "", previewable: false },
    { name: "poster.jpg", path: "多人共演/MIZD-527/poster.jpg", kind: "image", size: 81920, mod_time: "", previewable: true },
    { name: "MIZD-527.zh-CN.srt", path: "多人共演/MIZD-527/MIZD-527.zh-CN.srt", kind: "subtitle", size: 32000, mod_time: "", previewable: false },
  ]);
  assert.equal(summary.total, 4);
  assert.equal(summary.mediaCount, 1);
  assert.equal(summary.strmCount, 1);
  assert.equal(summary.nfoCount, 1);
  assert.equal(summary.imageCount, 1);
  assert.equal(summary.subtitleCount, 1);
  assert.equal(summary.subtitleEntries.length, 1);
});
