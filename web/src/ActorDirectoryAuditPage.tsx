import { useEffect, useMemo, useState } from "react";
import { request, type ActorDirectoryAuditGroup, type ActorDirectoryAuditTask, type ActorDirectoryWorkPreview } from "./api";
import { AppIcon } from "./AppIcon";
import { Button, Checkbox, Input } from "./ui";

const statusLabels: Record<ActorDirectoryAuditTask["status"], string> = {
  scanning: "扫描中",
  ready: "待核对",
  applying: "正在整理",
  cancelled: "已取消",
  failed: "扫描失败",
  interrupted: "服务重启中断",
};
const groupStatusLabels: Record<ActorDirectoryAuditGroup["state"], string> = {
  ready: "待确认",
  blocked: "有冲突",
  applying: "正在移动",
  completed: "已完成",
  partial: "部分完成",
  stale: "预览已过期",
  cancelled: "已取消",
  failed: "执行失败",
};

function formatBytes(value: number) {
  if (!Number.isFinite(value) || value < 0) return "—";
  if (value < 1024) return `${value} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let amount = value;
  for (const unit of units) {
    amount /= 1024;
    if (amount < 1024 || unit === "TB") return `${amount.toFixed(amount >= 10 ? 0 : 1)} ${unit}`;
  }
  return "—";
}

function fileStatus(action: string) {
  if (action === "move") return "将移动";
  if (action === "skip_identical") return "内容相同 · 保留原文件";
  if (action === "keep") return "已在目标目录";
  return "文件冲突 · 不能移动此作品";
}

function moveBytes(item: ActorDirectoryWorkPreview) {
  return item.files.reduce((sum, file) => sum + (file.action === "move" ? file.size : 0), 0);
}

function previewHref(taskID: string, groupID?: string, view: "selection" | "preview" = "selection") {
  const params = new URLSearchParams({ view });
  if (groupID) params.set("group_id", groupID);
  return `#/tasks/actor-directory-audit/${encodeURIComponent(taskID)}?${params.toString()}`;
}

function splitAliases(value: string) {
  return value.split(/[，、,\n]/).map((item) => item.trim()).filter(Boolean);
}

function WorkDiffCard({ item, checked, disabled, onCheckedChange }: {
  item: ActorDirectoryWorkPreview;
  checked: boolean;
  disabled: boolean;
  onCheckedChange: (value: boolean) => void;
}) {
  const workName = item.source_path.split("/").at(-1) || item.source_path;
  const canMove = item.move_count > 0;
  return (
    <article className={`actor-audit-work-card${item.action === "conflict" ? " has-conflict" : ""}${checked ? " is-selected" : ""}`}>
      <header className="actor-audit-work-card-header">
        <Checkbox checked={checked} disabled={disabled || !canMove} onCheckedChange={(value) => onCheckedChange(!!value)} />
        <div className="actor-audit-work-title">
          <strong>{workName}</strong>
          <span>{item.move_count} 个文件待移动 · 共 {formatBytes(item.total_bytes)}</span>
        </div>
        <span className={`actor-audit-action action-${item.action}`}>{item.action === "conflict" ? "有冲突" : canMove ? "可移动" : "无需移动"}</span>
      </header>
      <div className="actor-audit-diff-head" aria-label="来源和目标目录">
        <div><small>来源目录</small><code title={item.source_path}>{item.source_path}</code></div>
        <span aria-hidden="true">→</span>
        <div><small>目标目录</small><code title={item.target_path}>{item.target_path}</code></div>
      </div>
      <div className="actor-audit-diff-files">
        {item.files.map((file) => (
          <div className="actor-audit-diff-file" key={`${file.source}:${file.target}`}>
            <div className="actor-audit-diff-file-path" title={file.source}>{file.source.split("/").at(-1) || file.source}</div>
            <span className="actor-audit-diff-arrow" aria-hidden="true">→</span>
            <div className="actor-audit-diff-file-path target" title={file.target}>{file.target.split("/").at(-1) || file.target}</div>
            <div className="actor-audit-diff-file-meta">
              <span>{formatBytes(file.size)}</span>
              <span className={`actor-audit-file-status action-${file.action}`}>{fileStatus(file.action)}</span>
              {file.reason && <small>{file.reason}</small>}
            </div>
          </div>
        ))}
      </div>
    </article>
  );
}

