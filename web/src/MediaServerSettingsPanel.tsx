import { useState } from "react";
import {
  request,
  type ExternalIntegrationCheck,
  type IntegrationConfig,
  type JellyfinLibrary,
  type MediaServerInstance,
  type MediaServerLibraryFilter,
  type MediaServerLibraryFilterMode,
} from "./api";
import { AppIcon } from "./AppIcon";
import { Button, Checkbox, Input, Radio, RadioGroup, Select } from "./ui";

const providerLabels: Record<string, string> = { jellyfin: "Jellyfin", emby: "Emby" };
const emptyMapping = { local_prefix: "", media_server_prefix: "" };
const emptyLibraryFilter: MediaServerLibraryFilter = { mode: "", library_ids: [] };
const checkStatusLabels: Record<string, string> = {
  connected: "已连接",
  not_configured: "未配置",
  user_id_missing: "已连接（未填用户 ID）",
  disabled: "已停用",
  error: "连接失败",
};

type Draft = MediaServerInstance & { api_key?: string; clear_api_key?: boolean };

function normalizePrefix(value: string) {
  const trimmed = value.trim();
  if (!trimmed) return "";
  if (trimmed === "/") return "/";
  return trimmed.replace(/\/+$/, "");
}

function joinExamplePath(prefix: string, sampleSuffix: string) {
  const clean = normalizePrefix(prefix);
  if (!clean) return "";
  if (clean === "/") return `/${sampleSuffix}`;
  return `${clean}/${sampleSuffix}`;
}

function validatePathMapping(localPrefix: string, serverPrefix: string) {
  const local = localPrefix.trim();
  const server = serverPrefix.trim();
  if (!local && !server) return { valid: true, error: "" };
  if (!local || !server) {
    return { valid: false, error: "两端路径前缀必须同时填写，或同时留空。" };
  }
  if (!local.startsWith("/") || !server.startsWith("/")) {
    return { valid: false, error: "路径前缀必须是绝对路径（以 / 开头）。" };
  }
  return { valid: true, error: "" };
}

function normalizeLibraryFilter(filter?: MediaServerLibraryFilter): MediaServerLibraryFilter {
  const mode = (filter?.mode || "") as MediaServerLibraryFilterMode;
  if (mode !== "include" && mode !== "exclude") {
    return emptyLibraryFilter;
  }
  const seen = new Set<string>();
  const ids: string[] = [];
  for (const raw of filter?.library_ids || []) {
    const id = raw.trim();
    if (!id || seen.has(id)) continue;
    seen.add(id);
    ids.push(id);
  }
  return { mode, library_ids: ids };
}

function libraryFilterSummary(filter?: MediaServerLibraryFilter): string {
  const normalized = normalizeLibraryFilter(filter);
  const count = normalized.library_ids?.length || 0;
  if (normalized.mode === "include") {
    return count > 0 ? `仅管理 ${count} 个媒体库` : "仅管理选中库（尚未选择）";
  }
  if (normalized.mode === "exclude" && count > 0) {
    return `已排除 ${count} 个媒体库`;
  }
  return "全部媒体库";
}

