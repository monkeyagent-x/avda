import { useCallback, useEffect, useMemo, useState } from "react";
import { toast } from "sonner";
import { request, type WorkflowRunItem } from "./api";
import { AppIcon } from "./AppIcon";
import { Button, Select } from "./ui";

interface TaskWorkflow {
  id: string;
  name: string;
  enabled: boolean;
  deleted?: boolean;
  trigger: "media" | "release_watch";
}

interface TaskRunsResponse {
  items: WorkflowRunItem[];
  total: number;
}

const actorDirectoryWorkflowID = "actor-directory-audit";

function taskHref(run: WorkflowRunItem, returnWorkflowID: string) {
  const query = returnWorkflowID !== "all" ? `?return_workflow_id=${encodeURIComponent(returnWorkflowID)}` : "";
  return `#/tasks/${encodeURIComponent(run.workflow_id)}/${encodeURIComponent(run.id)}${query}`;
}

function timeLabel(value?: string) {
  if (!value) return "时间未知";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString("zh-CN");
}

function statusLabel(status: string) {
  return ({
    pending: "等待处理", running: "处理中", needs_confirmation: "等待确认",
    needs_review: "待核对", ready: "待核对", completed: "已完成", scanning: "扫描中", applying: "正在合并",
    interrupted: "服务重启中断", succeeded: "已完成", failed: "失败",
    cancelled: "已取消", skipped: "已跳过",
  } as Record<string, string>)[status] || status || "状态未知";
}

function triggerLabel(run: WorkflowRunItem) {
  if (run.source === "actor_directory_audit") return "演员目录核对";
  if (run.source === "aria2") return "aria2 下载完成";
  if (run.source === "release_watch") return "追更发现";
  if (run.trigger === "schedule") return "定时扫描";
  if (run.trigger === "manual") return "手动扫描";
  return run.trigger || "流程触发";
}

