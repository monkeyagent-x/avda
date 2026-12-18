import { useEffect, useState } from "react";
import { request, requestBlob, type Adapter, type Operation, type OperationEvent, type RescrapeImagePlan, type RescrapePlan, type RescrapeReceipt, type Settings } from "./api";
import { AppIcon } from "./AppIcon";
import CachedExternalImage from "./CachedExternalImage";
import { MetadataSourceLink } from "./MetadataSourceLink";
import { buildRescrapePreviewPayload, extractMetadataCandidates, rescrapeRecoveryLabel, resolveEnabledAdapters, type MetadataCandidateChoice, type SelectedCandidateRef } from "./rescrapeHelpers";
import { Button, Checkbox, Input, Select } from "./ui";

const defaultMetaTubeUpstreams = ["JavBus", "DMM", "FANZA", "JavDB", "Jav321", "MGStage"];

const allAdapters: { id: Adapter; label: string }[] = [
  { id: "metatube", label: "MetaTube" },
  { id: "javdb", label: "JavDB" },
  { id: "dmm", label: "DMM/FANZA" },
  { id: "r18dev", label: "R18.dev" },
];

const roleLabel: Record<string, string> = {
  nfo: "NFO 文件",
  poster: "竖版海报 (poster)",
  landscape: "横版封面 (landscape)",
};

const nfoStatusLabel: Record<string, string> = {
  create: "新建 NFO",
  update: "更新现有 NFO",
  unchanged: "内容无变化",
  skip: "跳过",
};

const imageStatusLabel: Record<string, string> = {
  create: "新增下载",
  update: "下载并替换",
  unavailable: "来源无可用图片（保留现状）",
  skip: "跳过",
};

const receiptStatusLabel: Record<string, string> = {
  saved: "已更新",
  unchanged: "无变化",
  failed: "失败",
  skipped: "已跳过",
};

export function parseRescrapePlan(result: unknown): RescrapePlan | null {
  if (!result || typeof result !== "object") return null;
  const candidate = result as Partial<RescrapePlan>;
  if (typeof candidate.version !== "string" || typeof candidate.target_directory !== "string" || !candidate.nfo_diff) {
    return null;
  }
  return candidate as RescrapePlan;
}

export function parseRescrapeReceipt(result: unknown): RescrapeReceipt | null {
  if (!result || typeof result !== "object") return null;
  const candidate = result as Partial<RescrapeReceipt>;
  if (!Array.isArray(candidate.results) || typeof candidate.target_directory !== "string") {
    return null;
  }
  return candidate as RescrapeReceipt;
}

function LocalLibraryThumb({ path, alt }: { path?: string; alt: string }) {
  const [src, setSrc] = useState("");
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    if (!path) {
      setSrc("");
      setFailed(false);
      return;
    }
    const controller = new AbortController();
    let active = true;
    let objectURL = "";
    setSrc("");
    setFailed(false);
    const query = new URLSearchParams({ root: "library", path });
    void requestBlob(`/media/image?${query}`, { signal: controller.signal }).then((blob) => {
      if (!active) return;
      objectURL = URL.createObjectURL(blob);
      setSrc(objectURL);
    }).catch(() => {
      if (active && !controller.signal.aborted) setFailed(true);
    });
    return () => {
      active = false;
      controller.abort();
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [path]);

  if (!path) return <div className="rescrape-art-empty">当前目录无此图片</div>;
  if (failed) return <div className="rescrape-art-empty">现有图片读取失败</div>;
  if (!src) return <div className="rescrape-art-empty">读取中…</div>;
  return <img className="rescrape-art-img" src={src} alt={alt} />;
}

