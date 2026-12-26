import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { newID } from "./shared";
import { toast } from "sonner";
import { Dialog } from "@base-ui/react/dialog";
import { Menu } from "@base-ui/react/menu";
import { Button, Checkbox, Input, Select } from "./ui";
import { AppIcon } from "./AppIcon";
import { transitionView } from "./motion";
import CachedExternalImage from "./CachedExternalImage";
import MagnetLinks from "./MagnetLinks";
import PreviewDialog from "./PreviewDialog";
import { ReleaseWatchGallery } from "./ReleaseWatchGallery";
import { operationDetailHref } from "./workContext";
import {
  request,
  requestBlob,
  type ExternalCollectionEntry,
  type ExternalCollectionKind,
  type ExternalCollectionProvider,
  type JavDBUserList,
  type JavDBUserListsResponse,
  type Operation,
  type ReleaseItem,
  type ReleaseItemStatus,
  type ReleaseList,
  type ReleaseWorkflowOption,
  type ReleaseSource,
  type ReleaseSubscription,
  type ReleaseTargetType,
  type Settings,
} from "./api";

type View = "discoveries" | "subscriptions" | "lists" | "blacklist";
type DiscoveryFilter = ReleaseItemStatus;

const targetLabels: Record<ReleaseTargetType, string> = {
  number_prefix: "番号前缀",
  actress: "女优",
  series: "系列",
};
const providerLabels: Record<string, string> = { javdb: "JavDB", javbus: "JavBus", javlibrary: "JAVLibrary", r18dev: "R18.dev", metatube: "MetaTube" };
const itemStatusLabels: Record<ReleaseItemStatus, string> = { new: "新发现", seen: "已看过", ignored: "已忽略" };

function newSource(targetType: ReleaseTargetType = "number_prefix", targetValue = ""): ReleaseSource {
  return { id: newID("source"), kind: "direct", provider: "javdb", feed_url: "", page_url: targetType === "number_prefix" ? javdbCodePrefixURL(targetValue) : "", enabled: true };
}

function javdbCodePrefixURL(prefix: string) {
  return `https://javdb.com/video_codes/${encodeURIComponent(prefix.trim().toUpperCase())}`;
}

function newSubscription(): ReleaseSubscription {
  return {
    id: "", workflow_id: "", name: "", target_type: "number_prefix", target_value: "", enabled: true,
    interval_minutes: 360, include_existing: false, baseline_complete: false,
    sources: [newSource()], javdb_add_mode: "off", created_at: "", updated_at: "",
  };
}

function safeExternalURL(value?: string) {
  if (!value) return "";
  try {
    const parsed = new URL(value);
    return (parsed.protocol === "https:" || parsed.protocol === "http:") && !parsed.username && !parsed.password ? parsed.href : "";
  } catch {
    return "";
  }
}

function formatDate(value?: string) {
  if (!value) return "日期未提供";
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime()) ? value : parsed.toLocaleDateString("zh-CN", { year: "numeric", month: "short", day: "numeric" });
}

function formatTime(value?: string) {
  if (!value) return "尚未检查";
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime()) ? "时间未知" : parsed.toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
}

function subscriptionSummary(item: ReleaseSubscription) {
  return `${targetLabels[item.target_type]} · ${item.target_value}`;
}

function sourceLabel(source: ReleaseSource) {
  return `${source.kind === "rsshub" ? "RSSHub" : "直连"} · ${providerLabels[source.provider] || source.provider}`;
}

function userListOptions(lists: JavDBUserList[], selected: string) {
  const options = [{ value: "", label: "选择 JavDB 用户清单" }, ...lists.map((item) => ({ value: item.id, label: `${item.name || "未命名清单"}（${item.id}）` }))];
  if (selected && !lists.some((item) => item.id === selected)) options.push({ value: selected, label: `当前 ID（${selected}）` });
  return options;
}

