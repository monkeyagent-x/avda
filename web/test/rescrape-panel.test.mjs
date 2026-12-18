import test from "node:test";
import assert from "node:assert/strict";
import {
  buildRescrapePreviewPayload,
  extractMetaTubeCandidates,
  extractMetadataCandidates,
  rescrapeRecoveryLabel,
  resolveEnabledAdapters,
} from "../src/rescrapeHelpers.ts";

test("resolveEnabledAdapters reads direct Settings response from /api/v1/settings", () => {
  assert.deepEqual(
    resolveEnabledAdapters({ enabled_adapters: ["metatube", "javdb"] }),
    ["metatube", "javdb"],
  );
  assert.equal(resolveEnabledAdapters({ enabled_adapters: [] }), null);
  assert.equal(resolveEnabledAdapters(null), null);
});

test("extractMetaTubeCandidates lists distinct MetaTube upstreams when multi-candidate merge blocks title", () => {
  const plan = {
    version: "v1",
    target_directory: "水卜さくら/MIDE-898",
    identity: "MIDE-898",
    metadata_digest: "",
    nfo_diff: { target_path: "MIDE-898.nfo", target_name: "MIDE-898.nfo", status: "create" },
    images: [],
    preserved_media: [],
    blockers: ["缺少有效的作品标题元数据，无法生成或更新元数据文件"],
    metadata_result: {
      metadata: {},
      provenance: {},
      differences: {},
      needs_review: true,
      outcomes: [
        {
          adapter: "metatube",
          duration: 120,
          candidates: [
            { source: { adapter: "metatube", upstream: "FANZA" }, metadata: { number: "MIDE-898", title: "Title A" } },
            { source: { adapter: "metatube", upstream: "JavBus" }, metadata: { number: "MIDE-898", title: "Title B" } },
            { source: { adapter: "metatube", upstream: "JavBus" }, metadata: { number: "MIDE-898", title: "Dup" } },
          ],
        },
        {
          adapter: "javdb",
          duration: 90,
          candidates: [{ source: { adapter: "javdb", upstream: "JavDB" }, metadata: { number: "MIDE-898", title: "Title C" } }],
        },
      ],
    },
  };

  assert.deepEqual(extractMetaTubeCandidates(plan), [
    { upstream: "FANZA", title: "Title A", number: "MIDE-898" },
    { upstream: "JavBus", title: "Title B", number: "MIDE-898" },
  ]);
});

test("buildRescrapePreviewPayload includes metatube_upstream only when metatube is selected", () => {
  const withMetaTube = buildRescrapePreviewPayload({
    targetPath: "水卜さくら/MIDE-898",
    number: " MIDE-898 ",
    adapters: ["metatube", "javdb"],
    metaTubeUpstream: "JavBus",
    includeNFO: true,
    includePoster: true,
    includeCover: true,
  });
  assert.equal(withMetaTube.metatube_upstream, "JavBus");
  assert.equal(withMetaTube.number, "MIDE-898");

  const withoutMetaTube = buildRescrapePreviewPayload({
    targetPath: "水卜さくら/MIDE-898",
    number: "MIDE-898",
    adapters: ["javdb"],
    metaTubeUpstream: "JavBus",
    includeNFO: true,
    includePoster: true,
    includeCover: true,
  });
  assert.equal("metatube_upstream" in withoutMetaTube, false);
});

test("single rescrape recovery asks for a fresh preview with evidence-backed scope", () => {
  const failedAssets = { results: [{ role: "poster", status: "saved" }, { role: "landscape", status: "failed" }] };
  assert.equal(rescrapeRecoveryLabel({ status: "needs_review", error_code: "partial_success" }, failedAssets), "仅预览失败项");
  assert.equal(rescrapeRecoveryLabel({ status: "failed", error_code: "rescrape_apply_failed" }, failedAssets), "仅预览失败项");
  assert.equal(rescrapeRecoveryLabel({ status: "failed", error_code: "stale_plan" }, null), "按当前文件重新预览");
  assert.equal(rescrapeRecoveryLabel({ status: "failed", error_code: "rescrape_apply_failed" }, null), "");
  assert.equal(rescrapeRecoveryLabel({ status: "succeeded" }, failedAssets), "");
});

test("extractMetadataCandidates lists all candidates across adapters and MetaTube upstreams", () => {
  const result = {
    metadata: { number: "AP-436", title: "Exact AP-436" },
    provenance: {},
    differences: {},
    needs_review: true,
    outcomes: [
      {
        adapter: "metatube",
        duration: 100,
        candidates: [
          {
            requested_identity: "AP-436",
            reported_identity: "APAA-436",
            source: { adapter: "metatube", upstream: "JavBus", upstream_id: "apaa00436" },
            metadata: { number: "APAA-436", title: "Prefix APAA-436" },
          },
          {
            requested_identity: "AP-436",
            reported_identity: "AP-436",
            source: { adapter: "metatube", upstream: "JavBus", upstream_id: "ap00436" },
            metadata: { number: "AP-436", title: "Exact AP-436", actors: ["Actor A"] },
          },
          {
            requested_identity: "AP-436",
            reported_identity: "AP-436",
            source: { adapter: "metatube", upstream: "JAV321", upstream_id: "321-ap436" },
            metadata: { number: "AP-436", title: "JAV321 AP-436" },
          },
        ],
      },
      {
        adapter: "javdb",
        duration: 90,
        candidates: [
          {
            requested_identity: "AP-436",
            reported_identity: "AP-436",
            source: { adapter: "javdb", upstream: "JavDB", upstream_id: "jdb-436" },
            metadata: { number: "AP-436", title: "JavDB AP-436" },
          },
        ],
      },
    ],
  };

  const candidates = extractMetadataCandidates(result, "ap-436");
  assert.equal(candidates.length, 4);
  assert.equal(candidates[0].reportedIdentity, "APAA-436");
  assert.equal(candidates[0].exactMatch, false);
  assert.equal(candidates[1].upstreamID, "ap00436");
  assert.equal(candidates[1].exactMatch, true);
  assert.equal(candidates[2].upstream, "JAV321");
  assert.equal(candidates[3].adapter, "javdb");
});