function RescrapeImageDiffCard({ image }: { image: RescrapeImagePlan }) {
  const [remoteFailed, setRemoteFailed] = useState(false);
  useEffect(() => { setRemoteFailed(false); }, [image.source_url]);

  return (
    <article className="rescrape-art-card">
      <header>
        <strong>{roleLabel[image.role] || image.role}</strong>
        <span className={`rescrape-badge status-${image.status}`}>{imageStatusLabel[image.status] || image.status}</span>
      </header>
      <div className="rescrape-art-compare">
        <div className="rescrape-art-slot">
          <small>当前文件{image.existing_name ? ` · ${image.existing_name}` : ""}{image.sibling_names?.length ? `（含同步 ${image.sibling_names.join("、")}）` : ""}</small>
          <LocalLibraryThumb path={image.existing_path} alt={`${image.role} 当前图片`} />
        </div>
        <span className="rescrape-art-arrow" aria-hidden="true">→</span>
        <div className="rescrape-art-slot">
          <small>目标文件{image.planned_name ? ` · ${image.planned_name}` : ""}{image.sibling_names?.length ? `（同步更新 ${image.sibling_names.length} 份同名海报）` : ""}</small>
          {image.status === "skip" || image.status === "unavailable" ? (
            <div className="rescrape-art-empty">{image.existing_name ? `保留 ${image.existing_name}` : "不写入新图片"}</div>
          ) : image.source_url && !remoteFailed ? (
            <CachedExternalImage src={image.source_url} alt={`${image.role} 新图片预览`} className={image.role === "poster" ? "rescrape-art-img rescrape-art-img-poster" : "rescrape-art-img"} onError={() => setRemoteFailed(true)} />
          ) : (
            <div className="rescrape-art-empty">远端预览暂不可用，确认时仍尝试下载并在失败时保留旧图</div>
          )}
        </div>
      </div>
    </article>
  );
}

export function LibraryRescrapeDiffView({ plan }: { plan: RescrapePlan }) {
  const nfo = plan.nfo_diff;
  const metadata = plan.metadata_result;
  const differences = Object.entries(metadata?.differences ?? {});
  return (
    <div className="rescrape-diff-view">
      <div className="rescrape-meta-summary">
        <div><span>目标媒体库目录</span><code>媒体库 / {plan.target_directory}</code></div>
        <div><span>作品编号</span><strong>{plan.identity}</strong></div>
        {plan.metadata?.title ? <div><span>新元数据标题</span><span>{String(plan.metadata.title)}</span></div> : null}
      </div>

      {differences.length > 0 && (
        <details className="operation-result-note" open>
          <summary>元数据来源差异（{differences.length} 个字段）</summary>
          <dl>
            {differences.map(([field, alternatives]) => {
              const selectedSource = metadata?.provenance?.[field];
              return (
                <div key={field} className="break-words">
                  <dt><code>{field}</code>{selectedSource && <> · 采用 <MetadataSourceLink source={selectedSource} /></>}</dt>
                  <dd><ul>{alternatives.map(({ source, value }, index) => (
                    <li key={index}><MetadataSourceLink source={source} /> · {typeof value === "string" ? value : JSON.stringify(value)}</li>
                  ))}</ul></dd>
                </div>
              );
            })}
          </dl>
        </details>
      )}

      {!!plan.blockers?.length && (
        <ul className="operation-result-alert" role="alert">
          {plan.blockers.map((blocker) => <li key={blocker}>{blocker}</li>)}
        </ul>
      )}

      <div className="rescrape-nfo-card">
        <header>
          <strong>NFO 文件 · {nfo.target_name}</strong>
          <span className={`rescrape-badge status-${nfo.status}`}>{nfoStatusLabel[nfo.status] || nfo.status}</span>
        </header>
        {nfo.status !== "skip" && (
          <div className="rescrape-nfo-columns">
            <div>
              <small>修改前{nfo.existing_name ? ` (${nfo.existing_name})` : "（无现有 NFO）"}</small>
              <pre className="nfo-source">{nfo.before_content || "无现有内容"}</pre>
            </div>
            <div>
              <small>修改后 ({nfo.target_name})</small>
              <pre className="nfo-source">{nfo.after_content || "无生成内容"}</pre>
            </div>
          </div>
        )}
      </div>

      <div className="rescrape-art-grid">
        {plan.images.map((image) => <RescrapeImageDiffCard key={image.role} image={image} />)}
      </div>

      <div className="rescrape-preserved">
        <strong>保留原字节不动的视频与 STRM 文件（{plan.preserved_media?.length || 0} 个）</strong>
        {plan.preserved_media?.length ? (
          <ul>
            {plan.preserved_media.map((file) => (
              <li key={file.path}>
                <code>{file.name}</code>
                <small>{file.kind === "strm" ? "STRM" : "视频"} · {file.size.toLocaleString("zh-CN")} 字节</small>
              </li>
            ))}
          </ul>
        ) : (
          <p className="muted">目录中未检测到视频或 STRM 文件。</p>
        )}
      </div>

      {!!plan.warnings?.length && (
        <ul className="operation-result-note">
          {plan.warnings.map((warning) => <li key={warning}>{warning}</li>)}
        </ul>
      )}
    </div>
  );
}