export default function ReleaseWatchPage() {
  const [view, setView] = useState<View>("discoveries");
  const [filter, setFilter] = useState<DiscoveryFilter>("new");
  const [subscriptions, setSubscriptions] = useState<ReleaseSubscription[]>([]);
  const [releaseWorkflows, setReleaseWorkflows] = useState<ReleaseWorkflowOption[]>([]);
  const [lists, setLists] = useState<ReleaseList[]>([]);
  const [items, setItems] = useState<ReleaseItem[]>([]);
  const [javdbLists, setJavdbLists] = useState<JavDBUserList[]>([]);
  const [collectionProviders, setCollectionProviders] = useState<ExternalCollectionProvider[]>([]);
  const [collectionProviderID, setCollectionProviderID] = useState("javdb");
  const [collectionKind, setCollectionKind] = useState<ExternalCollectionKind>("actors");
  const [collectionEntries, setCollectionEntries] = useState<ExternalCollectionEntry[]>([]);
  const [selectedCollectionIDs, setSelectedCollectionIDs] = useState<string[]>([]);
  const [collectionDialogOpen, setCollectionDialogOpen] = useState(false);
  const [collectionLoading, setCollectionLoading] = useState(false);
  const [collectionImporting, setCollectionImporting] = useState(false);
  const [collectionSearch, setCollectionSearch] = useState("");
  const [collectionError, setCollectionError] = useState("");
  const [javdbStatus, setJavdbStatus] = useState("");
  const [javdbError, setJavdbError] = useState("");
  const [activeListID, setActiveListID] = useState("watch-later");
  const [actionListID, setActionListID] = useState("watch-later");
  const [selectedItemIDs, setSelectedItemIDs] = useState<string[]>([]);
  const [batchWorking, setBatchWorking] = useState(false);
  const [actionJavDBListID, setActionJavDBListID] = useState("");
  const [watchSettings, setWatchSettings] = useState<Settings["release_watch"]>({ default_add_action: "avda", default_avda_list_id: "watch-later", default_javdb_list_id: "", blacklist_keywords: [], blacklist_numbers: [], blacklist_actresses: [] });
  const [blacklistDraft, setBlacklistDraft] = useState({ keywords: "", numbers: "", actresses: "" });
  const [blacklistSaving, setBlacklistSaving] = useState(false);
  const [dialogKind, setDialogKind] = useState<"avda" | "javdb" | null>(null);
  const [dialogItem, setDialogItem] = useState<ReleaseItem | null>(null);
  const [dialogAVDAListID, setDialogAVDAListID] = useState("watch-later");
  const [dialogJavDBListID, setDialogJavDBListID] = useState("");
  const [noticeOperationID, setNoticeOperationID] = useState("");
  const [draft, setDraft] = useState<ReleaseSubscription | null>(null);
  const [newListName, setNewListName] = useState("");
  const [editingListID, setEditingListID] = useState("");
  const [editingListName, setEditingListName] = useState("");
  const [loading, setLoading] = useState(true);
  const [loadingItems, setLoadingItems] = useState(false);
  const [saving, setSaving] = useState(false);
  const [workingID, setWorkingID] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const loadSubscriptions = useCallback(async () => {
    const result = await request<{ subscriptions: ReleaseSubscription[] }>("/release/subscriptions");
    setSubscriptions(result.subscriptions || []);
  }, []);

  const loadReleaseWorkflows = useCallback(async () => {
    const result = await request<{ items: ReleaseWorkflowOption[] }>("/workflows");
    setReleaseWorkflows((result.items || []).filter((item) => item.trigger === "release_watch"));
  }, []);

  const loadWatchSettings = useCallback(async () => {
    const result = await request<Settings>("/settings");
    const releaseSettings = {
      ...(result.release_watch || { default_add_action: "avda" as const, default_avda_list_id: "watch-later", default_javdb_list_id: "" }),
      blacklist_keywords: result.release_watch?.blacklist_keywords || [],
      blacklist_numbers: result.release_watch?.blacklist_numbers || [],
      blacklist_actresses: result.release_watch?.blacklist_actresses || [],
    };
    setWatchSettings(releaseSettings);
    setBlacklistDraft({
      keywords: (releaseSettings.blacklist_keywords || []).join("\n"),
      numbers: (releaseSettings.blacklist_numbers || []).join("\n"),
      actresses: (releaseSettings.blacklist_actresses || []).join("\n"),
    });
    setActionListID(releaseSettings.default_avda_list_id || "watch-later");
  }, []);

  const saveBlacklist = async (event: FormEvent) => {
    event.preventDefault();
    setBlacklistSaving(true);
    setError("");
    setNotice("");
    const entries = (value: string) => value.split("\n").map((item) => item.trim()).filter(Boolean);
    const nextSettings = {
      ...watchSettings,
      blacklist_keywords: entries(blacklistDraft.keywords),
      blacklist_numbers: entries(blacklistDraft.numbers),
      blacklist_actresses: entries(blacklistDraft.actresses),
    };
    try {
      const result = await request<Settings>("/settings", { method: "PATCH", body: JSON.stringify({ release_watch: nextSettings }) });
      const saved = result.release_watch || nextSettings;
      setWatchSettings(saved);
      setBlacklistDraft({ keywords: saved.blacklist_keywords.join("\n"), numbers: saved.blacklist_numbers.join("\n"), actresses: saved.blacklist_actresses.join("\n") });
      setNotice("追更黑名单已保存。自动发现和手动加入 AVDA 时都会拦截命中项，已有作品会从列表隐藏。");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "保存追更黑名单失败。");
    } finally {
      setBlacklistSaving(false);
    }
  };

  const loadLists = useCallback(async () => {
    const result = await request<{ lists: ReleaseList[] }>("/release/lists");
    const next = result.lists || [];
    setLists(next);
    setActiveListID((current) => next.some((item) => item.id === current) ? current : next[0]?.id || "");
  }, []);

  const loadJavDBLists = useCallback(async () => {
    setJavdbError("");
    try {
      const result = await request<JavDBUserListsResponse>("/integrations/javdb/lists");
      setJavdbLists(result.lists || []);
      setJavdbStatus(result.status || "");
    } catch (cause) {
      setJavdbError(cause instanceof Error ? cause.message : "无法读取 JavDB 清单。可手动填写清单 ID。");
    }
  }, []);

  const loadCollectionProviders = useCallback(async () => {
    const result = await request<{ providers: ExternalCollectionProvider[] }>("/integrations/collections/providers");
    const next = result.providers || [];
    setCollectionProviders(next);
    if (next.length && !next.some((item) => item.id === collectionProviderID)) {
      setCollectionProviderID(next[0].id);
      setCollectionKind(next[0].kinds[0] || "actors");
    }
  }, [collectionProviderID]);

  const fetchExternalCollection = useCallback(async (providerID: string, kind: ExternalCollectionKind) => {
    setCollectionLoading(true);
    setCollectionError("");
    try {
      const query = new URLSearchParams({ kind });
      const result = await request<{ entries: ExternalCollectionEntry[] }>(`/integrations/collections/${encodeURIComponent(providerID)}?${query.toString()}`);
      const next = result.entries || [];
      setCollectionEntries(next);
      setSelectedCollectionIDs([]);
    } catch (cause) {
      setCollectionEntries([]);
      setSelectedCollectionIDs([]);
      setCollectionError(cause instanceof Error ? cause.message : "读取外部收藏失败。");
    } finally {
      setCollectionLoading(false);
    }
  }, []);

  const loadItems = useCallback(async (background = false) => {
    if (view === "subscriptions") return;
    if (!background) setLoadingItems(true);
    try {
      const query = new URLSearchParams();
      if (view === "lists") {
        if (activeListID) query.set("list_id", activeListID);
      } else query.set("status", filter);
      const result = await request<{ items: ReleaseItem[] }>(`/release/items?${query.toString()}`);
      setItems(result.items || []);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "读取追更作品失败。");
    } finally {
      if (!background) setLoadingItems(false);
    }
  }, [activeListID, filter, view]);

  const refresh = useCallback(async () => {
    setError("");
    setNotice("");
    setLoading(true);
    const results = await Promise.allSettled([loadSubscriptions(), loadLists(), loadJavDBLists(), loadCollectionProviders(), loadReleaseWorkflows(), loadWatchSettings()]);
    const failed = results.find((item) => item.status === "rejected");
    if (failed?.status === "rejected") setError(failed.reason instanceof Error ? failed.reason.message : "读取追更中心失败。");
    setLoading(false);
  }, [loadCollectionProviders, loadJavDBLists, loadLists, loadReleaseWorkflows, loadSubscriptions, loadWatchSettings]);

  useEffect(() => { void refresh(); }, [refresh]);
  useEffect(() => { void loadItems(); }, [loadItems]);
  useEffect(() => { setSelectedItemIDs([]); }, [view, filter, activeListID]);
  useEffect(() => {
    if (lists.length === 0) {
      setActionListID("");
      return;
    }
    setActionListID((current) => lists.some((item) => item.id === current) ? current : lists[0].id);
  }, [lists]);

  const hasPendingActorEnrichment = view !== "subscriptions" && items.some((item) =>
    !item.actors?.length && item.sources.some((source) => source.provider.toLowerCase() === "javdb" && source.detail_url),
  );
  useEffect(() => {
    if (!hasPendingActorEnrichment) return;
    let attempts = 0;
    const timer = window.setInterval(() => {
      attempts += 1;
      void loadItems(true);
      if (attempts >= 12) window.clearInterval(timer);
    }, 15_000);
    return () => window.clearInterval(timer);
  }, [hasPendingActorEnrichment, loadItems]);

  const selectedList = useMemo(() => lists.find((item) => item.id === activeListID), [activeListID, lists]);
  const javdbSelectOptions = useMemo(() => userListOptions(javdbLists, dialogJavDBListID), [dialogJavDBListID, javdbLists]);
  const defaultAVDAListName = lists.find((item) => item.id === watchSettings.default_avda_list_id)?.name || "AVDA 清单";
  const defaultAddDescription = watchSettings.default_add_action === "avda" ? `加入 AVDA「${defaultAVDAListName}」`
    : watchSettings.default_add_action === "javdb" ? `加入 JavDB「${javdbLists.find((item) => item.id === watchSettings.default_javdb_list_id)?.name || watchSettings.default_javdb_list_id || "未设置清单"}」`
    : "加入 JavLibrary 想看";
  const targetCount = useMemo(() => subscriptions.filter((item) => item.enabled).length, [subscriptions]);
  const patchDraft = (patch: Partial<ReleaseSubscription>) => setDraft((current) => current ? { ...current, ...patch } : current);
  const updateSource = (sourceID: string, patch: Partial<ReleaseSource>) => setDraft((current) => current ? {
    ...current,
    sources: current.sources.map((source) => {
      if (source.id !== sourceID) return source;
      const updated = { ...source, ...patch };
      if (current.target_type === "number_prefix" && updated.kind === "direct" && updated.provider === "javdb") {
        updated.page_url = javdbCodePrefixURL(current.target_value);
      }
      return updated;
    }),
  } : current);

  const updateTargetType = (targetType: ReleaseTargetType) => setDraft((current) => current ? ({
    ...current,
    target_type: targetType,
    sources: current.sources.map((source) => source.kind === "direct" && source.provider === "javdb"
      ? { ...source, page_url: targetType === "number_prefix" ? javdbCodePrefixURL(current.target_value) : "" } : source),
  }) : current);

  const updateTargetValue = (targetValue: string) => setDraft((current) => current ? ({
    ...current,
    target_value: targetValue,
    sources: current.sources.map((source) => current.target_type === "number_prefix" && source.kind === "direct" && source.provider === "javdb"
      ? { ...source, page_url: javdbCodePrefixURL(targetValue) } : source),
  }) : current);

  const openCollectionImport = () => {
    const provider = collectionProviders.find((item) => item.id === collectionProviderID) || collectionProviders[0];
    const providerID = provider?.id || "javdb";
    const kind = provider?.kinds.includes(collectionKind) ? collectionKind : provider?.kinds[0] || "actors";
    setCollectionProviderID(providerID);
    setCollectionKind(kind);
    setCollectionDialogOpen(true);
    setCollectionSearch("");
    setCollectionEntries([]);
    setSelectedCollectionIDs([]);
    void fetchExternalCollection(providerID, kind);
  };

  const importExternalCollection = async () => {
    if (collectionImporting || selectedCollectionIDs.length === 0) return;
    setCollectionImporting(true);
    setCollectionError("");
    try {
      const result = await request<{ created: number; skipped: number }>(`/integrations/collections/${encodeURIComponent(collectionProviderID)}/import`, {
        method: "POST",
        body: JSON.stringify({ kind: collectionKind, ids: selectedCollectionIDs }),
      });
      setCollectionDialogOpen(false);
      await loadSubscriptions();
      setNotice(`已导入 ${result.created} 项，跳过 ${result.skipped} 项重复目标。`);
      setNoticeOperationID("");
    } catch (cause) {
      setCollectionError(cause instanceof Error ? cause.message : "导入收藏失败。");
    } finally {
      setCollectionImporting(false);
    }
  };

  const saveSubscription = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!draft || saving) return;
    setSaving(true);
    setError("");
    try {
      const endpoint = draft.id ? `/release/subscriptions/${encodeURIComponent(draft.id)}` : "/release/subscriptions";
      const result = await request<{ subscription: ReleaseSubscription }>(endpoint, {
        method: draft.id ? "PUT" : "POST",
        body: JSON.stringify(draft),
      });
      await loadSubscriptions();
      setDraft(null);
      setNotice(`已保存「${result.subscription.name}」。${result.subscription.enabled ? "首次扫描已排入队列。" : "启用后开始扫描。"}`);
      setNoticeOperationID("");
      if (result.subscription.enabled) {
        void request(`/release/subscriptions/${encodeURIComponent(result.subscription.id)}/scan`, { method: "POST" }).catch(() => undefined);
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "保存订阅失败。");
    } finally {
      setSaving(false);
    }
  };

  const editSubscription = (item: ReleaseSubscription) => {
    setDraft({ ...item, workflow_id: item.workflow_id || "", javdb_add_mode: item.javdb_add_mode === "automatic" ? "automatic" : "off", sources: item.sources.map((source) => ({
      ...source,
      page_url: item.target_type === "number_prefix" && source.kind === "direct" && source.provider === "javdb"
        ? javdbCodePrefixURL(item.target_value) : source.page_url,
    })) });
    setView("subscriptions");
    setError("");
    setNotice("");
  };

  const scanSubscription = async (item: ReleaseSubscription) => {
    setWorkingID(item.id);
    setError("");
    try {
      await request(`/release/subscriptions/${encodeURIComponent(item.id)}/scan`, { method: "POST" });
      setNotice(`「${item.name}」已加入扫描队列。完成后新作品会出现在“新发现”。`);
      setNoticeOperationID("");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "无法启动扫描。");
    } finally {
      setWorkingID("");
      window.setTimeout(() => { void loadSubscriptions(); void loadItems(); }, 1200);
    }
  };

  const deleteSubscription = async (item: ReleaseSubscription) => {
    if (!window.confirm(`删除订阅“${item.name}”？已发现作品和清单内容会保留。`)) return;
    setWorkingID(item.id);
    try {
      await request(`/release/subscriptions/${encodeURIComponent(item.id)}`, { method: "DELETE" });
      await loadSubscriptions();
      setNotice(`已删除订阅「${item.name}」。`);
      setNoticeOperationID("");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "删除订阅失败。");
    } finally { setWorkingID(""); }
  };

  const updateItemStatus = async (item: ReleaseItem, status: ReleaseItemStatus) => {
    setWorkingID(item.id);
    try {
      await request(`/release/items/${encodeURIComponent(item.id)}`, { method: "PATCH", body: JSON.stringify({ status }) });
      await loadItems();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "更新作品状态失败。");
    } finally { setWorkingID(""); }
  };

  const addToAVDAList = async (item: ReleaseItem, listID = actionListID) => {
    if (!listID) { setError("请先创建或选择一个 AVDA 清单。"); return; }
    setWorkingID(item.id);
    try {
      await request(`/release/items/${encodeURIComponent(item.id)}/lists/${encodeURIComponent(listID)}`, { method: "POST" });
      await Promise.all([loadLists(), loadItems()]);
      toast.success("已加入 AVDA 清单");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "加入 AVDA 清单失败。");
    } finally { setWorkingID(""); }
  };

  const removeFromAVDAList = async (item: ReleaseItem, listID = activeListID) => {
    setWorkingID(item.id);
    try {
      await request(`/release/items/${encodeURIComponent(item.id)}/lists/${encodeURIComponent(listID)}`, { method: "DELETE" });
      await Promise.all([loadLists(), loadItems()]);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "从 AVDA 清单移除失败。");
    } finally { setWorkingID(""); }
  };

  const toggleItemSelection = (itemID: string, checked: boolean) => {
    setSelectedItemIDs((current) => checked
      ? current.includes(itemID) ? current : [...current, itemID]
      : current.filter((id) => id !== itemID));
  };

  const runBatchAction = async (action: "set_status" | "add_to_list" | "remove_from_list" | "delete", status?: ReleaseItemStatus) => {
    const ids = selectedItemIDs.filter((id) => items.some((item) => item.id === id));
    if (!ids.length || batchWorking) return;
    if (action === "add_to_list" && !actionListID) {
      setError("请先创建或选择一个 AVDA 清单。");
      return;
    }
    if (action === "remove_from_list" && !activeListID) return;
    if (action === "delete" && !window.confirm(`永久删除所选 ${ids.length} 条 AVDA 追更记录？它们也会从所有 AVDA 清单移除；JavDB、JavLibrary 收藏和流程历史不会改变。此操作无法撤销。`)) return;

    setBatchWorking(true);
    setError("");
    setNotice("");
    setNoticeOperationID("");
    try {
      const result = await request<{ affected: number; skipped: number }>("/release/items/batch", {
        method: "POST",
        body: JSON.stringify({ action, ids, ...(status ? { status } : {}), ...(action === "add_to_list" ? { list_id: actionListID } : {}), ...(action === "remove_from_list" ? { list_id: activeListID } : {}) }),
      });
      setSelectedItemIDs([]);
      await Promise.all([loadLists(), loadItems()]);
      if (action === "set_status") {
        const label = status === "ignored" ? "设为忽略" : status === "seen" ? "标记为已看" : "恢复为新发现";
        setNotice(`已将 ${result.affected} 部作品${label}。`);
      } else if (action === "add_to_list") {
        const targetName = lists.find((item) => item.id === actionListID)?.name || "AVDA 清单";
        setNotice(`已将 ${result.affected} 部作品加入「${targetName}」${result.skipped ? `；另有 ${result.skipped} 部已在清单中` : ""}。`);
      } else if (action === "remove_from_list") {
        const targetName = lists.find((item) => item.id === activeListID)?.name || "当前清单";
        setNotice(`已从「${targetName}」移除 ${result.affected} 部作品${result.skipped ? `；${result.skipped} 部原本不在清单中` : ""}。`);
      } else {
        setNotice(`已删除 ${result.affected} 条 AVDA 追更记录，关联的 AVDA 清单条目也已移除。`);
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "批量操作失败，请刷新后重试。");
    } finally {
      setBatchWorking(false);
    }
  };

  const selectAllLoadedItems = () => {
    const loadedIDs = items.map((item) => item.id);
    const allSelected = loadedIDs.length > 0 && loadedIDs.every((id) => selectedItemIDs.includes(id));
    setSelectedItemIDs(allSelected ? [] : loadedIDs);
  };

  const batchToolbar = (context: "discoveries" | "list") => {
    if (items.length === 0) return null;
    const loadedIDs = items.map((item) => item.id);
    const selectedCount = loadedIDs.filter((id) => selectedItemIDs.includes(id)).length;
    const allSelected = loadedIDs.length > 0 && selectedCount === loadedIDs.length;
    return <div className="release-watch-batch-toolbar" aria-label="批量操作">
      <div className="release-watch-batch-selection">
        <Button type="button" onClick={selectAllLoadedItems} disabled={batchWorking}>
          {allSelected ? "取消全选" : `全选已加载 ${items.length} 部`}
        </Button>
        <span aria-live="polite">已选 {selectedCount} 部</span>
      </div>
      {selectedCount > 0 && <div className="release-watch-batch-actions">
        {context === "discoveries" ? <>
          <label className="release-watch-batch-target"><span>加入清单</span><Select label="批量加入目标清单" value={actionListID} onValueChange={setActionListID} disabled={batchWorking || lists.length === 0} options={lists.map((item) => ({ value: item.id, label: item.name }))} /></label>
          <Button type="button" onClick={() => void runBatchAction("add_to_list")} disabled={batchWorking || lists.length === 0}>{batchWorking ? "处理中…" : "加入所选"}</Button>
          {filter !== "seen" && <Button type="button" onClick={() => void runBatchAction("set_status", "seen")} disabled={batchWorking}>标记已看</Button>}
          {filter !== "ignored" && <Button type="button" onClick={() => void runBatchAction("set_status", "ignored")} disabled={batchWorking}>忽略</Button>}
          {filter !== "new" && <Button type="button" onClick={() => void runBatchAction("set_status", "new")} disabled={batchWorking}>恢复新发现</Button>}
          <Button className="release-watch-batch-delete" type="button" onClick={() => void runBatchAction("delete")} disabled={batchWorking}>删除所选</Button>
        </> : <Button type="button" onClick={() => void runBatchAction("remove_from_list")} disabled={batchWorking}>{batchWorking ? "处理中…" : "从当前清单移除"}</Button>}
      </div>}
    </div>;
  };

  const addToJavDB = async (item: ReleaseItem, listID = actionJavDBListID) => {
    if (!listID) { setError("请选择 JavDB 目标清单，或手动填写清单 ID。"); return; }
    setWorkingID(item.id);
    setError("");
    try {
      const result = await request<{ operation: Operation }>(`/release/items/${encodeURIComponent(item.id)}/javdb-add`, { method: "POST", body: JSON.stringify({ list_id: listID }) });
      setNotice("JavDB 加入操作已创建。");
      setNoticeOperationID(result.operation.id);
      toast.success("JavDB 清单操作已进入操作记录");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "无法加入 JavDB 清单。");
    } finally { setWorkingID(""); }
  };

  const addToJavLibraryWant = async (item: ReleaseItem) => {
    if (!item.number) { setError("该作品没有可用于 JavLibrary 核对的番号。"); return; }
    setWorkingID(item.id);
    setError("");
    try {
      const result = await request<{ operation: Operation }>(`/release/items/${encodeURIComponent(item.id)}/javlibrary-want`, { method: "POST" });
      setNotice("JavLibrary 想看操作已创建。");
      setNoticeOperationID(result.operation.id);
      toast.success("JavLibrary 想看操作已进入操作记录");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "无法加入 JavLibrary 想看。");
    } finally { setWorkingID(""); }
  };

  const openAddDialog = (item: ReleaseItem, kind: "avda" | "javdb") => {
    setDialogItem(item);
    setDialogKind(kind);
    setDialogAVDAListID(watchSettings.default_avda_list_id || lists[0]?.id || "");
    setDialogJavDBListID(watchSettings.default_javdb_list_id || javdbLists[0]?.id || "");
    setError("");
  };

  const closeAddDialog = () => {
    setDialogKind(null);
    setDialogItem(null);
  };

  const confirmAddFromDialog = async () => {
    if (!dialogItem || !dialogKind) return;
    if (dialogKind === "avda") await addToAVDAList(dialogItem, dialogAVDAListID);
    else await addToJavDB(dialogItem, dialogJavDBListID.trim());
    closeAddDialog();
  };

  const addUsingDefault = (item: ReleaseItem) => {
    if (watchSettings.default_add_action === "avda") return void addToAVDAList(item, watchSettings.default_avda_list_id);
    if (watchSettings.default_add_action === "javdb") return void addToJavDB(item, watchSettings.default_javdb_list_id);
    return void addToJavLibraryWant(item);
  };

  const createList = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const name = newListName.trim();
    if (!name) return;
    setSaving(true);
    try {
      const result = await request<{ list: ReleaseList }>("/release/lists", { method: "POST", body: JSON.stringify({ name }) });
      setNewListName("");
      await loadLists();
      setActiveListID(result.list.id);
      setNotice(`清单「${result.list.name}」已创建。`);
      setNoticeOperationID("");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "创建清单失败。");
    } finally { setSaving(false); }
  };

  const renameList = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!editingListID || !editingListName.trim()) return;
    setSaving(true);
    try {
      await request(`/release/lists/${encodeURIComponent(editingListID)}`, { method: "PUT", body: JSON.stringify({ name: editingListName.trim() }) });
      setEditingListID("");
      await loadLists();
      setNotice("清单名称已更新。");
      setNoticeOperationID("");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "重命名清单失败。");
    } finally { setSaving(false); }
  };

  const deleteList = async (item: ReleaseList) => {
    if (!window.confirm(`删除清单“${item.name}”？作品本身会保留。`)) return;
    try {
      await request(`/release/lists/${encodeURIComponent(item.id)}`, { method: "DELETE" });
      await loadLists();
      setNotice(`清单「${item.name}」已删除。`);
      setNoticeOperationID("");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "删除清单失败。");
    }
  };

  const viewTabs: { id: View; label: string; count?: number }[] = [
    { id: "discoveries", label: "新发现", count: view === "discoveries" ? items.length : undefined },
    { id: "subscriptions", label: "追更目标", count: targetCount },
    { id: "lists", label: "AVDA 清单", count: lists.length },
    { id: "blacklist", label: "黑名单", count: watchSettings.blacklist_keywords.length + watchSettings.blacklist_numbers.length + watchSettings.blacklist_actresses.length },
  ];
  const viewIcons = { discoveries: "discover", subscriptions: "target", lists: "collection", blacklist: "filter" } as const;
  const filterIcons = { new: "sparkle", seen: "eye", ignored: "eye-off" } as const;
  const filteredCollectionEntries = useMemo(() => collectionEntries.filter((item) => {
    const keywords = collectionSearch.trim().toLocaleLowerCase().split(/\s+/).filter(Boolean);
    if (keywords.length === 0) return true;
    const searchable = [item.name, item.target_value, item.id, item.url].join(" ").toLocaleLowerCase();
    return keywords.every((keyword) => searchable.includes(keyword));
  }), [collectionEntries, collectionSearch]);
  const filteredImportableIDs = filteredCollectionEntries
    .filter((item) => !item.imported && !item.target_exists)
    .map((item) => item.id);
  const selectFilteredCollectionEntries = () => {
    setSelectedCollectionIDs((current) => {
      const next = new Set(current);
      for (const id of filteredImportableIDs) {
        if (next.size >= 500) break;
        next.add(id);
      }
      return Array.from(next);
    });
  };

  return (
    <div className="release-watch-page">
      <header className="page-header release-watch-header">
        <div>
          <h1><AppIcon className="page-title-icon" name="calendar" size={27} />追更中心</h1>
          <p>按追更目标汇总新作品。核对封面、发行信息和来源后，再决定如何收藏。</p>
        </div>
        <div className="release-watch-summary">
          <span className="release-watch-running"><i aria-hidden="true" />{targetCount ? `${targetCount} 个追更目标正在运行` : "尚无运行中的追更目标"}</span>
          {view !== "subscriptions" && <Button className={targetCount === 0 ? "primary" : "release-watch-add-subscription"} type="button" onClick={() => { setView("subscriptions"); setDraft(newSubscription()); setError(""); setNotice(""); setNoticeOperationID(""); }}><AppIcon name="plus" size={16} />新增追更</Button>}
          <Button className="release-watch-refresh" type="button" onClick={() => { void refresh(); void loadItems(); }} disabled={loading || loadingItems}><AppIcon name="refresh" size={16} className={loading || loadingItems ? "is-spinning" : undefined} />{loading || loadingItems ? "正在刷新…" : "刷新追更中心"}</Button>
        </div>
      </header>

      {(error || notice) && <div className={`release-watch-message${error ? " is-error" : ""}`} role={error ? "alert" : "status"}>
        {error || <span>{notice}{noticeOperationID && <> <a href={operationDetailHref({ source: "release_watch" }, noticeOperationID)}>查看操作记录</a></>}</span>}
        <Button className="text-button" type="button" onClick={() => { setError(""); setNotice(""); setNoticeOperationID(""); }}>关闭</Button>
      </div>}

      <nav className="release-watch-tabs" aria-label="追更中心视图">
        {viewTabs.map((tab) => <button key={tab.id} type="button" className={view === tab.id ? "is-active" : ""} aria-current={view === tab.id ? "page" : undefined} onClick={() => { setView(tab.id); setError(""); }}>
          <AppIcon name={viewIcons[tab.id]} size={17} />{tab.label}{tab.count !== undefined && <span>{tab.count}</span>}
        </button>)}
      </nav>

      {view === "discoveries" && <>
        <section className="release-watch-controls" aria-label="新发现筛选和操作目标">
          <div className="release-watch-filter" role="group" aria-label="作品状态">
            {(["new", "seen", "ignored"] as DiscoveryFilter[]).map((status) => <button key={status} type="button" className={filter === status ? "is-active" : ""} aria-pressed={filter === status} onClick={() => setFilter(status)}><AppIcon name={filterIcons[status]} size={15} />{itemStatusLabels[status]}</button>)}
          </div>
          <p className="release-watch-default-note">卡片上的“加入”默认执行：<strong>{defaultAddDescription}</strong>。<a href="#/settings">修改默认行为</a></p>
          {javdbError && <p className="release-watch-help" role="status">{javdbError}</p>}
          {!javdbError && javdbStatus && javdbStatus !== "authenticated" && watchSettings.default_add_action === "javdb" && <p className="release-watch-help">JavDB 当前状态：{javdbStatus}。可以在单次加入弹框里手动填写清单 ID。</p>}
        </section>
        {batchToolbar("discoveries")}
        <div key={`${view}:${filter}`} className="release-watch-results-transition"><ReleaseItems items={items} subscriptions={subscriptions} loading={loadingItems} emptyTitle={filter === "new" ? "暂时没有新发现" : `没有${itemStatusLabels[filter]}作品`} emptyText="可以调整来源或手动检查订阅。AVDA 会按你设置的频率继续查找。" workingID={workingID} lists={lists} compact={false} selectedItemIDs={selectedItemIDs} selectionDisabled={batchWorking} onSelectItem={toggleItemSelection} defaultAction={watchSettings.default_add_action} defaultAVDAListID={watchSettings.default_avda_list_id} defaultJavDBListID={watchSettings.default_javdb_list_id} defaultActionLabel={defaultAddDescription} onDefaultAdd={addUsingDefault} onOpenAddDialog={openAddDialog} onAddToJavLibrary={addToJavLibraryWant} onStatus={updateItemStatus} /></div>
      </>}

      {view === "subscriptions" && <section key={view} className="release-watch-subscriptions release-watch-view-transition">
        {!draft && <div className="release-watch-section-heading"><div><h2>追更目标</h2><p>番号前缀会自动生成 JavDB 番号页地址；演员或系列可选择 RSSHub 或源站页面。</p></div><div className="release-watch-section-actions"><Button type="button" onClick={openCollectionImport}>从外部收藏导入</Button><Button className="primary" type="button" onClick={() => { setDraft(newSubscription()); setError(""); setNotice(""); setNoticeOperationID(""); }}>新增追更</Button></div></div>}
        {draft && <form className="release-watch-editor" onSubmit={(event) => void saveSubscription(event)}>
          <div className="release-watch-editor-heading"><div><h3>{draft.id ? "编辑追更目标" : "新增追更目标"}</h3><p>首次扫描默认建立基线，不把旧作品当作新发现。</p></div><Button className="text-button" type="button" onClick={() => setDraft(null)} disabled={saving}>返回追更目标</Button></div>
          <div className="release-watch-form-grid">
            <label className="field">订阅名称<Input value={draft.name} maxLength={80} required placeholder="例如 SNOS 新作品" onChange={(event) => patchDraft({ name: event.target.value })} disabled={saving} /></label>
            <label className="field">关注类型<Select label="关注类型" value={draft.target_type} onValueChange={(value) => updateTargetType(value as ReleaseTargetType)} disabled={saving} options={[{ value: "number_prefix", label: "番号前缀" }, { value: "actress", label: "女优" }, { value: "series", label: "系列" }]} /></label>
            <label className="field">关注对象<Input value={draft.target_value} maxLength={200} required placeholder={draft.target_type === "number_prefix" ? "SNOS" : draft.target_type === "actress" ? "女优名称或站点 ID" : "系列名称或站点 ID"} onChange={(event) => updateTargetValue(event.target.value)} disabled={saving} /></label>
            <label className="field">检查间隔<Select label="检查间隔" value={String(draft.interval_minutes)} onValueChange={(value) => patchDraft({ interval_minutes: Number(value) })} disabled={saving} options={[{ value: "60", label: "每小时" }, { value: "360", label: "每 6 小时" }, { value: "720", label: "每 12 小时" }, { value: "1440", label: "每天" }, { value: "10080", label: "每周" }]} /></label>
          </div>
          <label className="release-watch-check"><Checkbox checked={draft.enabled} disabled={saving} onCheckedChange={(checked) => patchDraft({ enabled: checked === true })} />启用此订阅</label>
          <label className="release-watch-check"><Checkbox checked={draft.include_existing} disabled={saving} onCheckedChange={(checked) => patchDraft({ include_existing: checked === true })} />首次扫描的现有作品也作为新发现处理</label>
          <div className="release-watch-source-heading"><div><h4>发现来源</h4><p>番号前缀会自动填写 JavDB 番号页地址；女优或系列可使用对象页面或 RSSHub Feed。</p></div><Button type="button" onClick={() => patchDraft({ sources: [...draft.sources, newSource(draft.target_type, draft.target_value)] })} disabled={saving || draft.sources.length >= 8}>添加来源</Button></div>
          <div className="release-watch-source-list">
            {draft.sources.map((source, index) => <fieldset className="release-watch-source" key={source.id}>
              <legend>来源 {index + 1}</legend>
              <div className="release-watch-source-fields">
                <label className="field">接入方式<Select label={`来源 ${index + 1} 接入方式`} value={source.kind} onValueChange={(value) => updateSource(source.id, { kind: value as ReleaseSource["kind"] })} disabled={saving} options={[{ value: "rsshub", label: "RSSHub Feed" }, { value: "direct", label: "直接读取源站" }]} /></label>
                <label className="field">源站<Select label={`来源 ${index + 1} 源站`} value={source.provider} onValueChange={(value) => updateSource(source.id, { provider: value as ReleaseSource["provider"] })} disabled={saving} options={[{ value: "javdb", label: "JavDB" }, { value: "javbus", label: "JavBus" }, { value: "javlibrary", label: "JAVLibrary" }]} /></label>
                {source.kind === "rsshub" && <label className="field release-watch-wide">RSSHub Feed 地址<Input type="url" value={source.feed_url || ""} maxLength={2048} required placeholder="http://你的-rsshub:1200/…" onChange={(event) => updateSource(source.id, { feed_url: event.target.value })} disabled={saving} /></label>}
                {draft.target_type === "number_prefix" && source.kind === "direct" && source.provider === "javdb"
                  ? <label className="field release-watch-wide">JavDB 番号页地址（自动生成）<Input type="url" value={source.page_url} readOnly aria-readonly="true" /></label>
                  : <label className="field release-watch-wide">源站对应页面链接<Input type="url" value={source.page_url} maxLength={2048} required placeholder="https://www.javdb.com/…" onChange={(event) => updateSource(source.id, { page_url: event.target.value })} disabled={saving} /></label>}
              </div>
              <div className="release-watch-source-footer"><label className="release-watch-check"><Checkbox checked={source.enabled} disabled={saving} onCheckedChange={(checked) => updateSource(source.id, { enabled: checked === true })} />启用来源</label><Button className="text-button" type="button" onClick={() => patchDraft({ sources: draft.sources.filter((item) => item.id !== source.id) })} disabled={saving || draft.sources.length === 1}>移除来源</Button></div>
            </fieldset>)}
          </div>
          <div className="release-watch-actions-config">
            <label className="field">发现后交给流程
              <Select
                label="发现后交给流程"
                value={draft.workflow_id || ""}
                onValueChange={(value) => patchDraft({ workflow_id: value, avda_list_id: "", javdb_list_id: "", javdb_add_mode: "off" })}
                disabled={saving}
                options={[{ value: "", label: "仅记录发现，不自动执行动作" }, ...releaseWorkflows.filter((workflow) => workflow.enabled || workflow.id === draft.workflow_id).map((workflow) => ({ value: workflow.id, label: `${workflow.name}${workflow.enabled ? "" : "（已停用）"}` }))]}
              />
            </label>
          </div>
          {draft.workflow_id ? <p className="release-watch-help">新发现会生成此流程的运行记录，并按流程编排中的步骤处理。清单收藏、JavDB 加入等动作请在流程步骤中配置。</p> : <p className="release-watch-help">此订阅只负责发现和聚合作品；你仍可在“新发现”里手动加入 AVDA 或 JavDB 清单。<a href="#/workflows" className="underline">先创建追更流程 →</a></p>}
          {!draft.workflow_id && (!!draft.avda_list_id || draft.javdb_add_mode === "automatic") && <p className="notice" role="status">此订阅还保留旧版自动清单动作。选择追更流程并保存后，这些订阅级动作会停用，请把需要保留的收藏动作添加到流程步骤中。</p>}
          <div className="release-watch-editor-actions"><Button className="primary" type="submit" disabled={saving}>{saving ? "保存中…" : draft.id ? "保存追更目标" : "创建追更目标"}</Button><Button type="button" onClick={() => setDraft(null)} disabled={saving}>取消</Button></div>
        </form>}
        {!draft && (loading ? <div className="loading" role="status">正在读取订阅…</div> : subscriptions.length === 0 ? <div className="release-watch-empty"><strong>还没有追更目标</strong><p>可以直接新建目标，或从已有的演员和番号收藏导入。</p><div className="release-watch-section-actions"><Button type="button" onClick={openCollectionImport}>从外部收藏导入</Button><Button className="primary" type="button" onClick={() => setDraft(newSubscription())}>添加第一个目标</Button></div></div> : <div className="release-watch-subscription-list">
          {subscriptions.map((item) => <article className="release-watch-subscription" key={item.id}>
            <div className="release-watch-subscription-main"><span className={`release-watch-enabled ${item.enabled ? "is-on" : ""}`}>{item.enabled ? "追更中" : "已暂停"}</span><h3>{item.name}</h3><p>{subscriptionSummary(item)}</p><p className="release-watch-scan-state">发现后流程：{item.workflow_id ? releaseWorkflows.find((workflow) => workflow.id === item.workflow_id)?.name || "已关联流程" : "仅记录发现"}</p><div className="release-watch-meta">{item.sources.map((source) => <span key={source.id}>{sourceLabel(source)}{!source.enabled && " · 已停用"}</span>)}</div><p className="release-watch-scan-state">上次检查 {formatTime(item.last_checked_at)} · 下次检查 {formatTime(item.next_scan_at)}{item.last_error ? ` · ${item.last_error}` : ""}</p></div>
            <div className="release-watch-subscription-actions"><Button type="button" onClick={() => void scanSubscription(item)} disabled={workingID === item.id}>{workingID === item.id ? "已排队…" : "立即检查"}</Button><Button type="button" onClick={() => editSubscription(item)}>编辑</Button><Button className="text-button" type="button" onClick={() => void deleteSubscription(item)} disabled={workingID === item.id}>删除</Button></div>
          </article>)}
        </div>)}
      </section>}

      {view === "lists" && <section key={view} className="release-watch-lists release-watch-view-transition">
        <div className="release-watch-section-heading"><div><h2>我的 AVDA 清单</h2><p>轻量收藏当前发现的作品；清单只保存在 AVDA，不会自动写入其他服务。</p></div></div>
        <div className="release-watch-list-workspace">
          <aside className="release-watch-list-sidebar" aria-label="AVDA 清单列表">
            <div className="release-watch-list-sidebar-heading"><h3><AppIcon name="collection" size={17} />清单列表</h3><span>{lists.length} 份</span></div>
            <form className="release-watch-new-list" onSubmit={(event) => void createList(event)}><label className="field">新建清单<Input value={newListName} maxLength={80} placeholder="例如 周末再看" onChange={(event) => setNewListName(event.target.value)} /></label><Button type="submit" disabled={saving || !newListName.trim()}><AppIcon name="plus" size={15} />创建清单</Button></form>
            <div className="release-watch-list-options">{lists.map((item) => <button key={item.id} type="button" className={activeListID === item.id ? "is-active" : ""} onClick={() => setActiveListID(item.id)}><span>{item.name}</span><strong>{item.item_count}</strong></button>)}</div>
            {selectedList && <div className="release-watch-list-management">
              {editingListID === selectedList.id ? <form onSubmit={(event) => void renameList(event)}><label className="field">清单名称<Input value={editingListName} maxLength={80} required onChange={(event) => setEditingListName(event.target.value)} /></label><div><Button type="submit" disabled={saving}>保存名称</Button><Button type="button" onClick={() => setEditingListID("")}>取消</Button></div></form> : <><Button type="button" onClick={() => { setEditingListID(selectedList.id); setEditingListName(selectedList.name); }}>重命名清单</Button>{selectedList.id !== "watch-later" && <Button className="text-button" type="button" onClick={() => void deleteList(selectedList)}>删除清单</Button>}</>}
            </div>}
          </aside>
          <div className="release-watch-list-items"><div className="release-watch-list-title"><h3>{selectedList?.name || "选择清单"}</h3><span>{selectedList?.item_count || 0} 部作品</span></div>{batchToolbar("list")}<div key={`${view}:${activeListID}`} className="release-watch-results-transition"><ReleaseItems items={items} subscriptions={subscriptions} loading={loadingItems} emptyTitle="清单还是空的" emptyText="在“新发现”里把作品加入这份清单。" workingID={workingID} lists={lists} compact listID={activeListID} selectedItemIDs={selectedItemIDs} selectionDisabled={batchWorking} onSelectItem={toggleItemSelection} defaultAction={watchSettings.default_add_action} defaultAVDAListID={watchSettings.default_avda_list_id} defaultJavDBListID={watchSettings.default_javdb_list_id} defaultActionLabel={defaultAddDescription} onDefaultAdd={addUsingDefault} onOpenAddDialog={openAddDialog} onAddToJavLibrary={addToJavLibraryWant} onRemoveFromList={removeFromAVDAList} onStatus={updateItemStatus} /></div></div>
        </div>
      </section>}

      {view === "blacklist" && <section key={view} className="release-watch-subscriptions release-watch-view-transition">
        <div className="release-watch-section-heading"><div><h2>追更黑名单</h2><p>命中的作品不会进入追更列表，也不会被手动加入 AVDA 清单或触发关联工作流。</p></div></div>
        <form className="release-watch-editor" onSubmit={(event) => void saveBlacklist(event)}>
          <div className="release-watch-form-grid">
            <label className="field">关键词（匹配标题或番号）<textarea className="ui-input settings-textarea" rows={5} maxLength={10000} value={blacklistDraft.keywords} onChange={(event) => setBlacklistDraft((current) => ({ ...current, keywords: event.target.value }))} disabled={blacklistSaving} placeholder={"每行一条，例如：\n総集編\nVR"} /></label>
            <label className="field">番号（标准化后精确匹配）<textarea className="ui-input settings-textarea" rows={5} maxLength={10000} value={blacklistDraft.numbers} onChange={(event) => setBlacklistDraft((current) => ({ ...current, numbers: event.target.value }))} disabled={blacklistSaving} placeholder={"每行一条，例如：\nABP-123\nIPX-535"} /></label>
            <label className="field">女优（按作品演员姓名匹配）<textarea className="ui-input settings-textarea" rows={5} maxLength={10000} value={blacklistDraft.actresses} onChange={(event) => setBlacklistDraft((current) => ({ ...current, actresses: event.target.value }))} disabled={blacklistSaving} placeholder={"每行一位，例如：\n女优姓名"} /></label>
          </div>
          <p className="release-watch-help">规则按行填写，匹配不区分英文字母大小写。删除规则并保存后，之前隐藏的作品会重新显示；黑名单不会删除已有记录。</p>
          <div className="release-watch-editor-actions"><Button className="primary" type="submit" disabled={blacklistSaving}>{blacklistSaving ? "正在保存…" : "保存黑名单"}</Button></div>
        </form>
      </section>}

      <Dialog.Root open={collectionDialogOpen} onOpenChange={(open) => { setCollectionDialogOpen(open); if (!open) setCollectionError(""); }}>
        <Dialog.Portal>
          <Dialog.Backdrop className="release-watch-dialog-backdrop" />
          <Dialog.Popup className="release-watch-dialog release-watch-collection-dialog">
            <div className="release-watch-dialog-heading">
              <div><Dialog.Title>从外部收藏导入</Dialog.Title><Dialog.Description>只导入到 AVDA 自己的追更列表，不会改动来源网站的收藏。</Dialog.Description></div>
              <Dialog.Close className="release-watch-dialog-close" aria-label="关闭">×</Dialog.Close>
            </div>
            <div className="release-watch-collection-controls">
              <label className="field">来源
                <Select label="外部收藏来源" value={collectionProviderID} onValueChange={(value) => {
                  const provider = collectionProviders.find((item) => item.id === value);
                  const kind = provider?.kinds.includes(collectionKind) ? collectionKind : provider?.kinds[0] || "actors";
                  setCollectionProviderID(value);
                  setCollectionKind(kind);
                  setCollectionEntries([]);
                  setSelectedCollectionIDs([]);
                  void fetchExternalCollection(value, kind);
                }} options={collectionProviders.map((item) => ({ value: item.id, label: item.name }))} />
              </label>
              <label className="field">收藏类型
                <Select label="收藏类型" value={collectionKind} onValueChange={(value) => {
                  const kind = value as ExternalCollectionKind;
                  setCollectionKind(kind);
                  setSelectedCollectionIDs([]);
                  void fetchExternalCollection(collectionProviderID, kind);
                }} options={(collectionProviders.find((item) => item.id === collectionProviderID)?.kinds || []).map((kind) => ({ value: kind, label: kind === "actors" ? "演员收藏" : "番号收藏" }))} />
              </label>
              <label className="field">关键词过滤<Input type="search" value={collectionSearch} placeholder="名称、番号或标识" onChange={(event) => setCollectionSearch(event.target.value)} /></label>
            </div>
            <div className="release-watch-collection-list-heading">
              <span>{collectionLoading ? "正在读取收藏…" : `共 ${collectionEntries.length} 项 · 显示 ${filteredCollectionEntries.length} 项 · 已选 ${selectedCollectionIDs.length} 项`}</span>
              <Button type="button" onClick={() => void fetchExternalCollection(collectionProviderID, collectionKind)} disabled={collectionLoading}>重新读取</Button>
            </div>
            {collectionError && <p className="release-watch-collection-error" role="alert">{collectionError}</p>}
            {!collectionLoading && !collectionError && collectionEntries.length === 0
              ? <div className="release-watch-collection-empty">没有可导入的收藏，或当前账号尚未收藏此类内容。</div>
              : !collectionLoading && !collectionError && filteredCollectionEntries.length === 0
                ? <div className="release-watch-collection-empty">没有匹配关键词的收藏。</div>
              : <div className="release-watch-collection-items">
                {filteredCollectionEntries.map((item) => {
                  const disabled = item.imported || item.target_exists;
                  const checked = selectedCollectionIDs.includes(item.id);
                  const nameKey = item.name.trim().normalize("NFKC").toLocaleLowerCase();
                  const targetKey = item.target_value.trim().normalize("NFKC").toLocaleLowerCase();
                  const targetAlreadyInName = Boolean(targetKey) && nameKey.startsWith(targetKey);
                  return <label className={`release-watch-collection-item${disabled ? " is-existing" : ""}`} key={item.id}>
                    <Checkbox checked={checked} disabled={disabled || collectionImporting} onCheckedChange={(value) => setSelectedCollectionIDs((current) => {
                      if (value === true) return current.includes(item.id) || current.length >= 500 ? current : [...current, item.id];
                      return current.filter((id) => id !== item.id);
                    })} />
                    <span className="release-watch-collection-item-name">{item.name}</span>
                    {(!targetAlreadyInName || disabled) && <span className="release-watch-collection-item-target">{targetAlreadyInName ? "" : item.target_value}{disabled ? (item.imported ? " · 已导入" : " · AVDA 已有相同目标") : ""}</span>}
                  </label>;
                })}
              </div>}
            <div className="release-watch-dialog-actions">
              <Dialog.Close className="release-watch-dialog-cancel">取消</Dialog.Close>
              <Button type="button" onClick={selectFilteredCollectionEntries} disabled={collectionLoading || collectionImporting || filteredImportableIDs.length === 0}>全选筛选结果</Button>
              <Button type="button" onClick={() => setSelectedCollectionIDs([])} disabled={collectionLoading || collectionImporting || selectedCollectionIDs.length === 0}>全不选</Button>
              <Button className="primary" type="button" onClick={() => void importExternalCollection()} disabled={collectionImporting || collectionLoading || selectedCollectionIDs.length === 0}>{collectionImporting ? "正在导入…" : `导入 ${selectedCollectionIDs.length} 项`}</Button>
            </div>
          </Dialog.Popup>
        </Dialog.Portal>
      </Dialog.Root>

      <Dialog.Root open={dialogKind !== null} onOpenChange={(open) => { if (!open) closeAddDialog(); }}>
        <Dialog.Portal>
          <Dialog.Backdrop className="release-watch-dialog-backdrop" />
          <Dialog.Popup className="release-watch-dialog">
            <div className="release-watch-dialog-heading">
              <div><Dialog.Title>{dialogKind === "avda" ? "加入 AVDA 清单" : "加入 JavDB 清单"}</Dialog.Title><Dialog.Description>{dialogItem?.number ? `${dialogItem.number} · ` : ""}{dialogKind === "avda" ? "选择要保存到的 AVDA 清单。" : "选择已读取的清单，或直接填写清单 ID。"}</Dialog.Description></div>
              <Dialog.Close className="release-watch-dialog-close" aria-label="关闭">×</Dialog.Close>
            </div>
            {dialogKind === "avda" ? <label className="field">目标清单
              <Select label="目标 AVDA 清单" value={dialogAVDAListID} onValueChange={setDialogAVDAListID} options={lists.map((item) => ({ value: item.id, label: item.name }))} />
            </label> : <div className="release-watch-dialog-fields">
              <div className="release-watch-dialog-list-heading"><span>已登录账号的清单</span><Button className="text-button" type="button" onClick={() => void loadJavDBLists()} disabled={workingID === dialogItem?.id}>刷新清单</Button></div>
              <label className="field">
                <Select label="JavDB 目标清单" value={dialogJavDBListID} onValueChange={setDialogJavDBListID} options={javdbSelectOptions} />
              </label>
              <label className="field">JavDB 清单 ID<Input value={dialogJavDBListID} maxLength={128} placeholder="也可以直接填写清单 ID" onChange={(event) => setDialogJavDBListID(event.target.value)} /></label>
              {javdbError && <p className="release-watch-help" role="status">{javdbError}</p>}
            </div>}
            <div className="release-watch-dialog-actions">
              <Dialog.Close className="release-watch-dialog-cancel">取消</Dialog.Close>
              <Button type="button" className="primary" disabled={workingID === dialogItem?.id || dialogKind === "avda" && (!dialogAVDAListID || lists.length === 0) || dialogKind === "javdb" && (!dialogJavDBListID.trim() || !dialogItem?.number)} onClick={() => void confirmAddFromDialog()}>{workingID === dialogItem?.id ? "正在加入…" : "确认加入"}</Button>
            </div>
          </Dialog.Popup>
        </Dialog.Portal>
      </Dialog.Root>
    </div>
  );
}

