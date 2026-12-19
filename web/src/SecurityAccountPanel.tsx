import { useCallback, useEffect, useState } from "react";
import {
  changePassword,
  createAPIKey,
  listAPIKeys,
  listAuthSessions,
  revokeAPIKey,
  revokeAuthSession,
  setupAdminAccount,
  type APIKey,
  type AuthSession,
  type AuthStatusResponse,
  type CreatedAPIKey,
} from "./api";
import { AppIcon } from "./AppIcon";
import { Button, Checkbox, Input, Select } from "./ui";

function formatShortTime(value?: string) {
  if (!value) return "尚未使用";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return "-";
  return parsed.toLocaleString("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function summarizeUA(ua?: string) {
  if (!ua) return "未知客户端";
  if (/Edg\//i.test(ua)) return "Edge 浏览器";
  if (/Chrome\//i.test(ua) && !/Chromium/i.test(ua)) return "Chrome 浏览器";
  if (/Safari\//i.test(ua) && !/Chrome\//i.test(ua)) return "Safari 浏览器";
  if (/Firefox\//i.test(ua)) return "Firefox 浏览器";
  return ua.length > 48 ? `${ua.slice(0, 48)}…` : ua;
}

const authMethodLabels: Record<string, string> = {
  session: "浏览器会话 Cookie",
  api_key: "应用 API Key",
  admin_token: "静态管理令牌 (AVDA_ADMIN_TOKEN)",
  open: "本机免登录模式",
};

export function SecurityAccountPanel({
  authStatus,
  onAuthChanged,
  onLogout,
}: {
  authStatus: AuthStatusResponse | null;
  onAuthChanged: () => void;
  onLogout: () => Promise<void>;
}) {
  const [sessions, setSessions] = useState<AuthSession[]>([]);
  const [apiKeys, setApiKeys] = useState<APIKey[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const [setupUsername, setSetupUsername] = useState("admin");
  const [setupDisplayName, setSetupDisplayName] = useState("");
  const [setupPassword, setSetupPassword] = useState("");
  const [setupConfirm, setSetupConfirm] = useState("");
  const [setupAdminToken, setSetupAdminToken] = useState("");
  const [setupBusy, setSetupBusy] = useState(false);

  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmNewPassword, setConfirmNewPassword] = useState("");
  const [revokeOthers, setRevokeOthers] = useState(true);
  const [passwordBusy, setPasswordBusy] = useState(false);

  const [keyName, setKeyName] = useState("");
  const [keyExpiryDays, setKeyExpiryDays] = useState("0");
  const [keyBusy, setKeyBusy] = useState(false);
  const [createdKey, setCreatedKey] = useState<CreatedAPIKey | null>(null);
  const [copiedSecret, setCopiedSecret] = useState(false);

  const loadData = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const [keysResp, sessionsResp] = await Promise.all([
        listAPIKeys(),
        authStatus?.auth_method === "session" ? listAuthSessions() : Promise.resolve({ sessions: [] }),
      ]);
      setApiKeys(keysResp.api_keys || []);
      setSessions(sessionsResp.sessions || []);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "读取安全与凭证信息失败。");
    } finally {
      setLoading(false);
    }
  }, [authStatus?.auth_method]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const handleSetupAdmin = async (event: React.FormEvent) => {
    event.preventDefault();
    setError("");
    setNotice("");
    if (setupPassword.length < 8) {
      setError("密码长度至少需要 8 个字符。");
      return;
    }
    if (setupPassword !== setupConfirm) {
      setError("两次输入的密码不一致。");
      return;
    }
    setSetupBusy(true);
    try {
      await setupAdminAccount({
        username: setupUsername.trim(),
        display_name: setupDisplayName.trim() || undefined,
        password: setupPassword,
        ...(authStatus?.legacy_token_configured && setupAdminToken.trim() ? { admin_token: setupAdminToken.trim() } : {}),
      });
      sessionStorage.removeItem("avda_token");
      setSetupPassword("");
      setSetupConfirm("");
      setSetupAdminToken("");
      setNotice("管理员账号已创建并已切换为会话登录。");
      onAuthChanged();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "创建管理员账号失败。");
    } finally {
      setSetupBusy(false);
    }
  };

  const handlePasswordChange = async (event: React.FormEvent) => {
    event.preventDefault();
    setError("");
    setNotice("");
    if (newPassword.length < 8) {
      setError("新密码长度至少需要 8 个字符。");
      return;
    }
    if (newPassword !== confirmNewPassword) {
      setError("两次输入的新密码不一致。");
      return;
    }
    setPasswordBusy(true);
    try {
      await changePassword({
        current_password: currentPassword,
        new_password: newPassword,
        revoke_other_sessions: revokeOthers,
      });
      setCurrentPassword("");
      setNewPassword("");
      setConfirmNewPassword("");
      setNotice("登录密码已更新。");
      await loadData();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "修改密码失败。");
    } finally {
      setPasswordBusy(false);
    }
  };

  const handleCreateAPIKey = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!keyName.trim()) return;
    setError("");
    setNotice("");
    setKeyBusy(true);
    setCopiedSecret(false);
    try {
      const result = await createAPIKey({
        name: keyName.trim(),
        expires_in_days: Number(keyExpiryDays) || 0,
      });
      setCreatedKey(result.api_key);
      setKeyName("");
      setNotice(`已创建 API Key「${result.api_key.name}」。请立即复制密钥，关闭后无法再次查看完整内容。`);
      await loadData();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "创建 API Key 失败。");
    } finally {
      setKeyBusy(false);
    }
  };

  const handleRevokeAPIKey = async (item: APIKey) => {
    if (!window.confirm(`确定吊销 API Key「${item.name}」（${item.key_prefix}…）？吊销后使用该密钥的外部应用将立即失去访问权限。`)) {
      return;
    }
    setError("");
    setNotice("");
    try {
      await revokeAPIKey(item.id);
      if (createdKey?.id === item.id) setCreatedKey(null);
      setNotice(`已吊销 API Key「${item.name}」。`);
      await loadData();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "吊销 API Key 失败。");
    }
  };

  const handleRevokeSession = async (session: AuthSession) => {
    const promptText = session.current
      ? "注销当前会话将立即退出登录。确定继续？"
      : "确定注销该设备的登录会话？";
    if (!window.confirm(promptText)) return;
    setError("");
    setNotice("");
    try {
      await revokeAuthSession(session.id);
      if (session.current) {
        onAuthChanged();
      } else {
        setNotice("已注销该设备会话。");
        await loadData();
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "注销会话失败。");
    }
  };

  const copySecret = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedSecret(true);
    } catch {
      setError("浏览器未授予剪贴板权限，请手动选中复制。");
    }
  };

  return (
    <div className="security-account-panel grid gap-2">
      {error && <p className="connection-check-error" role="alert">{error}</p>}
      {notice && <p className="footnote" role="status">{notice}</p>}

      <section className="setting-section" aria-labelledby="security-account-title">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div>
            <h2 id="security-account-title"><AppIcon className="section-title-icon" name="user" size={19} />管理员账号与登录</h2>
            <p>
              当前鉴权方式：<strong>{authMethodLabels[authStatus?.auth_method || ""] || "未知"}</strong>
              {authStatus?.user && ` · ${authStatus.user.display_name || authStatus.user.username}（@${authStatus.user.username}）`}
            </p>
          </div>
          {authStatus?.auth_required && (
            <Button type="button" onClick={() => void onLogout()}>退出登录</Button>
          )}
        </div>

        {!authStatus?.has_users ? (
          <form className="mt-4 grid gap-3 border-t border-[var(--line)] pt-4" onSubmit={(e) => void handleSetupAdmin(e)}>
            <h3>启用账号密码登录</h3>
            <p className="footnote">
              当前尚未创建管理员账号。创建后浏览器将通过安全 HttpOnly Cookie 保持登录（关闭标签页不会丢失登录态，且实时事件推送可正常工作）。
            </p>
            <div className="settings-rule-grid">
              <label className="field">
                用户名
                <Input required value={setupUsername} placeholder="admin" onChange={(e) => setSetupUsername(e.target.value)} disabled={setupBusy} />
              </label>
              <label className="field">
                显示名称（可选）
                <Input value={setupDisplayName} placeholder="例如：站长" onChange={(e) => setSetupDisplayName(e.target.value)} disabled={setupBusy} />
              </label>
              <label className="field">
                登录密码（至少 8 位）
                <Input type="password" required minLength={8} autoComplete="new-password" value={setupPassword} onChange={(e) => setSetupPassword(e.target.value)} disabled={setupBusy} />
              </label>
              <label className="field">
                确认密码
                <Input type="password" required minLength={8} autoComplete="new-password" value={setupConfirm} onChange={(e) => setSetupConfirm(e.target.value)} disabled={setupBusy} />
              </label>
              {authStatus?.legacy_token_configured && (
                <label className="field">
                  服务器管理令牌（AVDA_ADMIN_TOKEN）
                  <Input type="password" required autoComplete="off" value={setupAdminToken} placeholder="验证初始化权限" onChange={(e) => setSetupAdminToken(e.target.value)} disabled={setupBusy} />
                </label>
              )}
            </div>
            <div>
              <Button type="submit" className="primary" disabled={setupBusy || !setupUsername.trim() || !setupPassword || !setupConfirm}>
                {setupBusy ? "正在创建…" : "创建管理员账号"}
              </Button>
            </div>
          </form>
        ) : authStatus.auth_method === "session" ? (
          <form className="mt-4 grid gap-3 border-t border-[var(--line)] pt-4" onSubmit={(e) => void handlePasswordChange(e)}>
            <h3>修改登录密码</h3>
            <div className="settings-rule-grid">
              <label className="field">
                当前密码
                <Input type="password" required autoComplete="current-password" value={currentPassword} onChange={(e) => setCurrentPassword(e.target.value)} disabled={passwordBusy} />
              </label>
              <label className="field">
                新密码（至少 8 位）
                <Input type="password" required minLength={8} autoComplete="new-password" value={newPassword} onChange={(e) => setNewPassword(e.target.value)} disabled={passwordBusy} />
              </label>
              <label className="field">
                确认新密码
                <Input type="password" required minLength={8} autoComplete="new-password" value={confirmNewPassword} onChange={(e) => setConfirmNewPassword(e.target.value)} disabled={passwordBusy} />
              </label>
            </div>
            <label className="aria2-toggle">
              <Checkbox checked={revokeOthers} disabled={passwordBusy} onCheckedChange={(checked) => setRevokeOthers(Boolean(checked))} />
              修改后同时注销其他设备的登录会话
            </label>
            <div>
              <Button type="submit" className="primary" disabled={passwordBusy || !currentPassword || !newPassword || !confirmNewPassword}>
                {passwordBusy ? "正在更新…" : "更新密码"}
              </Button>
            </div>
          </form>
        ) : (
          <p className="footnote mt-3">
            当前正在使用非账号会话方式访问。如需修改账号密码或管理浏览器会话，请退出后改用用户名和密码登录。
          </p>
        )}
      </section>

      {authStatus?.auth_method === "session" && (
        <section className="setting-section" aria-labelledby="security-sessions-title">
          <h2 id="security-sessions-title"><AppIcon className="section-title-icon" name="clock" size={19} />活跃登录会话</h2>
          <p>管理已登录的浏览器会话。发现陌生设备可立即注销。</p>
          {loading ? (
            <p className="footnote" role="status">正在读取会话列表…</p>
          ) : sessions.length === 0 ? (
            <p className="footnote">暂无活跃会话。</p>
          ) : (
            <ul className="list-none p-0 mt-3 grid gap-2">
              {sessions.map((ses) => (
                <li key={ses.id} className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--line)] py-2.5">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <strong>{summarizeUA(ses.user_agent)}</strong>
                      {ses.current && <span className="badge status-succeeded">当前会话</span>}
                    </div>
                    <small className="muted block">
                      IP：{ses.ip_address || "未知"} · 最近活跃：{formatShortTime(ses.last_seen_at)} · 到期：{formatShortTime(ses.expires_at)}
                    </small>
                  </div>
                  <Button type="button" className="text-button" onClick={() => void handleRevokeSession(ses)}>
                    {ses.current ? "退出当前会话" : "注销"}
                  </Button>
                </li>
              ))}
            </ul>
          )}
        </section>
      )}

      <section className="setting-section" aria-labelledby="security-apikeys-title">
        <h2 id="security-apikeys-title"><AppIcon className="section-title-icon" name="shield" size={19} />API Key（应用与脚本接入）</h2>
        <p>
          为外部应用（如自动化脚本、Bot、MCP 客户端或媒体代理）创建独立的 API Key。
          请求头支持 <code>Authorization: Bearer &lt;key&gt;</code> 或 <code>X-API-Key: &lt;key&gt;</code>。
          密钥仅以 SHA-256 哈希保存，创建后只显示一次。
        </p>

        <form className="mt-4 flex flex-wrap items-end gap-3" onSubmit={(e) => void handleCreateAPIKey(e)}>
          <label className="field flex-1 min-w-[200px]">
            应用名称
            <Input
              required
              maxLength={64}
              placeholder="例如：media-agent / Telegram Bot / 自动化脚本"
              value={keyName}
              onChange={(e) => setKeyName(e.target.value)}
              disabled={keyBusy}
            />
          </label>
          <label className="field w-[160px]">
            有效期
            <Select
              label="API Key 有效期"
              value={keyExpiryDays}
              disabled={keyBusy}
              onValueChange={setKeyExpiryDays}
              options={[
                { value: "0", label: "永不过期" },
                { value: "30", label: "30 天" },
                { value: "90", label: "90 天" },
                { value: "365", label: "365 天" },
              ]}
            />
          </label>
          <Button type="submit" className="primary" disabled={keyBusy || !keyName.trim()}>
            <AppIcon name="plus" size={16} />{keyBusy ? "正在生成…" : "创建 API Key"}
          </Button>
        </form>

        {createdKey && (
          <div className="mt-4 rounded-lg border border-[#c7d9cc] bg-[#f4f9f5] p-4" role="status">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <strong>新创建的 API Key：{createdKey.name}（仅显示这一次，请立即保存）</strong>
              <Button type="button" className="text-button" onClick={() => setCreatedKey(null)}>我已保存，关闭</Button>
            </div>
            <div className="mt-2 flex flex-wrap items-center gap-2">
              <code className="flex-1 break-all rounded bg-white px-3 py-2 text-xs border border-[#dce6df]">{createdKey.secret}</code>
              <Button type="button" className="primary" onClick={() => void copySecret(createdKey.secret)}>
                {copiedSecret ? "已复制" : "复制密钥"}
              </Button>
            </div>
            <p className="footnote mt-2">
              请求头示例：<code>X-API-Key: {createdKey.secret}</code> 或 <code>Authorization: Bearer {createdKey.secret}</code>
            </p>
          </div>
        )}

        <div className="mt-4 border-t border-[var(--line)] pt-3">
          {loading ? (
            <p className="footnote" role="status">正在读取 API Key 列表…</p>
          ) : apiKeys.length === 0 ? (
            <p className="footnote">尚未创建 API Key。{authStatus?.legacy_token_configured ? "当前仍可通过环境变量配置的 AVDA_ADMIN_TOKEN 访问。" : ""}</p>
          ) : (
            <ul className="list-none p-0 grid gap-2">
              {apiKeys.map((item) => (
                <li key={item.id} className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--line)] py-2.5">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <strong>{item.name}</strong>
                      <code className="text-xs text-[#6f6369]">{item.key_prefix}…</code>
                    </div>
                    <small className="muted block">
                      创建于 {formatShortTime(item.created_at)} · 最近使用：{formatShortTime(item.last_used_at)}
                      {item.expires_at ? ` · 过期时间：${formatShortTime(item.expires_at)}` : " · 永不过期"}
                    </small>
                  </div>
                  <Button type="button" className="text-button" onClick={() => void handleRevokeAPIKey(item)}>吊销</Button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </section>
    </div>
  );
}