export function LibraryRescrapeReceiptView({ receipt }: { receipt: RescrapeReceipt }) {
  return (
    <div className="rescrape-receipt-view">
      <p>目标目录：<strong>媒体库 / {receipt.target_directory}</strong></p>
      <ul className="operation-subtitle-list">
        {receipt.results.map((item, index) => (
          <li key={`${item.role}-${item.path || item.kept_path || index}`}>
            <strong>{roleLabel[item.role] || item.role}</strong>
            <span>
              {receiptStatusLabel[item.status] || item.status}
              {item.path ? ` · ${item.path}` : ""}
              {item.replaced_path ? `（已替换 ${item.replaced_path}）` : ""}
              {item.kept_path ? `（保留 ${item.kept_path}）` : ""}
              {item.reason && item.status === "failed" ? ` · ${item.reason}` : ""}
            </span>
          </li>
        ))}
      </ul>
      {receipt.preserved_media?.length > 0 && (
        <p className="operation-result-note">以下 {receipt.preserved_media.length} 个视频或 STRM 文件保持原字节未修改：{receipt.preserved_media.map((item) => item.name).join("、")}</p>
      )}
      {!!receipt.warnings?.length && (
        <ul className="operation-result-note">
          {receipt.warnings.map((warning, index) => <li key={`${warning}-${index}`}>{warning}</li>)}
        </ul>
      )}
    </div>
  );
}

