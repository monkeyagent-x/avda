import { useState } from "react";
import { request, type IntegrationConfig, type MediaServerInstance } from "./api";
import { AppIcon } from "./AppIcon";
import { Button, Checkbox, Input, Select } from "./ui";

const providerLabels: Record<string, string> = { jellyfin: "Jellyfin", emby: "Emby" };
const emptyMapping = { local_prefix: "", media_server_prefix: "" };

type Draft = MediaServerInstance & { api_key?: string; clear_api_key?: boolean };

export function MediaServerSettingsPanel({ config, onSaved }: { config: IntegrationConfig; onSaved: (config: IntegrationConfig) => void }) {
  const [draft, setDraft] = useState<Draft | null>(null);
  const [saving, setSaving] = useState(false);
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const instances = config.media_servers ?? [];
  const providers = config.media_server?.available_providers ?? [];
  const options = providers.map((value) => ({ value, label: providerLabels[value] || value }));
  const locked = saving || !config.can_save;
  const savedInstance = instances.find((instance) => instance.id === draft?.id);
  const storedKey = savedInstance?.provider === draft?.provider && savedInstance?.api_key_set;
  const mapping = draft?.path_mapping ?? emptyMapping;

  function openEditor(instance: Draft) {
    setError("");
    setMessage("");
    setDraft(instance);
  }

  async function save(instance: Draft) {
    if (locked) return;
    const { id, name, enabled, provider, url, user_id, path_mapping, api_key, clear_api_key } = instance;
    setSaving(true);
    setMessage("");
    setError("");
    try {
      const result = await request<{ config: IntegrationConfig }>("/integrations/config", {
        method: "PUT",
        body: JSON.stringify({ media_servers: [{ id, name, enabled, provider, url, user_id, path_mapping, api_key, clear_api_key }] }),
      });
      onSaved(result.config);
      setDraft(null);
      setMessage(`${name.trim()} 的设置已保存。`);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "保存媒体服务器设置失败。");
    } finally {
      setSaving(false);
    }
  }

  return <section className="setting-section service-config" aria-labelledby="media-servers-title">
    <header className="integration-hub-heading flex-wrap">
      <div>
        <h2 id="media-servers-title">媒体服务器</h2>
        <p>已启用的实例参与媒体库浏览、搜索和入库刷新。停用后仍保留连接设置和凭据。</p>
      </div>
      <Button type="button" disabled={locked || !!draft || !options.length || instances.length >= 16}
        onClick={() => openEditor({ id: "", name: "", enabled: true, provider: providers.includes("emby") ? "emby" : providers[0], url: "", user_id: "", api_key_set: false, path_mapping: emptyMapping })}>
        <AppIcon name="plus" size={16} />添加实例
      </Button>
    </header>
    {!config.can_save && <p className="notice" role="status">服务端凭据加密存储不可用，当前无法保存实例设置。</p>}
    {instances.length === 0 && !draft && <p className="footnote">尚未配置实例。添加一台 Jellyfin 或 Emby 服务器即可开始使用。</p>}
    {instances.length > 0 && <ul className="integration-hub-list list-none p-0" aria-label="媒体服务器实例">
      {instances.map((instance) => <li key={instance.id} className="grid min-w-0 gap-3 border-b border-[var(--line)] py-3 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center">
        <div className="integration-hub-description">
          <strong className="break-words">{instance.name}</strong>
          <small className="break-words">{providerLabels[instance.provider] || instance.provider}{instance.url && ` · ${instance.url}`}</small>
          <small>{instance.enabled ? instance.api_key_set ? "已启用" : "已启用 · 缺少 API Key" : "已停用"}</small>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button type="button" disabled={locked || !!draft} aria-label={`编辑 ${instance.name}`} onClick={() => openEditor(instance)}>编辑</Button>
          <Button type="button" disabled={locked || !!draft} aria-label={`${instance.enabled ? "停用" : "启用"} ${instance.name}`} onClick={() => void save({ ...instance, enabled: !instance.enabled })}>{instance.enabled ? "停用" : "启用"}</Button>
        </div>
      </li>)}
    </ul>}
    {draft && <form className="integration-service-form mt-5" onSubmit={(event) => { event.preventDefault(); void save(draft); }}>
      <fieldset className="integration-service-card grid min-w-0 gap-4" disabled={locked}>
        <h3>{draft.id ? `编辑 ${savedInstance?.name || draft.name}` : "添加媒体服务器"}</h3>
        <label className="field">显示名称<Input required maxLength={64} value={draft.name} placeholder="例如：家庭 Emby" onChange={(event) => setDraft({ ...draft, name: event.target.value })} /></label>
        <label className="field">服务类型<Select label="媒体服务器类型" value={draft.provider} options={options} disabled={locked} onValueChange={(provider) => setDraft({ ...draft, provider, api_key: "", clear_api_key: false })} /></label>
        <label className="field">服务地址<Input required type="url" maxLength={2048} value={draft.url} placeholder="http://192.168.1.10:8096" onChange={(event) => setDraft({ ...draft, url: event.target.value })} /></label>
        <label className="field">API Key<Input type="password" autoComplete="new-password" maxLength={4096} value={draft.api_key || ""} placeholder={storedKey ? "已保存，留空保留" : "填写此实例的 API Key"} onChange={(event) => setDraft({ ...draft, api_key: event.target.value, clear_api_key: false })} /></label>
        {storedKey && <label className="aria2-toggle"><Checkbox checked={!!draft.clear_api_key} disabled={locked} onCheckedChange={(checked) => setDraft({ ...draft, clear_api_key: checked === true, api_key: "" })} />清除已保存的 API Key</label>}
        <label className="field">用户 ID（可选）<Input value={draft.user_id} onChange={(event) => setDraft({ ...draft, user_id: event.target.value })} /></label>
        <div>
          <h3>路径映射（可选）</h3>
          <p className="footnote" id="media-server-path-mapping-help">路径相同时留空。填写映射后，此实例仅接收该 AVDA 目录内文件的入库刷新。</p>
          <label className="field mt-3">AVDA 路径前缀<Input aria-describedby="media-server-path-mapping-help" value={mapping.local_prefix} onChange={(event) => setDraft({ ...draft, path_mapping: { ...mapping, local_prefix: event.target.value } })} placeholder="/mnt/data/media-index" /></label>
          <label className="field mt-3">媒体服务器路径前缀<Input aria-describedby="media-server-path-mapping-help" value={mapping.media_server_prefix} onChange={(event) => setDraft({ ...draft, path_mapping: { ...mapping, media_server_prefix: event.target.value } })} placeholder="/media" /></label>
        </div>
        <label className="aria2-toggle"><Checkbox checked={draft.enabled} disabled={locked} onCheckedChange={(checked) => setDraft({ ...draft, enabled: checked === true })} />启用此实例</label>
        <div className="flex flex-wrap gap-2">
          <Button type="submit" className="primary" disabled={locked || !draft.name.trim() || !draft.url.trim()}>{saving ? "正在保存…" : "保存实例"}</Button>
          <Button type="button" disabled={saving} onClick={() => setDraft(null)}>取消</Button>
        </div>
      </fieldset>
    </form>}
    {message && <p role="status" className="footnote mt-3">{message}</p>}
    {error && <p role="alert" className="connection-check-error">{error}</p>}
  </section>;
}
