import { useCallback, useEffect, useState, type FormEvent, type KeyboardEvent } from "react";
import { Button, Checkbox, Input, Select } from "./ui";
import { AppIcon } from "./AppIcon";
import {
  request,
  type IntegrationConfig,
  type NotionRecord,
  type NotionSchemaInfo,
  type NotionSearchResult,
  type NotionUpsertInput,
} from "./api";

type NotionView = "records" | "database";
type RecordEditor = { kind: "upsert" } | { kind: "update"; record: NotionRecord };

function safeNotionURL(value: string) {
  try {
    const url = new URL(value);
    const host = url.hostname.toLowerCase();
    return url.protocol === "https:" && !url.username && !url.password && (!url.port || url.port === "443") &&
      (host === "notion.so" || host.endsWith(".notion.so") || host === "notion.com" || host.endsWith(".notion.com"))
      ? url.href
      : "";
  } catch {
    return "";
  }
}

function splitList(value: string) {
  return value.split(",").map((item) => item.trim()).filter(Boolean);
}

function dateLabel(value?: string) {
  if (!value) return "";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleDateString("zh-CN");
}

function listValue(values?: string[]) {
  return (values || []).join(", ");
}

export default function NotionPage({
  busy,
  onUpsert,
}: {
  busy: boolean;
  onUpsert: (input: NotionUpsertInput) => Promise<boolean>;
}) {
  const [integrationConfig, setIntegrationConfig] = useState<IntegrationConfig | null>(null);
  const [configLoading, setConfigLoading] = useState(true);
  const [configSaving, setConfigSaving] = useState(false);
  const [integrationToken, setIntegrationToken] = useState("");
  const [clearToken, setClearToken] = useState(false);
  const [apiVersionDirty, setApiVersionDirty] = useState(false);
  const [configNotice, setConfigNotice] = useState("");
  const [configError, setConfigError] = useState("");

  const [schema, setSchema] = useState<NotionSchemaInfo | null>(null);
  const [schemaLoading, setSchemaLoading] = useState(true);
  const [schemaError, setSchemaError] = useState("");
  const [feedback, setFeedback] = useState("");
  const [requestBusy, setRequestBusy] = useState(false);
  const [dataSourceID, setDataSourceID] = useState("");
  const [parentPageID, setParentPageID] = useState("");
  const [databaseTitle, setDatabaseTitle] = useState("Adult");
  const [databaseConfirmed, setDatabaseConfirmed] = useState(false);

  const [view, setView] = useState<NotionView>("records");
  const [query, setQuery] = useState("");
  const [searchResult, setSearchResult] = useState<NotionSearchResult | null>(null);
  const [searchError, setSearchError] = useState("");
  const [searching, setSearching] = useState(false);
  const [nextCursor, setNextCursor] = useState("");

  const [editor, setEditor] = useState<RecordEditor | null>(null);
  const [number, setNumber] = useState("");
  const [title, setTitle] = useState("");
  const [actors, setActors] = useState("");
  const [tags, setTags] = useState("");
  const [dateStart, setDateStart] = useState("");
  const [dateEnd, setDateEnd] = useState("");
  const [downloadStatus, setDownloadStatus] = useState("");
  const [referenceURL, setReferenceURL] = useState("");

  const refreshSchema = useCallback(async () => {
    setSchemaLoading(true);
    setSchemaError("");
    try {
      const value = await request<NotionSchemaInfo>("/integrations/notion/schema");
      setSchema(value);
      setDataSourceID(value.data_source_id || "");
    } catch (error) {
      setSchemaError(error instanceof Error ? error.message : "读取 Notion 数据库结构失败");
    } finally {
      setSchemaLoading(false);
    }
  }, []);

  const refreshIntegrationConfig = useCallback(async () => {
    setConfigLoading(true);
    setConfigError("");
    try {
      const value = await request<IntegrationConfig>("/integrations/config");
      setIntegrationConfig((current) => current
        ? { ...value, notion: { ...value.notion, api_version: current.notion.api_version } }
        : value);
      setDataSourceID(value.notion.data_source_id || "");
    } catch (error) {
      setConfigError(error instanceof Error ? error.message : "读取 Notion 连接配置失败");
    } finally {
      setConfigLoading(false);
    }
  }, []);

  useEffect(() => {
    void refreshIntegrationConfig();
    void refreshSchema();
  }, [refreshIntegrationConfig, refreshSchema]);

  const databaseReady = !!schema?.configured && schema.compatible === true;
  const propertyType = (name: string) => schema?.properties.find((property) => property.name === name)?.type;
  const supportsActors = ["multi_select", "select"].includes(propertyType("演员") || "");
  const supportsTags = ["multi_select", "select"].includes(propertyType("标签") || "");
  const supportsDate = propertyType("日期") === "date";
  const supportsDownloadStatus = ["status", "select"].includes(propertyType("下载过") || "");
  const supportsReferenceURL = propertyType("url") === "url";
  useEffect(() => {
    if (!databaseReady) setView("database");
  }, [databaseReady]);

  const updateNotionConfig = (patch: Partial<IntegrationConfig["notion"]>) => {
    setIntegrationConfig((current) => current ? { ...current, notion: { ...current.notion, ...patch } } : current);
    setConfigNotice("");
  };

  const moveView = (event: KeyboardEvent<HTMLDivElement>) => {
    const views: NotionView[] = databaseReady ? ["records", "database"] : ["database"];
    const current = views.indexOf(view);
    const next = event.key === "ArrowRight" ? views[(current + 1) % views.length]
      : event.key === "ArrowLeft" ? views[(current + views.length - 1) % views.length]
      : event.key === "Home" ? views[0]
      : event.key === "End" ? views[views.length - 1]
      : undefined;
    if (!next) return;
    event.preventDefault();
    setView(next);
    document.getElementById(`notion-tab-${next}`)?.focus();
  };

  const saveConnection = async (event: FormEvent) => {
    event.preventDefault();
    if (!integrationConfig) return;
    setConfigSaving(true);
    setConfigError("");
    setConfigNotice("");
    try {
      const result = await request<{
        config: IntegrationConfig;
        applied_immediately: boolean;
      }>("/integrations/notion/config", {
        method: "PATCH",
        body: JSON.stringify({
          token: integrationToken,
          clear_token: clearToken,
          api_version: integrationConfig.notion.api_version,
        }),
      });
      setIntegrationConfig(result.config);
      setIntegrationToken("");
      setClearToken(false);
      setApiVersionDirty(false);
      setConfigNotice(result.applied_immediately ? "Notion 连接设置已保存并立即生效。" : "Notion 设置已保存，但当前连接未切换；请检查服务状态后重试。");
      await refreshSchema();
    } catch (error) {
      setConfigError(error instanceof Error ? error.message : "保存 Notion 连接设置失败");
    } finally {
      setConfigSaving(false);
    }
  };

  const selectDataSource = async (event: FormEvent) => {
    event.preventDefault();
    setRequestBusy(true);
    setFeedback("");
    setSchemaError("");
    try {
      await request("/integrations/notion/data-source", {
        method: "POST",
        body: JSON.stringify({ data_source_id: dataSourceID.trim(), confirmed: true }),
      });
      setFeedback("数据库结构已验证，当前数据库已切换。");
      await refreshIntegrationConfig();
      await refreshSchema();
    } catch (error) {
      setSchemaError(error instanceof Error ? error.message : "选择 Notion 数据库失败");
    } finally {
      setRequestBusy(false);
    }
  };

  const createDatabase = async (event: FormEvent) => {
    event.preventDefault();
    setRequestBusy(true);
    setFeedback("");
    setSchemaError("");
    try {
      const result = await request<{
        database: { database_id: string; data_source_id: string; url: string };
        persisted: boolean;
        selected: boolean;
      }>("/integrations/notion/databases", {
        method: "POST",
        body: JSON.stringify({ parent_page_id: parentPageID.trim(), title: databaseTitle.trim(), confirmed: true }),
      });
      const pageURL = safeNotionURL(result.database.url) || `https://www.notion.so/${result.database.database_id.replaceAll("-", "")}`;
      setFeedback(`已创建「${databaseTitle.trim()}」。${result.selected ? "已切换并保存为当前数据库。" : "AVDA 没有切换当前数据库；可稍后重试选择。"} ${pageURL}`);
      await refreshIntegrationConfig();
      await refreshSchema();
    } catch (error) {
      setSchemaError(error instanceof Error ? error.message : "创建 Notion 数据库失败");
      await refreshSchema();
    } finally {
      setRequestBusy(false);
    }
  };

  const loadSearch = async (cursor = "") => {
    setSearching(true);
    setSearchError("");
    try {
      const params = new URLSearchParams({ q: query.trim(), limit: "25" });
      if (cursor) params.set("cursor", cursor);
      const result = await request<NotionSearchResult>(`/integrations/notion/search?${params.toString()}`);
      setSearchResult(cursor && searchResult ? { ...result, records: [...searchResult.records, ...result.records] } : result);
      setNextCursor(result.next_cursor || "");
    } catch (error) {
      setSearchError(error instanceof Error ? error.message : "Notion 记录查询失败");
      setSearchResult(null);
      setNextCursor("");
    } finally {
      setSearching(false);
    }
  };

  const search = async (event: FormEvent) => {
    event.preventDefault();
    await loadSearch();
  };

  const openUpsertEditor = () => {
    setNumber("");
    setTitle("");
    setActors("");
    setTags("");
    setDateStart("");
    setDateEnd("");
    setDownloadStatus("");
    setReferenceURL("");
    setEditor({ kind: "upsert" });
  };

  const openUpdateEditor = (record: NotionRecord) => {
    setNumber(record.number);
    setTitle(record.title);
    setActors(listValue(record.actors));
    setTags(listValue(record.tags));
    setDateStart(record.date?.start || "");
    setDateEnd(record.date?.end || "");
    setDownloadStatus(record.download_status || "");
    setReferenceURL("");
    setEditor({ kind: "update", record });
  };

  const updateHasChanges = editor?.kind === "update" && (() => {
    const record = editor.record;
    return title !== record.title || listValue(splitList(actors)) !== listValue(record.actors) ||
      listValue(splitList(tags)) !== listValue(record.tags) || dateStart !== (record.date?.start || "") ||
      dateEnd !== (record.date?.end || "") || downloadStatus !== (record.download_status || "");
  })();

  const submitRecord = async (event: FormEvent) => {
    event.preventDefault();
    if (!editor) return;
    if ((propertyType("演员") === "select" && splitList(actors).length > 1) ||
      (propertyType("标签") === "select" && splitList(tags).length > 1)) {
      setSchemaError("当前数据库的演员或标签字段是单选类型，请每个字段只填写一个值。");
      return;
    }
    setSchemaError("");
    const input: NotionUpsertInput = { number: number.trim(), allow_create: editor.kind === "upsert" };
    if (editor.kind === "upsert") {
      if (title.trim()) input.title = title.trim();
      const actorValues = splitList(actors);
      if (supportsActors && actorValues.length) input.actors = actorValues;
      const tagValues = splitList(tags);
      if (supportsTags && tagValues.length) input.tags = tagValues;
      if (supportsDate && (dateStart || dateEnd)) input.date = { start: dateStart.trim(), end: dateEnd.trim() };
      if (supportsDownloadStatus && downloadStatus.trim()) input.download_status = downloadStatus.trim();
      if (supportsReferenceURL && referenceURL.trim()) input.url = referenceURL.trim();
    } else {
      const original = editor.record;
      if (title !== original.title) input.title = title;
      if (supportsActors && listValue(splitList(actors)) !== listValue(original.actors)) input.actors = splitList(actors);
      if (supportsTags && listValue(splitList(tags)) !== listValue(original.tags)) input.tags = splitList(tags);
      if (supportsDate && (dateStart !== (original.date?.start || "") || dateEnd !== (original.date?.end || ""))) {
        input.date = { start: dateStart.trim(), end: dateEnd.trim() };
      }
      if (supportsDownloadStatus && downloadStatus !== (original.download_status || "")) input.download_status = downloadStatus.trim();
    }
    if (await onUpsert(input)) setEditor(null);
  };

  const notionStatus = schemaLoading || configLoading
    ? "正在检查"
    : !schema?.can_authenticate
      ? "尚未连接"
      : databaseReady
        ? "数据库可用"
        : schema?.configured
          ? "结构不兼容"
          : "待选择数据库";
  const statusClass = databaseReady ? "notion-status-ready" : "notion-status-pending";

  return (
    <section className="notion-integration-page">
      <header className="page-header notion-integration-header">
        <div>
          <p className="notion-breadcrumb">配置</p>
          <h1><AppIcon className="page-title-icon" name="notion" size={27} />Notion 集成</h1>
          <p>管理 Notion 记录和数据库结构。跨来源查找仍在「统一搜索」中进行。</p>
        </div>
        <span className={`notion-status ${statusClass}`} role="status" aria-live="polite">
          <span aria-hidden="true" />{notionStatus}
        </span>
      </header>

      {(configError || schemaError || feedback || configNotice) && (
        <div className="notice notion-feedback" role={configError || schemaError ? "alert" : "status"}>
          {configError || schemaError || feedback || configNotice}
        </div>
      )}

      <div className="notion-workspace-nav" role="tablist" aria-label="Notion 集成功能" onKeyDown={moveView}>
        <button id="notion-tab-records" type="button" role="tab" aria-selected={view === "records"} aria-controls="notion-view-records" tabIndex={view === "records" ? 0 : -1} disabled={!databaseReady} onClick={() => setView("records")}>
          <AppIcon name="document" size={19} /><span><strong>记录管理</strong><small>查找、录入和更新</small></span>
        </button>
        <button id="notion-tab-database" type="button" role="tab" aria-selected={view === "database"} aria-controls="notion-view-database" tabIndex={view === "database" ? 0 : -1} onClick={() => setView("database")}>
          <AppIcon name="database" size={19} /><span><strong>数据库与结构</strong><small>连接、字段和数据源</small></span>
        </button>
      </div>

      <div id="notion-view-records" className="notion-view" role="tabpanel" aria-labelledby="notion-tab-records" tabIndex={0} hidden={view !== "records"}>
        <header className="notion-section-heading">
          <div>
            <h2><AppIcon className="section-title-icon" name="document" size={19} />Notion 记录</h2>
            <p>这里只查找当前 Notion 数据库。更新搜索结果中的记录时，AVDA 会再次按编号核对，并且不会新建记录。</p>
          </div>
          <Button className="primary" disabled={!databaseReady || busy} onClick={openUpsertEditor}><AppIcon name="plus" size={16} />录入或更新</Button>
        </header>

        <form className="notion-search-form" onSubmit={(event) => void search(event)}>
          <label className="field">
            按编号或标题查找
            <Input value={query} onChange={(event) => setQuery(event.target.value)} maxLength={200} placeholder="例如 SNOS-315 或标题关键词" disabled={!databaseReady || searching} required />
          </label>
          <Button type="submit" disabled={!databaseReady || searching || !query.trim()}><AppIcon name="search" size={16} />{searching ? "正在查找…" : "查找记录"}</Button>
        </form>

        {searchError && <p className="error-text mt-4" role="alert">{searchError}</p>}
        {searchResult && (searchResult.records.length ? (
          <ul className="notion-record-list" aria-label="Notion 搜索结果">
            {searchResult.records.map((record) => {
              const href = safeNotionURL(record.url);
              return (
                <li className="notion-record-row" key={record.id}>
                  <div className="notion-record-main">
                    <div className="notion-record-meta">
                      {record.number && <span>{record.number}</span>}
                      <time dateTime={record.last_edited_time}>{dateLabel(record.last_edited_time)}</time>
                    </div>
                    <h3>{href ? <a href={href} target="_blank" rel="noopener noreferrer">{record.title || record.number}</a> : record.title || record.number}</h3>
                    <p>{[
                      record.actors?.length ? `演员：${record.actors.join("、")}` : "",
                      record.tags?.length ? `标签：${record.tags.join("、")}` : "",
                      record.date?.start ? `日期：${dateLabel(record.date.start)}` : "",
                      record.download_status ? `下载状态：${record.download_status}` : "",
                    ].filter(Boolean).join(" · ") || "暂无其他字段"}</p>
                  </div>
                  <Button type="button" onClick={() => openUpdateEditor(record)} disabled={busy}>更新记录</Button>
                </li>
              );
            })}
          </ul>
        ) : <div className="notion-record-empty"><p>没有匹配的 Notion 记录。</p><span>如果要新增记录，请使用右上角「录入或更新」。</span></div>)}
        {nextCursor && <Button className="notion-load-more" disabled={searching} onClick={() => void loadSearch(nextCursor)}>{searching ? "正在读取…" : "读取更多结果"}</Button>}

        {editor && (
          <form className="notion-record-editor" onSubmit={(event) => void submitRecord(event)}>
            <header>
              <div>
                <h2>{editor.kind === "update" ? "更新 Notion 记录" : "按编号录入或更新"}</h2>
                <p>{editor.kind === "update" ? "仅更新当前编号已存在的记录；如果记录已被删除，操作会失败且不会新建。" : "已有编号会更新；没有匹配记录时会新建。新建时需要填写标题。"}</p>
              </div>
              <Button type="button" onClick={() => setEditor(null)} disabled={busy}>关闭</Button>
            </header>
            <label className="field">作品编号<Input value={number} onChange={(event) => setNumber(event.target.value)} maxLength={200} disabled={editor.kind === "update" || busy} required /></label>
            <label className="field">标题{editor.kind === "upsert" ? "（新建时必填）" : ""}<Input value={title} onChange={(event) => setTitle(event.target.value)} maxLength={1000} disabled={busy} required={editor.kind === "upsert"} /></label>
            {supportsActors && <label className="field">演员<Input value={actors} onChange={(event) => setActors(event.target.value)} placeholder={propertyType("演员") === "select" ? "单个值" : "多个值用逗号分隔"} maxLength={3000} disabled={busy} /></label>}
            {supportsTags && <label className="field">标签<Input value={tags} onChange={(event) => setTags(event.target.value)} placeholder={propertyType("标签") === "select" ? "单个值" : "多个值用逗号分隔"} maxLength={3000} disabled={busy} /></label>}
            {supportsDate && <div className="notion-date-fields">
              <label className="field">日期开始<Input value={dateStart} onChange={(event) => { setDateStart(event.target.value); if (!event.target.value) setDateEnd(""); }} placeholder="YYYY-MM-DD" disabled={busy} /></label>
              <label className="field">日期结束<Input value={dateEnd} onChange={(event) => setDateEnd(event.target.value)} placeholder="可选" disabled={busy || !dateStart} /></label>
            </div>}
            {supportsDownloadStatus && <label className="field">下载状态
              <Select label="下载状态" value={downloadStatus} onValueChange={setDownloadStatus} disabled={busy} options={[
                { value: "", label: editor.kind === "update" ? "清除状态" : "不设置" },
                ...["Not started", "In progress", "Done"].map((value) => ({ value, label: value })),
                ...(downloadStatus && !["Not started", "In progress", "Done"].includes(downloadStatus) ? [{ value: downloadStatus, label: `${downloadStatus}（当前值）` }] : []),
              ]} />
            </label>}
            {editor.kind === "upsert" && supportsReferenceURL && <label className="field">Notion 页面中的外部链接（可选）<Input type="url" value={referenceURL} onChange={(event) => setReferenceURL(event.target.value)} placeholder="https://…" disabled={busy} /></label>}
            {editor.kind === "update" && !updateHasChanges && <p className="notion-editor-hint">修改字段后才能提交更新。</p>}
            <div className="notion-editor-actions">
              <Button type="button" onClick={() => setEditor(null)} disabled={busy}>取消</Button>
              <Button type="submit" className="primary" disabled={busy || !number.trim() || (editor.kind === "upsert" && !title.trim()) || (editor.kind === "update" && !updateHasChanges)}>
                {busy ? "正在提交…" : editor.kind === "update" ? "提交更新" : "录入或更新记录"}
              </Button>
            </div>
          </form>
        )}
      </div>

      <div id="notion-view-database" className="notion-view" role="tabpanel" aria-labelledby="notion-tab-database" tabIndex={0} hidden={view !== "database"}>
        <section className="notion-config-section">
          <header className="notion-section-heading">
            <div>
              <h2><AppIcon className="section-title-icon" name="link" size={19} />连接 Notion</h2>
              <p>凭据会在本机加密保存。已保存的 Token 不会回显；输入留空会保留原值。</p>
            </div>
          </header>
          {configLoading ? <p role="status">正在读取连接设置…</p> : integrationConfig && <form className="notion-connection-form" onSubmit={(event) => void saveConnection(event)}>
            <label className="field">Integration Token
              <Input type="password" autoComplete="new-password" value={integrationToken} placeholder={integrationConfig.notion.token_set ? "已保存；留空保留" : "secret_…"} onChange={(event) => { setIntegrationToken(event.target.value); setClearToken(false); setConfigNotice(""); }} disabled={!integrationConfig.can_save || configSaving} />
            </label>
            <label className="field">Notion API 版本
              <Input value={integrationConfig.notion.api_version} onChange={(event) => { updateNotionConfig({ api_version: event.target.value }); setApiVersionDirty(true); }} placeholder="2026-03-11" disabled={!integrationConfig.can_save || configSaving} />
            </label>
            <div className="notion-connection-actions">
              {integrationConfig.notion.token_set && integrationConfig.can_save && (
                <Button type="button" disabled={configSaving} onClick={() => { setClearToken((value) => !value); setIntegrationToken(""); setConfigNotice(""); }}>
                  {clearToken ? "撤销清除" : "清除已保存 Token"}
                </Button>
              )}
              <Button type="submit" className="primary" disabled={!integrationConfig.can_save || configSaving || (!integrationToken.trim() && !clearToken && !apiVersionDirty)}>
                {configSaving ? "正在保存…" : "保存连接设置"}
              </Button>
            </div>
            {clearToken && <p className="notion-warning" role="status">保存后会断开 Notion 并清除当前数据库选择。</p>}
            {!integrationConfig.can_save && <p className="notion-warning" role="status">服务器尚未配置凭据加密密钥，不能在页面中保存 Token；请先配置服务端密钥后重试。</p>}
          </form>}
        </section>

        <section className="notion-config-section">
          <header className="notion-section-heading">
            <div>
              <h2><AppIcon className="section-title-icon" name="database" size={19} />数据库结构</h2>
              <p>优先复用现有数据库。AVDA 只检查结构，不会自动增加、删除或改写现有属性。</p>
            </div>
            <Button disabled={schemaLoading || requestBusy || !schema?.can_authenticate} onClick={() => void refreshSchema()}>
              {schemaLoading ? "正在检查…" : "刷新结构"}
            </Button>
          </header>

          {!schemaLoading && !schema?.can_authenticate && <p className="notion-warning">先保存 Notion Integration Token，再选择或创建数据库。</p>}
          {schema?.configured && (
            <div className="notion-schema-summary">
              <div className="notion-schema-summary-heading">
                <span>当前 data source</span>
                <code>{schema.data_source_id}</code>
                <span className={`notion-schema-compatibility${schema.compatible ? " is-compatible" : ""}`}>{schema.compatible ? "兼容 AVDA" : "需要检查"}</span>
              </div>
              <ul className="notion-property-list" aria-label="当前 Notion 数据库字段">
                {schema.properties.map((property) => (
                  <li key={property.name}><span>{property.name}</span><span>{property.type}</span></li>
                ))}
              </ul>
              {schema.compatible === false && <p className="notion-warning">当前数据库需要「标题」标题属性和「番号」文本或数字属性。请选择兼容数据库，或创建 AVDA 模板数据库。</p>}
            </div>
          )}

          <div className="notion-database-actions">
            <form className="notion-database-form" onSubmit={(event) => void selectDataSource(event)}>
              <h3>选择已有数据库</h3>
              <p>将数据库分享给 Notion 集成后，输入它的 data source ID；AVDA 会验证必需字段后再切换。</p>
              <label className="field">Data source ID<Input value={dataSourceID} onChange={(event) => setDataSourceID(event.target.value)} maxLength={36} placeholder="从 Notion 数据库设置或链接中获取 UUID" disabled={!schema?.can_authenticate || requestBusy} required /></label>
              <Button type="submit" disabled={!schema?.can_authenticate || requestBusy || !dataSourceID.trim()}>{requestBusy ? "正在验证…" : "验证并切换"}</Button>
            </form>
            <form className="notion-database-form" onSubmit={(event) => void createDatabase(event)}>
              <h3>新建 AVDA 数据库</h3>
              <p>仅在你明确确认后，才会在指定父页面下创建新数据库。</p>
              <label className="field">父页面 ID<Input value={parentPageID} onChange={(event) => setParentPageID(event.target.value)} maxLength={36} placeholder="需提前将父页面分享给 Notion 集成" disabled={!schema?.can_authenticate || requestBusy} required /></label>
              <label className="field">数据库名称<Input value={databaseTitle} onChange={(event) => setDatabaseTitle(event.target.value)} maxLength={100} disabled={!schema?.can_authenticate || requestBusy} required /></label>
              <label className="notion-confirm-choice"><Checkbox checked={databaseConfirmed} onCheckedChange={(checked) => setDatabaseConfirmed(checked === true)} disabled={!schema?.can_authenticate || requestBusy} />我确认在此父页面下新建数据库</label>
              <small>模板字段：标题、番号、演员、标签、日期和下载状态。</small>
              <Button type="submit" className="primary" disabled={!schema?.can_authenticate || requestBusy || !parentPageID.trim() || !databaseTitle.trim() || !databaseConfirmed}>{requestBusy ? "正在创建…" : "创建并切换数据库"}</Button>
            </form>
          </div>
        </section>
      </div>
    </section>
  );
}