export function LibraryRescrapePanel({
  targetPath,
  initialIdentity,
  workContextID,
  onCompleted,
}: {
  targetPath: string;
  initialIdentity: string;
  workContextID?: string;
  onCompleted: () => void;
}) {
  const [number, setNumber] = useState(initialIdentity);
  const [adapters, setAdapters] = useState<Adapter[]>(["metatube", "javdb", "dmm", "r18dev"]);
  const [metaTubeUpstream, setMetaTubeUpstream] = useState("");
  const [includeNFO, setIncludeNFO] = useState(true);
  const [includePoster, setIncludePoster] = useState(true);
  const [includeCover, setIncludeCover] = useState(true);
  const [previewOp, setPreviewOp] = useState<Operation | null>(null);
  const [applyOp, setApplyOp] = useState<Operation | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [applying, setApplying] = useState(false);
  const [error, setError] = useState("");
  const [preservedCandidates, setPreservedCandidates] = useState<MetadataCandidateChoice[]>([]);
  const [selectedCandidateKey, setSelectedCandidateKey] = useState("");

  useEffect(() => { setNumber(initialIdentity); }, [initialIdentity]);

  useEffect(() => {
    void request<Settings>("/settings").then((settings) => {
      const enabled = resolveEnabledAdapters(settings);
      if (enabled) {
        setAdapters(enabled);
      }
    }).catch(() => undefined);
  }, []);

  useEffect(() => {
    if (!previewOp || (previewOp.status !== "pending" && previewOp.status !== "running")) return;
    let active = true;
    const timer = window.setInterval(() => {
      void request<{ operation: Operation; events: OperationEvent[] }>(`/operations/${encodeURIComponent(previewOp.id)}`).then(({ operation }) => {
        if (active) setPreviewOp(operation);
      }).catch(() => undefined);
    }, 1000);
    return () => { active = false; window.clearInterval(timer); };
  }, [previewOp?.id, previewOp?.status]);

  useEffect(() => {
    if (!applyOp || (applyOp.status !== "pending" && applyOp.status !== "running")) return;
    let active = true;
    const timer = window.setInterval(() => {
      void request<{ operation: Operation }>(`/operations/${encodeURIComponent(applyOp.id)}`).then(({ operation }) => {
        if (!active) return;
        setApplyOp(operation);
        if (operation.status === "succeeded" || operation.status === "needs_review") {
          onCompleted();
        }
      }).catch(() => undefined);
    }, 1000);
    return () => { active = false; window.clearInterval(timer); };
  }, [applyOp?.id, applyOp?.status]);

  const toggleAdapter = (id: Adapter, checked: boolean) => {
    setAdapters((current) => checked ? (current.includes(id) ? current : [...current, id]) : current.filter((item) => item !== id));
  };

  const submitPreview = async (options?: {
    upstreamOverride?: string;
    adaptersOverride?: Adapter[];
    selectedCandidate?: SelectedCandidateRef;
    selectedKey?: string;
    keepPreserved?: boolean;
  }) => {
    setError("");
    setApplyOp(null);
    setSubmitting(true);
    if (!options?.keepPreserved) {
      setPreservedCandidates([]);
      setSelectedCandidateKey("");
    } else if (options.selectedKey !== undefined) {
      setSelectedCandidateKey(options.selectedKey);
    }
    try {
      const targetAdapters = options?.adaptersOverride ?? adapters;
      const { operation } = await request<{ operation: Operation }>("/operations/library-rescrape-preview", {
        method: "POST",
        body: JSON.stringify(buildRescrapePreviewPayload({
          targetPath,
          number,
          adapters: targetAdapters,
          metaTubeUpstream: options?.upstreamOverride !== undefined ? options.upstreamOverride : metaTubeUpstream,
          selectedCandidate: options?.selectedCandidate,
          includeNFO,
          includePoster,
          includeCover,
          workContextID,
        })),
      });
      setPreviewOp(operation);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "创建重新刮削预览失败。");
    } finally {
      setSubmitting(false);
    }
  };

  const handlePreview = async (event: React.FormEvent) => {
    event.preventDefault();
    await submitPreview();
  };

  const plan = previewOp ? parseRescrapePlan(previewOp.result) : null;
  const currentCandidates = extractMetadataCandidates(plan?.metadata_result, plan?.identity || number);
  useEffect(() => {
    if (currentCandidates.length > 1) {
      setPreservedCandidates(currentCandidates);
    }
  }, [previewOp?.id, previewOp?.status, currentCandidates.length]);
  const selectableCandidates = currentCandidates.length > 1 ? currentCandidates : preservedCandidates;
  const metaTubeUpstreamOptions = Array.from(new Set([
    ...defaultMetaTubeUpstreams,
    ...selectableCandidates.filter((item) => item.adapter === "metatube" && item.upstream).map((item) => item.upstream),
    ...(metaTubeUpstream ? [metaTubeUpstream] : []),
  ]));
  const receipt = applyOp ? parseRescrapeReceipt(applyOp.result) : null;
  const recoveryLabel = applyOp ? rescrapeRecoveryLabel(applyOp, receipt) : "";
  const previewBusy = submitting || previewOp?.status === "pending" || previewOp?.status === "running";
  const applyBusy = applying || applyOp?.status === "pending" || applyOp?.status === "running";

  const handleRecovery = async () => {
    if (!applyOp || !recoveryLabel) return;
    setError("");
    setSubmitting(true);
    try {
      const { operation } = await request<{ operation: Operation }>(`/operations/${encodeURIComponent(applyOp.id)}/retry`, { method: "POST" });
      const options = operation.input?.options as { include_nfo: boolean; include_poster: boolean; include_cover: boolean } | undefined;
      if (options) {
        setIncludeNFO(options.include_nfo);
        setIncludePoster(options.include_poster);
        setIncludeCover(options.include_cover);
      }
      const recoveredAdapters = resolveEnabledAdapters({ enabled_adapters: operation.input?.adapters });
      if (recoveredAdapters) setAdapters(recoveredAdapters);
      setNumber(operation.media_key ?? number);
      setMetaTubeUpstream(typeof operation.input?.metatube_upstream === "string" ? operation.input.metatube_upstream : "");
      setPreviewOp(operation);
      setApplyOp(null);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "无法生成恢复预览。");
    } finally {
      setSubmitting(false);
    }
  };

  const handleApply = async () => {
    if (!previewOp || !plan || plan.blockers?.length || previewBusy || applyBusy) return;
    setError("");
    setApplying(true);
    try {
      const { operation } = await request<{ operation: Operation }>(`/operations/${encodeURIComponent(previewOp.id)}/apply`, {
        method: "POST",
        body: JSON.stringify({ plan_version: plan.version, confirmed: true }),
      });
      setApplyOp(operation);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "提交重新刮削失败。");
    } finally {
      setApplying(false);
    }
  };

  return (
    <section className="work-item-context-section rescrape-panel" id="work-item-library-rescrape" aria-labelledby="work-item-rescrape-title">
      <div className="work-item-section-heading">
        <div>
          <h2 id="work-item-rescrape-title"><AppIcon className="section-title-icon" name="refresh" size={19} />重新刮削已整理作品</h2>
          <p>按番号重新查询元数据并预览 NFO、海报与横版图差异。确认前不会覆盖现有文件；视频与 STRM 文件始终保留原字节。</p>
        </div>
      </div>

      <form className="rescrape-form" onSubmit={(event) => void handlePreview(event)}>
        <div className="rescrape-form-row">
          <label className="field">
            作品编号
            <Input value={number} maxLength={100} placeholder="例如 IPX-535" onChange={(event) => setNumber(event.target.value)} disabled={previewBusy || applyBusy} required />
          </label>
          <div className="field">
            <span>媒体库目录</span>
            <code className="rescrape-target-path">媒体库 / {targetPath}</code>
          </div>
        </div>

        <fieldset className="rescrape-fieldset">
          <legend>元数据来源</legend>
          <div className="sources flex flex-wrap gap-4">
            {allAdapters.map((adapter) => (
              <label className="source-choice flex items-center gap-2" key={adapter.id}>
                <Checkbox checked={adapters.includes(adapter.id)} disabled={previewBusy || applyBusy} onCheckedChange={(checked) => toggleAdapter(adapter.id, checked === true)} />
                {adapter.label}
              </label>
            ))}
          </div>
          {adapters.includes("metatube") && (
            <div className="mt-3 max-w-xs">
              <Select
                label="MetaTube 上游"
                value={metaTubeUpstream}
                onValueChange={setMetaTubeUpstream}
                disabled={previewBusy || applyBusy}
                options={[
                  { value: "", label: "搜索全部 MetaTube 上游（默认）" },
                  ...metaTubeUpstreamOptions.map((upstream) => ({ value: upstream, label: upstream })),
                ]}
              />
            </div>
          )}
        </fieldset>

        <fieldset className="rescrape-fieldset">
          <legend>预览与更新范围</legend>
          <div className="sources flex flex-wrap gap-4">
            <label className="source-choice flex items-center gap-2">
              <Checkbox checked={includeNFO} disabled={previewBusy || applyBusy} onCheckedChange={(checked) => setIncludeNFO(checked === true)} />
              NFO 文件
            </label>
            <label className="source-choice flex items-center gap-2">
              <Checkbox checked={includePoster} disabled={previewBusy || applyBusy} onCheckedChange={(checked) => setIncludePoster(checked === true)} />
              竖版海报 (poster)
            </label>
            <label className="source-choice flex items-center gap-2">
              <Checkbox checked={includeCover} disabled={previewBusy || applyBusy} onCheckedChange={(checked) => setIncludeCover(checked === true)} />
              横版封面 (landscape)
            </label>
          </div>
        </fieldset>

        <div className="rescrape-actions">
          <Button type="submit" className="primary" disabled={previewBusy || applyBusy || !number.trim() || !adapters.length || (!includeNFO && !includePoster && !includeCover)}>
            {previewBusy && <AppIcon className="avda-status-spinner" name="refresh" size={15} />}
            {previewBusy ? "正在查询并生成差异预览…" : "重新查询并预览差异"}
          </Button>
          {(previewOp || applyOp) && (
            <Button type="button" disabled={previewBusy || applyBusy} onClick={() => { setPreviewOp(null); setApplyOp(null); setError(""); setPreservedCandidates([]); setSelectedCandidateKey(""); }}>
              清除预览
            </Button>
          )}
        </div>
      </form>

      {error && <p className="work-item-error" role="alert">{error}</p>}
      {previewOp?.status === "failed" && <p className="work-item-error" role="alert">{previewOp.error_message || "生成重新刮削预览失败。"}</p>}

      {plan && (
        <div className="rescrape-preview-box">
          {selectableCandidates.length > 1 && (
            <div className="metadata-candidate-picker" role="region" aria-label="选择元数据候选结果">
              <div className="metadata-candidate-picker-header">
                <p>
                  {plan.blockers?.length
                    ? `共检索到 ${selectableCandidates.length} 个候选结果，当前自动合并已阻止。请选择一个候选结果重新生成预览：`
                    : `共检索到 ${selectableCandidates.length} 个候选结果，可选择其中一个用于预览并确认应用：`}
                </p>
                {selectedCandidateKey && (
                  <Button
                    type="button"
                    disabled={previewBusy || applyBusy}
                    onClick={() => void submitPreview()}
                  >
                    重新查询全部已选来源
                  </Button>
                )}
              </div>
              <div className="metadata-candidate-list">
                {selectableCandidates.map((choice) => {
                  const sourceLabel = allAdapters.find((item) => item.id === choice.adapter)?.label || choice.adapter;
                  const fullSource = choice.upstream && choice.upstream.toLowerCase() !== sourceLabel.toLowerCase()
                    ? `${sourceLabel} · ${choice.upstream}`
                    : sourceLabel;
                  const isSelected = selectedCandidateKey === choice.key || (!selectedCandidateKey
                    && plan.metadata_result?.provenance?.title?.adapter === choice.adapter
                    && (!plan.metadata_result?.provenance?.title?.upstream || plan.metadata_result?.provenance?.title?.upstream === choice.upstream)
                    && (!plan.metadata_result?.provenance?.title?.upstream_id || plan.metadata_result?.provenance?.title?.upstream_id === choice.upstreamID));
                  return (
                    <div key={choice.key} className={`metadata-candidate-row${isSelected ? " is-selected" : ""}`}>
                      <div className="metadata-candidate-meta">
                        <div className="metadata-candidate-head">
                          <strong>{fullSource}</strong>
                          <code className="metadata-candidate-number">{choice.number || choice.reportedIdentity || "未知番号"}</code>
                          {!choice.exactMatch && <span className="metadata-candidate-mismatch">番号不完全一致</span>}
                          {isSelected && <span className="metadata-candidate-active">当前预览</span>}
                        </div>
                        {choice.title && <div className="metadata-candidate-title">{choice.title}</div>}
                        {(choice.releaseDate || choice.actors.length > 0) && (
                          <div className="metadata-candidate-detail">
                            {[choice.releaseDate, choice.actors.slice(0, 4).join("、")].filter(Boolean).join(" · ")}
                          </div>
                        )}
                      </div>
                      <Button
                        type="button"
                        className="metadata-candidate-action"
                        disabled={previewBusy || applyBusy}
                        onClick={() => {
                          if (choice.adapter === "metatube" && choice.upstream) {
                            setMetaTubeUpstream(choice.upstream);
                          }
                          void submitPreview({
                            adaptersOverride: [choice.adapter],
                            upstreamOverride: choice.adapter === "metatube" ? choice.upstream : "",
                            selectedCandidate: {
                              adapter: choice.adapter,
                              ...(choice.upstream ? { upstream: choice.upstream } : {}),
                              ...(choice.upstreamID ? { upstream_id: choice.upstreamID } : {}),
                              ...(choice.number ? { number: choice.number } : {}),
                            },
                            selectedKey: choice.key,
                            keepPreserved: true,
                          });
                        }}
                      >
                        {isSelected ? "重新预览此候选" : "使用此候选预览"}
                      </Button>
                    </div>
                  );
                })}
              </div>
            </div>
          )}
          <LibraryRescrapeDiffView plan={plan} />
          {!applyOp && previewOp?.status === "succeeded" && !plan.blockers?.length && (
            <div className="rescrape-confirm-bar">
              <p>请确认以上 NFO 与图片变更。若预览后目录内容被其他进程修改，更新会自动中止。</p>
              <Button type="button" className="primary" disabled={previewBusy || applyBusy} onClick={() => void handleApply()}>
                {applyBusy && <AppIcon className="avda-status-spinner" name="refresh" size={15} />}
                {applyBusy ? "正在更新元数据文件…" : "确认并更新元数据文件"}
              </Button>
            </div>
          )}
        </div>
      )}

      {applyOp && (
        <div className={`rescrape-apply-status status-${applyOp.status}`} role={applyOp.status === "failed" || applyOp.status === "needs_review" ? "alert" : "status"}>
          <h3>
            {applyOp.status === "pending" || applyOp.status === "running" ? "正在执行重新刮削更新…"
              : applyOp.status === "succeeded" ? "元数据文件已更新"
              : applyOp.status === "needs_review" ? "部分更新完成，请检查详情"
              : "更新未完成"}
          </h3>
          {applyOp.error_message && <p>{applyOp.error_message}</p>}
          {receipt && <LibraryRescrapeReceiptView receipt={receipt} />}
          {recoveryLabel && (
            <Button type="button" disabled={previewBusy || applyBusy} onClick={() => void handleRecovery()}>
              {submitting ? "正在生成恢复预览…" : recoveryLabel}
            </Button>
          )}
        </div>
      )}
    </section>
  );
}