function ReleaseItems({
  items, subscriptions, loading, emptyTitle, emptyText, workingID, lists, compact = false, listID,
  selectedItemIDs = [], selectionDisabled = false, onSelectItem,
  defaultAction, defaultAVDAListID, defaultJavDBListID, defaultActionLabel,
  onDefaultAdd, onOpenAddDialog, onAddToJavLibrary, onRemoveFromList, onStatus,
}: {
  items: ReleaseItem[]; subscriptions: ReleaseSubscription[]; loading: boolean; emptyTitle: string; emptyText: string; workingID: string;
  lists: ReleaseList[]; compact?: boolean; listID?: string;
  selectedItemIDs?: string[]; selectionDisabled?: boolean; onSelectItem?: (itemID: string, checked: boolean) => void;
  defaultAction: Settings["release_watch"]["default_add_action"];
  defaultAVDAListID: string; defaultJavDBListID: string; defaultActionLabel: string;
  onDefaultAdd: (item: ReleaseItem) => void;
  onOpenAddDialog: (item: ReleaseItem, kind: "avda" | "javdb") => void;
  onAddToJavLibrary: (item: ReleaseItem) => Promise<void>;
  onRemoveFromList?: (item: ReleaseItem, listID?: string) => Promise<void>;
  onStatus: (item: ReleaseItem, status: ReleaseItemStatus) => Promise<void>;
}) {
  const [magnetIdentity, setMagnetIdentity] = useState("");
  const [coverPreview, setCoverPreview] = useState<ReleaseItem | null>(null);
  const [transitioningCoverID, setTransitioningCoverID] = useState("");
  const openCoverPreview = (item: ReleaseItem) => transitionView({
    scope: "media-image",
    before: () => setTransitioningCoverID(item.id),
    update: () => setCoverPreview(item),
    fallback: () => { setCoverPreview(item); setTransitioningCoverID(""); },
    after: () => setTransitioningCoverID(""),
  });
  const closeCoverPreview = () => {
    if (!coverPreview) return;
    const item = coverPreview;
    transitionView({
      scope: "media-image",
      before: () => setTransitioningCoverID(item.id),
      update: () => setCoverPreview(null),
      fallback: () => { setCoverPreview(null); setTransitioningCoverID(""); },
      after: () => setTransitioningCoverID(""),
    });
  };
  if (loading && !items.length) return <div className="loading release-watch-loading" role="status">正在读取作品…</div>;
  if (!items.length) return <div className="release-watch-empty"><strong>{emptyTitle}</strong><p>{emptyText}</p></div>;
  return <div className={`release-watch-item-list${compact ? " is-compact" : ""}`} aria-busy={loading}>
    {items.map((item) => {
      const coverURL = safeExternalURL(item.cover_url);
      const sourceLinks = item.sources.map((source) => ({
        source,
        href: safeExternalURL(source.detail_url),
      })).filter((entry): entry is { source: ReleaseItem["sources"][number]; href: string } => Boolean(entry.href));
      const mediaLinks = (item.media_links || []).map((link) => ({
        link,
        href: safeExternalURL(link.url),
      })).filter((entry): entry is { link: NonNullable<ReleaseItem["media_links"]>[number]; href: string } => entry.href.startsWith("https://"));
      const matchedTargets = item.subscription_ids.map((id) => subscriptions.find((subscription) => subscription.id === id)?.name).filter((name): name is string => Boolean(name));
      const alreadyAddedToDefault = defaultAction === "avda" && item.list_ids.includes(defaultAVDAListID);
      const selected = selectedItemIDs.includes(item.id);
      return <article className={`release-watch-item${coverURL ? " has-cover" : ""}${compact ? " is-compact" : ""}${selected ? " is-selected" : ""}`} key={item.id}>
        {coverURL && <button className="release-watch-cover-frame release-watch-cover-trigger" type="button" aria-label={`放大查看 ${item.number ? `${item.number} ` : ""}${item.title} 封面`} onClick={() => openCoverPreview(item)} style={{ viewTransitionName: transitioningCoverID === item.id ? "avda-media-image" : "none" }}>
          <CachedExternalImage className="release-watch-cover" src={coverURL} alt="" onLoad={(image) => {
            const frame = image.parentElement;
            if (!frame || !image.naturalWidth || !image.naturalHeight) return;
            frame.style.setProperty("--cover-ratio", String(image.naturalWidth / image.naturalHeight));
            frame.classList.toggle("is-portrait", image.naturalHeight > image.naturalWidth);
            frame.classList.toggle("is-landscape", image.naturalWidth >= image.naturalHeight);
          }} onError={(image) => image.parentElement?.classList.add("is-missing")} />
          <span className="release-watch-cover-zoom"><AppIcon name="image" size={14} />查看大图</span>
        </button>}
        <div className="release-watch-item-content">
          <div className="release-watch-item-heading"><div>{onSelectItem && <label className="release-watch-item-select"><Checkbox checked={selected} disabled={selectionDisabled || workingID === item.id} aria-label={`选择 ${item.number || item.title}`} onCheckedChange={(checked) => onSelectItem(item.id, checked === true)} /></label>}<span key={item.status} className={`release-watch-status status-${item.status} avda-state-change`}><AppIcon name={item.status === "new" ? "sparkle" : item.status === "seen" ? "eye" : "eye-off"} size={13} />{itemStatusLabels[item.status]}</span>{item.number && <span className="release-watch-number">{item.number}</span>}</div></div>
          <h3>{item.title}</h3>
          {!!item.actors?.length && <p className="release-watch-actors"><span>出演</span>{item.actors.join("、")}</p>}
          <ReleaseWatchGallery title={item.title} number={item.number} images={item.gallery || []} videos={item.media_links || []} releaseDate={item.release_date} checkedAt={item.media_checked_at} galleryCheckedAt={item.gallery_checked_at} />
          <dl className="release-watch-item-facts"><div><dt><AppIcon name="calendar" size={13} />发行日期</dt><dd>{formatDate(item.release_date)}</dd></div><div><dt><AppIcon name="clock" size={13} />首次发现</dt><dd><time>{formatTime(item.first_seen_at)}</time></dd></div>{item.sources.length > 1 && <div><dt><AppIcon name="link" size={13} />发现来源</dt><dd>{item.sources.length} 个</dd></div>}</dl>
          {!!matchedTargets.length && <div className="release-watch-target-match"><span>来自追更目标</span><strong>{matchedTargets.join("、")}</strong></div>}
          {compact && <div className="release-watch-item-footer">{item.last_seen_at && <span>最近发现 {formatTime(item.last_seen_at)}</span>}</div>}
        </div>
        <div className="release-watch-item-actions">
          {compact && listID && onRemoveFromList ? <Button type="button" disabled={workingID === item.id} onClick={() => void onRemoveFromList(item, listID)}>从此清单移除</Button> : <>
              <div className="release-watch-split-button">
                <Button className="primary release-watch-main-add" type="button" title={`默认行为：${defaultActionLabel}`} aria-label={`加入，默认行为：${defaultActionLabel}`} disabled={workingID === item.id || defaultAction === "avda" && (!defaultAVDAListID || alreadyAddedToDefault) || defaultAction === "javdb" && (!defaultJavDBListID || !item.number) || defaultAction === "javlibrary" && !item.number} onClick={() => onDefaultAdd(item)}>{alreadyAddedToDefault ? "已加入" : `加入 ${defaultActionLabel.replace(/^加入\s*/, "")}`}</Button>
                <Menu.Root>
                  <Menu.Trigger className="release-watch-add-menu-trigger" aria-label="选择加入目标" disabled={workingID === item.id}>
                    <AppIcon name="chevron-down" size={16} />
                  </Menu.Trigger>
                  <Menu.Portal>
                    <Menu.Positioner className="release-watch-add-menu-positioner" sideOffset={5} align="end">
                      <Menu.Popup className="release-watch-add-menu">
                        <Menu.Item className="release-watch-add-menu-item" onClick={() => onOpenAddDialog(item, "avda")}>加入 AVDA 清单…</Menu.Item>
                        <Menu.Item className="release-watch-add-menu-item" disabled={!item.number} onClick={() => onOpenAddDialog(item, "javdb")}>加入 JavDB 清单…</Menu.Item>
                        <Menu.Separator className="release-watch-add-menu-separator" />
                        <Menu.Item className="release-watch-add-menu-item" disabled={!item.number} onClick={() => void onAddToJavLibrary(item)}>加入 JavLibrary 想看</Menu.Item>
                      </Menu.Popup>
                    </Menu.Positioner>
                  </Menu.Portal>
                </Menu.Root>
              </div>
              {item.status === "new" && <Button className="text-button" type="button" disabled={workingID === item.id} onClick={() => void onStatus(item, "seen")}>标记已看</Button>}
              {item.status !== "ignored" && <Button className="text-button" type="button" disabled={workingID === item.id} onClick={() => void onStatus(item, "ignored")}>忽略</Button>}
              {item.status === "ignored" && <Button className="text-button" type="button" disabled={workingID === item.id} onClick={() => void onStatus(item, "new")}>恢复新发现</Button>}
          </>}
          {item.number && <Button className="text-button" type="button" aria-haspopup="dialog" onClick={() => setMagnetIdentity(item.number || "")}>查看磁力</Button>}
          {!!mediaLinks.length && <div className="release-watch-media-links" role="group" aria-label="作品预览与下载">
            {mediaLinks.map(({ link, href }) => <a key={`${link.provider || ""}-${link.kind}-${href}`} href={href} target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer">
              <AppIcon name={link.kind === "preview_video" ? "play" : "download"} size={15} />
              <span>{link.kind === "preview_video" ? `播放${link.label || "官方预览片段"}` : link.label || "打开下载链接"}</span>
              <small>{providerLabels[link.provider || ""] || link.provider || "来源"}</small>
            </a>)}
          </div>}
          {!!sourceLinks.length && <div className="release-watch-source-links" role="group" aria-label="打开作品源站">
            {sourceLinks.map(({ source, href }) => <a key={`${source.source_id}-${href}`} href={href} target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer"><AppIcon name="external" size={14} /><span>打开 {source.title || providerLabels[source.provider] || source.provider}</span></a>)}
          </div>}
        </div>
      </article>;
    })}
    <MagnetLinks identity={magnetIdentity} open={Boolean(magnetIdentity)} onClose={() => setMagnetIdentity("")} />
    <ReleaseWatchCoverPreview item={coverPreview} transitioning={Boolean(transitioningCoverID)} onClose={closeCoverPreview} />
  </div>;
}

function ReleaseWatchCoverPreview({ item, transitioning, onClose }: { item: ReleaseItem | null; transitioning: boolean; onClose: () => void }) {
  const url = item ? safeExternalURL(item.cover_url) : "";
  const [src, setSrc] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!item || !url) { setSrc(""); setLoading(false); setError(""); return; }
    const controller = new AbortController();
    let active = true;
    let objectURL = "";
    setSrc("");
    setError("");
    setLoading(true);
    void requestBlob("/media/image-preview", {
      method: "POST",
      body: JSON.stringify({ url }),
      signal: controller.signal,
    }).then((blob) => {
      if (!active) return;
      objectURL = URL.createObjectURL(blob);
      setSrc(objectURL);
    }).catch((cause: unknown) => {
      if (active && !controller.signal.aborted) setError(cause instanceof Error ? cause.message : "封面读取失败，请稍后重试。");
    }).finally(() => { if (active) setLoading(false); });
    return () => {
      active = false;
      controller.abort();
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [item?.id, url]);

  return <PreviewDialog
    open={Boolean(item)}
    title={`${item?.number ? `${item.number} · ` : ""}${item?.title || "封面预览"}`}
    description="追更作品封面 · 点击遮罩或按 Esc 关闭"
    className="image-preview-dialog release-watch-cover-dialog"
    onClose={onClose}
  >
    <div className="release-watch-cover-viewer" style={{ viewTransitionName: transitioning ? "avda-media-image" : "none" }}>
      {src ? <img className="metadata-image-full" src={src} alt={`${item?.number ? `${item.number}：` : ""}${item?.title || "作品"} 封面`} />
        : error ? <p role="alert">封面读取失败：{error}</p>
          : <p role="status" aria-busy="true">{loading ? "正在读取封面…" : "没有可显示的封面。"}</p>}
    </div>
  </PreviewDialog>;
}
