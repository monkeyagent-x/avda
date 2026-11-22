import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { toast } from "sonner";
import { Button, Checkbox, Input, Select } from "./ui";
import { AppIcon } from "./AppIcon";
import { workbenchHref } from "./workContext";
import { request, type Adapter, type FilePlan, type IntegrationUpstreams, type JavDBUserList, type JavDBUserListsResponse, type MediaRoot, type ReleaseList } from "./api";
import { FilePlanDiff } from "./FilePlanDiff";
import CachedExternalImage from "./CachedExternalImage";

type WorkflowTrigger = "media" | "release_watch";
type WorkflowStepKind = "metadata.lookup" | "files.preview" | "files.apply" | "subtitles.search" | "notion.upsert" | "media_server.refresh" | "javdb.remove_from_list" | "javdb.add_to_list" | "release_list.add" | "release_list.remove" | "javlibrary.mark_owned";
type WorkflowMode = "automatic" | "confirm";

interface WorkflowStep {
  id: string;
  kind: WorkflowStepKind;
  mode: WorkflowMode;
  config?: Record<string, unknown>;
}

interface WorkflowScan {
  enabled: boolean;
  interval_minutes: number;
  stable_seconds: number;
  recursive: boolean;
  aria2_completed_enabled: boolean;
}

type WorkflowFilePlan = FilePlan;

interface Workflow {
  id: string;
  name: string;
  trigger: WorkflowTrigger;
  enabled: boolean;
  deleted?: boolean;
  version: number;
  steps: WorkflowStep[];
  scan: WorkflowScan;
  updated_at: string;
}

interface WorkflowDraft {
  name: string;
  trigger: WorkflowTrigger;
  enabled: boolean;
  steps: WorkflowStep[];
  scan: WorkflowScan;
}

interface WorkflowRun {
  id: string;
  workflow_id: string;
  workflow_version: number;
  status: string;
  trigger: string;
  source?: string;
  candidate_count: number;
  created_at?: string;
  started_at?: string;
  finished_at?: string;
  updated_at?: string;
  error?: string;
  progress_message?: string;
  next_check_at?: string;
}

export interface WorkflowCandidate {
  id: string;
  run_id: string;
  workflow_id: string;
  source_root_id?: string;
  source_path: string;
  release_item_id?: string;
  release_item_title?: string;
  identity: string;
  size: number;
  mtime: string;
  status: string;
  current_step: string;
  operation_id: string;
  error: string;
  overrides?: Record<string, { value: unknown; locked: boolean }>;
  can_repair?: boolean;
  can_retry?: boolean;
  can_recover_operation?: boolean;
  requires_notion_absence_confirmation?: boolean;
  can_regenerate_preview?: boolean;
  operation_kind?: string;
  operation_status?: string;
  operation_error_code?: string;
  can_reconcile_javdb_removal?: boolean;
  subtitle_search?: WorkflowSubtitleSearch;
  file_plan?: WorkflowFilePlan;
  suggested_title?: string;
  suggested_actors?: string[];
  cover_url?: string;
  suggestions?: WorkflowMetadataSuggestion[];
  created_at: string;
  updated_at: string;
}

interface WorkflowSubtitleSearch {
  number: string;
  root: MediaRoot;
  video_path: string;
  skipped?: boolean;
  skip_reason?: string;
  items: { id: string; title: string; description?: string; languages: { code: string; label: string }[] }[];
  checked: number;
  truncated?: boolean;
  warnings?: string[];
}

interface WorkflowMetadataSuggestion {
  number: string;
  title: string;
  actors?: string[];
  adapter?: string;
  upstream?: string;
}

interface WorkflowListResponse {
  items: Workflow[];
  import_root?: string;
}

interface WorkflowRunsResponse {
  items: WorkflowRun[];
}

interface WorkflowCandidatesResponse {
  items: WorkflowCandidate[];
}

interface MetadataAdapterInfo {
  id: Adapter;
  configured: boolean;
}

interface WorkflowRunResponse {
  run: WorkflowRun;
}

const stepInfo: Record<WorkflowStepKind, { title: string; description: string }> = {
  "metadata.lookup": {
    title: "查询元数据",
    description: "查询资料并核对作品编号；也可以配置无资料时按番号继续整理。",
  },
  "files.preview": {
    title: "预览文件整理",
    description: "显示来源目录到目标目录的文件映射，并检查目标路径；预览不会修改文件。",
  },
  "files.apply": {
    title: "整理文件到媒体库",
    description: "按整理计划复制或移动来源文件；提交前重新核对文件和目标。",
  },
  "subtitles.search": {
    title: "查找中文字幕",
    description: "按作品编号搜索 SubtitleCat；可按文件名标记跳过，并在候选详情里选择下载。",
  },
  "notion.upsert": {
    title: "写入 Notion",
    description: "按作品编号创建或更新 Notion 记录。",
  },
  "media_server.refresh": {
    title: "同步并核对媒体服务器",
    description: "文件整理后通知媒体服务器，并按回执中的视频路径精确核对入库结果。",
  },
  "javdb.remove_from_list": {
    title: "从 JavDB 清单移除",
    description: "按编号查找唯一精确作品，再从指定的 JavDB 清单移除；结果不明确时会先暂停核对。",
  },
  "javdb.add_to_list": {
    title: "加入 JavDB 清单",
    description: "按番号查找唯一精确作品，再加入指定的 JavDB 清单并核对结果。",
  },
  "release_list.add": {
    title: "加入 AVDA 清单",
    description: "把追更发现的作品加入 AVDA 轻量清单。",
  },
  "release_list.remove": {
    title: "从 AVDA 清单移除",
    description: "将追更发现的作品从指定 AVDA 轻量清单移除；作品仍保留在追更中心和其它清单。",
  },
  "javlibrary.mark_owned": {
    title: "JavLibrary 标记为已拥有",
    description: "按作品编号精确匹配后，将作品加入 JavLibrary 的‘我拥有’收藏架；失败或结果不明确时暂停核对。",
  },
};

function candidateCurrentStepLabel(workflow: Workflow, candidate: WorkflowCandidate) {
  if (!candidate.current_step) return "已结束";
  const step = workflow.steps.find((item) => item.id === candidate.current_step);
  return step ? stepInfo[step.kind].title : candidate.current_step;
}

const stepOptions: { value: WorkflowStepKind; label: string }[] = [
  { value: "metadata.lookup", label: stepInfo["metadata.lookup"].title },
  { value: "files.preview", label: stepInfo["files.preview"].title },
  { value: "files.apply", label: stepInfo["files.apply"].title },
  { value: "subtitles.search", label: stepInfo["subtitles.search"].title },
  { value: "notion.upsert", label: stepInfo["notion.upsert"].title },
  { value: "media_server.refresh", label: stepInfo["media_server.refresh"].title },
  { value: "javdb.remove_from_list", label: stepInfo["javdb.remove_from_list"].title },
  { value: "javdb.add_to_list", label: stepInfo["javdb.add_to_list"].title },
  { value: "release_list.add", label: stepInfo["release_list.add"].title },
  { value: "release_list.remove", label: stepInfo["release_list.remove"].title },
  { value: "javlibrary.mark_owned", label: stepInfo["javlibrary.mark_owned"].title },
];

const metadataAdapterOptions: { id: Adapter; label: string }[] = [
  { id: "metatube", label: "MetaTube" },
  { id: "javdb", label: "JavDB（使用当前登录态）" },
  { id: "dmm", label: "DMM/FANZA" },
  { id: "r18dev", label: "R18.dev" },
];

function newID(prefix: string) {
  const randomID = globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(36).slice(2)}`;
  return `${prefix}-${randomID}`;
}

function defaultDraft(): WorkflowDraft {
  return {
    name: "下载后自动整理",
    trigger: "media",
    enabled: true,
    steps: [
      { id: newID("step"), kind: "metadata.lookup", mode: "automatic" },
      { id: newID("step"), kind: "files.preview", mode: "automatic" },
      { id: newID("step"), kind: "files.apply", mode: "confirm" },
      { id: newID("step"), kind: "notion.upsert", mode: "confirm" },
    ],
    scan: { enabled: false, interval_minutes: 30, stable_seconds: 60, recursive: true, aria2_completed_enabled: false },
  };
}

function draftFromWorkflow(workflow: Workflow): WorkflowDraft {
  return {
    name: workflow.name,
    trigger: workflow.trigger || "media",
    enabled: workflow.enabled,
    steps: workflow.steps.map((step) => ({ ...step, config: step.config ? { ...step.config } : undefined })),
    scan: { ...workflow.scan, aria2_completed_enabled: workflow.scan.aria2_completed_enabled ?? false },
  };
}

function payloadFromDraft(draft: WorkflowDraft) {
  return {
    name: draft.name.trim(),
    trigger: draft.trigger,
    enabled: draft.enabled,
    steps: draft.steps.map((step) => ({ ...step, config: step.config ? { ...step.config } : undefined })),
    scan: { ...draft.scan },
  };
}

function extractWorkflow(value: unknown): Workflow | null {
  if (!value || typeof value !== "object") return null;
  const outer = value as { workflow?: unknown; item?: unknown };
  const candidate = (outer.workflow || outer.item || value) as Partial<Workflow>;
  if (
    typeof candidate.id !== "string" ||
    typeof candidate.name !== "string" ||
    !Array.isArray(candidate.steps) ||
    !candidate.scan
  ) return null;
  return candidate as Workflow;
}

function dateLabel(value?: string) {
  if (!value) return "时间未知";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString("zh-CN");
}

function runStatusLabel(status: string) {
  return ({
    pending: "等待处理",
    running: "处理中",
    needs_confirmation: "等待确认",
    succeeded: "已完成",
    failed: "失败",
    needs_review: "待确认",
    cancelled: "已取消",
    skipped: "已跳过",
  } as Record<string, string>)[status] || status || "状态未知";
}

function workflowTaskHref(workflowID: string, runID: string, candidateID?: string) {
	const candidateQuery = candidateID ? `?candidate_id=${encodeURIComponent(candidateID)}` : "";
	return `#/tasks/${encodeURIComponent(workflowID)}/${encodeURIComponent(runID)}${candidateQuery}`;
}

function candidateStatusLabel(status: string) {
  return ({
    discovered: "新发现",
    pending: "等待处理",
    running: "处理中",
    needs_confirmation: "等待确认",
    succeeded: "已完成",
    failed: "失败",
    cancelled: "已取消",
    skipped: "已跳过",
    needs_review: "需要检查",
  } as Record<string, string>)[status] || status || "状态未知";
}

function formatCandidateSize(bytes: number) {
  if (!Number.isFinite(bytes) || bytes <= 0) return "—";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return `${unit === 0 ? Math.round(value) : value.toFixed(1)} ${units[unit]}`;
}

function safeWorkflowCoverURL(value?: string) {
  if (!value?.trim()) return "";
  try {
    const url = new URL(value);
    // External cover providers commonly still publish HTTP image URLs. The image
    // is fetched through our same-origin preview endpoint, so it does not create
    // mixed-content requests in the browser.
    return (url.protocol === "https:" || url.protocol === "http:") && !url.username && !url.password ? url.href : "";
  } catch {
    return "";
  }
}

function operationStatusLabel(status: string) {
  return ({
    pending: "等待执行",
    running: "执行中",
    succeeded: "已完成",
    failed: "失败",
    cancelled: "已中止",
    needs_review: "等待核对",
  } as Record<string, string>)[status] || status || "状态未知";
}

function boundedNumber(value: string, minimum: number, maximum: number) {
  const parsed = Number(value);
  if (!Number.isFinite(parsed)) return minimum;
  return Math.min(maximum, Math.max(minimum, Math.floor(parsed)));
}

function stepConfigString(step: WorkflowStep, key: string) {
  const value = step.config?.[key];
  return typeof value === "string" ? value : "";
}

function stepConfigStringList(step: WorkflowStep, key: string, fallback: string[] = []) {
  const value = step.config?.[key];
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : fallback;
}

function stepMetadataAdapters(step: WorkflowStep): string[] {
  const configured = step.config?.adapters;
  if (!Array.isArray(configured)) return [];
  return configured.flatMap((item) => {
    if (typeof item === "string") return [item];
    if (item && typeof item === "object" && typeof (item as { adapter?: unknown }).adapter === "string") {
      return [(item as { adapter: string }).adapter];
    }
    return [];
  });
}

const allMetaTubeUpstreams = "__all__";

function stepMetaTubeUpstream(step: WorkflowStep) {
  const configured = Array.isArray(step.config?.adapters) ? step.config.adapters : [];
  const selection = configured.find((item) => item && typeof item === "object" && (item as { adapter?: unknown }).adapter === "metatube") as { upstreams?: unknown } | undefined;
  const upstreams = Array.isArray(selection?.upstreams) ? selection.upstreams.filter((item): item is string => typeof item === "string") : [];
  return upstreams[0] || allMetaTubeUpstreams;
}

function withStepConfigValue(step: WorkflowStep, key: string, value: unknown) {
  const config = { ...(step.config || {}) };
  if (value === undefined || value === "") delete config[key];
  else config[key] = value;
  return { ...step, config: Object.keys(config).length ? config : undefined };
}

function javDBUserListOptions(lists: JavDBUserList[], currentID: string, loaded: boolean) {
  const options = [{ value: "", label: "选择 JavDB 用户清单" }, ...lists.map((list) => ({
    value: list.id,
    label: `${list.name || "未命名清单"}（${list.id}）`,
  }))];
  if (currentID && !lists.some((list) => list.id === currentID)) {
    options.splice(1, 0, {
      value: currentID,
      label: loaded ? `当前配置 ID（清单目录未返回）：${currentID}` : `当前配置 ID：${currentID}`,
    });
  }
  return options;
}

function withMetadataAdapters(step: WorkflowStep, adapterIDs: string[], metaTubeUpstream = stepMetaTubeUpstream(step)) {
  const existing = Array.isArray(step.config?.adapters) ? step.config.adapters : [];
  const adapters = adapterIDs.map((adapterID) => {
    const oldValue = existing.find((item) =>
      item && typeof item === "object" && (item as { adapter?: unknown }).adapter === adapterID,
    );
    if (adapterID === "metatube") {
      return metaTubeUpstream === allMetaTubeUpstreams
        ? "metatube"
        : { adapter: "metatube", upstreams: [metaTubeUpstream] };
    }
    return oldValue || adapterID;
  });
  return withStepConfigValue(step, "adapters", adapters.length ? adapters : undefined);
}