export default function ActorDirectoryAuditPage({ taskID, view = "selection", groupID }: { taskID: string; view?: string; groupID?: string }) {
  const [task, setTask] = useState<ActorDirectoryAuditTask | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [canonicalName, setCanonicalName] = useState("");
  const [aliasesText, setAliasesText] = useState("");
  const [selectedWorkPaths, setSelectedWorkPaths] = useState<string[]>([]);

  const selectedDirectories = useMemo(() => (task?.directories || []).filter((item) => selected.includes(item.path)), [task?.directories, selected]);
  const activeGroup = useMemo(() => task?.groups.find((group) => group.id === groupID), [task?.groups, groupID]);
  const isPreview = view === "preview" && !!groupID;

  const loadTask = async (signal?: AbortSignal) => {
    const result = await request<{ task: ActorDirectoryAuditTask }>(`/directory-audits/${encodeURIComponent(taskID)}`, { signal });
    setTask(result.task);
  };

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    void loadTask(controller.signal).catch((reason) => {
      if (!controller.signal.aborted) setError(reason instanceof Error ? reason.message : "读取目录核对任务失败。");
    }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [taskID]);

  useEffect(() => {
    if (!taskID || (task?.status !== "scanning" && task?.status !== "applying")) return;
    const timer = window.setInterval(() => {
      void loadTask().catch((reason) => setError(reason instanceof Error ? reason.message : "刷新任务状态失败。"));
    }, 1200);
    return () => window.clearInterval(timer);
  }, [taskID, task?.status]);

  useEffect(() => {
    if (!activeGroup) return;
    setCanonicalName(activeGroup.canonical_name);
    setAliasesText((activeGroup.aliases || []).join(", "));
    setSelectedWorkPaths(activeGroup.selected_work_paths || (activeGroup.work_preview || []).filter((item) => item.selected).map((item) => item.source_path));
  }, [activeGroup?.id]);

  const startScan = async () => {
    setBusy(true); setError("");
    try {
      const result = await request<{ task: ActorDirectoryAuditTask }>("/directory-audits", { method: "POST", body: JSON.stringify({ root: "library" }) });
      window.location.hash = previewHref(result.task.id);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "创建扫描任务失败。");
    } finally { setBusy(false); }
  };

  const cancelScan = async () => {
    if (!taskID) return;
    const message = task?.status === "applying"
      ? "关闭会中止当前目录移动；已经移动的文件不会回滚。是否继续？"
      : task?.status === "scanning"
        ? "中止当前扫描？扫描不会修改媒体文件。"
        : "关闭这条演员目录核对任务？已完成的目录变更会保留。";
    if (!window.confirm(message)) return;
    setBusy(true); setError("");
    try {
      await request(`/directory-audits/${encodeURIComponent(taskID)}/cancel`, { method: "POST" });
      await loadTask();
    } catch (reason) { setError(reason instanceof Error ? reason.message : "关闭任务失败。"); }
    finally { setBusy(false); }
  };

  const saveGroup = async (groupIDToSave?: string, paths = selected, values?: { canonicalName: string; aliasesText: string }, selectedWorks?: string[]) => {
    const payload: Record<string, unknown> = {
      directory_paths: paths,
      canonical_name: (values?.canonicalName ?? canonicalName).trim(),
      aliases: splitAliases(values?.aliasesText ?? aliasesText),
    };
    if (selectedWorks !== undefined) payload.selected_work_paths = selectedWorks;
    setBusy(true); setError("");
    try {
      const endpoint = `/directory-audits/${encodeURIComponent(taskID)}/groups${groupIDToSave ? `/${encodeURIComponent(groupIDToSave)}` : ""}`;
      const result = await request<{ task: ActorDirectoryAuditTask; group: ActorDirectoryAuditGroup }>(endpoint, { method: groupIDToSave ? "PUT" : "POST", body: JSON.stringify(payload) });
      setTask(result.task);
      setSelected([]);
      setCanonicalName(result.group.canonical_name);
      setAliasesText((result.group.aliases || []).join(", "));
      setSelectedWorkPaths(result.group.selected_work_paths || []);
      window.location.hash = previewHref(taskID, result.group.id, "preview");
      return result.group;
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "生成整理预览失败。");
      return null;
    } finally { setBusy(false); }
  };

  const updatePreview = async (group: ActorDirectoryAuditGroup, works = selectedWorkPaths) => {
    setBusy(true); setError("");
    try {
      const result = await request<{ task: ActorDirectoryAuditTask; group: ActorDirectoryAuditGroup }>(`/directory-audits/${encodeURIComponent(taskID)}/groups/${encodeURIComponent(group.id)}`, {
        method: "PUT",
        body: JSON.stringify({ directory_paths: group.directory_paths, canonical_name: canonicalName.trim(), aliases: splitAliases(aliasesText), selected_work_paths: works }),
      });
      setTask(result.task);
      setCanonicalName(result.group.canonical_name);
      setAliasesText((result.group.aliases || []).join(", "));
      setSelectedWorkPaths(result.group.selected_work_paths || []);
      return result.group;
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "更新整理预览失败。");
      return null;
    } finally { setBusy(false); }
  };

  const applyGroup = async (group: ActorDirectoryAuditGroup) => {
    if (!taskID) return;
    const chosen = (group.work_preview || []).filter((item) => selectedWorkPaths.includes(item.source_path));
    const conflictCount = chosen.filter((item) => item.action === "conflict").length;
    const moveCount = chosen.reduce((sum, item) => sum + item.move_count, 0);
    const bytesToMove = chosen.reduce((sum, item) => sum + moveBytes(item), 0);
    if (canonicalName.trim() !== group.canonical_name) {
      setError("目标演员目录名已修改，请先更新预览，再确认移动。");
      return;
    }
    if (conflictCount > 0) {
      setError("所选作品目录里有文件冲突。请取消勾选冲突作品，或调整目标目录后重新预览。");
      return;
    }
    if (moveCount === 0 || selectedWorkPaths.length === 0) {
      setError("请至少选择一个有待移动文件的作品目录。");
      return;
    }
    if (!window.confirm(`将整理 ${selectedWorkPaths.length} 个作品目录中的 ${moveCount} 个文件（${formatBytes(bytesToMove)}）。确认移动？`)) return;

    setBusy(true); setError("");
    try {
      const saved = await request<{ task: ActorDirectoryAuditTask; group: ActorDirectoryAuditGroup }>(`/directory-audits/${encodeURIComponent(taskID)}/groups/${encodeURIComponent(group.id)}`, {
        method: "PUT",
        body: JSON.stringify({ directory_paths: group.directory_paths, canonical_name: canonicalName.trim(), aliases: splitAliases(aliasesText), selected_work_paths: selectedWorkPaths }),
      });
      setTask(saved.task);
      if (saved.group.state !== "ready" || saved.group.move_count === 0) {
        setError(saved.group.blockers?.[0] || "当前预览不可执行，请检查冲突或作品选择。");
        return;
      }
      await request(`/directory-audits/${encodeURIComponent(taskID)}/groups/${encodeURIComponent(group.id)}/apply`, { method: "POST" });
      await loadTask();
    } catch (reason) { setError(reason instanceof Error ? reason.message : "提交作品目录整理失败。"); }
    finally { setBusy(false); }
  };

  const toggleDirectory = (directory: string, checked: boolean) => {
    setSelected((current) => checked ? [...current, directory] : current.filter((item) => item !== directory));
  };

  if (loading && !task) return <section className="actor-audit-page"><p className="actor-audit-empty">正在读取目录核对任务…</p></section>;
  if (!task) return <section className="actor-audit-page"><p className="actor-audit-error" role="alert">{error || "目录核对任务不存在。"}</p><a href="#/tasks?workflow_id=actor-directory-audit">返回流程任务</a></section>;

  const allSelected = task.directories.length > 0 && selected.length === task.directories.length;
  const selectedWorkItems = activeGroup?.work_preview?.filter((item) => selectedWorkPaths.includes(item.source_path)) || [];
  const selectedMoveCount = selectedWorkItems.reduce((sum, item) => sum + item.move_count, 0);
  const selectedConflictCount = selectedWorkItems.filter((item) => item.action === "conflict").length;
  const previewDirty = !!activeGroup && canonicalName.trim() !== activeGroup.canonical_name;

  return (
    <section className="actor-audit-page" aria-labelledby="actor-audit-title">
      <a className="actor-audit-back" href="#/tasks?workflow_id=actor-directory-audit"><span aria-hidden="true">←</span>返回目录核对任务列表</a>
      <header className="page-header actor-audit-header actor-audit-detail-header">
        <div>
          <h1 id="actor-audit-title">演员目录核对 <small>{task.id}</small></h1>
          <p>扫描演员目录和 NFO，再按作品目录预览整理结果。扫描与预览都不会修改媒体文件。</p>
        </div>
        <div className="actor-audit-header-actions">
          <span className={`actor-audit-status status-${task.status}`}>{statusLabels[task.status]}</span>
          {task.status !== "cancelled" ? <Button type="button" onClick={() => void cancelScan()} disabled={busy}>{task.status === "scanning" ? "中止扫描" : task.status === "applying" ? "关闭并中止移动" : "关闭任务"}</Button> : null}
          {task.status === "cancelled" || task.status === "failed" || task.status === "interrupted" ? <Button type="button" className="primary" onClick={() => void startScan()} disabled={busy}>重新扫描</Button> : null}
        </div>
      </header>

      <nav className="actor-audit-steps" aria-label="目录核对步骤">
        <span className={!isPreview ? "is-active" : "is-complete"}><b>1</b>选择演员目录</span><i aria-hidden="true">→</i><span className={isPreview ? "is-active" : ""}><b>2</b>预览并确认作品移动</span>
      </nav>

      {error && <p className="actor-audit-error" role="alert">{error}</p>}
      {task.error && <p className="actor-audit-note" role="status">{task.error}</p>}

      <p className="actor-audit-summary" aria-label="扫描摘要">本次扫描：{task.directories.length} 个演员目录 · {task.directories.reduce((sum, item) => sum + item.video_count, 0)} 个视频 · {task.directories.reduce((sum, item) => sum + item.nfo_count, 0)} 个 NFO · {task.groups.length} 个整理预览</p>

      {!isPreview ? <>
        {(task.suggestions || []).length > 0 && <section className="actor-audit-suggestions" aria-labelledby="actor-audit-suggestions-title">
          <div><h2 id="actor-audit-suggestions-title">已确认别名</h2><p>来自之前确认的演员目录关系。打开预览后仍需逐作品确认。</p></div>
          <div className="actor-audit-suggestion-list">{task.suggestions.map((suggestion) => {
            const saved = task.groups.find((group) => group.canonical_name === suggestion.canonical_name && suggestion.directory_paths.every((path) => group.directory_paths.includes(path)));
            return <article key={`${suggestion.canonical_name}:${suggestion.directory_paths.join("|")}`}>
              <div><strong>{suggestion.canonical_name}</strong><span>{suggestion.directory_paths.join(" + ")}</span><small>{suggestion.reason}</small></div>
              <Button type="button" disabled={busy || task.status !== "ready"} onClick={() => {
                if (saved) window.location.hash = previewHref(taskID, saved.id, "preview");
                else { setSelected(suggestion.directory_paths); setCanonicalName(suggestion.canonical_name); setAliasesText(suggestion.aliases.join(", ")); }
              }}>{saved ? "打开整理预览" : "选择这些目录"}</Button>
            </article>;
          })}</div>
        </section>}

        <section className="actor-audit-sheet" aria-labelledby="actor-audit-directories-title">
          <div className="actor-audit-section-heading">
            <div><h2 id="actor-audit-directories-title">第 1 步 · 选择演员目录</h2><p>勾选你认为属于同一演员的目录。MetaTube 会核对演员资料和曾用名，无法核实时会标明，需要你人工判断。</p></div>
            <span className="actor-audit-count">{task.directories.length} 个目录</span>
          </div>
          {task.status === "scanning" ? <div className="actor-audit-empty"><strong>正在扫描目录和 NFO</strong><span>大媒体库可能需要一些时间。扫描期间不会移动或写入文件。</span></div> : task.directories.length === 0 ? <div className="actor-audit-empty"><strong>没有发现演员目录</strong><span>请确认媒体库使用“按演员 / 作品编号”整理，且目录配置正确。</span></div> : <>
            <div className="actor-audit-selection-bar">
              <label className="actor-audit-select-all"><Checkbox checked={allSelected} onCheckedChange={(value) => setSelected(value ? task.directories.map((item) => item.path) : [])} />全选</label>
              <span>{selected.length} 个目录已选</span>
              <Button type="button" className="primary" disabled={selected.length < 1 || busy || task.status !== "ready"} onClick={() => void saveGroup(undefined, selected, { canonicalName, aliasesText })}>
                <span aria-hidden="true">→</span>下一步：整理预览
              </Button>
            </div>
            <div className="actor-audit-table-wrap">
              <table className="actor-audit-table">
                <thead><tr><th aria-label="选择" /><th>演员目录</th><th>作品目录</th><th>视频</th><th>NFO</th><th>目录大小</th><th>NFO 演员名</th></tr></thead>
                <tbody>{task.directories.map((directory) => <tr key={directory.path}>
                  <td><Checkbox checked={selected.includes(directory.path)} onCheckedChange={(value) => toggleDirectory(directory.path, !!value)} /></td>
                  <td><strong className="actor-audit-folder-name">{directory.name}</strong></td>
                  <td>{directory.work_count}</td><td>{directory.video_count}</td><td>{directory.nfo_count}</td><td>{formatBytes(directory.total_bytes)}</td>
                  <td><div className="actor-audit-tags">{(directory.actor_names || []).slice(0, 8).map((name) => <span key={name}>{name}</span>)}{(directory.actor_names || []).length > 8 && <small>+{directory.actor_names!.length - 8}</small>}{!directory.actor_names?.length && <small>无 NFO 演员信息</small>}</div></td>
                </tr>)}</tbody>
              </table>
            </div>
          </>}
        </section>

        {task.groups.length > 0 && <section className="actor-audit-groups" aria-labelledby="actor-audit-previews-title">
          <div className="actor-audit-section-heading"><div><h2 id="actor-audit-previews-title">本任务的整理预览</h2><p>每条预览只包含当前选中的演员目录和作品移动清单。</p></div></div>
          <div className="actor-audit-saved-groups">{task.groups.slice().reverse().map((group) => <article className="actor-audit-saved-group" key={group.id}>
            <div><span className={`actor-audit-status status-${group.state}`}>{groupStatusLabels[group.state]}</span><strong>{group.directory_paths.join(" + ")} <span aria-hidden="true">→</span> {group.canonical_name}</strong><small>{group.selected_work_paths?.length || 0} 个作品目录 · {group.move_count} 个文件 · {formatBytes(group.total_bytes)}</small></div>
            <Button type="button" onClick={() => { setSelected(group.directory_paths); window.location.hash = previewHref(taskID, group.id, "preview"); }}>{group.state === "completed" ? "查看结果" : "打开预览"}</Button>
          </article>)}</div>
        </section>}
      </> : !activeGroup ? <section className="actor-audit-sheet"><p className="actor-audit-error">找不到这条整理预览。</p><Button type="button" onClick={() => { window.location.hash = previewHref(taskID); }}>返回选择页面</Button></section> : <>
        <section className="actor-audit-preview-intro">
          <div>
            <span className="actor-audit-eyebrow">第 2 步 · 来源 → 目标</span>
            <h2>{activeGroup.directory_paths.join(" + ")} <span aria-hidden="true">→</span> {canonicalName || activeGroup.canonical_name}</h2>
            <p>按作品目录选择移动；未选的作品保持原位。确认后会执行文件移动，不会复制后再删除。</p>
          </div>
          <span className={`actor-audit-status status-${activeGroup.state}`}>{groupStatusLabels[activeGroup.state]}</span>
        </section>

        <section className="actor-audit-identity" aria-labelledby="actor-audit-identity-title">
          <div className="actor-audit-section-heading"><div><h3 id="actor-audit-identity-title">演员身份核对</h3><p>优先读取 MetaTube 演员资料中的现名和别名；只有同一资料 ID 关联所选目录时才自动确认。</p></div></div>
          {activeGroup.identity_status === "confirmed" ? <div className="actor-audit-identity-confirmed"><AppIcon name="check" size={18} /><div><strong>MetaTube 已找到共同演员资料</strong><span>规范名建议：{activeGroup.identity_evidence?.find((item) => item.matched)?.canonical_name || activeGroup.canonical_name}</span></div></div> : <p className="actor-audit-identity-caution">{activeGroup.identity_status === "not_configured" ? "MetaTube 尚未配置，无法自动核对；请检查演员资料后再决定是否移动。" : activeGroup.identity_status === "ambiguous" ? "MetaTube 返回多个可能的演员资料，系统没有自动合并；请人工核对现名和曾用名。" : activeGroup.identity_status === "unavailable" ? "MetaTube 查询失败或超时，系统没有自动合并；可稍后重试或人工核对。" : "MetaTube 没有提供足够的别名证据，系统没有自动合并；请人工核对目录关系。"}</p>}
          <div className="actor-audit-identity-evidence">{(activeGroup.identity_evidence || []).map((item, index) => <div key={`${item.directory_path}:${item.provider}:${item.provider_id}:${index}`}>
            <strong>{item.directory_path}</strong><span>MetaTube 查询：{item.query_name}</span>{item.canonical_name && <span>资料现名：{item.canonical_name}</span>}{item.aliases?.length ? <span>资料别名：{item.aliases.join("、")}</span> : null}{item.provider && <small>{item.provider}{item.provider_id ? ` · ${item.provider_id}` : ""}</small>}{item.error && <small className="is-error">{item.error}</small>}
          </div>)}</div>
        </section>

        <section className="actor-audit-sheet actor-audit-target-sheet">
          <div className="actor-audit-form-grid">
            <label className="field">整理到的演员目录<Input value={canonicalName} onChange={(event) => setCanonicalName(event.target.value)} maxLength={256} disabled={busy || activeGroup.state === "applying" || activeGroup.state === "completed"} /></label>
            <label className="field">补充目录别名（可选）<Input value={aliasesText} onChange={(event) => setAliasesText(event.target.value)} maxLength={2048} placeholder="多个名称用逗号分开" disabled={busy || activeGroup.state === "applying" || activeGroup.state === "completed"} /><small>确认移动后保存为后续入库的演员目录别名，不会改写 NFO。</small></label>
          </div>
          {previewDirty && <div className="actor-audit-stale-notice">目标目录名已变更。先更新预览，核对新的目标路径后再移动。</div>}
          <div className="actor-audit-selection-bar actor-audit-work-selection-bar">
            <label className="actor-audit-select-all"><Checkbox checked={!!activeGroup.work_preview?.length && selectedWorkPaths.length === activeGroup.work_preview.filter((item) => item.move_count > 0 && !item.source_path.endsWith("/_根目录")).length} onCheckedChange={(value) => setSelectedWorkPaths(value ? activeGroup.work_preview?.filter((item) => item.move_count > 0 && !item.source_path.endsWith("/_根目录")).map((item) => item.source_path) || [] : [])} />选择所有可移动作品</label>
              <span>已选 {selectedWorkPaths.length} 部 · {selectedMoveCount} 个待移动文件 · {formatBytes(selectedWorkItems.reduce((sum, item) => sum + moveBytes(item), 0))}{selectedConflictCount ? ` · ${selectedConflictCount} 部有冲突` : ""}</span>
            {previewDirty ? <Button type="button" className="primary" disabled={busy} onClick={() => void updatePreview(activeGroup)}>{busy ? "更新中…" : "更新整理预览"}</Button> : null}
          </div>
          <div className="actor-audit-work-diff-list">
            {(activeGroup.work_preview || []).map((item) => <WorkDiffCard key={item.source_path} item={item} checked={selectedWorkPaths.includes(item.source_path)} disabled={busy || activeGroup.state === "applying" || activeGroup.state === "completed"} onCheckedChange={(checked) => setSelectedWorkPaths((current) => checked ? [...current, item.source_path] : current.filter((path) => path !== item.source_path))} />)}
            {(activeGroup.work_preview || []).length === 0 && <div className="actor-audit-empty"><strong>没有可比较的作品文件</strong><span>请重新扫描目录，再生成预览。</span></div>}
          </div>
          {activeGroup.blockers?.map((blocker) => <p className="actor-audit-blocker" key={blocker}>{blocker}</p>)}
          {activeGroup.message && <p className={`actor-audit-note${activeGroup.state === "failed" || activeGroup.state === "partial" ? " is-warning" : ""}`} role="status">{activeGroup.message}</p>}
          <footer className="actor-audit-preview-footer">
            <Button type="button" disabled={busy} onClick={() => { setSelected(activeGroup.directory_paths); window.location.hash = previewHref(taskID); }}>返回选择目录</Button>
            <div>
              {activeGroup.state === "ready" && <Button type="button" className="primary" disabled={busy || task.status !== "ready" || previewDirty || selectedMoveCount === 0 || selectedConflictCount > 0} onClick={() => void applyGroup(activeGroup)}>{busy ? "正在提交…" : `确认移动 ${selectedWorkPaths.length} 部作品`}</Button>}
              {(activeGroup.state === "stale" || activeGroup.state === "blocked" || activeGroup.state === "failed" || activeGroup.state === "partial" || activeGroup.state === "cancelled") && <Button type="button" className="primary" disabled={busy || task.status !== "ready"} onClick={() => void updatePreview(activeGroup, selectedWorkPaths)}>{busy ? "刷新中…" : "重新生成预览"}</Button>}
            </div>
          </footer>
        </section>
      </>}
    </section>
  );
}
