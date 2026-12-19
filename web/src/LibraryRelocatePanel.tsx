import { useEffect, useState } from "react";
import { request } from "./api";
import { AppIcon } from "./AppIcon";
import { Button, Input } from "./ui";

interface LibraryRelocateFile {
  name: string;
  size: number;
  fingerprint: string;
}

interface LibraryRelocatePlan {
  version: string;
  source_directory: string;
  target_directory: string;
  files: LibraryRelocateFile[];
  total_bytes: number;
  warnings: string[];
  blockers: string[];
}

interface LibraryRelocateReceipt {
  source_directory: string;
  target_directory: string;
  file_count: number;
  moved_bytes: number;
  completed_at: string;
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

export function LibraryRelocatePanel({
  sourcePath,
  identity,
  refreshSignal = 0,
  onRelocated,
}: {
  sourcePath: string;
  identity: string;
  refreshSignal?: number;
  onRelocated: (newTargetDir: string) => void;
}) {
  const [targetPath, setTargetPath] = useState("");
  const [suggestedTarget, setSuggestedTarget] = useState("");
  const [plan, setPlan] = useState<LibraryRelocatePlan | null>(null);
  const [receipt, setReceipt] = useState<LibraryRelocateReceipt | null>(null);
  const [loadingSuggestion, setLoadingSuggestion] = useState(false);
  const [previewing, setPreviewing] = useState(false);
  const [applying, setApplying] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    setPlan(null);
    setReceipt(null);
    setError("");
    setTargetPath("");
    setSuggestedTarget("");
  }, [sourcePath]);

  useEffect(() => {
    if (!sourcePath) return;
    let active = true;
    setLoadingSuggestion(true);
    void request<{ plan: LibraryRelocatePlan; suggested_target_directory?: string }>("/media/library-relocate-preview", {
      method: "POST",
      body: JSON.stringify({
        source_path: sourcePath,
        number: identity,
      }),
    }).then((response) => {
      if (!active) return;
      const suggested = response.suggested_target_directory || response.plan.target_directory || "";
      setSuggestedTarget(suggested);
      setTargetPath((current) => current || suggested);
    }).catch(() => {
      if (active) setSuggestedTarget("");
    }).finally(() => {
      if (active) setLoadingSuggestion(false);
    });
    return () => { active = false; };
  }, [sourcePath, identity, refreshSignal]);

  const handlePreview = async (overrideTarget?: string) => {
    setError("");
    setReceipt(null);
    setPreviewing(true);
    try {
      const requestedTarget = (overrideTarget !== undefined ? overrideTarget : targetPath).trim();
      const response = await request<{ plan: LibraryRelocatePlan; suggested_target_directory?: string }>("/media/library-relocate-preview", {
        method: "POST",
        body: JSON.stringify({
          source_path: sourcePath,
          ...(requestedTarget ? { target_path: requestedTarget } : {}),
          number: identity,
        }),
      });
      setPlan(response.plan);
      if (response.suggested_target_directory) {
        setSuggestedTarget(response.suggested_target_directory);
      }
      setTargetPath(response.plan.target_directory);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "生成目录归位预览失败。");
    } finally {
      setPreviewing(false);
    }
  };

  const handleApply = async () => {
    if (!plan || plan.blockers?.length || previewing || applying) return;
    setError("");
    setApplying(true);
    try {
      const { receipt: applied } = await request<{ receipt: LibraryRelocateReceipt }>("/media/library-relocate-apply", {
        method: "POST",
        body: JSON.stringify({
          source_path: plan.source_directory,
          target_path: plan.target_directory,
          plan_version: plan.version,
          confirmed: true,
        }),
      });
      setReceipt(applied);
      setPlan(null);
      onRelocated(applied.target_directory);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "移动作品目录失败。");
    } finally {
      setApplying(false);
    }
  };

  const needsRelocate = Boolean(suggestedTarget && suggestedTarget !== sourcePath);
  const busy = previewing || applying;

  return (
    <section className="work-item-context-section relocate-panel" aria-labelledby="work-item-relocate-title">
      <div className="work-item-section-heading">
        <div>
          <h2 id="work-item-relocate-title"><AppIcon className="section-title-icon" name="folder" size={19} />移动作品目录（归位）</h2>
          <p>按媒体库目录规则原子移动当前作品目录（不复制字节、不修改视频与 STRM），移走后仅删除完全空的父目录。</p>
        </div>
      </div>

      {needsRelocate && !plan && !receipt && (
        <div className="relocate-suggestion" role="status">
          <span>
            已可归位到 <code>媒体库 / {suggestedTarget}</code>
          </span>
          <Button
            type="button"
            disabled={busy}
            onClick={() => {
              setTargetPath(suggestedTarget);
              void handlePreview(suggestedTarget);
            }}
          >
            {previewing ? "生成中…" : "生成预览"}
          </Button>
        </div>
      )}

      <div className="relocate-form-grid">
        <div className="field">
          <span>当前目录</span>
          <code className="rescrape-target-path">媒体库 / {sourcePath}</code>
        </div>
        <label className="field">
          目标目录（相对媒体库根目录）
          <Input
            value={targetPath}
            maxLength={512}
            placeholder={loadingSuggestion ? "正在计算建议目录…" : "例如 小倉由菜/STAR-886"}
            onChange={(event) => {
              setTargetPath(event.target.value);
              setPlan(null);
            }}
            disabled={busy}
          />
        </label>
      </div>

      <div className="rescrape-actions">
        <Button type="button" disabled={busy || !targetPath.trim()} onClick={() => void handlePreview()}>
          {previewing && <AppIcon className="avda-status-spinner" name="refresh" size={15} />}
          {previewing ? "正在生成归位预览…" : "生成归位预览"}
        </Button>
        {plan && (
          <Button type="button" disabled={busy} onClick={() => { setPlan(null); setError(""); }}>
            清除预览
          </Button>
        )}
      </div>

      {error && <p className="work-item-error" role="alert">{error}</p>}

      {plan && (
        <div className="relocate-preview">
          <div className="relocate-path-diff">
            <div>
              <small>源目录</small>
              <code>媒体库 / {plan.source_directory}</code>
            </div>
            <span className="rescrape-art-arrow" aria-hidden="true">→</span>
            <div>
              <small>目标目录</small>
              <code>媒体库 / {plan.target_directory}</code>
            </div>
          </div>
          <p className="relocate-summary">
            共 {plan.files.length} 个条目，总大小 {formatBytes(plan.total_bytes)}（原子重命名，不复制字节）
          </p>
          {!!plan.blockers?.length && (
            <ul className="operation-result-alert" role="alert">
              {plan.blockers.map((blocker) => <li key={blocker}>{blocker}</li>)}
            </ul>
          )}
          {!!plan.warnings?.length && (
            <ul className="operation-result-note">
              {plan.warnings.map((warning) => <li key={warning}>{warning}</li>)}
            </ul>
          )}
          {!plan.blockers?.length && (
            <div className="rescrape-confirm-bar">
              <p>确认将整个作品目录移动到新位置。若移走后原父目录变空，会自动清理空父目录（不影响非空兄弟目录）。</p>
              <Button type="button" className="primary" disabled={busy} onClick={() => void handleApply()}>
                {applying && <AppIcon className="avda-status-spinner" name="refresh" size={15} />}
                {applying ? "正在移动目录…" : "确认并移动目录"}
              </Button>
            </div>
          )}
        </div>
      )}

      {receipt && (
        <p className="relocate-receipt" role="status">
          已将 {receipt.file_count} 个条目从 <code>{receipt.source_directory}</code> 移动到 <code>{receipt.target_directory}</code>。
        </p>
      )}
    </section>
  );
}
