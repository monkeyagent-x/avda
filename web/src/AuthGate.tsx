import { useEffect, useState } from "react";
import {
  isSafeAuthToken,
  loginWithPassword,
  setupAdminAccount,
  type AuthStatusResponse,
} from "./api";
import { AppIcon } from "./AppIcon";
import { Button, Checkbox, Input } from "./ui";

type GateMode = "login" | "setup" | "token";

export function AuthGate({
  status,
  initialError,
  onAuthenticated,
  onTokenSubmitted,
}: {
  status: AuthStatusResponse | null;
  initialError?: string;
  onAuthenticated: () => void;
  onTokenSubmitted: (token: string) => void;
}) {
  const hasUsers = status?.has_users ?? true;
  const legacyTokenConfigured = status?.legacy_token_configured ?? false;

  const defaultMode: GateMode = hasUsers ? "login" : "setup";
  const [mode, setMode] = useState<GateMode>(defaultMode);
  const [username, setUsername] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [remember, setRemember] = useState(true);
  const [adminToken, setAdminToken] = useState("");
  const [tokenInput, setTokenInput] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState(initialError || "");

  useEffect(() => {
    setMode(hasUsers ? "login" : "setup");
  }, [hasUsers]);

  useEffect(() => {
    if (initialError) setError(initialError);
  }, [initialError]);

  const switchMode = (next: GateMode) => {
    setMode(next);
    setError("");
  };

  const handleLogin = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!username.trim() || !password) return;
    setSubmitting(true);
    setError("");
    try {
      await loginWithPassword({ username: username.trim(), password, remember });
      sessionStorage.removeItem("avda_token");
      setPassword("");
      onAuthenticated();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "登录失败，请检查用户名和密码。");
    } finally {
      setSubmitting(false);
    }
  };

  const handleSetup = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!username.trim() || !password) return;
    if (password.length < 8) {
      setError("密码长度至少需要 8 个字符。");
      return;
    }
    if (password !== confirmPassword) {
      setError("两次输入的密码不一致。");
      return;
    }
    setSubmitting(true);
    setError("");
    try {
      await setupAdminAccount({
        username: username.trim(),
        display_name: displayName.trim() || undefined,
        password,
        ...(legacyTokenConfigured && adminToken.trim() ? { admin_token: adminToken.trim() } : {}),
      });
      sessionStorage.removeItem("avda_token");
      setPassword("");
      setConfirmPassword("");
      setAdminToken("");
      onAuthenticated();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "初始化管理员账号失败。");
    } finally {
      setSubmitting(false);
    }
  };

  const handleTokenLogin = (event: React.FormEvent) => {
    event.preventDefault();
    const token = tokenInput.trim();
    if (!isSafeAuthToken(token)) {
      setError("令牌需为纯英文、数字或符号，不能包含空格或换行。");
      return;
    }
    setError("");
    setSubmitting(true);
    setTokenInput("");
    onTokenSubmitted(token);
  };

  return (
    <main className="auth-gate" aria-labelledby="auth-gate-title">
      <div className="auth-gate-layout">
        <section className="auth-gate-story" aria-label="AVDA 媒体工作台">
          <a className="auth-gate-brand" href="#/home" aria-label="AVDA">
            <img src="/avda-cine-logo.png" alt="" />
            <span>AVDA<small>日本媒体管理</small></span>
          </a>
          <div className="auth-gate-art" aria-hidden="true">
            <span className="auth-gate-rule" />
            <img src="/avda-cine-logo.png" alt="" />
            <span className="auth-gate-art-caption">本地媒体 · 有序收藏</span>
          </div>
          <div className="auth-gate-intro">
            <h1>你的媒体工作台</h1>
            <p>检索作品、整理媒体目录，并查看个人媒体库。</p>
          </div>
          <div className="auth-gate-footnote"><span>AVDA</span><span>连接你自己的媒体服务</span></div>
        </section>

        <section className="auth-gate-panel" aria-labelledby="auth-gate-title">
          <div className="auth-gate-panel-top">
            <span className="auth-gate-seal" aria-hidden="true">A</span>
            <span>{mode === "setup" ? "首次初始化" : mode === "token" ? "管理令牌登录" : "账号登录"}</span>
          </div>

          <h2 id="auth-gate-title">
            {mode === "setup" ? "创建管理员账号" : mode === "token" ? "使用访问令牌" : "登录 AVDA"}
          </h2>
          <p className="auth-gate-description">
            {mode === "setup"
              ? "设置管理员用户名与密码。登录后使用安全会话 Cookie 保持登录状态，并支持实时更新与 API Key 管理。"
              : mode === "token"
                ? "输入服务器配置的静态管理令牌（AVDA_ADMIN_TOKEN）或应用 API Key 继续访问。"
                : "使用管理员账号登录你的 AVDA 媒体工作台。"}
          </p>

          {mode === "login" && (
            <form className="auth-gate-form" onSubmit={(e) => void handleLogin(e)}>
              <label className="auth-gate-label" htmlFor="avda-login-username">用户名</label>
              <Input
                id="avda-login-username"
                autoComplete="username"
                required
                placeholder="输入用户名"
                value={username}
                onChange={(e) => { setUsername(e.target.value); setError(""); }}
              />
              <label className="auth-gate-label" htmlFor="avda-login-password">密码</label>
              <Input
                id="avda-login-password"
                type="password"
                autoComplete="current-password"
                required
                placeholder="输入密码"
                value={password}
                onChange={(e) => { setPassword(e.target.value); setError(""); }}
              />
              <label className="aria2-toggle mt-1">
                <Checkbox checked={remember} onCheckedChange={(checked) => setRemember(Boolean(checked))} />
                保持登录（30 天）
              </label>
              {error && <span className="auth-gate-error" role="alert">{error}</span>}
              <Button type="submit" className="primary auth-gate-submit" disabled={!username.trim() || !password || submitting}>
                {submitting && <AppIcon className="auth-gate-spinner" name="refresh" aria-hidden="true" />}
                {submitting ? "正在登录…" : "登录"}
              </Button>
            </form>
          )}

          {mode === "setup" && (
            <form className="auth-gate-form" onSubmit={(e) => void handleSetup(e)}>
              <label className="auth-gate-label" htmlFor="avda-setup-username">管理员用户名</label>
              <Input
                id="avda-setup-username"
                autoComplete="username"
                required
                placeholder="例如：admin"
                value={username}
                onChange={(e) => { setUsername(e.target.value); setError(""); }}
              />
              <label className="auth-gate-label" htmlFor="avda-setup-display">显示名称（可选）</label>
              <Input
                id="avda-setup-display"
                placeholder="例如：站长"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
              />
              <label className="auth-gate-label" htmlFor="avda-setup-password">密码（至少 8 位）</label>
              <Input
                id="avda-setup-password"
                type="password"
                autoComplete="new-password"
                required
                minLength={8}
                placeholder="设置登录密码"
                value={password}
                onChange={(e) => { setPassword(e.target.value); setError(""); }}
              />
              <label className="auth-gate-label" htmlFor="avda-setup-confirm">确认密码</label>
              <Input
                id="avda-setup-confirm"
                type="password"
                autoComplete="new-password"
                required
                minLength={8}
                placeholder="再次输入密码"
                value={confirmPassword}
                onChange={(e) => { setConfirmPassword(e.target.value); setError(""); }}
              />
              {legacyTokenConfigured && (
                <>
                  <label className="auth-gate-label" htmlFor="avda-setup-token">服务器管理令牌（AVDA_ADMIN_TOKEN）</label>
                  <Input
                    id="avda-setup-token"
                    type="password"
                    autoComplete="off"
                    required
                    placeholder="用于验证当前服务器初始化权限"
                    value={adminToken}
                    onChange={(e) => { setAdminToken(e.target.value); setError(""); }}
                  />
                </>
              )}
              {error && <span className="auth-gate-error" role="alert">{error}</span>}
              <Button type="submit" className="primary auth-gate-submit" disabled={!username.trim() || !password || !confirmPassword || (legacyTokenConfigured && !adminToken.trim()) || submitting}>
                {submitting && <AppIcon className="auth-gate-spinner" name="refresh" aria-hidden="true" />}
                {submitting ? "正在创建…" : "创建并登录"}
              </Button>
            </form>
          )}

          {mode === "token" && (
            <form className="auth-gate-form" onSubmit={handleTokenLogin}>
              <label className="auth-gate-label" htmlFor="avda-access-token">访问令牌 / API Key</label>
              <Input
                id="avda-access-token"
                type="password"
                autoComplete="off"
                spellCheck={false}
                required
                placeholder="粘贴 AVDA_ADMIN_TOKEN 或 avdak_..."
                value={tokenInput}
                onChange={(e) => { setTokenInput(e.target.value); setError(""); }}
              />
              {error
                ? <span className="auth-gate-error" role="alert">{error}</span>
                : <span className="auth-gate-help">令牌仅保存在当前浏览器标签页中。</span>}
              <Button type="submit" className="primary auth-gate-submit" disabled={!tokenInput.trim() || submitting}>
                {submitting && <AppIcon className="auth-gate-spinner" name="refresh" aria-hidden="true" />}
                {submitting ? "正在连接…" : "连接 AVDA"}
              </Button>
            </form>
          )}

          <div className="mt-4 flex flex-wrap gap-3 text-xs">
            {mode !== "login" && hasUsers && (
              <Button type="button" className="text-button" onClick={() => switchMode("login")}>
                使用账号密码登录
              </Button>
            )}
            {mode !== "setup" && !hasUsers && (
              <Button type="button" className="text-button" onClick={() => switchMode("setup")}>
                初始化管理员账号
              </Button>
            )}
            {mode !== "token" && (legacyTokenConfigured || hasUsers) && (
              <Button type="button" className="text-button" onClick={() => switchMode("token")}>
                改用访问令牌 / API Key
              </Button>
            )}
          </div>

          <div className="auth-gate-note"><AppIcon name="shield" size={15} /><span>仅连接你自己的 AVDA 管理服务</span></div>
        </section>
      </div>
      <footer className="auth-gate-footer"><span>AVDA · 日本媒体管理</span><span>个人媒体库 · 本地服务</span></footer>
    </main>
  );
}