export default function WorkflowPage({ mode = "tasks", initialWorkflowID, initialRunID, initialCandidateID, initialReturnWorkflowFilter }: { mode?: "tasks" | "settings"; initialWorkflowID?: string; initialRunID?: string; initialCandidateID?: string; initialReturnWorkflowFilter?: string }) {
  const isRunDetail = mode === "tasks" && !!initialWorkflowID && !!initialRunID;
  const focusedCandidateRef = useRef("");
  const [workflows, setWorkflows] = useState<Workflow[]>([]);
  const [workflowFallback, setWorkflowFallback] = useState<Workflow | null>(null);
  const [importRoot, setImportRoot] = useState("");
  const [selectedID, setSelectedID] = useState<string | null>(null);
  const [draft, setDraft] = useState<WorkflowDraft | null>(null);
  const [newStepKind, setNewStepKind] = useState("");
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const [disablingID, setDisablingID] = useState("");
  const [deletingID, setDeletingID] = useState("");
  const [runningIDs, setRunningIDs] = useState<string[]>([]);
  const [runErrors, setRunErrors] = useState<Record<string, string>>({});
  const [runsByWorkflow, setRunsByWorkflow] = useState<Record<string, WorkflowRun[]>>({});
  const [runsLoadingID, setRunsLoadingID] = useState("");
  const [runsError, setRunsError] = useState("");
  const [expandedRunIDs, setExpandedRunIDs] = useState<string[]>([]);
  const [collapsingRunIDs, setCollapsingRunIDs] = useState<string[]>([]);
  const runCollapseTimers = useRef(new Map<string, number>());
  const [candidatesByRun, setCandidatesByRun] = useState<Record<string, WorkflowCandidate[]>>({});
  const [candidatesLoading, setCandidatesLoading] = useState<Record<string, boolean>>({});
  const [candidateErrors, setCandidateErrors] = useState<Record<string, string>>({});
  const [closingCandidateIDs, setClosingCandidateIDs] = useState<string[]>([]);
  const [candidateCloseErrors, setCandidateCloseErrors] = useState<Record<string, string>>({});
  const [closingRunIDs, setClosingRunIDs] = useState<string[]>([]);
  const [runCloseErrors, setRunCloseErrors] = useState<Record<string, string>>({});
  const [confirmingCandidateIDs, setConfirmingCandidateIDs] = useState<string[]>([]);
  const [confirmationErrors, setConfirmationErrors] = useState<Record<string, string>>({});
  const [retryingCandidateIDs, setRetryingCandidateIDs] = useState<string[]>([]);
  const [retryErrors, setRetryErrors] = useState<Record<string, string>>({});
  const [reconcilingJavDBIDs, setReconcilingJavDBIDs] = useState<string[]>([]);
  const [javDBReconcileErrors, setJavDBReconcileErrors] = useState<Record<string, string>>({});
  const [editingRepairIDs, setEditingRepairIDs] = useState<string[]>([]);
  const [metadataAdapters, setMetadataAdapters] = useState<Record<string, boolean>>({});
  const [metadataAdaptersLoading, setMetadataAdaptersLoading] = useState(true);
  const [metadataAdaptersError, setMetadataAdaptersError] = useState("");
  const [metadataUpstreams, setMetadataUpstreams] = useState<string[]>([]);
  const [metadataUpstreamsLoading, setMetadataUpstreamsLoading] = useState(false);
  const [metadataUpstreamsError, setMetadataUpstreamsError] = useState("");
  const [javDBUserLists, setJavDBUserLists] = useState<JavDBUserList[]>([]);
  const [javDBUserListsLoaded, setJavDBUserListsLoaded] = useState(false);
  const [javDBUserListsLoading, setJavDBUserListsLoading] = useState(false);
  const [javDBUserListsMessage, setJavDBUserListsMessage] = useState("");
  const [releaseLists, setReleaseLists] = useState<ReleaseList[]>([]);
  const [downloadingSubtitleIDs, setDownloadingSubtitleIDs] = useState<string[]>([]);
  const [subtitleDownloadErrors, setSubtitleDownloadErrors] = useState<Record<string, string>>({});
  const [selectedCandidateIDs, setSelectedCandidateIDs] = useState<string[]>([]);
  const [candidateSearch, setCandidateSearch] = useState("");
  const [candidateStatusFilter, setCandidateStatusFilter] = useState("all");
  const [candidateRawStatusFilter, setCandidateRawStatusFilter] = useState("all");
  const [bulkWorking, setBulkWorking] = useState(false);
  const [bulkActionErrors, setBulkActionErrors] = useState<Record<string, string>>({});
  const [expandedCandidateIDs, setExpandedCandidateIDs] = useState<string[]>([]);
  const [collapsingCandidateIDs, setCollapsingCandidateIDs] = useState<string[]>([]);
  const candidateCollapseTimers = useRef(new Map<string, number>());
  const [actionFeedbackCandidateIDs, setActionFeedbackCandidateIDs] = useState<string[]>([]);
  const actionFeedbackTimer = useRef<number | null>(null);

  useEffect(() => () => {
    runCollapseTimers.current.forEach((timer) => window.clearTimeout(timer));
    candidateCollapseTimers.current.forEach((timer) => window.clearTimeout(timer));
    if (actionFeedbackTimer.current !== null) window.clearTimeout(actionFeedbackTimer.current);
  }, []);

  const selectedWorkflow = workflows.find((workflow) => workflow.id === selectedID) || (workflowFallback?.id === selectedID ? workflowFallback : null);
  const selectedRunIDsSignature = JSON.stringify(selectedID ? (runsByWorkflow[selectedID] || []).map((run) => run.id) : []);
  const activeRunSignature = JSON.stringify(selectedID
    ? (runsByWorkflow[selectedID] || [])
      .filter((run) => run.status === "pending" || run.status === "running")
      .map((run) => run.id)
    : []);
  const isDirty = !!draft && (
    !selectedWorkflow ||
    JSON.stringify(payloadFromDraft(draft)) !== JSON.stringify(payloadFromDraft(draftFromWorkflow(selectedWorkflow)))
  );
  const compatibleStepOptions = draft?.trigger === "release_watch"
    ? stepOptions.filter((option) => ["metadata.lookup", "notion.upsert", "javdb.add_to_list", "javlibrary.mark_owned", "release_list.add", "release_list.remove"].includes(option.value))
    : stepOptions.filter((option) => option.value !== "release_list.add" && option.value !== "release_list.remove" && option.value !== "javdb.add_to_list");

  const loadWorkflows = useCallback(async (notify = false) => {
    setLoading(true);
    setLoadError("");
    try {
      const result = await request<WorkflowListResponse>("/workflows");
      setWorkflows(Array.isArray(result.items) ? result.items : []);
      setImportRoot(result.import_root || "");
      return Array.isArray(result.items) ? result.items : [];
    } catch (error) {
      const message = error instanceof Error ? error.message : "读取工作流失败。";
      setLoadError(message);
      if (notify) toast.error(message);
      return null;
    } finally {
      setLoading(false);
    }
  }, []);

  const refreshJavDBUserLists = useCallback(async () => {
    setJavDBUserListsLoading(true);
    setJavDBUserListsMessage("");
    try {
      const result = await request<JavDBUserListsResponse>("/integrations/javdb/lists");
      const lists = Array.isArray(result.lists) ? result.lists : [];
      setJavDBUserLists(lists);
      const authenticated = result.status === "authenticated";
      setJavDBUserListsLoaded(authenticated);
      if (authenticated) {
        setJavDBUserListsMessage(lists.length ? `已读取 ${lists.length} 个 JavDB 用户清单。` : "登录有效，但账号中没有可用的自定义清单。")
      } else {
        const statusMessages: Record<string, string> = {
          not_configured: "请先在“设置 → 服务与账号”中登录 JavDB。",
          unauthenticated: "JavDB 登录已过期，请重新登录后刷新。",
          forbidden: "JavDB 拒绝了清单读取请求。",
          rate_limited: "JavDB 请求过于频繁，请稍后再刷新。",
          challenge: "JavDB 当前要求额外验证，暂时无法读取清单。",
          timeout: "读取 JavDB 清单超时，请稍后重试。",
          unavailable: "JavDB 暂时不可用，请稍后重试。",
          network_error: "无法连接 JavDB，请检查服务器网络。",
          cancelled: "清单读取已取消。",
        };
        setJavDBUserListsMessage(statusMessages[result.status] || "JavDB 未返回可识别的清单目录；仍可手动填写清单 ID。")
      }
    } catch (error) {
      setJavDBUserListsLoaded(false);
      setJavDBUserListsMessage(error instanceof Error ? error.message : "读取 JavDB 清单失败；仍可手动填写清单 ID。")
    } finally {
      setJavDBUserListsLoading(false);
    }
  }, []);

  useEffect(() => {
    let active = true;
    void loadWorkflows().then((items) => {
      if (!active || !items) return;
      if (initialWorkflowID) {
        setSelectedID(initialWorkflowID);
        const requested = items.find((item) => item.id === initialWorkflowID);
        if (requested) {
          setWorkflowFallback(null);
          setDraft(draftFromWorkflow(requested));
          return;
        }
        void request<{ workflow: Workflow }>(`/workflows/${encodeURIComponent(initialWorkflowID)}`)
          .then((result) => {
            if (!active) return;
            setWorkflowFallback(result.workflow);
            setDraft(draftFromWorkflow(result.workflow));
          })
          .catch(() => { if (active) setLoadError("此工作流已从配置列表删除，任务历史仍可查看。"); });
        return;
      }
      if (!items.length) return;
      const first = mode === "tasks" ? items.find((item) => item.enabled) || items[0] : items[0];
      setSelectedID(first.id);
      setDraft(draftFromWorkflow(first));
    });
    return () => { active = false; };
  }, [loadWorkflows, mode, initialWorkflowID]);

  useEffect(() => {
    setCandidateSearch("");
    setCandidateStatusFilter("all");
    setSelectedCandidateIDs([]);
    setExpandedCandidateIDs([]);
    focusedCandidateRef.current = "";
  }, [initialWorkflowID, initialRunID]);

  useEffect(() => {
    let active = true;
    void request<{ items: MetadataAdapterInfo[] }>("/metadata/adapters")
      .then((result) => {
        if (!active) return;
        const configured = Object.fromEntries((result.items || []).map((item) => [item.id, item.configured]));
        setMetadataAdapters(configured);
        setMetadataAdaptersError("");
      })
      .catch((error) => {
        if (!active) return;
        const message = error instanceof Error ? error.message : "无法读取元数据服务配置。";
        setMetadataAdaptersError(message);
        toast.error(message);
      })
      .finally(() => { if (active) setMetadataAdaptersLoading(false); });
    return () => { active = false; };
  }, []);

  useEffect(() => {
    if (mode !== "settings") return;
    let active = true;
    setMetadataUpstreamsLoading(true);
    setMetadataUpstreamsError("");
    void request<IntegrationUpstreams>("/integrations/upstreams")
      .then((result) => {
        if (!active) return;
        setMetadataUpstreams(Array.isArray(result.metatube?.items) ? result.metatube.items : []);
        setMetadataUpstreamsError(result.metatube?.error || "");
      })
      .catch((error) => {
        if (!active) return;
        setMetadataUpstreamsError(error instanceof Error ? error.message : "无法读取 MetaTube 上游列表。");
      })
      .finally(() => { if (active) setMetadataUpstreamsLoading(false); });
    return () => { active = false; };
  }, [mode]);

  useEffect(() => {
    let active = true;
    void request<{ lists: ReleaseList[] }>("/release/lists")
      .then((result) => { if (active) setReleaseLists(Array.isArray(result.lists) ? result.lists : []); })
      .catch(() => { if (active) setReleaseLists([]); });
    return () => { active = false; };
  }, []);

  const loadRuns = useCallback(async (workflowID: string, notify = false, background = false) => {
    if (!background) {
      setRunsLoadingID(workflowID);
      setRunsError("");
    }
    try {
      if (isRunDetail && workflowID === initialWorkflowID && initialRunID) {
        const result = await request<WorkflowRunResponse>(`/workflows/${encodeURIComponent(workflowID)}/runs/${encodeURIComponent(initialRunID)}`);
        setRunsByWorkflow((current) => ({ ...current, [workflowID]: [result.run] }));
      } else {
        const result = await request<WorkflowRunsResponse>(`/workflows/${encodeURIComponent(workflowID)}/runs`);
        setRunsByWorkflow((current) => ({ ...current, [workflowID]: Array.isArray(result.items) ? result.items : [] }));
      }
      setRunsError("");
    } catch (error) {
      const message = error instanceof Error ? error.message : "读取运行记录失败。";
      setRunsError(message);
      if (notify) toast.error(message);
    } finally {
      if (!background) setRunsLoadingID((current) => current === workflowID ? "" : current);
    }
  }, [isRunDetail, initialWorkflowID, initialRunID]);

  const loadCandidates = useCallback(async (workflowID: string, runID: string, notify = true, background = false) => {
    const key = `${workflowID}:${runID}`;
    if (!background) {
      setCandidatesLoading((current) => ({ ...current, [key]: true }));
      setCandidateErrors((current) => ({ ...current, [key]: "" }));
    }
    try {
      const result = await request<WorkflowCandidatesResponse>(`/workflows/${encodeURIComponent(workflowID)}/runs/${encodeURIComponent(runID)}/candidates`);
      setCandidatesByRun((current) => ({ ...current, [key]: Array.isArray(result.items) ? result.items : [] }));
      setCandidateErrors((current) => ({ ...current, [key]: "" }));
      return true;
    } catch (error) {
      const message = error instanceof Error ? error.message : "读取候选文件失败。";
      setCandidateErrors((current) => ({ ...current, [key]: message }));
      if (notify) toast.error(message);
      return false;
    } finally {
      if (!background) setCandidatesLoading((current) => ({ ...current, [key]: false }));
    }
  }, []);

  useEffect(() => {
    if (selectedID && mode === "tasks") void loadRuns(selectedID);
    else setRunsError("");
  }, [selectedID, loadRuns, mode]);

  useEffect(() => {
    if (mode !== "tasks" || !initialWorkflowID || !initialRunID || selectedID !== initialWorkflowID) return;
    const runs = runsByWorkflow[selectedID] || [];
    if (!runs.some((run) => run.id === initialRunID)) return;
    setExpandedRunIDs((current) => current.includes(initialRunID) ? current : [...current, initialRunID]);
    const key = `${selectedID}:${initialRunID}`;
    if (!candidatesByRun[key] && !candidatesLoading[key] && !candidateErrors[key]) void loadCandidates(selectedID, initialRunID, false);
  }, [mode, initialWorkflowID, initialRunID, selectedID, selectedRunIDsSignature, candidatesByRun, candidatesLoading, candidateErrors, loadCandidates]);

  useEffect(() => {
    if (mode !== "tasks" || !initialRunID || !initialCandidateID) return;
    const candidates = candidatesByRun[`${initialWorkflowID}:${initialRunID}`] || [];
    if (!candidates.some((candidate) => candidate.id === initialCandidateID)) return;
    if (!expandedCandidateIDs.includes(initialCandidateID)) {
      setExpandedCandidateIDs((current) => current.includes(initialCandidateID) ? current : [...current, initialCandidateID]);
      return;
    }
    if (focusedCandidateRef.current === initialCandidateID) return;
    const target = document.getElementById(`workflow-candidate-${initialCandidateID}`);
    if (!target) return;
    target.scrollIntoView({ behavior: "smooth", block: "center" });
    focusedCandidateRef.current = initialCandidateID;
  }, [mode, initialWorkflowID, initialRunID, initialCandidateID, candidatesByRun, expandedCandidateIDs]);

  useEffect(() => {
    if (mode !== "tasks" || !selectedID || activeRunSignature === "[]") return;
    const selectedRunIDs = new Set(JSON.parse(selectedRunIDsSignature) as string[]);

    let refreshInFlight = false;
    const interval = window.setInterval(() => {
      if (refreshInFlight) return;
      refreshInFlight = true;
      const expandedRuns = expandedRunIDs.filter((runID) => selectedRunIDs.has(runID));
      void Promise.all([
        loadRuns(selectedID, false, true),
        ...expandedRuns.map((runID) => loadCandidates(selectedID, runID, false, true)),
      ]).finally(() => { refreshInFlight = false; });
    }, 5000);

    return () => window.clearInterval(interval);
  }, [mode, selectedID, activeRunSignature, selectedRunIDsSignature, expandedRunIDs, loadRuns, loadCandidates]);

  const confirmLoseDraft = () => !isDirty || window.confirm("当前修改尚未保存。继续操作会放弃这些修改。\n\n是否继续？");

  const selectWorkflow = (workflow: Workflow) => {
    if (workflow.id === selectedID || !confirmLoseDraft()) return;
    setSelectedID(workflow.id);
    setDraft(draftFromWorkflow(workflow));
    setNewStepKind("");
  };

  const startNewWorkflow = () => {
    if (!confirmLoseDraft()) return;
    setSelectedID(null);
    setDraft(defaultDraft());
    setNewStepKind("");
  };

  const changeDraft = (update: (current: WorkflowDraft) => WorkflowDraft) => {
    setDraft((current) => current ? update(current) : current);
  };

  const changeTrigger = (trigger: WorkflowTrigger) => {
    if (!draft || trigger === draft.trigger) return;
    if (!window.confirm("切换触发来源会重置当前步骤，避免把依赖文件的动作带到追更流程中。是否继续？")) return;
    const nextSteps = trigger === "release_watch"
      ? [{ id: newID("step"), kind: "release_list.add" as WorkflowStepKind, mode: "automatic" as WorkflowMode, config: { list_id: releaseLists[0]?.id || "watch-later" } }]
      : defaultDraft().steps;
    changeDraft((current) => ({
      ...current,
      trigger,
      steps: nextSteps,
      scan: trigger === "release_watch" ? { ...current.scan, enabled: false, aria2_completed_enabled: false } : current.scan,
    }));
    setNewStepKind("");
  };

  const addStep = () => {
    if (!compatibleStepOptions.some((option) => option.value === newStepKind)) return;
    const kind = newStepKind as WorkflowStepKind;
    changeDraft((current) => ({
      ...current,
      steps: [...current.steps, {
        id: newID("step"), kind,
        mode: kind === "metadata.lookup" || kind === "files.preview" || kind === "subtitles.search" || kind === "release_list.add" || kind === "release_list.remove" ? "automatic" : "confirm",
        config: kind === "subtitles.search" ? { skip_markers: ["-C"] } : kind === "release_list.add" || kind === "release_list.remove" ? { list_id: releaseLists[0]?.id || "watch-later" } : undefined,
      }],
    }));
    setNewStepKind("");
  };

  const moveStep = (index: number, direction: -1 | 1) => {
    changeDraft((current) => {
      const nextIndex = index + direction;
      if (nextIndex < 0 || nextIndex >= current.steps.length) return current;
      const steps = [...current.steps];
      [steps[index], steps[nextIndex]] = [steps[nextIndex], steps[index]];
      return { ...current, steps };
    });
  };

  const updateStep = (stepID: string, update: (step: WorkflowStep) => WorkflowStep) => {
    changeDraft((current) => ({ ...current, steps: current.steps.map((step) => step.id === stepID ? update(step) : step) }));
  };

  const saveWorkflow = async (event: FormEvent) => {
    event.preventDefault();
    if (!draft || !draft.name.trim() || draft.steps.length === 0) return;
    setSaving(true);
    setLoadError("");
    const payload = payloadFromDraft(draft);
    const creating = !selectedID;
    try {
      const result = await request<unknown>(creating ? "/workflows" : `/workflows/${encodeURIComponent(selectedID!)}`, {
        method: creating ? "POST" : "PUT",
        body: JSON.stringify(payload),
      });
      let saved = extractWorkflow(result);
      if (!saved) {
        const items = await loadWorkflows();
        saved = items?.find((workflow) => workflow.id === selectedID || (creating && workflow.name === payload.name)) || null;
      } else {
        setWorkflows((current) => creating
          ? [saved!, ...current.filter((workflow) => workflow.id !== saved!.id)]
          : current.map((workflow) => workflow.id === saved!.id ? saved! : workflow));
      }
      if (saved) {
        setSelectedID(saved.id);
        setDraft(draftFromWorkflow(saved));
      } else if (creating) {
        setDraft(null);
        setSelectedID(null);
      }
      toast.success(creating ? "工作流已创建。" : "工作流已保存。");
    } catch (error) {
      const message = error instanceof Error ? error.message : "保存工作流失败。";
      setLoadError(message);
      toast.error(message);
    } finally {
      setSaving(false);
    }
  };

  const disableWorkflow = async (workflow: Workflow) => {
    if (!workflow.enabled) return;
    if (!window.confirm(`停用工作流「${workflow.name}」？停用后会暂停新扫描；工作流会保留在列表中，你可以在编辑器中重新启用。`)) return;
    setDisablingID(workflow.id);
    setLoadError("");
    try {
      const disabledWorkflow = await request<{ workflow: Workflow }>(`/workflows/${encodeURIComponent(workflow.id)}`, {
        method: "PUT",
        body: JSON.stringify(payloadFromDraft({ ...draftFromWorkflow(workflow), enabled: false })),
      }).then((result) => result.workflow);
      setWorkflows((current) => current.map((item) => item.id === workflow.id ? disabledWorkflow : item));
      if (selectedID === workflow.id) setDraft((current) => current ? { ...current, enabled: false } : current);
      toast.success("工作流已停用。可在编辑器中重新启用。");
    } catch (error) {
      const message = error instanceof Error ? error.message : "停用工作流失败。";
      setLoadError(message);
      toast.error(message);
    } finally {
      setDisablingID("");
    }
  };

  const deleteWorkflow = async (workflow: Workflow) => {
    if (!window.confirm(`删除工作流「${workflow.name}」？它会从流程配置列表移除并停止新的运行；已有任务、候选和操作记录会保留，仍可在流程任务中查看。正在进行的运行不会被撤销。`)) return;
    setDeletingID(workflow.id);
    setLoadError("");
    try {
      await request<void>(`/workflows/${encodeURIComponent(workflow.id)}`, { method: "DELETE" });
      setWorkflows((current) => current.filter((item) => item.id !== workflow.id));
      setWorkflowFallback((current) => current?.id === workflow.id ? null : current);
      if (selectedID === workflow.id) {
        setSelectedID(null);
        setDraft(null);
      }
      toast.success("工作流已删除，历史任务仍保留。");
      void loadWorkflows();
    } catch (error) {
      const message = error instanceof Error ? error.message : "删除工作流失败。";
      setLoadError(message);
      toast.error(message);
    } finally {
      setDeletingID("");
    }
  };

  const scanNow = async (workflow: Workflow) => {
    setRunningIDs((current) => current.includes(workflow.id) ? current : [...current, workflow.id]);
    setRunErrors((current) => ({ ...current, [workflow.id]: "" }));
    try {
      const result = await request<WorkflowRunResponse>(`/workflows/${encodeURIComponent(workflow.id)}/scan`, { method: "POST" });
      setRunsByWorkflow((current) => ({
        ...current,
        [workflow.id]: [result.run, ...(current[workflow.id] || []).filter((run) => run.id !== result.run.id)].slice(0, 8),
      }));
      toast.success("已提交立即扫描。");
      void loadRuns(workflow.id);
    } catch (error) {
      const message = error instanceof Error ? error.message : "立即扫描失败。";
      setRunErrors((current) => ({ ...current, [workflow.id]: message }));
      toast.error(message);
    } finally {
      setRunningIDs((current) => current.filter((id) => id !== workflow.id));
    }
  };

  const rescanWorkflow = async (workflow: Workflow) => {
    if (!workflow.enabled || workflow.trigger !== "media") return;
    if (!window.confirm(`重新扫描「${importRoot || "导入目录"}」并创建一条新的流程任务？当前任务及其操作记录会保留。`)) return;
    try {
      const result = await request<WorkflowRunResponse>(`/workflows/${encodeURIComponent(workflow.id)}/scan`, { method: "POST" });
      toast.success("已创建新的扫描任务。");
      window.location.hash = workflowTaskHref(workflow.id, result.run.id);
    } catch (error) {
      const message = error instanceof Error ? error.message : "重新扫描失败。";
      setLoadError(message);
      toast.error(message);
    }
  };

  const toggleRunDetails = (workflowID: string, runID: string) => {
    const isExpanded = expandedRunIDs.includes(runID);
    if (isExpanded) {
      const existingTimer = runCollapseTimers.current.get(runID);
      if (existingTimer !== undefined) window.clearTimeout(existingTimer);
      setCollapsingRunIDs((current) => current.includes(runID) ? current : [...current, runID]);
      runCollapseTimers.current.set(runID, window.setTimeout(() => {
        setExpandedRunIDs((current) => current.filter((id) => id !== runID));
        setCollapsingRunIDs((current) => current.filter((id) => id !== runID));
        runCollapseTimers.current.delete(runID);
      }, 150));
      return;
    }
    const existingTimer = runCollapseTimers.current.get(runID);
    if (existingTimer !== undefined) window.clearTimeout(existingTimer);
    runCollapseTimers.current.delete(runID);
    setCollapsingRunIDs((current) => current.filter((id) => id !== runID));
    setExpandedRunIDs((current) => current.includes(runID) ? current : [...current, runID]);
    const key = `${workflowID}:${runID}`;
    if (!(key in candidatesByRun)) void loadCandidates(workflowID, runID);
  };

  const toggleCandidateDetails = (candidateID: string) => {
    const isExpanded = expandedCandidateIDs.includes(candidateID);
    if (isExpanded) {
      const existingTimer = candidateCollapseTimers.current.get(candidateID);
      if (existingTimer !== undefined) window.clearTimeout(existingTimer);
      setCollapsingCandidateIDs((current) => current.includes(candidateID) ? current : [...current, candidateID]);
      candidateCollapseTimers.current.set(candidateID, window.setTimeout(() => {
        setExpandedCandidateIDs((current) => current.filter((id) => id !== candidateID));
        setCollapsingCandidateIDs((current) => current.filter((id) => id !== candidateID));
        candidateCollapseTimers.current.delete(candidateID);
      }, 150));
      return;
    }
    const existingTimer = candidateCollapseTimers.current.get(candidateID);
    if (existingTimer !== undefined) window.clearTimeout(existingTimer);
    candidateCollapseTimers.current.delete(candidateID);
    setCollapsingCandidateIDs((current) => current.filter((id) => id !== candidateID));
    setExpandedCandidateIDs((current) => current.includes(candidateID) ? current : [...current, candidateID]);
  };

  const flashCandidates = (candidateIDs: string[]) => {
    if (!candidateIDs.length) return;
    if (actionFeedbackTimer.current !== null) window.clearTimeout(actionFeedbackTimer.current);
    setActionFeedbackCandidateIDs(candidateIDs);
    actionFeedbackTimer.current = window.setTimeout(() => {
      setActionFeedbackCandidateIDs([]);
      actionFeedbackTimer.current = null;
    }, 900);
  };

  const confirmCandidate = async (workflowID: string, runID: string, candidate: WorkflowCandidate) => {
    setConfirmingCandidateIDs((current) => current.includes(candidate.id) ? current : [...current, candidate.id]);
    setConfirmationErrors((current) => ({ ...current, [candidate.id]: "" }));
    try {
      await request<unknown>(`/workflows/${encodeURIComponent(workflowID)}/runs/${encodeURIComponent(runID)}/candidates/${encodeURIComponent(candidate.id)}/confirm`, {
        method: "POST",
        body: JSON.stringify({ confirmed: true }),
      });
      flashCandidates([candidate.id]);
      toast.success("已确认继续处理，正在刷新候选和运行记录。");
      await Promise.all([
        loadCandidates(workflowID, runID, false),
        loadRuns(workflowID, false),
      ]);
    } catch (error) {
      const message = error instanceof Error ? error.message : "确认继续失败。";
      setConfirmationErrors((current) => ({ ...current, [candidate.id]: message }));
      toast.error(message);
    } finally {
      setConfirmingCandidateIDs((current) => current.filter((id) => id !== candidate.id));
    }
  };

  const retryCandidate = async (workflowID: string, runID: string, candidate: WorkflowCandidate) => {
    setRetryingCandidateIDs((current) => current.includes(candidate.id) ? current : [...current, candidate.id]);
    setRetryErrors((current) => ({ ...current, [candidate.id]: "" }));
    try {
      await request<unknown>(`/workflows/${encodeURIComponent(workflowID)}/runs/${encodeURIComponent(runID)}/candidates/${encodeURIComponent(candidate.id)}/retry`, {
        method: "POST",
        body: JSON.stringify({}),
      });
      flashCandidates([candidate.id]);
      toast.success("已重新排入安全步骤，正在刷新候选和运行记录。");
      await Promise.all([loadCandidates(workflowID, runID, false), loadRuns(workflowID, false)]);
    } catch (error) {
      const message = error instanceof Error ? error.message : "重试失败。";
      setRetryErrors((current) => ({ ...current, [candidate.id]: message }));
      toast.error(message);
    } finally {
      setRetryingCandidateIDs((current) => current.filter((id) => id !== candidate.id));
    }
  };

  const closeCandidate = async (workflowID: string, runID: string, candidate: WorkflowCandidate) => {
    setClosingCandidateIDs((current) => current.includes(candidate.id) ? current : [...current, candidate.id]);
    setCandidateCloseErrors((current) => ({ ...current, [candidate.id]: "" }));
    try {
      await request<unknown>(`/workflows/${encodeURIComponent(workflowID)}/runs/${encodeURIComponent(runID)}/candidates/${encodeURIComponent(candidate.id)}/close-inbox`, { method: "POST" });
      flashCandidates([candidate.id]);
      toast.success("已关闭此候选待办；操作记录仍保留。");
      await Promise.all([loadCandidates(workflowID, runID, false), loadRuns(workflowID, false)]);
    } catch (error) {
      const message = error instanceof Error ? error.message : "关闭候选待办失败。";
      setCandidateCloseErrors((current) => ({ ...current, [candidate.id]: message }));
      toast.error(message);
    } finally {
      setClosingCandidateIDs((current) => current.filter((id) => id !== candidate.id));
    }
  };

  const closeWorkflowRun = async (workflowID: string, run: WorkflowRun) => {
    const approved = window.confirm(
      `关闭这次流程运行及旗下全部候选和操作？排队和运行中的步骤会收到中止请求；已完成的文件移动和外部写入不会撤销，执行中的操作也可能已有部分效果。此运行关闭后不能恢复。`,
    );
    if (!approved) return;
    setClosingRunIDs((current) => current.includes(run.id) ? current : [...current, run.id]);
    setRunCloseErrors((current) => ({ ...current, [run.id]: "" }));
    try {
      const result = await request<{
        cancelled_candidate_count: number;
        cancelled_operation_count: number;
        closed_operation_count: number;
      }>(`/workflows/${encodeURIComponent(workflowID)}/runs/${encodeURIComponent(run.id)}/cancel`, { method: "POST" });
      toast.success(`已关闭整次流程：结束 ${result.cancelled_candidate_count} 个候选，中止 ${result.cancelled_operation_count} 条操作，并关闭 ${result.closed_operation_count} 条操作记录的待办。`);
      await Promise.all([
        loadCandidates(workflowID, run.id, false),
        loadRuns(workflowID, false),
      ]);
    } catch (error) {
      const message = error instanceof Error ? error.message : "关闭整次流程失败。";
      setRunCloseErrors((current) => ({ ...current, [run.id]: message }));
      toast.error(message);
    } finally {
      setClosingRunIDs((current) => current.filter((id) => id !== run.id));
    }
  };

  const downloadWorkflowSubtitle = async (workflowID: string, runID: string, candidate: WorkflowCandidate, subtitleID: string, language: string) => {
    const key = `${candidate.id}:${subtitleID}:${language}`;
    setDownloadingSubtitleIDs((current) => current.includes(key) ? current : [...current, key]);
    setSubtitleDownloadErrors((current) => ({ ...current, [key]: "" }));
    try {
      await request<{ operation: { id: string } }>(`/workflows/${encodeURIComponent(workflowID)}/runs/${encodeURIComponent(runID)}/candidates/${encodeURIComponent(candidate.id)}/subtitle-download`, {
        method: "POST",
        body: JSON.stringify({ subtitle_id: subtitleID, language }),
      });
      toast.success("字幕下载已提交，可在操作记录中查看写入结果。");
    } catch (error) {
      const message = error instanceof Error ? error.message : "提交字幕下载失败。";
      setSubtitleDownloadErrors((current) => ({ ...current, [key]: message }));
      toast.error(message);
    } finally {
      setDownloadingSubtitleIDs((current) => current.filter((value) => value !== key));
    }
  };

  const reconcileJavDBRemoval = async (workflowID: string, runID: string, candidate: WorkflowCandidate) => {
    const authorized = window.confirm("AVDA 会先读取 JavDB 的指定清单状态。若作品仍在清单中，才会再次发送移除请求。是否授权在这种情况下重试？");
    if (!authorized) return;
    setReconcilingJavDBIDs((current) => current.includes(candidate.id) ? current : [...current, candidate.id]);
    setJavDBReconcileErrors((current) => ({ ...current, [candidate.id]: "" }));
    try {
      await request<unknown>(`/workflows/${encodeURIComponent(workflowID)}/runs/${encodeURIComponent(runID)}/candidates/${encodeURIComponent(candidate.id)}/javdb-removal/reconcile`, {
        method: "POST",
        body: JSON.stringify({ confirm_retry: true }),
      });
      toast.success("JavDB 状态已核对，候选正在继续处理。");
      await Promise.all([loadCandidates(workflowID, runID, false), loadRuns(workflowID, false)]);
    } catch (error) {
      const message = error instanceof Error ? error.message : "JavDB 状态核对失败。";
      setJavDBReconcileErrors((current) => ({ ...current, [candidate.id]: message }));
      toast.error(message);
    } finally {
      setReconcilingJavDBIDs((current) => current.filter((id) => id !== candidate.id));
    }
  };

  const runBulkCandidateAction = async (
    workflowID: string,
    runID: string,
    selectedCandidates: WorkflowCandidate[],
    action: "confirm" | "retry" | "close" | "recover" | "recover-notion" | "regenerate-preview" | "reconcile-javdb",
  ) => {
    if (!selectedCandidates.length || bulkWorking) return;
    const actionName = action === "confirm" ? "确认继续"
      : action === "retry" ? "重试安全步骤"
        : action === "close" ? "关闭待办"
          : action === "recover" ? "恢复文件操作"
            : action === "recover-notion" ? "核对并恢复 Notion"
              : action === "regenerate-preview" ? "重新生成预览"
                : "核对并重试 JavDB";
    if (action === "close" && !window.confirm(`关闭所选的 ${selectedCandidates.length} 个候选待办？操作历史会保留，但这些候选不会继续执行。`)) return;
    if (action === "recover-notion" && !window.confirm(`AVDA 将逐个按作品编号精确查询 Notion；只有确认记录不存在的候选才会恢复写入。是否处理所选 ${selectedCandidates.length} 个候选？`)) return;
    if (action === "reconcile-javdb" && !window.confirm(`AVDA 将逐个读取 JavDB 指定清单；只有仍在清单中的作品才会再次发送移除请求。是否处理所选 ${selectedCandidates.length} 个候选？`)) return;
    setBulkWorking(true);
    setLoadError("");
    const failed: { id: string; label: string; error: string }[] = [];
    const succeeded: string[] = [];
    for (const candidate of selectedCandidates) {
      const label = candidate.identity || candidate.source_path;
      const path = `/workflows/${encodeURIComponent(workflowID)}/runs/${encodeURIComponent(runID)}/candidates/${encodeURIComponent(candidate.id)}`;
      setBulkActionErrors((current) => ({ ...current, [candidate.id]: "" }));
      if (action === "confirm") {
        setConfirmingCandidateIDs((current) => current.includes(candidate.id) ? current : [...current, candidate.id]);
        setConfirmationErrors((current) => ({ ...current, [candidate.id]: "" }));
      } else if (action === "retry") {
        setRetryingCandidateIDs((current) => current.includes(candidate.id) ? current : [...current, candidate.id]);
        setRetryErrors((current) => ({ ...current, [candidate.id]: "" }));
      } else {
        setClosingCandidateIDs((current) => current.includes(candidate.id) ? current : [...current, candidate.id]);
        setCandidateCloseErrors((current) => ({ ...current, [candidate.id]: "" }));
      }
      try {
        if (action === "confirm") {
          await request<unknown>(`${path}/confirm`, { method: "POST", body: JSON.stringify({ confirmed: true }) });
        } else if (action === "retry") {
          await request<unknown>(`${path}/retry`, { method: "POST", body: JSON.stringify({}) });
        } else if (action === "close") {
          await request<unknown>(`${path}/close-inbox`, { method: "POST" });
        } else if (action === "recover" || action === "recover-notion") {
          await request<unknown>(`${path}/recover-operation`, {
            method: "POST",
            body: JSON.stringify({ confirm_notion_create_absent: action === "recover-notion" }),
          });
        } else if (action === "regenerate-preview") {
          await request<unknown>(`${path}/regenerate-preview`, { method: "POST", body: JSON.stringify({}) });
        } else {
          await request<unknown>(`${path}/javdb-removal/reconcile`, {
            method: "POST",
            body: JSON.stringify({ confirm_retry: true }),
          });
        }
        succeeded.push(candidate.id);
      } catch (error) {
        const message = error instanceof Error ? error.message : `${actionName}失败`;
        failed.push({ id: candidate.id, label, error: message });
        if (action === "confirm") setConfirmationErrors((current) => ({ ...current, [candidate.id]: message }));
        else if (action === "retry") setRetryErrors((current) => ({ ...current, [candidate.id]: message }));
        else if (action === "close") setCandidateCloseErrors((current) => ({ ...current, [candidate.id]: message }));
        else {
          setBulkActionErrors((current) => ({ ...current, [candidate.id]: message }));
        }
      } finally {
        setConfirmingCandidateIDs((current) => current.filter((id) => id !== candidate.id));
        setRetryingCandidateIDs((current) => current.filter((id) => id !== candidate.id));
        setClosingCandidateIDs((current) => current.filter((id) => id !== candidate.id));
      }
    }
    if (succeeded.length) {
      flashCandidates(succeeded);
      setSelectedCandidateIDs((current) => current.filter((id) => !succeeded.includes(id)));
    }
    await Promise.all([loadCandidates(workflowID, runID, false), loadRuns(workflowID, false)]);
    setBulkWorking(false);
    if (succeeded.length) toast.success(`${actionName}已提交 ${succeeded.length} 部作品。`);
    if (failed.length) {
      toast.error(`${failed.length} 部作品${actionName}失败；错误已显示在对应候选下。`);
      console.warn("工作流候选批量操作失败", failed);
    }
  };

  return (
    <>
      <header className="page-header">
        <div>
          <h1><AppIcon className="page-title-icon" name={mode === "tasks" ? "tasks" : "workflow"} size={27} />{isRunDetail ? selectedWorkflow?.name || "流程任务详情" : mode === "tasks" ? "流程任务详情" : "流程编排"}</h1>
          <p>{mode === "tasks" ? isRunDetail ? "查看本次任务的进度、作品列表、文件去向和可执行操作。" : "选择工作流后查看其运行记录和候选作品。" : "定义扫描来源、处理步骤和每一步的确认方式；运行与候选处理在流程任务中进行。"}</p>
          {mode === "settings" && importRoot && <p className="mt-2">导入目录：<code className="break-all">{importRoot}</code></p>}
        </div>
        {mode === "settings" ? <div className="flex flex-wrap gap-2">
          <Button onClick={() => void loadWorkflows(true).then((items) => {
            if (items?.length && !selectedID && !draft) {
              setSelectedID(items[0].id);
              setDraft(draftFromWorkflow(items[0]));
            }
          })} disabled={loading || saving}>
            <AppIcon name="refresh" size={16} />{loading ? "读取中…" : "刷新列表"}
          </Button>
          <Button className="primary" onClick={startNewWorkflow} disabled={saving}><AppIcon name="plus" size={17} />新建工作流</Button>
        </div> : <div className="workflow-task-header-links">
          {isRunDetail && <a className="workflow-settings-link" href={`#/tasks${initialReturnWorkflowFilter ? `?workflow_id=${encodeURIComponent(initialReturnWorkflowFilter)}` : ""}`}>返回任务列表 <span aria-hidden="true">→</span></a>}
          <a className="workflow-settings-link" href="#/workflows">管理流程编排 <span aria-hidden="true">→</span></a>
        </div>}
      </header>

      {!importRoot && !loading && !loadError && (
        <p className="notice mb-5" role="status">服务端没有返回导入目录。请确认服务器已配置扫描根目录后再启用定时扫描。</p>
      )}
      {loadError && <p className="error-text mb-5" role="alert">{loadError}</p>}

      <div className={`workflow-workspace${mode === "tasks" ? " workflow-task-center" : ""}`}>
        {mode === "settings" && (
        <section className="workflow-list-panel" aria-labelledby="workflow-list-title">
          <div className="section-heading">
            <div>
              <h2 id="workflow-list-title"><AppIcon className="section-title-icon" name="workflow" size={19} />工作流</h2>
                <p className="mb-0">{workflows.length} 个配置</p>
            </div>
          </div>
          {loading && !workflows.length ? (
            <div className="empty compact mt-4" role="status"><p>正在读取工作流…</p></div>
          ) : workflows.length ? (
            <ul className="workflow-list">
              {workflows.map((workflow) => (
                <li className={`workflow-list-item${selectedID === workflow.id ? " is-selected" : ""}`} key={workflow.id}>
                  <button
                    className="workflow-list-select"
                    type="button"
                    aria-current={selectedID === workflow.id ? "true" : undefined}
                    onClick={() => selectWorkflow(workflow)}
                  >
                    <strong className="workflow-list-name">{workflow.name}</strong>
                    <span className="workflow-list-meta">
                      {workflow.enabled
                        ? workflow.trigger === "release_watch" ? "追更订阅触发" : [workflow.scan.enabled ? `定时扫描每 ${workflow.scan.interval_minutes} 分钟` : "定时扫描已关闭", workflow.scan.aria2_completed_enabled ? "aria2 完成触发已启用" : "aria2 完成触发已关闭"].join(" · ")
                        : "工作流已停用 · 自动扫描已暂停"}
                    </span>
                    <span className="workflow-step-count">{workflow.steps.length} 个步骤</span>
                  </button>
                  <div className="flex flex-wrap gap-2">
                    <Button className="!min-h-9 !px-3 !py-1.5 text-sm" onClick={() => void disableWorkflow(workflow)} disabled={!workflow.enabled || disablingID === workflow.id || saving}>
                      {disablingID === workflow.id ? "停用中…" : workflow.enabled ? "停用" : "已停用"}
                    </Button>
                    <Button className="!min-h-9 !px-3 !py-1.5 text-sm" onClick={() => void deleteWorkflow(workflow)} disabled={deletingID === workflow.id || saving}>
                      {deletingID === workflow.id ? "删除中…" : "删除"}
                    </Button>
                  </div>
                </li>
              ))}
            </ul>
          ) : (
            <div className="empty compact mt-4"><p>{loadError ? "工作流列表读取失败，请刷新后重试。" : "还没有工作流。新建一个配置来定义扫描和处理步骤。"}</p></div>
          )}
        </section>
        )}

        <section className="workflow-editor-panel" aria-labelledby="workflow-editor-title">
          {mode === "tasks" && !isRunDetail && (
            <section className="workflow-task-launch" aria-labelledby="workflow-task-launch-title">
              <div>
                <h2 id="workflow-task-launch-title"><AppIcon className="section-title-icon" name="tasks" size={19} />选择工作流</h2>
                <p>{selectedWorkflow?.trigger === "release_watch" ? "由追更订阅发现新作品后自动触发；订阅对象和来源在追更中心配置。" : "扫描会检查配置的导入目录；已经处理过的文件不会重复创建候选。"}</p>
              </div>
              <label className="field">
                要运行的工作流
                <Select
                  label="要运行的工作流"
                  value={selectedID || ""}
                  onValueChange={(id) => {
                    const workflow = workflows.find((item) => item.id === id);
                    if (workflow) selectWorkflow(workflow);
                  }}
                  disabled={loading || workflows.length === 0}
                  options={workflows.length ? workflows.map((workflow) => ({ value: workflow.id, label: `${workflow.name}${workflow.enabled ? "" : "（已停用）"}` })) : [{ value: "", label: loading ? "正在读取工作流…" : "还没有可运行的工作流" }]}
                />
              </label>
              {selectedWorkflow && <p className="workflow-task-summary">{selectedWorkflow.steps.length} 个步骤 · {selectedWorkflow.trigger === "release_watch" ? "追更订阅触发" : `${selectedWorkflow.scan.enabled ? `定时扫描每 ${selectedWorkflow.scan.interval_minutes} 分钟` : "定时扫描关闭"} · ${selectedWorkflow.scan.aria2_completed_enabled ? "接收 aria2 完成事件" : "仅目录扫描"}`}</p>}
              {selectedWorkflow && !selectedWorkflow.enabled && <p className="notice mb-0" role="status">此工作流已停用。请在流程编排中启用并保存后再启动。</p>}
              {selectedWorkflow && runErrors[selectedWorkflow.id] && <p className="error-text mb-0" role="alert">{runErrors[selectedWorkflow.id]}</p>}
              {selectedWorkflow?.trigger === "release_watch" && <p className="notice mb-0" role="status">请到<a href="#/watch" className="underline">追更中心</a>创建或立即检查关联订阅。发现新作品后会自动生成运行记录。</p>}
              {selectedWorkflow && selectedWorkflow.trigger !== "release_watch" && <Button className="primary" onClick={() => void scanNow(selectedWorkflow)} disabled={!selectedWorkflow.enabled || runningIDs.includes(selectedWorkflow.id) || loading}>
                {runningIDs.includes(selectedWorkflow.id) && <AppIcon className="avda-status-spinner" name="refresh" size={15} />}
                {runningIDs.includes(selectedWorkflow.id) ? "正在提交扫描…" : "扫描导入目录"}
              </Button>}
              {!workflows.length && !loading && !loadError && <p className="workflow-task-empty">还没有工作流。先到流程编排定义处理步骤，再回来启动扫描。</p>}
            </section>
          )}
          {mode === "settings" && (!draft ? (
            <div className="empty compact"><h2>选择或新建工作流</h2><p>可以调整步骤顺序、扫描节奏和确认方式。</p></div>
          ) : (
            <form onSubmit={(event) => void saveWorkflow(event)}>
              <div className="section-heading mb-5">
                <div>
                  <h2 id="workflow-editor-title"><AppIcon className="section-title-icon" name="wrench" size={19} />{selectedID ? "编辑工作流" : "新建工作流"}</h2>
                  <p className="mb-0">{isDirty ? "有未保存的修改。" : "当前配置已保存。"}</p>
                </div>
                {selectedWorkflow && <span className="muted">版本 {selectedWorkflow.version}</span>}
              </div>

              {selectedWorkflow && !selectedWorkflow.enabled && (
                <p className="notice mb-5" role="status">此工作流已停用。选中“启用此工作流”并保存后即可重新运行；定时扫描是否开启由下方设置决定。</p>
              )}

              <label className="field">
                工作流名称
                <Input value={draft.name} maxLength={120} onChange={(event) => changeDraft((current) => ({ ...current, name: event.target.value }))} disabled={saving} required />
              </label>

              <label className="field mt-4">
                触发来源
                <Select label="工作流触发来源" value={draft.trigger} onValueChange={(value) => changeTrigger(value as WorkflowTrigger)} disabled={saving} options={[{ value: "media", label: "本地媒体文件（目录扫描 / aria2）" }, { value: "release_watch", label: "追更中心（发现新作品）"}]} />
              </label>

              <label className="source-choice mt-5">
                <Checkbox checked={draft.enabled} onCheckedChange={(checked) => changeDraft((current) => ({ ...current, enabled: checked === true }))} disabled={saving} />
                启用此工作流
              </label>

              {draft.trigger === "release_watch" ? <fieldset className="workflow-scan-settings">
                <legend className="px-1">追更触发</legend>
                <p className="mb-2 mt-1 text-sm">在追更中心为此流程配置多个订阅。每个订阅可以独立指定女优、系列或番号前缀，以及 RSSHub 或直连来源。</p>
                <p className="mb-0 text-sm"><a href="#/watch" className="underline">打开追更中心设置订阅 →</a></p>
                <p className="mb-0 mt-3 text-xs">追更工作流不提供依赖本地文件的步骤。作品编号和源站链接会随候选记录保存，运行记录可在流程任务中查看。</p>
              </fieldset> : <fieldset className="workflow-scan-settings">
                <legend className="px-1">定时扫描</legend>
                <label className="source-choice">
                  <Checkbox checked={draft.scan.enabled} onCheckedChange={(checked) => changeDraft((current) => ({ ...current, scan: { ...current.scan, enabled: checked === true } }))} disabled={saving} />
                  定时检查导入目录中的新下载
                </label>
                <p className="mb-4 mt-2 text-xs">关闭时不会自动扫描；你仍可在“流程任务”中手动启动。</p>
                <div className="form-grid !my-0">
                  <label className="field">
                    扫描间隔（分钟）
                    <Input type="number" min={1} max={1440} step={1} value={draft.scan.interval_minutes} onChange={(event) => changeDraft((current) => ({ ...current, scan: { ...current.scan, interval_minutes: boundedNumber(event.target.value, 1, 1440) } }))} disabled={saving} />
                    <small className="muted">允许范围：1–1440 分钟。</small>
                  </label>
                  <label className="field">
                    稳定时间（秒）
                    <Input type="number" min={0} max={86400} step={1} value={draft.scan.stable_seconds} onChange={(event) => changeDraft((current) => ({ ...current, scan: { ...current.scan, stable_seconds: boundedNumber(event.target.value, 0, 86400) } }))} disabled={saving} />
                    <small className="muted">文件至少保持不变这段时间后才进入处理。</small>
                  </label>
                </div>
                <label className="source-choice mt-4">
                  <Checkbox checked={draft.scan.recursive} onCheckedChange={(checked) => changeDraft((current) => ({ ...current, scan: { ...current.scan, recursive: checked === true } }))} disabled={saving} />
                  递归检查子目录
                </label>
                <div className="mt-5 border-t border-[#dfe6df] pt-4">
                  <label className="source-choice">
                    <Checkbox checked={draft.scan.aria2_completed_enabled} onCheckedChange={(checked) => changeDraft((current) => ({ ...current, scan: { ...current.scan, aria2_completed_enabled: checked === true } }))} disabled={saving} />
                    接收 aria2 下载完成事件
                  </label>
                  <p className="mb-2 mt-2 text-xs">AVDA 会用已保存的 aria2 实例核对 GID 和完成状态，校验视频位于导入目录、文件大小匹配且保持稳定后再建候选。重复回调会自动去重。</p>
                  <p className="mb-0 break-all text-xs">回调地址：<code>{typeof window === "undefined" ? "/api/v1/workflows/aria2-complete" : `${window.location.origin}/api/v1/workflows/aria2-complete`}</code></p>
                  <p className="mb-0 mt-1 text-xs">POST JSON：<code>{'{"instance_id":"已保存的实例编号","gid":"aria2 GID"}'}</code>。开启管理令牌时，请携带同一管理令牌的 Bearer Authorization。</p>
                </div>
              </fieldset>}

              <fieldset className="mt-7">
                <legend>工作流步骤</legend>
                <p className="mb-4 mt-1 text-xs">使用上移和下移调整顺序。{draft.trigger === "release_watch" ? "每个追更订阅触发后，按此顺序执行所选动作。" : "文件整理前会先生成源目录到目标目录的计划。"}</p>
                {draft.steps.length ? (
                  <ol className="grid list-none gap-3 p-0">
                    {draft.steps.map((step, index) => (
                      <li className="workflow-step-card" key={step.id}>
                        <div className="flex flex-wrap items-start justify-between gap-3">
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-2">
                              <span className="grid size-7 shrink-0 place-items-center rounded-full bg-[#fce8ed] text-xs font-semibold text-[#71374b]">{index + 1}</span>
                              <strong>{stepInfo[step.kind]?.title || step.kind}</strong>
                            </div>
                            <p className="mb-0 ml-9 mt-1 text-xs">{stepInfo[step.kind]?.description || ""}</p>
                          </div>
                          <div className="flex gap-1">
                            <Button className="!min-h-9 !px-3 !py-1.5 text-sm" aria-label={`将“${stepInfo[step.kind]?.title || step.kind}”上移`} onClick={() => moveStep(index, -1)} disabled={saving || index === 0}>上移</Button>
                            <Button className="!min-h-9 !px-3 !py-1.5 text-sm" aria-label={`将“${stepInfo[step.kind]?.title || step.kind}”下移`} onClick={() => moveStep(index, 1)} disabled={saving || index === draft.steps.length - 1}>下移</Button>
                            <Button className="!min-h-9 !px-3 !py-1.5 text-sm" aria-label={`移除“${stepInfo[step.kind]?.title || step.kind}”`} onClick={() => changeDraft((current) => ({ ...current, steps: current.steps.filter((item) => item.id !== step.id) }))} disabled={saving}>移除</Button>
                          </div>
                        </div>
                        <label className="field mt-4 max-w-xs">
                          执行方式
                            <Select
                            label={step.kind === "files.apply" ? "文件整理的执行方式" : `${stepInfo[step.kind]?.title || step.kind}执行方式`}
                            value={step.mode}
                            onValueChange={(mode) => updateStep(step.id, (current) => ({ ...current, mode: mode as WorkflowMode }))}
                            disabled={saving}
                            options={[{ value: "automatic", label: "自动执行" }, { value: "confirm", label: "等待确认" }]}
                          />
                        </label>
                        {step.kind === "metadata.lookup" && (
                          <fieldset className="workflow-step-overrides">
                            <legend className="px-1">资料核对与来源</legend>
                            <label className="field mb-4">
                              没有可用资料时
                              <Select
                                label="没有可用资料时的处理方式"
                                value={stepConfigString(step, "data_policy") || "required"}
                                onValueChange={(value) => updateStep(step.id, (current) => withStepConfigValue(current, "data_policy", value))}
                                disabled={saving}
                                options={[
                                  { value: "required", label: "必须取得资料并核对番号" },
                                  { value: "allow_empty", label: "来源无结果时按番号继续" },
                                  { value: "skip", label: "跳过资料查询，按番号继续" },
                                ]}
                              />
                              <small className="muted">无资料时仅用于文件整理，不会伪造演员或片名；冲突、超时、限流仍会暂停核对。Notion 等需要真实资料的步骤不会使用番号占位内容。</small>
                            </label>
                            {stepConfigString(step, "data_policy") === "skip" ? (
                              <p className="notice mb-0 mt-3" role="status">当前步骤不会访问元数据来源；目标文件名和 NFO 使用标准化番号。</p>
                            ) : <>
                              <p className="mb-3 mt-1 text-xs">这里选择的来源会并行查询，并按顺序合并资料；JavDB 复用当前登录态，DMM/FANZA 无需单独配置。MetaTube 可指定一个上游或搜索全部上游。</p>
                              <div className="flex flex-wrap gap-x-5 gap-y-3">
                                {metadataAdapterOptions.map((adapter) => {
                                  const selected = stepMetadataAdapters(step).includes(adapter.id);
                                  return (
                                    <label className="source-choice" key={adapter.id}>
                                      <Checkbox
                                        checked={selected}
                                        disabled={saving}
                                        onCheckedChange={(checked) => updateStep(step.id, (current) => {
                                          const currentAdapters = stepMetadataAdapters(current);
                                          const nextAdapters = checked === true
                                            ? [...new Set([...currentAdapters, adapter.id])]
                                            : currentAdapters.filter((value) => value !== adapter.id);
                                          return withMetadataAdapters(current, nextAdapters, stepMetaTubeUpstream(current));
                                        })}
                                      />
                                      <span>{adapter.label}</span>
                                      {!metadataAdaptersLoading && !metadataAdaptersError && metadataAdapters[adapter.id] === false && (
                                        <span className="text-xs text-[#943e2d]" role="status">服务端未配置</span>
                                      )}
                                    </label>
                                  );
                                })}
                              </div>
                              {stepMetadataAdapters(step).includes("metatube") && (() => {
                                const selectedUpstream = stepMetaTubeUpstream(step);
                                const upstreamOptions = [
                                  { value: allMetaTubeUpstreams, label: "搜索全部 MetaTube 上游（默认）" },
                                  ...metadataUpstreams.map((upstream) => ({ value: upstream, label: `仅搜索 ${upstream}` })),
                                  ...(selectedUpstream !== allMetaTubeUpstreams && !metadataUpstreams.includes(selectedUpstream)
                                    ? [{ value: selectedUpstream, label: `当前工作流上游：${selectedUpstream}` }]
                                    : []),
                                ];
                                return <div className="mt-4 max-w-xl">
                                  <label className="field">
                                    MetaTube 搜索范围
                                    <Select
                                      label="MetaTube 搜索范围"
                                      value={selectedUpstream}
                                      onValueChange={(value) => updateStep(step.id, (current) => withMetadataAdapters(current, stepMetadataAdapters(current), value))}
                                      disabled={saving}
                                      options={upstreamOptions}
                                    />
                                  </label>
                                  <p className="muted mb-0 mt-2 text-xs">搜索全部会由 MetaTube 并行查询可用站点，并保留每条结果的来源。若找到多个候选，流程会暂停供你核对。</p>
                                  {metadataUpstreamsLoading && <p className="muted mb-0 mt-2 text-xs" role="status">正在读取 MetaTube 上游列表…</p>}
                                  {metadataUpstreamsError && <p className="error-text mb-0 mt-2 text-xs" role="status">{metadataUpstreamsError}；仍可选择搜索全部上游。</p>}
                                </div>;
                              })()}
                              {metadataAdaptersLoading && <p className="muted mb-0 mt-3" role="status">正在检查元数据服务配置…</p>}
                              {metadataAdaptersError && <p className="error-text mb-0 mt-3" role="alert">{metadataAdaptersError} 可在设置中检查元数据服务连接。</p>}
                              {!stepMetadataAdapters(step).length && !metadataAdaptersError && !metadataAdaptersLoading && (
                                <p className="notice mb-0 mt-3" role="status">此步骤未指定适配器，将使用全局配置。若全局来源也未配置，元数据查询无法完成。</p>
                              )}
                              {stepMetadataAdapters(step).some((adapter) => metadataAdapters[adapter] === false) && (
                                <p className="notice mb-0 mt-3" role="status">已选择的元数据服务尚未在服务器配置，执行此步骤前请在设置中配置服务地址。</p>
                              )}
                            </>}
                          </fieldset>
                        )}
                        {step.kind === "files.preview" && (
                          <div className="workflow-step-overrides workflow-step-grid">
                            <label className="field">
                              文件整理方式
                              <Select
                                label="文件整理方式"
                                value={stepConfigString(step, "transfer_mode") || "move"}
                                onValueChange={(value) => updateStep(step.id, (current) => withStepConfigValue(current, "transfer_mode", value))}
                                disabled={saving}
                                options={[
                                  { value: "move", label: "安全移动（复制完成后移除来源，默认）" },
                                  { value: "direct_move", label: "直接移动（同一文件系统内 mv）" },
                                  { value: "copy", label: "复制（保留来源）" },
                                ]}
                              />
                              <small className="muted">直接移动要求来源和媒体库位于同一文件系统，且目标作品目录不存在；不满足时会停止，不会自动改成复制。</small>
                            </label>
                            <label className="field">
                              目录模式
                              <Select
                                label="文件整理目录模式"
                                value={stepConfigString(step, "directory_layout")}
                                onValueChange={(value) => updateStep(step.id, (current) => withStepConfigValue(current, "directory_layout", value))}
                                disabled={saving}
                                options={[{ value: "", label: "默认（沿用全局设置）" }, { value: "identity", label: "按作品编号" }, { value: "actor", label: "按演员" }]}
                              />
                            </label>
                            <label className="field">
                              多人演员策略
                              <Select
                                label="多人演员策略"
                                value={stepConfigString(step, "multi_actor_policy")}
                                onValueChange={(value) => updateStep(step.id, (current) => withStepConfigValue(current, "multi_actor_policy", value))}
                                disabled={saving}
                                options={[{ value: "", label: "默认（分开处理）" }, { value: "separate", label: "分开处理 separate" }, { value: "first", label: "只用首位演员 first" }]}
                              />
                              <small className="muted">默认不写入配置；运行时按 separate 处理。</small>
                            </label>
                            <label className="field">
                              目标文件已存在时
                              <Select
                                label="目标文件冲突处理方式"
                                value={stepConfigString(step, "conflict_policy")}
                                onValueChange={(value) => updateStep(step.id, (current) => withStepConfigValue(current, "conflict_policy", value))}
                                disabled={saving}
                                options={[{ value: "", label: "默认（沿用全局设置）" }, { value: "skip", label: "跳过并保留来源" }, { value: "overwrite", label: "覆盖目标同名文件" }]}
                              />
                            </label>
                          </div>
                        )}
                        {step.kind === "subtitles.search" && (
                          <div className="workflow-step-overrides">
                            <label className="field">
                              文件名命中以下标记时跳过字幕搜索（每行一个）
                              <textarea
                                className="min-h-24 w-full rounded-md border border-[#c9d3ca] bg-white px-3 py-2 text-sm"
                                value={stepConfigStringList(step, "skip_markers", ["-C"]).join("\n")}
                                onChange={(event) => updateStep(step.id, (current) => withStepConfigValue(
                                  current,
                                  "skip_markers",
                                  event.target.value.split(/[\n,，]/).map((value) => value.trim()).filter(Boolean),
                                ))}
                                disabled={saving}
                                maxLength={700}
                                placeholder="-C"
                              />
                            </label>
                            <p className="mb-0 mt-2 text-xs">默认识别 `-C`（常见的中文字幕标记）；按完整文件名标记匹配，`-CH` 等更长标记不会误命中。清空此框会关闭跳过规则。建议将此步骤放在文件整理之后，搜索结果会对应整理后的媒体库视频。</p>
                          </div>
                        )}
                        {step.kind === "notion.upsert" && (
                          <div className="workflow-step-overrides">
                            <label className="source-choice">
                              <Checkbox
                                checked={step.config?.allow_create === true}
                                disabled={saving}
                                onCheckedChange={(checked) => updateStep(step.id, (current) => withStepConfigValue(current, "allow_create", checked === true))}
                              />
                              自动执行时允许无匹配时创建 Notion 记录
                            </label>
                            <p className="mb-0 ml-6 mt-2 text-xs">自动执行（automatic）模式必须勾选此项，才允许无匹配时创建。等待确认（confirm）模式由每次点击“确认继续”单独授权本次创建；此复选框不会代替人工确认。</p>
                          </div>
                        )}
                        {(step.kind === "javdb.remove_from_list" || step.kind === "javdb.add_to_list") && (
                          <div className="workflow-step-overrides">
                            <div className="flex flex-col gap-3 sm:flex-row sm:items-end">
                              <label className="field min-w-0 flex-1">
                                JavDB 用户清单
                                <Select
                                  label="JavDB 用户清单"
                                  value={stepConfigString(step, "list_id")}
                                  onValueChange={(value) => updateStep(step.id, (current) => withStepConfigValue(current, "list_id", value))}
                                  disabled={saving}
                                  options={javDBUserListOptions(javDBUserLists, stepConfigString(step, "list_id"), javDBUserListsLoaded)}
                                />
                              </label>
                              <Button type="button" onClick={() => void refreshJavDBUserLists()} disabled={saving || javDBUserListsLoading}>
                                {javDBUserListsLoading ? "正在读取…" : "刷新 JavDB 清单"}
                              </Button>
                            </div>
                            <label className="field mt-3 max-w-sm">
                              清单 ID（也可手动填写）
                              <Input value={stepConfigString(step, "list_id")} maxLength={128} onChange={(event) => updateStep(step.id, (current) => withStepConfigValue(current, "list_id", event.target.value.trim()))} disabled={saving} placeholder="JavDB 用户清单 ID" />
                            </label>
                            {javDBUserListsMessage && <p className="mb-0 mt-2 text-xs" role="status" aria-live="polite">{javDBUserListsMessage}</p>}
                            <p className="mb-0 mt-2 text-xs">刷新会通过已登录的 JavDB 会话只读获取清单名称和 ID。此步骤还受服务器“外部同步写入”开关控制；自动执行会立即{step.kind === "javdb.add_to_list" ? "加入" : "移除"}，等待确认会在发送请求前暂停。</p>
                          </div>
                        )}
                        {(step.kind === "release_list.add" || step.kind === "release_list.remove") && <div className="workflow-step-overrides">
                          <label className="field max-w-lg">
                            AVDA 轻量清单
                            <Select label="AVDA 轻量清单" value={stepConfigString(step, "list_id")} onValueChange={(value) => updateStep(step.id, (current) => withStepConfigValue(current, "list_id", value))} disabled={saving} options={[{ value: "", label: "选择 AVDA 清单" }, ...releaseLists.map((list) => ({ value: list.id, label: `${list.name}（${list.item_count}）` }))]} />
                          </label>
                          <p className="mb-0 mt-2 text-xs">清单在追更中心的“AVDA 清单”中管理；{step.kind === "release_list.add" ? "重复加入保持幂等。" : "只移除当前作品与此清单的关联，不会删除作品或影响其它清单；重复移除也安全。"}</p>
                        </div>}
                        {step.kind === "javlibrary.mark_owned" && (
                          <p className="notice mb-0 mt-4">此步骤使用设置中的 JavLibrary Cookie；仅在工作流确认后执行，并且受服务器“外部同步写入”开关控制。JavLibrary 接口不提供可靠回执时会暂停，要求先检查“我拥有”状态。</p>
                        )}
                        {step.kind === "media_server.refresh" && (
                          <p className="notice mb-0 mt-4">此步骤需要放在“提交文件整理”之后，并且服务器已启用外部同步写入和 媒体服务器连接。它只发送回执中的视频路径，不会触发全库扫描。</p>
                        )}
                      </li>
                    ))}
                  </ol>
                ) : (
                  <p className="notice" role="status">请至少添加一个步骤后再保存。</p>
                )}
                <div className="mt-4 flex flex-col gap-2 sm:flex-row">
                  <div className="min-w-0 flex-1">
                    <Select label="要添加的步骤" value={newStepKind} onValueChange={setNewStepKind} disabled={saving} options={[{ value: "", label: "选择步骤类型" }, ...compatibleStepOptions]} />
                  </div>
                  <Button onClick={addStep} disabled={saving || !newStepKind}>添加步骤</Button>
                </div>
              </fieldset>

              <div className="mt-7 flex flex-wrap items-center gap-3">
                <Button className="primary" type="submit" disabled={saving || !draft.name.trim() || draft.steps.length === 0}>
                  {saving && <AppIcon className="avda-status-spinner" name="refresh" size={15} />}
                  {saving ? "保存中…" : selectedID ? "保存修改" : "创建工作流"}
                </Button>
                {isDirty && <Button onClick={() => {
                  if (selectedWorkflow) setDraft(draftFromWorkflow(selectedWorkflow));
                  else { setDraft(null); setSelectedID(null); }
                }} disabled={saving}>放弃修改</Button>}
              </div>
            </form>
          ))}

          {mode === "tasks" && selectedWorkflow && (
            <section className="mt-8 border-t border-[#dfe6df] pt-6" aria-labelledby="workflow-runs-title">
              <div className="section-heading">
                <div>
                  <h3 id="workflow-runs-title"><AppIcon className="section-title-icon" name="activity" size={18} />{isRunDetail ? "任务概览" : "运行记录"}</h3>
                <p className="mb-0 text-xs">{isRunDetail ? "本页只包含这次运行及其候选作品和关联操作。" : "打开一条记录可进入只包含该次运行的独立任务页。"}</p>
                </div>
                <Button className="!min-h-9 !px-3 !py-1.5 text-sm" onClick={() => void loadRuns(selectedWorkflow.id, true)} disabled={runsLoadingID === selectedWorkflow.id}>
                  {runsLoadingID === selectedWorkflow.id ? "读取中…" : "刷新记录"}
                </Button>
              </div>
              {runsError && <p className="error-text mt-3" role="alert">{runsError}</p>}
              {runsLoadingID === selectedWorkflow.id && !(runsByWorkflow[selectedWorkflow.id]?.length) ? (
                <p className="muted mt-4" role="status">正在读取运行记录…</p>
              ) : runsByWorkflow[selectedWorkflow.id]?.length ? (
                <ul className="mt-3 divide-y divide-[#dfe6df] p-0">
                  {runsByWorkflow[selectedWorkflow.id].slice(0, 8).map((run) => {
                    const key = `${selectedWorkflow.id}:${run.id}`;
                    const expanded = isRunDetail || expandedRunIDs.includes(run.id);
                    const candidates = candidatesByRun[key];
                    const candidatesAreLoading = !!candidatesLoading[key];
                    const candidatesHaveError = !!candidateErrors[key];
                    const plannedCandidates = candidates?.filter((candidate) => candidate.file_plan) || [];
                    const candidateIDs = (candidates || []).map((candidate) => candidate.id);
                    const movableCandidates = (candidates || []).filter((candidate) => candidate.status === "needs_confirmation" && candidate.operation_kind === "files.apply" && !!candidate.file_plan?.entries.length);
                    const selectedCandidates = (candidates || []).filter((candidate) => selectedCandidateIDs.includes(candidate.id));
                    const selectedMovableCandidates = movableCandidates.filter((candidate) => selectedCandidateIDs.includes(candidate.id));
                    const selectedConfirmCandidates = selectedCandidates.filter((candidate) => candidate.status === "needs_confirmation" && candidate.operation_kind !== "files.apply");
                    const selectedRetryCandidates = selectedCandidates.filter((candidate) => candidate.can_retry);
                    const selectedClosableCandidates = selectedCandidates.filter((candidate) => ["needs_confirmation", "needs_review", "failed"].includes(candidate.status));
                    const selectedRecoverCandidates = selectedCandidates.filter((candidate) => candidate.can_recover_operation && !candidate.requires_notion_absence_confirmation);
                    const selectedNotionRecoverCandidates = selectedCandidates.filter((candidate) => candidate.can_recover_operation && candidate.requires_notion_absence_confirmation);
                    const selectedPreviewCandidates = selectedCandidates.filter((candidate) => candidate.can_regenerate_preview);
                    const selectedJavDBReconcileCandidates = selectedCandidates.filter((candidate) => candidate.can_reconcile_javdb_removal);
                    const selectedMoveFileCount = selectedMovableCandidates.reduce((total, candidate) => total + (candidate.file_plan?.entries.length || 0), 0);
                    const planEntries = plannedCandidates.flatMap((candidate) => candidate.file_plan?.entries || []);
                    const sourceDirectories = [...new Set(plannedCandidates.map((candidate) => candidate.file_plan?.source_directory_path || candidate.file_plan?.source_directory).filter((value): value is string => !!value))];
                    const targetDirectories = [...new Set(plannedCandidates.map((candidate) => candidate.file_plan?.target_directory_path || candidate.file_plan?.target_directory).filter(Boolean))];
                    const configuredTransferMode = selectedWorkflow.steps.find((step) => step.kind === "files.preview");
                    const transferMode = plannedCandidates.find((candidate) => candidate.file_plan?.transfer_mode)?.file_plan?.transfer_mode
                      || (configuredTransferMode ? stepConfigString(configuredTransferMode, "transfer_mode") : "") || "move";
                    const transferVerb = transferMode === "copy" ? "复制" : transferMode === "direct_move" ? "直接移动" : "安全移动";
                    const sourceDirectoryLabel = sourceDirectories.length > 1 ? `${sourceDirectories[0]} 等 ${sourceDirectories.length} 个目录` : sourceDirectories[0] || "等待文件预览";
                    const targetDirectoryLabel = targetDirectories.length > 1 ? `${targetDirectories[0]} 等 ${targetDirectories.length} 个作品目录` : targetDirectories[0] || "等待文件预览";
                    const videoCount = planEntries.filter((entry) => entry.kind === "video").length;
                    const imageCount = planEntries.filter((entry) => entry.kind === "image").length + plannedCandidates.reduce((total, candidate) => total + (candidate.file_plan?.images?.length || 0), 0);
                    const subtitleCount = planEntries.filter((entry) => entry.kind === "subtitle").length;
                    const attachmentCount = planEntries.filter((entry) => entry.kind === "attachment").length;
                    const nfoCount = planEntries.filter((entry) => entry.kind === "generated_nfo").length;
                    const finishedCount = (candidates || []).filter((candidate) => candidate.status === "succeeded" || candidate.status === "skipped").length;
                    const needsConfirmationCount = (candidates || []).filter((candidate) => candidate.status === "needs_confirmation").length;
                    const processingCount = (candidates || []).filter((candidate) => ["discovered", "pending", "running"].includes(candidate.status)).length;
                    const needsAttentionCount = (candidates || []).filter((candidate) => candidate.status === "failed" || candidate.status === "needs_review").length;
                    const candidateCount = candidates ? candidates.length : run.candidate_count;
                    const matchingCandidates = (candidates || []).filter((candidate) => {
                      const statusMatches = candidateStatusFilter === "all"
                        || (candidateStatusFilter === "attention" && ["needs_confirmation", "needs_review", "failed"].includes(candidate.status))
                        || (candidateStatusFilter === "processing" && ["discovered", "pending", "running"].includes(candidate.status))
                        || (candidateStatusFilter === "completed" && ["succeeded", "skipped"].includes(candidate.status));
                      const rawStatusMatches = candidateRawStatusFilter === "all" || candidate.status === candidateRawStatusFilter;
                      if (!statusMatches || !rawStatusMatches) return false;
                      const query = candidateSearch.trim().toLowerCase();
                      if (!query) return true;
                      const planPaths = (candidate.file_plan?.entries || []).flatMap((entry) => [entry.source, entry.target]);
                      return [candidate.identity, candidate.suggested_title, candidate.source_path, ...(candidate.suggested_actors || []), ...planPaths].filter(Boolean).join(" ").toLowerCase().includes(query);
                    });
                    const visibleCandidateIDs = matchingCandidates.map((candidate) => candidate.id);
                    const allVisibleCandidatesSelected = visibleCandidateIDs.length > 0 && visibleCandidateIDs.every((id) => selectedCandidateIDs.includes(id));
                    const selectedCandidateCount = candidateIDs.filter((id) => selectedCandidateIDs.includes(id)).length;
                    const selectedOutsideFilterCount = candidateIDs.filter((id) => selectedCandidateIDs.includes(id) && !visibleCandidateIDs.includes(id)).length;
                    const runTime = run.updated_at || run.finished_at || run.started_at || run.created_at;
                    const hasOpenCandidates = candidates?.some((candidate) => ["discovered", "pending", "running", "needs_confirmation", "needs_review", "failed"].includes(candidate.status)) || false;
                    const canCloseRun = run.status === "pending" || run.status === "running" || run.status === "failed" || hasOpenCandidates;
                    return (
                      <li className="list-none py-3" key={run.id}>
                        <div className="workflow-run-detail-head">
                          <div className="workflow-run-detail-context">
                            <strong key={run.status} className={`workflow-run-status status-${run.status} avda-state-change`}>
                              {run.status === "running" && <AppIcon className="avda-status-spinner" name="refresh" size={15} />}
                              {runStatusLabel(run.status)}
                            </strong>
                            <span>{run.source === "aria2" ? "aria2 下载完成" : run.source === "release_watch" ? "追更发现" : run.trigger === "manual" ? "手动扫描" : run.trigger === "schedule" ? "定时扫描" : run.trigger}</span>
                            <span>{candidateCount} 部作品</span>
                            <span>工作流版本 {run.workflow_version}</span>
                            <time dateTime={runTime}>{dateLabel(runTime)}</time>
                            {!isRunDetail && <a className="workflow-task-run-link" href={workflowTaskHref(selectedWorkflow.id, run.id)}>打开本次任务</a>}
                          </div>
                          <div className="workflow-run-detail-actions">
                            {canCloseRun && (
                              <Button
                                className="text-button !min-h-8 !px-2 !py-1 text-xs"
                                onClick={() => void closeWorkflowRun(selectedWorkflow.id, run)}
                                disabled={closingRunIDs.includes(run.id)}
                              >
                                {closingRunIDs.includes(run.id) && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}
                                {closingRunIDs.includes(run.id) ? "正在关闭…" : "关闭整次流程任务"}
                              </Button>
                            )}
                          </div>
                        </div>
                        {run.error && <p className={run.status === "cancelled" ? "muted mt-1" : "error-text mt-1"} role="status">{run.error}</p>}
                        {run.progress_message && <p className="workflow-run-progress" role="status">{run.progress_message}{run.next_check_at && run.status === "running" ? ` 下次检查：${dateLabel(run.next_check_at)}` : ""}</p>}
                        {runCloseErrors[run.id] && <p className="error-text mt-1" role="alert">{runCloseErrors[run.id]}</p>}
                        {!isRunDetail && <Button
                          className="text-button mt-2 !min-h-8 !px-1.5 !py-1 text-sm"
                          aria-expanded={expanded}
                          aria-controls={`workflow-run-candidates-${run.id}`}
                          onClick={() => toggleRunDetails(selectedWorkflow.id, run.id)}
                        >
                          {expanded ? "收起候选详情" : `查看候选详情（${run.candidate_count}）`}
                        </Button>}
                        {expanded && (
                          <div className={`workflow-run-candidates${collapsingRunIDs.includes(run.id) ? " is-closing" : ""}`} id={`workflow-run-candidates-${run.id}`}>
                            <section className="workflow-diff-overview" aria-label="本次流程状态">
                              <div className="workflow-diff-metrics">
                                <div><strong>{candidateCount}</strong><span>作品</span></div>
                                <div><strong>{candidates ? needsConfirmationCount : "—"}</strong><span>待确认</span></div>
                                <div><strong>{candidates ? processingCount : "—"}</strong><span>处理中</span></div>
                                <div><strong>{candidates ? needsAttentionCount : "—"}</strong><span>需检查</span></div>
                                <div><strong>{candidates ? finishedCount : "—"}</strong><span>已结束</span></div>
                              </div>
                              {selectedWorkflow.steps.some((step) => step.kind === "files.preview" || step.kind === "files.apply") && <div className="workflow-diff-config">
                                <h4>文件去向</h4>
                                <dl>
                                  <div><dt>来源目录</dt><dd><code title={sourceDirectoryLabel}>{sourceDirectoryLabel}</code></dd></div>
                                  <div><dt>目标目录</dt><dd><code title={targetDirectoryLabel}>{targetDirectoryLabel}</code></dd></div>
                                  <div><dt>整理方式</dt><dd>{transferMode === "copy" ? "复制（保留来源）" : transferMode === "direct_move" ? "直接移动（同一文件系统内重命名）" : "安全移动（复制完成后移除来源）"}</dd></div>
                                </dl>
                                <p className="workflow-diff-file-summary">预览文件：视频 {videoCount} · 图片 {imageCount} · 字幕 {subtitleCount} · 配套文件 {attachmentCount} · NFO {nfoCount}</p>
                              </div>}
                            </section>
                            <div className="workflow-diff-toolbar">
                              <label className="workflow-diff-select-all">
                                <Checkbox
                                  checked={allVisibleCandidatesSelected}
                                  disabled={!visibleCandidateIDs.length}
                                  onCheckedChange={(checked) => setSelectedCandidateIDs((current) => checked === true
                                    ? [...new Set([...current, ...visibleCandidateIDs])]
                                    : current.filter((id) => !visibleCandidateIDs.includes(id)))}
                                />
                                已选 {selectedCandidateCount} 部{selectedOutsideFilterCount ? `（当前筛选外 ${selectedOutsideFilterCount} 部）` : ""} · 全选当前结果
                              </label>
                              <div className="workflow-diff-toolbar-actions">
                                <Button type="button" onClick={() => void loadCandidates(selectedWorkflow.id, run.id, true)} disabled={candidatesAreLoading}>
                                  <AppIcon name="refresh" size={16} />{candidatesAreLoading ? "读取中…" : "刷新候选"}
                                </Button>
                                {selectedWorkflow.enabled && selectedWorkflow.trigger === "media" && <Button type="button" onClick={() => void rescanWorkflow(selectedWorkflow)}>
                                  <AppIcon name="refresh" size={16} />新建扫描任务
                                </Button>}
                                {selectedCandidates.length > 0 && <Button type="button" onClick={() => setSelectedCandidateIDs((current) => current.filter((id) => !candidateIDs.includes(id)))} disabled={bulkWorking}>清除选择</Button>}
                                {!!selectedMovableCandidates.length && <Button className="primary" type="button" onClick={() => void runBulkCandidateAction(selectedWorkflow.id, run.id, selectedMovableCandidates, "confirm")} disabled={bulkWorking}>
                                  {bulkWorking ? "正在提交…" : `执行${transferVerb}（${selectedMoveFileCount} 个文件）`}
                                </Button>}
                                {!!selectedConfirmCandidates.length && <Button className="primary" type="button" onClick={() => void runBulkCandidateAction(selectedWorkflow.id, run.id, selectedConfirmCandidates, "confirm")} disabled={bulkWorking}>
                                  {bulkWorking ? "正在提交…" : `确认继续（${selectedConfirmCandidates.length}）`}
                                </Button>}
                                {!!selectedRetryCandidates.length && <Button type="button" onClick={() => void runBulkCandidateAction(selectedWorkflow.id, run.id, selectedRetryCandidates, "retry")} disabled={bulkWorking}>
                                  {bulkWorking ? "正在提交…" : `重试安全步骤（${selectedRetryCandidates.length}）`}
                                </Button>}
                                {!!selectedClosableCandidates.length && <Button type="button" onClick={() => void runBulkCandidateAction(selectedWorkflow.id, run.id, selectedClosableCandidates, "close")} disabled={bulkWorking}>
                                  {bulkWorking ? "正在提交…" : `关闭待办（${selectedClosableCandidates.length}）`}
                                </Button>}
                                {!!selectedRecoverCandidates.length && <Button type="button" onClick={() => void runBulkCandidateAction(selectedWorkflow.id, run.id, selectedRecoverCandidates, "recover")} disabled={bulkWorking}>
                                  {bulkWorking ? "正在提交…" : `恢复文件操作（${selectedRecoverCandidates.length}）`}
                                </Button>}
                                {!!selectedPreviewCandidates.length && <Button type="button" onClick={() => void runBulkCandidateAction(selectedWorkflow.id, run.id, selectedPreviewCandidates, "regenerate-preview")} disabled={bulkWorking}>
                                  {bulkWorking ? "正在提交…" : `重新生成预览（${selectedPreviewCandidates.length}）`}
                                </Button>}
                                {!!selectedNotionRecoverCandidates.length && <Button type="button" onClick={() => void runBulkCandidateAction(selectedWorkflow.id, run.id, selectedNotionRecoverCandidates, "recover-notion")} disabled={bulkWorking}>
                                  {bulkWorking ? "正在核对…" : `核对并恢复 Notion（${selectedNotionRecoverCandidates.length}）`}
                                </Button>}
                                {!!selectedJavDBReconcileCandidates.length && <Button type="button" onClick={() => void runBulkCandidateAction(selectedWorkflow.id, run.id, selectedJavDBReconcileCandidates, "reconcile-javdb")} disabled={bulkWorking}>
                                  {bulkWorking ? "正在核对…" : `核对并重试 JavDB（${selectedJavDBReconcileCandidates.length}）`}
                                </Button>}
                              </div>
                            </div>
                            <div className="workflow-diff-filter-row">
                              <label className="workflow-diff-search">
                                <span className="sr-only">搜索番号、片名、演员或文件名</span>
                                <AppIcon name="search" size={18} />
                                <Input value={candidateSearch} onChange={(event) => setCandidateSearch(event.target.value)} placeholder="搜索番号、片名、演员、文件名…" />
                              </label>
                              <label className="workflow-diff-status-filter">
                                按分类筛选
                                <Select
                                  label="按分类筛选候选作品"
                                  value={candidateStatusFilter}
                                  onValueChange={setCandidateStatusFilter}
                                  options={[
                                    { value: "all", label: "全部分类" },
                                    { value: "attention", label: "需要我处理" },
                                    { value: "processing", label: "正在处理" },
                                    { value: "completed", label: "已完成" },
                                  ]}
                                />
                              </label>
                              <label className="workflow-diff-status-filter">
                                按原始状态筛选
                                <Select
                                  label="按原始状态筛选候选作品"
                                  value={candidateRawStatusFilter}
                                  onValueChange={setCandidateRawStatusFilter}
                                  options={[
                                    { value: "all", label: "全部原始状态" },
                                    { value: "discovered", label: "新发现" },
                                    { value: "pending", label: "等待处理" },
                                    { value: "running", label: "处理中" },
                                    { value: "needs_confirmation", label: "等待确认" },
                                    { value: "needs_review", label: "需要检查" },
                                    { value: "failed", label: "失败" },
                                    { value: "succeeded", label: "已完成" },
                                    { value: "skipped", label: "已跳过" },
                                    { value: "cancelled", label: "已取消" },
                                  ]}
                                />
                              </label>
                              <p className="workflow-diff-result-count">显示 {matchingCandidates.length} / {candidateCount} 部</p>
                            </div>
                            <div className="workflow-diff-table-head" aria-hidden="true"><span></span><span></span><span>番号</span><span>片名</span><span>演员</span><span>视频大小</span><span>文件构成</span><span>状态</span><span>详情</span></div>
                            {candidatesAreLoading && !candidates?.length && <p className="muted mb-0 workflow-loading-state" role="status"><AppIcon className="avda-status-spinner" name="refresh" size={15} />正在读取候选作品…</p>}
                            {candidatesHaveError && <p className="error-text mb-0" role="alert">{candidateErrors[key]}</p>}
                            {candidates?.length ? matchingCandidates.length ? (
                              <ul className="workflow-diff-groups">
                                {matchingCandidates.map((candidate) => {
                                  const coverURL = safeWorkflowCoverURL(candidate.cover_url);
                                  return (
                                    <li className={`workflow-candidate${actionFeedbackCandidateIDs.includes(candidate.id) ? " is-action-confirmed" : ""}`} id={`workflow-candidate-${candidate.id}`} key={candidate.id}>
                                    <div className="workflow-diff-candidate-row">
                                      <label className="workflow-diff-row-check">
                                        <Checkbox
                                          checked={selectedCandidateIDs.includes(candidate.id)}
                                          aria-label={`选择 ${candidate.identity || candidate.source_path}`}
                                          onCheckedChange={(checked) => setSelectedCandidateIDs((current) => checked === true
                                            ? [...new Set([...current, candidate.id])]
                                            : current.filter((id) => id !== candidate.id))}
                                        />
                                      </label>
                                      <div className={`workflow-diff-cover${coverURL ? "" : " is-missing"}`} aria-label={`${candidate.identity || "作品"}封面`}>
                                        <AppIcon className="workflow-diff-cover-placeholder" name="image" size={16} />
                                        {coverURL && <CachedExternalImage src={coverURL} alt="" onError={(image) => image.parentElement?.classList.add("is-missing")} />}
                                      </div>
                                      <strong className="workflow-diff-number">{candidate.identity || "未识别"}</strong>
                                      <span className="workflow-diff-title">
                                        <strong>{candidate.suggested_title || candidate.release_item_title || "片名待核对"}</strong>
                                      </span>
                                      <span className="workflow-diff-actors" title={candidate.suggested_actors?.join("、") || "演员信息待核对"}>{candidate.suggested_actors?.length ? candidate.suggested_actors.join("、") : "演员信息待核对"}</span>
                                      <span className="workflow-diff-size" title={`${candidate.size.toLocaleString("zh-CN")} 字节`}>{formatCandidateSize(candidate.size)}</span>
                                      <span className="workflow-diff-file-counts">
                                        {candidate.file_plan ? <>
                                          <span>视频 {candidate.file_plan.entries.filter((entry) => entry.kind === "video").length}</span>
                                          <span>图片 {candidate.file_plan.entries.filter((entry) => entry.kind === "image").length + (candidate.file_plan.images?.length || 0)}</span>
                                          <span>字幕 {candidate.file_plan.entries.filter((entry) => entry.kind === "subtitle").length}</span>
                                          <span>配套 {candidate.file_plan.entries.filter((entry) => entry.kind === "attachment").length}</span>
                                          <span>NFO {candidate.file_plan.entries.filter((entry) => entry.kind === "generated_nfo").length}</span>
                                        </> : <span>等待文件预览</span>}
                                      </span>
                                      <span key={`${candidate.status}:${candidate.operation_status || ""}`} className={`workflow-diff-status status-${candidate.status} avda-state-change`}>
                                        {(candidate.status === "running" || candidate.operation_status === "running") && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}
                                        {candidateStatusLabel(candidate.status)}
                                      </span>
                                      <Button
                                        type="button"
                                        className="workflow-diff-expand"
                                        aria-expanded={expandedCandidateIDs.includes(candidate.id)}
                                        aria-controls={`workflow-candidate-details-${candidate.id}`}
                                        onClick={() => toggleCandidateDetails(candidate.id)}
                                      >
                                        {expandedCandidateIDs.includes(candidate.id) ? "收起" : "详情"}
                                      </Button>
                                    </div>
                                    {expandedCandidateIDs.includes(candidate.id) && <div className={`workflow-candidate-expanded${collapsingCandidateIDs.includes(candidate.id) ? " is-closing" : ""}`} id={`workflow-candidate-details-${candidate.id}`}>
                                    <div className="workflow-candidate-detail-heading">
                                      <span key={`${candidate.status}:${candidate.current_step}`} className="avda-state-change">当前步骤：{candidateCurrentStepLabel(selectedWorkflow, candidate)}</span>
                                      {!candidate.release_item_id && <a className="workflow-candidate-workbench-link" href={workbenchHref({ identity: candidate.identity || undefined, title: candidate.suggested_title || undefined, root: candidate.source_root_id ? `import:${candidate.source_root_id}` : "import", path: candidate.source_path, pathKind: "video", source: run.source === "aria2" ? "aria2" : "workflow", workflowId: selectedWorkflow.id, runId: run.id, candidateId: candidate.id, focus: candidate.status === "needs_review" ? "metadata" : "overview" })}>打开作品工作台</a>}
                                    </div>
                                    <div className="workflow-candidate-facts">
                                      {candidate.release_item_id ? <p>追更发现：<a href="#/watch">{candidate.release_item_title || candidate.identity || candidate.release_item_id}</a></p> : <p>来源文件：<code>{candidate.source_path}</code></p>}
                                      {candidate.suggested_title && <p>片名：{candidate.suggested_title}</p>}
                                      {!!candidate.suggested_actors?.length && <p>演员：{candidate.suggested_actors.join("、")}</p>}
                                    </div>
                                    {candidate.operation_status && <p className="workflow-candidate-operation-status">{candidate.operation_status === "running" && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}关联操作：{operationStatusLabel(candidate.operation_status)}{candidate.operation_error_code ? ` · ${candidate.operation_error_code}` : ""}</p>}
                                    {candidate.error && <p className="error-text mt-2" role="status">{candidate.error}</p>}
                                    {candidateCloseErrors[candidate.id] && <p className="error-text mt-2" role="alert">{candidateCloseErrors[candidate.id]}</p>}
                                    {javDBReconcileErrors[candidate.id] && <p className="error-text mt-2" role="alert">{javDBReconcileErrors[candidate.id]}</p>}
                                    {confirmationErrors[candidate.id] && <p className="error-text mt-2" role="alert">{confirmationErrors[candidate.id]}</p>}
                                    {retryErrors[candidate.id] && <p className="error-text mt-2" role="alert">{retryErrors[candidate.id]}</p>}
                                    {bulkActionErrors[candidate.id] && <p className="error-text mt-2" role="alert">批量操作失败：{bulkActionErrors[candidate.id]}</p>}
                                    {(candidate.can_reconcile_javdb_removal || candidate.can_recover_operation || candidate.can_regenerate_preview || candidate.status === "needs_confirmation" || candidate.can_retry || candidate.can_repair || ["needs_confirmation", "needs_review", "failed"].includes(candidate.status)) && <div className="workflow-candidate-next-actions" aria-label="此作品的下一步操作">
                                      <span>下一步</span>
                                      <div>
                                        {candidate.can_reconcile_javdb_removal && <Button
                                          type="button"
                                          onClick={() => void reconcileJavDBRemoval(selectedWorkflow.id, run.id, candidate)}
                                          disabled={reconcilingJavDBIDs.includes(candidate.id) || bulkWorking}
                                        >
                                          {reconcilingJavDBIDs.includes(candidate.id) && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}
                                          {reconcilingJavDBIDs.includes(candidate.id) ? "核对中…" : "核对 JavDB 移除状态"}
                                        </Button>}
                                        {(candidate.can_recover_operation || candidate.can_regenerate_preview) && <WorkflowCandidateRecovery
                                          workflowID={selectedWorkflow.id}
                                          runID={run.id}
                                          candidate={candidate}
                                          disabled={bulkWorking}
                                          onSaved={async () => {
                                            await Promise.all([loadCandidates(selectedWorkflow.id, run.id, false), loadRuns(selectedWorkflow.id, false)]);
                                          }}
                                        />}
                                        {candidate.status === "needs_confirmation" && <Button
                                          className="primary"
                                          onClick={() => void confirmCandidate(selectedWorkflow.id, run.id, candidate)}
                                          disabled={confirmingCandidateIDs.includes(candidate.id) || bulkWorking}
                                        >
                                          {confirmingCandidateIDs.includes(candidate.id) && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}
                                          {confirmingCandidateIDs.includes(candidate.id) ? "提交中…" : candidate.operation_kind === "files.apply" ? `确认并${transferVerb}` : "确认继续"}
                                        </Button>}
                                        {candidate.can_retry && <Button
                                          onClick={() => void retryCandidate(selectedWorkflow.id, run.id, candidate)}
                                          disabled={retryingCandidateIDs.includes(candidate.id) || bulkWorking}
                                        >
                                          {retryingCandidateIDs.includes(candidate.id) && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}
                                          {retryingCandidateIDs.includes(candidate.id) ? "重新排队中…" : "重试此步骤"}
                                        </Button>}
                                        {candidate.can_repair && !editingRepairIDs.includes(candidate.id) && <Button
                                          onClick={() => setEditingRepairIDs((current) => [...current, candidate.id])}
                                        >
                                          {candidate.release_item_id && !candidate.identity ? "补全番号并续跑" : "修订元数据并续跑"}
                                        </Button>}
                                        {["needs_confirmation", "needs_review", "failed"].includes(candidate.status) && <Button
                                          className="text-button"
                                          onClick={() => void closeCandidate(selectedWorkflow.id, run.id, candidate)}
                                          disabled={closingCandidateIDs.includes(candidate.id) || bulkWorking}
                                        >
                                          {closingCandidateIDs.includes(candidate.id) && <AppIcon className="avda-status-spinner" name="refresh" size={14} />}
                                          {closingCandidateIDs.includes(candidate.id) ? "正在关闭…" : "关闭此作品待办"}
                                        </Button>}
                                      </div>
                                    </div>}
                                    {candidate.can_repair && editingRepairIDs.includes(candidate.id) && <WorkflowCandidateRepair
                                      workflowID={selectedWorkflow.id}
                                      runID={run.id}
                                      candidate={candidate}
                                      disabled={bulkWorking}
                                      onCancel={() => setEditingRepairIDs((current) => current.filter((id) => id !== candidate.id))}
                                      onSaved={async () => {
                                        setEditingRepairIDs((current) => current.filter((id) => id !== candidate.id));
                                        await Promise.all([loadCandidates(selectedWorkflow.id, run.id, false), loadRuns(selectedWorkflow.id, false)]);
                                      }}
                                    />}
                                    {candidate.file_plan && <section className="workflow-candidate-file-plan" aria-label="文件整理预览">
                                      <h4>文件整理预览</h4>
                                      <FilePlanDiff plan={candidate.file_plan} />
                                    </section>}
                                    {candidate.subtitle_search && (
                                      <section className="mt-3 rounded-lg border border-[#dfe6df] bg-white p-3" aria-label="字幕搜索结果">
                                        <strong className="text-sm">字幕搜索</strong>
                                        {candidate.subtitle_search.skipped ? (
                                          <p className="mb-0 mt-1 text-sm">已按规则跳过：{candidate.subtitle_search.skip_reason || "命中文件名标记"}</p>
                                        ) : candidate.subtitle_search.items.length ? (
                                          <>
                                            <p className="mb-2 mt-1 text-xs">找到 {candidate.subtitle_search.items.length} 个候选 · 视频：<code>{candidate.subtitle_search.root}/{candidate.subtitle_search.video_path}</code>{candidate.subtitle_search.truncated ? " · 结果已截断" : ""}</p>
                                            <ul className="grid gap-3 p-0">
                                              {candidate.subtitle_search.items.map((subtitle) => (
                                                <li className="list-none border-t border-[#e6ebe6] pt-2" key={subtitle.id}>
                                                  <p className="mb-2 break-all text-sm">{subtitle.title}</p>
                                                  <div className="flex flex-wrap gap-2">
                                                    {subtitle.languages.filter((language) => ["zh", "zh-CN", "zh-TW"].includes(language.code)).map((language) => {
                                                      const downloadKey = `${candidate.id}:${subtitle.id}:${language.code}`;
                                                      return (
                                                        <Button
                                                          className="!min-h-8 !px-2 !py-1 text-xs"
                                                          key={language.code}
                                                          onClick={() => void downloadWorkflowSubtitle(selectedWorkflow.id, run.id, candidate, subtitle.id, language.code)}
                                                          disabled={downloadingSubtitleIDs.includes(downloadKey)}
                                                        >
                                                          {downloadingSubtitleIDs.includes(downloadKey) ? "提交中…" : `下载${language.label || "中文字幕"}`}
                                                        </Button>
                                                      );
                                                    })}
                                                  </div>
                                                  {subtitle.languages.every((language) => !["zh", "zh-CN", "zh-TW"].includes(language.code)) && <p className="mb-0 text-xs text-[#68665f]">此候选没有可下载的中文字幕。</p>}
                                                  {subtitle.languages.map((language) => {
                                                    const downloadKey = `${candidate.id}:${subtitle.id}:${language.code}`;
                                                    return subtitleDownloadErrors[downloadKey] ? <p className="error-text mb-0 mt-2" role="alert" key={`error-${language.code}`}>{subtitleDownloadErrors[downloadKey]}</p> : null;
                                                  })}
                                                </li>
                                              ))}
                                            </ul>
                                          </>
                                        ) : (
                                          <p className="mb-0 mt-1 text-sm">没有找到可用中文字幕。视频：<code>{candidate.subtitle_search.root}/{candidate.subtitle_search.video_path}</code></p>
                                        )}
                                        {candidate.subtitle_search.warnings?.map((warning, index) => <p className="mb-0 mt-2 text-xs" role="status" key={`${warning}-${index}`}>{warning}</p>)}
                                      </section>
                                    )}
                                    </div>}
                                  </li>
                                  );
                                })}
                              </ul>
                            ) : (
                              <p className="workflow-candidate-filter-empty" role="status">没有符合当前搜索和状态筛选的作品。请调整筛选条件。</p>
                            ) : !candidatesAreLoading && !candidatesHaveError ? (
                              <p className="muted mb-0">此运行没有候选文件。</p>
                            ) : null}
                            {candidatesHaveError && (
                              <Button className="mt-3 !min-h-9 !px-3 !py-1.5 text-sm" onClick={() => void loadCandidates(selectedWorkflow.id, run.id)} disabled={candidatesAreLoading}>
                                {candidatesAreLoading ? "重试中…" : "重试读取"}
                              </Button>
                            )}
                          </div>
                        )}
                      </li>
                    );
                  })}
                </ul>
              ) : !runsLoadingID && !runsError ? (
                <p className="muted mt-4">还没有运行记录。选择工作流后扫描导入目录，新的运行会显示在这里。</p>
              ) : null}
            </section>
          )}
        </section>
      </div>
    </>
  );
}