export default function WorkflowTaskListPage() {
  const [workflows, setWorkflows] = useState<TaskWorkflow[]>([]);
  const [runs, setRuns] = useState<WorkflowRunItem[]>([]);
  const [total, setTotal] = useState(0);
  const [workflowID, setWorkflowID] = useState(() => {
    const query = window.location.hash.split("?")[1] || "";
    return new URLSearchParams(query).get("workflow_id") || "all";
  });
  const [scanWorkflowID, setScanWorkflowID] = useState("");
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const [starting, setStarting] = useState(false);
  const [startingActorAudit, setStartingActorAudit] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);

  const load = useCallback(async (showRefresh = false, selectedWorkflow = workflowID) => {
    showRefresh ? setRefreshing(true) : setLoading(true);
    setError("");
    try {
      const [workflowResult, runResult] = await Promise.all([
        request<{ items: TaskWorkflow[] }>("/workflows?include_deleted=1"),
        request<TaskRunsResponse>(`/workflow-runs?limit=50${selectedWorkflow !== "all" ? `&workflow_id=${encodeURIComponent(selectedWorkflow)}` : ""}`),
      ]);
      setWorkflows(workflowResult.items || []);
      setRuns(runResult.items || []);
      setTotal(runResult.total || 0);
      setScanWorkflowID((current) => {
        const available = (workflowResult.items || []).filter((item) => item.enabled && !item.deleted && item.trigger === "media");
        return available.some((item) => item.id === current) ? current : available[0]?.id || "";
      });
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "读取流程任务失败。");
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, [workflowID]);

  useEffect(() => { void load(); }, [load]);

  const names = useMemo(() => new Map(workflows.map((workflow) => [workflow.id, workflow])), [workflows]);
  const scanOptions = workflows.filter((workflow) => workflow.enabled && !workflow.deleted && workflow.trigger === "media");
  const actorAuditOnly = workflowID === actorDirectoryWorkflowID;
  const hasOpenRuns = runs.some((run) => run.status === "pending" || run.status === "running");

  useEffect(() => {
    if (!hasOpenRuns) return;
    const timer = window.setInterval(() => { void load(true); }, 10_000);
    return () => window.clearInterval(timer);
  }, [hasOpenRuns, load]);

  const loadMore = async () => {
    setLoadingMore(true);
    setError("");
    try {
      const result = await request<TaskRunsResponse>(`/workflow-runs?limit=50&offset=${runs.length}${workflowID !== "all" ? `&workflow_id=${encodeURIComponent(workflowID)}` : ""}`);
      setRuns((current) => [...current, ...(result.items || [])]);
      setTotal(result.total);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "读取更多流程任务失败。");
    } finally {
      setLoadingMore(false);
    }
  };

  const changeFilter = (value: string) => {
    setWorkflowID(value);
    const query = value === "all" ? "" : `?workflow_id=${encodeURIComponent(value)}`;
    window.location.hash = `/tasks${query}`;
  };

  const startScan = async () => {
    if (!scanWorkflowID) return;
    setStarting(true);
    setError("");
    try {
      await request(`/workflows/${encodeURIComponent(scanWorkflowID)}/scan`, { method: "POST" });
      toast.success("目录扫描已提交，运行记录会出现在列表顶部。");
      await load(true);
    } catch (cause) {
      const message = cause instanceof Error ? cause.message : "启动目录扫描失败。";
      setError(message);
      toast.error(message);
    } finally {
      setStarting(false);
    }
  };

  const startActorDirectoryAudit = async () => {
    setStartingActorAudit(true);
    setError("");
    try {
      const result = await request<{ task: { id: string } }>("/directory-audits", { method: "POST", body: JSON.stringify({ root: "library" }) });
      toast.success("演员目录扫描已启动。");
      window.location.hash = `/tasks/${encodeURIComponent(actorDirectoryWorkflowID)}/${encodeURIComponent(result.task.id)}`;
    } catch (cause) {
      const message = cause instanceof Error ? cause.message : "启动演员目录核对失败。";
      setError(message);
      toast.error(message);
    } finally {
      setStartingActorAudit(false);
    }
  };

  return (
    <section className="workflow-task-index" aria-labelledby="workflow-task-index-title">
      <header className="page-header">
        <div>
          <h1 id="workflow-task-index-title"><AppIcon className="page-title-icon" name="tasks" size={27} />流程任务</h1>
          <p>每条记录代表一次独立运行。打开记录后，只查看这次运行及其候选操作。</p>
        </div>
        <a className="workflow-settings-link" href="#/workflows">管理流程编排 <span aria-hidden="true">→</span></a>
      </header>

      <div className={`workflow-task-index-tools${actorAuditOnly ? " is-actor-audit" : ""}`}>
        <label className="field">
          筛选工作流
          <Select
            label="筛选工作流"
            value={workflowID}
            onValueChange={changeFilter}
            options={[
              { value: "all", label: "全部工作流" },
              { value: actorDirectoryWorkflowID, label: "演员目录核对" },
              ...workflows.map((workflow) => ({ value: workflow.id, label: `${workflow.name}${workflow.deleted ? "（已删除）" : workflow.enabled ? "" : "（已停用）"}` })),
            ]}
          />
        </label>
        {!actorAuditOnly && <div className="workflow-task-scan-tools">
          <label className="field">
            手动扫描
            <Select
              label="手动扫描使用的工作流"
              value={scanWorkflowID}
              onValueChange={setScanWorkflowID}
              options={scanOptions.length
                ? scanOptions.map((workflow) => ({ value: workflow.id, label: workflow.name }))
                : [{ value: "", label: "没有可运行的媒体流程" }]}
            />
          </label>
          <Button className="primary" type="button" onClick={() => void startScan()} disabled={!scanWorkflowID || starting || startingActorAudit || refreshing}>
            <AppIcon name="refresh" size={16} />{starting ? "正在提交…" : "扫描导入目录"}
          </Button>
        </div>}
        <Button type="button" onClick={() => void load(true)} disabled={loading || refreshing || starting || startingActorAudit}>
          <AppIcon name="refresh" size={16} />{refreshing ? "正在刷新…" : "刷新任务"}
        </Button>
        <Button className={actorAuditOnly ? "primary" : undefined} type="button" onClick={() => void startActorDirectoryAudit()} disabled={starting || startingActorAudit || refreshing}>
          <AppIcon name="user" size={16} />{startingActorAudit ? "正在创建…" : actorAuditOnly ? "扫描演员目录" : "核对演员目录"}
        </Button>
      </div>

      {error && <p className="error-text mt-4" role="alert">{error}</p>}
      <section className="workflow-task-record-section" aria-labelledby="workflow-task-records-title">
        <div className="section-heading">
          <div>
            <h2 id="workflow-task-records-title">运行记录</h2>
            <p className="mb-0">{loading ? "正在读取…" : `显示 ${runs.length} / ${total} 条${workflowID === "all" ? "近期" : "所选工作流的"}任务记录`}</p>
          </div>
        </div>
        {loading && !runs.length ? <p className="muted mt-4" role="status">正在读取流程任务…</p> : runs.length ? (
          <ol className="workflow-task-records">
            {runs.map((run) => {
              const workflow = names.get(run.workflow_id);
              const actorAudit = run.source === "actor_directory_audit";
              const displayStatus = actorAudit ? run.special_status || run.status : run.status;
              const statusClass = actorAudit
                ? ({ ready: "needs_confirmation", completed: "succeeded", scanning: "running", applying: "running", interrupted: "failed" } as Record<string, string>)[displayStatus] || displayStatus
                : run.status;
              const updatedAt = run.updated_at || run.finished_at || run.started_at || run.created_at;
              return (
                <li className="workflow-task-record" key={run.id}>
                  <a className="workflow-task-record-link" href={taskHref(run, workflowID)}>
                    <span key={displayStatus} className={`workflow-task-record-status status-${statusClass} avda-state-change`}>
                      {(displayStatus === "running" || displayStatus === "scanning" || displayStatus === "applying") && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}
                      {statusLabel(displayStatus)}
                    </span>
                    <span className="workflow-task-record-main">
                      <strong>{actorAudit ? "演员目录核对" : workflow?.name || run.workflow_id}</strong>
                      <span>{actorAudit ? `媒体库扫描 · ${run.record_count || 0} 个演员目录 · ${run.preview_count || 0} 个核对预览` : `${triggerLabel(run)} · ${run.candidate_count} 个候选 · 版本 ${run.workflow_version}`}</span>
                      {run.progress_message && <small className="workflow-task-record-progress">{run.progress_message}</small>}
                      {run.error && <small>{run.error}</small>}
                    </span>
                    <time dateTime={updatedAt}>{timeLabel(updatedAt)}</time>
                    <span className="workflow-task-record-arrow" aria-hidden="true">→</span>
                  </a>
                </li>
              );
            })}
          </ol>
        ) : (
          <div className="empty compact mt-4"><p>{error ? "任务列表读取失败，请刷新后重试。" : "还没有流程运行记录。"}</p></div>
        )}
        {runs.length < total && <div className="mt-4 text-center"><Button type="button" onClick={() => void loadMore()} disabled={loadingMore}>{loadingMore ? "正在读取…" : "加载更多任务"}</Button></div>}
      </section>
    </section>
  );
}