export function MediaServerSettingsPanel({
  config,
  libraryRoot,
  onSaved,
}: {
  config: IntegrationConfig;
  libraryRoot?: string;
  onSaved: (config: IntegrationConfig) => void;
}) {
  const [draft, setDraft] = useState<Draft | null>(null);
  const [mappingEnabled, setMappingEnabled] = useState(false);
  const [saving, setSaving] = useState(false);
  const [checking, setChecking] = useState(false);
  const [checkResults, setCheckResults] = useState<Record<string, { status: string; error?: string }>>({});
  const [remoteLibraries, setRemoteLibraries] = useState<JellyfinLibrary[]>([]);
  const [librariesLoaded, setLibrariesLoaded] = useState(false);
  const [loadingLibraries, setLoadingLibraries] = useState(false);
  const [librariesError, setLibrariesError] = useState("");
  const [manualLibraryID, setManualLibraryID] = useState("");
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const instances = config.media_servers ?? [];
  const providers = config.media_server?.available_providers ?? [];
  const options = providers.map((value) => ({ value, label: providerLabels[value] || value }));
  const locked = saving || !config.can_save;
  const savedInstance = instances.find((instance) => instance.id === draft?.id);
  const storedKey = savedInstance?.provider === draft?.provider && savedInstance?.api_key_set;
  const mapping = draft?.path_mapping ?? emptyMapping;
  const libraryFilter = normalizeLibraryFilter(draft?.library_filter);
  const selectedLibraryIDs = libraryFilter.library_ids || [];
  const cleanLibraryRoot = normalizePrefix(libraryRoot || "");

  const pathCheck = mappingEnabled
    ? validatePathMapping(mapping.local_prefix, mapping.media_server_prefix)
    : { valid: true, error: "" };

  const sampleRelative = "演员名/SSIS-001/SSIS-001.mp4";
  const previewLocal = mappingEnabled && mapping.local_prefix.trim()
    ? joinExamplePath(mapping.local_prefix, sampleRelative)
    : cleanLibraryRoot
      ? joinExamplePath(cleanLibraryRoot, sampleRelative)
      : `/mnt/data/library/${sampleRelative}`;
  const previewServer = mappingEnabled && mapping.media_server_prefix.trim()
    ? joinExamplePath(mapping.media_server_prefix, sampleRelative)
    : previewLocal;

  const providerDisplay = draft ? (providerLabels[draft.provider] || draft.provider) : "媒体服务器";
  const remoteLibraryIDSet = new Set(remoteLibraries.map((lib) => lib.id));
  const unmatchedSelectedIDs = selectedLibraryIDs.filter((id) => !remoteLibraryIDSet.has(id));

  function openEditor(instance: Draft) {
    setError("");
    setMessage("");
    setRemoteLibraries([]);
    setLibrariesLoaded(false);
    setLibrariesError("");
    setManualLibraryID("");
    const hasMapping = !!(instance.path_mapping?.local_prefix?.trim() || instance.path_mapping?.media_server_prefix?.trim());
    setMappingEnabled(hasMapping);
    const normalizedFilter = normalizeLibraryFilter(instance.library_filter);
    const nextDraft: Draft = { ...instance, library_filter: normalizedFilter };
    setDraft(nextDraft);
    if (instance.id && instance.url && instance.api_key_set && normalizedFilter.mode) {
      void fetchRemoteLibraries(nextDraft);
    }
  }

  async function fetchRemoteLibraries(target: Draft) {
    setLoadingLibraries(true);
    setLibrariesError("");
    try {
      const result = await request<{ items: JellyfinLibrary[] }>("/integrations/media-servers/libraries", {
        method: "POST",
        body: JSON.stringify({
          id: target.id || "",
          provider: target.provider,
          url: target.url.trim(),
          user_id: target.user_id.trim(),
          api_key: (target.api_key || "").trim(),
        }),
      });
      setRemoteLibraries(result.items || []);
      setLibrariesLoaded(true);
    } catch (cause) {
      setLibrariesError(cause instanceof Error ? cause.message : "读取媒体库列表失败。");
    } finally {
      setLoadingLibraries(false);
    }
  }

  function setFilterMode(mode: MediaServerLibraryFilterMode) {
    if (!draft) return;
    const nextFilter: MediaServerLibraryFilter = mode === "include" || mode === "exclude"
      ? { mode, library_ids: selectedLibraryIDs }
      : emptyLibraryFilter;
    const nextDraft = { ...draft, library_filter: nextFilter };
    setDraft(nextDraft);
    if ((mode === "include" || mode === "exclude") && !librariesLoaded && !loadingLibraries && draft.url.trim() && (storedKey || (draft.api_key || "").trim())) {
      void fetchRemoteLibraries(nextDraft);
    }
  }

  function toggleLibraryID(id: string, checked: boolean) {
    if (!draft) return;
    const nextIDs = checked
      ? [...selectedLibraryIDs.filter((item) => item !== id), id]
      : selectedLibraryIDs.filter((item) => item !== id);
    setDraft({
      ...draft,
      library_filter: { mode: libraryFilter.mode, library_ids: nextIDs },
    });
  }

  function addManualLibraryID() {
    if (!draft) return;
    const parts = manualLibraryID
      .split(/[\s,，]+/)
      .map((item) => item.trim())
      .filter(Boolean);
    if (!parts.length) return;
    const nextIDs = [...new Set([...selectedLibraryIDs, ...parts])];
    setDraft({
      ...draft,
      library_filter: { mode: libraryFilter.mode, library_ids: nextIDs },
    });
    setManualLibraryID("");
  }

  async function runConnectionCheck() {
    setChecking(true);
    setError("");
    try {
      const result = await request<ExternalIntegrationCheck>("/integrations/check", { method: "POST" });
      const next: Record<string, { status: string; error?: string }> = {};
      for (const item of result.media_servers || []) {
        next[item.id] = { status: item.status, error: item.error };
      }
      setCheckResults(next);
      setMessage("已完成媒体服务器连接测试。");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "测试连接失败，请稍后重试。");
    } finally {
      setChecking(false);
    }
  }

  async function save(instance: Draft, useMapping = mappingEnabled) {
    if (locked) return;
    const effectiveMapping = useMapping
      ? {
          local_prefix: normalizePrefix(instance.path_mapping?.local_prefix || ""),
          media_server_prefix: normalizePrefix(instance.path_mapping?.media_server_prefix || ""),
        }
      : emptyMapping;
    const validation = validatePathMapping(effectiveMapping.local_prefix, effectiveMapping.media_server_prefix);
    if (!validation.valid) {
      setError(validation.error);
      return;
    }
    const effectiveFilter = normalizeLibraryFilter(instance.library_filter);
    const { id, name, enabled, provider, url, user_id, api_key, clear_api_key } = instance;
    setSaving(true);
    setMessage("");
    setError("");
    try {
      const result = await request<{ config: IntegrationConfig }>("/integrations/config", {
        method: "PUT",
        body: JSON.stringify({
          media_servers: [{
            id,
            name,
            enabled,
            provider,
            url,
            user_id,
            path_mapping: effectiveMapping,
            library_filter: effectiveFilter,
            api_key,
            clear_api_key,
          }],
        }),
      });
      window.dispatchEvent(new Event("avda:catalog-invalidate"));
      onSaved(result.config);
      setDraft(null);
      setMessage(`${name.trim()} 的设置已保存。可点击“测试连接”验证可用性。`);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "保存媒体服务器设置失败。");
    } finally {
      setSaving(false);
    }
  }

  return (
    <section className="setting-section service-config" aria-labelledby="media-servers-title">
      <header className="integration-hub-heading flex-wrap">
        <div>
          <h2 id="media-servers-title">媒体服务器</h2>
          <p>已启用的实例参与媒体库浏览、演员/作品索引、搜索和入库刷新。停用后仍保留连接设置和凭据。</p>
        </div>
        <div className="flex flex-wrap gap-2">
          {instances.length > 0 && (
            <Button type="button" disabled={checking || saving} onClick={() => void runConnectionCheck()}>
              <AppIcon name="refresh" size={16} className={checking ? "is-spinning" : undefined} />
              {checking ? "测试中…" : "测试连接"}
            </Button>
          )}
          <Button
            type="button"
            disabled={locked || !!draft || !options.length || instances.length >= 16}
            onClick={() => openEditor({
              id: "",
              name: "",
              enabled: true,
              provider: providers.includes("emby") ? "emby" : providers[0],
              url: "",
              user_id: "",
              api_key_set: false,
              path_mapping: emptyMapping,
              library_filter: emptyLibraryFilter,
            })}
          >
            <AppIcon name="plus" size={16} />添加实例
          </Button>
        </div>
      </header>
      {!config.can_save && <p className="notice" role="status">服务端凭据加密存储不可用，当前无法保存实例设置。</p>}
      {instances.length === 0 && !draft && <p className="footnote">尚未配置实例。添加一台 Jellyfin 或 Emby 服务器即可开始使用。</p>}
      {instances.length > 0 && (
        <ul className="integration-hub-list list-none p-0" aria-label="媒体服务器实例">
          {instances.map((instance) => {
            const check = checkResults[instance.id];
            const hasMap = !!(instance.path_mapping?.local_prefix && instance.path_mapping?.media_server_prefix);
            return (
              <li key={instance.id} className="grid min-w-0 gap-3 border-b border-[var(--line)] py-3 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center">
                <div className="integration-hub-description">
                  <strong className="break-words">{instance.name}</strong>
                  <small className="break-words">{providerLabels[instance.provider] || instance.provider}{instance.url && ` · ${instance.url}`}</small>
                  <small>
                    {instance.enabled ? instance.api_key_set ? "已启用" : "已启用 · 缺少 API Key" : "已停用"}
                    {" · "}
                    {libraryFilterSummary(instance.library_filter)}
                    {hasMap
                      ? ` · 路径映射：${instance.path_mapping?.local_prefix} → ${instance.path_mapping?.media_server_prefix}`
                      : " · 路径一致（直接通知）"}
                  </small>
                  {check && (
                    <small className={`connection-status connection-${check.status}`}>
                      连接测试：{checkStatusLabels[check.status] || check.status}{check.error ? `（${check.error}）` : ""}
                    </small>
                  )}
                </div>
                <div className="flex flex-wrap gap-2">
                  <Button type="button" disabled={locked || !!draft} aria-label={`编辑 ${instance.name}`} onClick={() => openEditor(instance)}>编辑</Button>
                  <Button
                    type="button"
                    disabled={locked || !!draft}
                    aria-label={`${instance.enabled ? "停用" : "启用"} ${instance.name}`}
                    onClick={() => void save({ ...instance, enabled: !instance.enabled }, hasMap)}
                  >
                    {instance.enabled ? "停用" : "启用"}
                  </Button>
                </div>
              </li>
            );
          })}
        </ul>
      )}
      {draft && (
        <form className="integration-service-form mt-5" onSubmit={(event) => { event.preventDefault(); void save(draft); }}>
          <fieldset className="integration-service-card grid min-w-0 gap-4" disabled={locked}>
            <h3>{draft.id ? `编辑 ${savedInstance?.name || draft.name}` : "添加媒体服务器"}</h3>
            <label className="field">显示名称<Input required maxLength={64} value={draft.name} placeholder="例如：家庭 Emby" onChange={(event) => setDraft({ ...draft, name: event.target.value })} /></label>
            <label className="field">服务类型<Select label="媒体服务器类型" value={draft.provider} options={options} disabled={locked} onValueChange={(provider) => setDraft({ ...draft, provider, api_key: "", clear_api_key: false })} /></label>
            <label className="field">服务地址<Input required type="url" maxLength={2048} value={draft.url} placeholder="http://192.168.1.10:8096" onChange={(event) => setDraft({ ...draft, url: event.target.value })} /></label>
            <label className="field">API Key<Input type="password" autoComplete="new-password" maxLength={4096} value={draft.api_key || ""} placeholder={storedKey ? "已保存，留空保留" : `填写 ${providerDisplay} 后台生成的 API Key`} onChange={(event) => setDraft({ ...draft, api_key: event.target.value, clear_api_key: false })} /></label>
            {storedKey && <label className="aria2-toggle"><Checkbox checked={!!draft.clear_api_key} disabled={locked} onCheckedChange={(checked) => setDraft({ ...draft, clear_api_key: checked === true, api_key: "" })} />清除已保存的 API Key</label>}
            <label className="field">
              用户 ID（可选）
              <Input value={draft.user_id} placeholder="留空则查询全局媒体库" onChange={(event) => setDraft({ ...draft, user_id: event.target.value })} />
              <small className="muted">在 {providerDisplay} 后台「用户」页面 URL 中的 userId 参数可查到，用于按用户权限读取最近入库。</small>
            </label>

            <div className="rounded-lg border border-[var(--line)] bg-[#faf8f4] p-4 grid gap-3">
              <div>
                <h3>媒体库范围</h3>
                <p className="footnote" id="media-server-library-filter-help">
                  如果这台 {providerDisplay} 里同时放了普通电影、剧集、动画和成人媒体库，可以只纳入或排除指定媒体库。此设置会同步作用于「演员」、「作品索引」、「媒体库浏览」、「统一搜索」和「最近入库」。
                </p>
              </div>

              <RadioGroup
                value={libraryFilter.mode || "all"}
                onValueChange={(value) => setFilterMode(value === "include" || value === "exclude" ? value : "")}
                disabled={locked}
                aria-label="媒体库范围模式"
              >
                <label className="radio-line">
                  <Radio value="all" />
                  <span>
                    全部媒体库（默认）
                    <small>纳入此 {providerDisplay} 上的所有媒体库。</small>
                  </span>
                </label>
                <label className="radio-line">
                  <Radio value="include" />
                  <span>
                    仅管理选中的媒体库（白名单）
                    <small>只读取勾选的媒体库，最适合服务器里只有一两个成人库的场景。</small>
                  </span>
                </label>
                <label className="radio-line">
                  <Radio value="exclude" />
                  <span>
                    排除选中的媒体库（黑名单）
                    <small>读取除勾选项以外的所有媒体库，后续新建的媒体库也会自动纳入。</small>
                  </span>
                </label>
              </RadioGroup>

              {(libraryFilter.mode === "include" || libraryFilter.mode === "exclude") && (
                <div className="grid gap-3 border-t border-[var(--line)] pt-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-sm font-medium text-[#3b2f35]">
                      {libraryFilter.mode === "include" ? "选择要纳入 AVDA 的媒体库" : "选择要排除的媒体库"}
                      {selectedLibraryIDs.length > 0 && <small className="ml-2 muted">已选 {selectedLibraryIDs.length} 个</small>}
                    </span>
                    <div className="flex flex-wrap gap-2">
                      {remoteLibraries.length > 0 && (
                        <>
                          <Button
                            type="button"
                            className="text-button"
                            onClick={() => setDraft({
                              ...draft,
                              library_filter: { mode: libraryFilter.mode, library_ids: remoteLibraries.map((lib) => lib.id) },
                            })}
                          >
                            全选
                          </Button>
                          <Button
                            type="button"
                            className="text-button"
                            onClick={() => setDraft({
                              ...draft,
                              library_filter: { mode: libraryFilter.mode, library_ids: [] },
                            })}
                          >
                            清空
                          </Button>
                        </>
                      )}
                      <Button
                        type="button"
                        disabled={loadingLibraries || !draft.url.trim() || (!storedKey && !(draft.api_key || "").trim())}
                        onClick={() => void fetchRemoteLibraries(draft)}
                      >
                        <AppIcon name="refresh" size={15} className={loadingLibraries ? "is-spinning" : undefined} />
                        {loadingLibraries ? "读取中…" : librariesLoaded ? "重新读取媒体库" : "读取服务器媒体库列表"}
                      </Button>
                    </div>
                  </div>

                  {librariesError && <p className="connection-check-error" role="alert">{librariesError}</p>}

                  {remoteLibraries.length > 0 ? (
                    <div className="grid gap-2 rounded border border-[#e3dfd6] bg-white p-3 sm:grid-cols-2">
                      {remoteLibraries.map((lib) => {
                        const checked = selectedLibraryIDs.includes(lib.id);
                        return (
                          <label key={lib.id} className="aria2-toggle cursor-pointer items-start rounded px-2 py-1.5 hover:bg-[#faf8f4]">
                            <Checkbox
                              checked={checked}
                              disabled={locked}
                              onCheckedChange={(value) => toggleLibraryID(lib.id, value === true)}
                            />
                            <span className="grid min-w-0">
                              <strong className="truncate text-sm font-medium">{lib.name}</strong>
                              <small className="muted truncate">
                                {lib.collection_type ? `${lib.collection_type} · ` : ""}ID: {lib.id}
                              </small>
                            </span>
                          </label>
                        );
                      })}
                    </div>
                  ) : librariesLoaded ? (
                    <p className="footnote">该服务器未返回任何媒体库。</p>
                  ) : (
                    <p className="footnote">
                      填写服务地址和 API Key 后，点击“读取服务器媒体库列表”即可直接按名称勾选。
                    </p>
                  )}

                  {unmatchedSelectedIDs.length > 0 && (
                    <div className="grid gap-1.5">
                      <small className="muted">
                        {librariesLoaded ? "已选但未在当前服务器列表中出现的媒体库 ID：" : "当前已保存的媒体库 ID："}
                      </small>
                      <div className="flex flex-wrap gap-1.5">
                        {unmatchedSelectedIDs.map((id) => (
                          <span key={id} className="inline-flex items-center gap-1.5 rounded border border-[var(--line)] bg-white px-2 py-0.5 text-xs">
                            <code>{id}</code>
                            <button
                              type="button"
                              className="text-muted hover:text-black"
                              aria-label={`移除媒体库 ID ${id}`}
                              onClick={() => toggleLibraryID(id, false)}
                            >
                              ×
                            </button>
                          </span>
                        ))}
                      </div>
                    </div>
                  )}

                  <div className="flex flex-wrap items-end gap-2">
                    <label className="field flex-1 min-w-[200px]">
                      <small className="muted">手动补充媒体库 ID（服务器暂不可达时可用，逗号或空格分隔）</small>
                      <Input
                        value={manualLibraryID}
                        placeholder="例如：4、12 或 f137a2dd21bbc1b99aa5c0f6bf02a805"
                        onChange={(event) => setManualLibraryID(event.target.value)}
                        onKeyDown={(event) => {
                          if (event.key === "Enter") {
                            event.preventDefault();
                            addManualLibraryID();
                          }
                        }}
                      />
                    </label>
                    <Button type="button" disabled={!manualLibraryID.trim()} onClick={addManualLibraryID}>添加 ID</Button>
                  </div>

                  {libraryFilter.mode === "include" && selectedLibraryIDs.length === 0 && (
                    <p className="footnote" role="status">
                      提示：白名单模式下若未勾选任何媒体库，此实例将不会向演员与作品索引提供任何内容。
                    </p>
                  )}
                </div>
              )}
            </div>

            <div className="rounded-lg border border-[var(--line)] bg-[#faf8f4] p-4 grid gap-3">
              <div>
                <h3>目录路径映射</h3>
                <p className="footnote" id="media-server-path-mapping-help">
                  AVDA 整理完文件后，会通知 {providerDisplay} 刷新对应目录。如果两者在不同 Docker 容器或不同主机上，同一个媒体文件夹挂载路径不一样，就需要在这里做前缀替换。
                </p>
              </div>

              <RadioGroup
                value={mappingEnabled ? "mapped" : "same"}
                onValueChange={(value) => {
                  const nextMapped = value === "mapped";
                  setMappingEnabled(nextMapped);
                  setError("");
                  if (!nextMapped) {
                    setDraft({ ...draft, path_mapping: emptyMapping });
                  } else if (!mapping.local_prefix && cleanLibraryRoot) {
                    setDraft({ ...draft, path_mapping: { ...mapping, local_prefix: cleanLibraryRoot } });
                  }
                }}
                disabled={locked}
                aria-label="路径映射模式"
              >
                <label className="radio-line">
                  <Radio value="same" />
                  <span>
                    路径完全一致（无需映射）
                    <small>AVDA 和 {providerDisplay} 看到的媒体库路径一模一样，例如都是 {cleanLibraryRoot || "/mnt/media"}。</small>
                  </span>
                </label>
                <label className="radio-line">
                  <Radio value="mapped" />
                  <span>
                    挂载路径不同（需要前缀替换）
                    <small>例如 AVDA 容器里挂载为 {cleanLibraryRoot || "/mnt/disk/library"}，而 {providerDisplay} 容器里挂载为 /media。</small>
                  </span>
                </label>
              </RadioGroup>

              {mappingEnabled && (
                <div className="grid gap-3 border-t border-[var(--line)] pt-3">
                  <div className="field">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <label htmlFor="ms-local-prefix">1. AVDA 看到的媒体库目录（本地路径前缀）</label>
                      {cleanLibraryRoot && (
                        <Button
                          type="button"
                          className="text-button"
                          onClick={() => setDraft({ ...draft, path_mapping: { ...mapping, local_prefix: cleanLibraryRoot } })}
                        >
                          填入当前 AVDA 媒体库：{cleanLibraryRoot}
                        </Button>
                      )}
                    </div>
                    <Input
                      id="ms-local-prefix"
                      aria-describedby="media-server-path-mapping-help"
                      value={mapping.local_prefix}
                      onChange={(event) => setDraft({ ...draft, path_mapping: { ...mapping, local_prefix: event.target.value } })}
                      placeholder={cleanLibraryRoot || "/mnt/disk/porn"}
                    />
                    <small className="muted">
                      填 AVDA 整理后文件实际落盘的目录前缀（通常就是「设置 → 媒体与规则」里的媒体库目标目录）。只有落在这个目录下的文件才会通知此实例刷新。
                    </small>
                  </div>

                  <div className="field">
                    <label htmlFor="ms-server-prefix">2. {providerDisplay} 看到的同一目录（媒体服务器路径前缀）</label>
                    <Input
                      id="ms-server-prefix"
                      aria-describedby="media-server-path-mapping-help"
                      value={mapping.media_server_prefix}
                      onChange={(event) => setDraft({ ...draft, path_mapping: { ...mapping, media_server_prefix: event.target.value } })}
                      placeholder="/media"
                    />
                    <small className="muted">
                      打开 {providerDisplay} 后台 → 媒体库 → 查看对应媒体库里添加的「文件夹」路径，把指向同一个目录的前缀填到这里。
                    </small>
                  </div>

                  {!pathCheck.valid && (
                    <p className="connection-check-error" role="alert">{pathCheck.error}</p>
                  )}

                  {cleanLibraryRoot && mapping.local_prefix.trim() && !cleanLibraryRoot.startsWith(normalizePrefix(mapping.local_prefix)) && !normalizePrefix(mapping.local_prefix).startsWith(cleanLibraryRoot) && (
                    <p className="footnote" role="status">
                      提示：你填写的 AVDA 路径前缀与当前 AVDA 媒体库目录（<code>{cleanLibraryRoot}</code>）不重合；除非这是刻意为其他目录配置的，否则入库刷新不会触发此实例。
                    </p>
                  )}

                  <div className="rounded border border-[#e3dfd6] bg-white p-3 text-xs grid gap-1.5">
                    <strong className="text-[#4a3b42]">实时路径转换预览</strong>
                    <div>
                      <span className="muted">AVDA 入库文件：</span>
                      <code className="break-all">{previewLocal}</code>
                    </div>
                    <div>
                      <span className="muted">通知 {providerDisplay} 刷新：</span>
                      <code className="break-all text-[#3c6e4f]">{previewServer}</code>
                    </div>
                  </div>
                </div>
              )}
            </div>

            <label className="aria2-toggle"><Checkbox checked={draft.enabled} disabled={locked} onCheckedChange={(checked) => setDraft({ ...draft, enabled: checked === true })} />启用此实例</label>
            <div className="flex flex-wrap gap-2">
              <Button type="submit" className="primary" disabled={locked || !draft.name.trim() || !draft.url.trim() || !pathCheck.valid}>
                {saving ? "正在保存…" : "保存实例"}
              </Button>
              <Button type="button" disabled={saving} onClick={() => setDraft(null)}>取消</Button>
            </div>
          </fieldset>
        </form>
      )}
      {message && <p role="status" className="footnote mt-3">{message}</p>}
      {error && <p role="alert" className="connection-check-error">{error}</p>}
    </section>
  );
}