export function WorkflowCandidateRepair({
  workflowID,
  runID,
  candidate,
  disabled = false,
  onCancel,
  onSaved,
}: {
  workflowID: string;
  runID: string;
  candidate: WorkflowCandidate;
  disabled?: boolean;
  onCancel: () => void;
  onSaved: () => Promise<void>;
}) {
  const savedTitle = candidate.overrides?.title?.value;
  const savedActors = candidate.overrides?.actors?.value;
  const [identity, setIdentity] = useState(candidate.identity);
  const [title, setTitle] = useState(candidate.suggested_title || (typeof savedTitle === "string" ? savedTitle : ""));
  const [actors, setActors] = useState(candidate.suggested_actors?.join(", ") || (Array.isArray(savedActors) ? savedActors.filter((value): value is string => typeof value === "string").join(", ") : ""));
  const [acceptManualMetadata, setAcceptManualMetadata] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const identityOnly = !!candidate.release_item_id && !candidate.identity;

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (disabled) return;
    setSaving(true);
    setError("");
    try {
      await request<unknown>(`/workflows/${encodeURIComponent(workflowID)}/runs/${encodeURIComponent(runID)}/candidates/${encodeURIComponent(candidate.id)}/repair`, {
        method: "POST",
        body: JSON.stringify({
          identity: identity.trim(),
          title: title.trim(),
          actors: actors.split(/[，,\n]/).map((actor) => actor.trim()).filter(Boolean),
          accept_manual_metadata: acceptManualMetadata,
        }),
      });
      toast.success(identityOnly ? "番号已补全，正在继续流程。" : acceptManualMetadata ? "已接受人工元数据并继续处理。" : "修订已保存，正在重新查询并继续处理。");
      await onSaved();
    } catch (submitError) {
      const message = submitError instanceof Error ? submitError.message : "保存候选修订失败。";
      setError(message);
      toast.error(message);
    } finally {
      setSaving(false);
    }
  };

  const identityID = `candidate-identity-${candidate.id}`;
  const titleID = `candidate-title-${candidate.id}`;
  const actorsID = `candidate-actors-${candidate.id}`;
  return (
    <form className="workflow-candidate-repair mt-3 grid gap-3" onSubmit={(event) => void submit(event)}>
      <p className="muted mb-0 text-sm">{identityOnly ? "此追更发现没有提取到番号。补全后会从当前流程步骤继续，不会重新扫描来源。" : "核对编号；来源建议可直接修改。填写的标题和演员会作为锁定人工值保存。不勾选人工接受时会重新查询，若来源仍有冲突，候选会继续待检查。"}</p>
      {!!candidate.suggestions?.length && (
        <div className="grid gap-2 rounded-md bg-[#f5f8f5] p-3">
          <strong className="text-sm">查询来源候选</strong>
          {candidate.suggestions.map((suggestion, index) => (
            <div className="flex flex-wrap items-center justify-between gap-2" key={`${suggestion.adapter}-${suggestion.upstream}-${index}`}>
              <span className="min-w-0 break-all text-xs">
                {suggestion.title} · {suggestion.number || "来源未报告编号"} · {[suggestion.adapter, suggestion.upstream].filter(Boolean).join(" / ") || "未知来源"}
              </span>
              <Button
                className="!min-h-8 !px-2 !py-1 text-xs"
                onClick={() => {
                  setTitle(suggestion.title);
                  setActors(suggestion.actors?.join(", ") || "");
                }}
                disabled={saving || disabled}
              >
                使用此候选
              </Button>
            </div>
          ))}
        </div>
      )}
      <label className="workflow-candidate-repair-field grid gap-1 text-sm" htmlFor={identityID}>
        作品编号
        <Input id={identityID} value={identity} maxLength={256} onChange={(event) => setIdentity(event.target.value)} disabled={saving || disabled} required />
      </label>
      {!identityOnly && <label className="workflow-candidate-repair-field grid gap-1 text-sm" htmlFor={titleID}>
        标题
        <Input id={titleID} value={title} maxLength={1000} onChange={(event) => setTitle(event.target.value)} disabled={saving || disabled} />
      </label>}
      {!identityOnly && <label className="workflow-candidate-repair-field grid gap-1 text-sm" htmlFor={actorsID}>
        演员（逗号分隔）
        <Input id={actorsID} value={actors} maxLength={6000} onChange={(event) => setActors(event.target.value)} disabled={saving || disabled} />
      </label>}
      {!identityOnly && <label className="flex items-start gap-2 text-sm">
        <Checkbox checked={acceptManualMetadata} onCheckedChange={(checked) => setAcceptManualMetadata(checked === true)} disabled={saving || disabled || !title.trim()} />
        <span>我已核对编号和标题，接受人工元数据并继续后续步骤</span>
      </label>}
      {error && <p className="error-text mb-0" role="alert">{error}</p>}
      <div className="flex flex-wrap gap-2">
        <Button className="primary !min-h-9 !px-3 !py-1.5 text-sm" type="submit" disabled={saving || disabled}>
          {saving ? "保存中…" : identityOnly ? "保存番号并继续" : acceptManualMetadata ? "接受修订并继续" : "保存修订并重查"}
        </Button>
        <Button className="!min-h-9 !px-3 !py-1.5 text-sm" onClick={onCancel} disabled={saving || disabled}>取消</Button>
      </div>
    </form>
  );
}

function WorkflowCandidateRecovery({
  workflowID,
  runID,
  candidate,
  disabled = false,
  onSaved,
}: {
  workflowID: string;
  runID: string;
  candidate: WorkflowCandidate;
  disabled?: boolean;
  onSaved: () => Promise<void>;
}) {
  const [confirmNotionAbsent, setConfirmNotionAbsent] = useState(false);
  const [working, setWorking] = useState<"operation" | "preview" | "">("");
  const [error, setError] = useState("");
  const basePath = `/workflows/${encodeURIComponent(workflowID)}/runs/${encodeURIComponent(runID)}/candidates/${encodeURIComponent(candidate.id)}`;

  const recoverOperation = async () => {
    if (disabled) return;
    if (candidate.requires_notion_absence_confirmation && !confirmNotionAbsent) {
      setError("请先确认已核对作品编号，并授权服务端查询 Notion 后恢复写入。");
      return;
    }
    setWorking("operation");
    setError("");
    try {
      await request<unknown>(`${basePath}/recover-operation`, {
        method: "POST",
        body: JSON.stringify({ confirm_notion_create_absent: confirmNotionAbsent }),
      });
      toast.success(candidate.requires_notion_absence_confirmation ? "Notion 已核对，候选正在恢复。" : "操作已恢复，候选正在续跑。");
      await onSaved();
    } catch (recoverError) {
      const message = recoverError instanceof Error ? recoverError.message : "恢复操作失败。";
      setError(message);
      toast.error(message);
    } finally {
      setWorking("");
    }
  };

  const regeneratePreview = async () => {
    if (disabled) return;
    setWorking("preview");
    setError("");
    try {
      await request<unknown>(`${basePath}/regenerate-preview`, {
        method: "POST",
        body: JSON.stringify({}),
      });
      toast.success("已从预览步骤重新生成计划并续跑。");
      await onSaved();
    } catch (recoverError) {
      const message = recoverError instanceof Error ? recoverError.message : "重新生成预览失败。";
      setError(message);
      toast.error(message);
    } finally {
      setWorking("");
    }
  };

  return (
    <div className="mt-3 grid gap-2 rounded-lg border border-[#dfe6df] bg-white p-3">
      {candidate.requires_notion_absence_confirmation && (
        <>
          <p className="mb-0 text-sm">为避免重复写入，请先在 Notion 按作品编号核对并确认没有对应记录。提交后服务端还会再做一次精确查询；查到记录或查询失败时，不会恢复写入。</p>
          <label className="flex items-start gap-2 text-sm">
            <Checkbox checked={confirmNotionAbsent} onCheckedChange={(checked) => setConfirmNotionAbsent(checked === true)} disabled={disabled || !!working} />
            <span>我已核对 Notion，确认当前没有该作品编号的记录</span>
          </label>
        </>
      )}
      {candidate.can_recover_operation && (
        <Button
          className="primary w-fit !min-h-9 !px-3 !py-1.5 text-sm"
          onClick={() => void recoverOperation()}
          disabled={disabled || !!working || (candidate.requires_notion_absence_confirmation && !confirmNotionAbsent)}
        >
          {working === "operation" ? "核对并恢复中…" : candidate.requires_notion_absence_confirmation ? "核对 Notion 并恢复" : "恢复此操作并续跑"}
        </Button>
      )}
      {candidate.can_regenerate_preview && (
        <>
          <p className="mb-0 text-sm">原预览已失效或目标状态发生变化。重新预览后会使用新计划继续处理。</p>
          <Button className="w-fit !min-h-9 !px-3 !py-1.5 text-sm" onClick={() => void regeneratePreview()} disabled={disabled || !!working}>
            {working === "preview" ? "重新预览中…" : "重新生成预览并续跑"}
          </Button>
        </>
      )}
      {error && <p className="error-text mb-0" role="alert">{error}</p>}
    </div>
  );
}
