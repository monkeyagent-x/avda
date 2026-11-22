import { useEffect, useRef, useState, type ClipboardEvent, type KeyboardEvent, type MouseEvent, type WheelEvent } from "react";
import { Button } from "./ui";
import type { JavDBCheckStatus, JavDBSessionStatus } from "./api";

export type JavDBBrowserLoginState =
  | "disabled"
  | "stopped"
  | "starting"
  | "login_pending"
  | "authenticated"
  | "error";

export interface JavDBBrowserLoginStatus {
  available: boolean;
  running: boolean;
  state: JavDBBrowserLoginState;
  backend?: "system" | "docker" | "";
  error?: string;
}

export interface JavDBBrowserInput {
  type: "click" | "scroll" | "text" | "key";
  x?: number;
  y?: number;
  text?: string;
  key?: string;
}

interface CompletionResult {
  status: JavDBCheckStatus;
  session: JavDBSessionStatus;
}

export interface JavDBBrowserLoginProps {
  status: JavDBBrowserLoginStatus;
  secureTransport: boolean;
  cookieImportAllowed: boolean;
  browserControlAllowed: boolean;
  onStart: () => Promise<JavDBBrowserLoginStatus>;
  onScreenshot: () => Promise<Blob>;
  onInput: (input: JavDBBrowserInput) => Promise<void>;
  onComplete: () => Promise<CompletionResult>;
  onCancel: () => Promise<JavDBBrowserLoginStatus>;
}

const sessionLabels: Record<JavDBCheckStatus, string> = {
  not_configured: "尚未配置登录态",
  authenticated: "JavDB 登录成功",
  unauthenticated: "尚未登录或登录已失效",
  forbidden: "JavDB 拒绝访问",
  rate_limited: "JavDB 请求频率受限",
  challenge: "需要完成站点验证",
  timeout: "检查超时",
  unavailable: "JavDB 暂不可用",
  network_error: "网络连接失败",
  cancelled: "检查已取消",
  unexpected: "无法确认登录状态",
};

const stateLabels: Record<JavDBBrowserLoginState, string> = {
  disabled: "不可用",
  stopped: "已停止",
  starting: "正在启动",
  login_pending: "等待登录",
  authenticated: "已登录",
  error: "发生错误",
};

const specialKeys = new Set([
  "Enter",
  "Tab",
  "Escape",
  "Backspace",
  "Delete",
  "ArrowLeft",
  "ArrowRight",
  "ArrowUp",
  "ArrowDown",
  "Home",
  "End",
  "PageUp",
  "PageDown",
  "Insert",
  "CapsLock",
]);

function errorMessage(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message;
  return "操作失败，请稍后重试。";
}

function isPrintableKey(key: string): boolean {
  return key !== "Unidentified" && Array.from(key).length === 1;
}

export function JavDBBrowserLogin({
  status,
  secureTransport,
  cookieImportAllowed,
  browserControlAllowed,
  onStart,
  onScreenshot,
  onInput,
  onComplete,
  onCancel,
}: JavDBBrowserLoginProps) {
  const [localStatus, setLocalStatus] = useState<JavDBBrowserLoginStatus | null>(null);
  const [screenshot, setScreenshot] = useState<Blob | null>(null);
  const [screenshotURL, setScreenshotURL] = useState("");
  const [screenshotError, setScreenshotError] = useState("");
  const [actionError, setActionError] = useState("");
  const [completion, setCompletion] = useState<CompletionResult | null>(null);
  const [busyAction, setBusyAction] = useState<"start" | "complete" | "cancel" | null>(null);
  const screenshotInFlight = useRef(false);
  const screenshotCallback = useRef(onScreenshot);
  const inputCallback = useRef(onInput);
  const inputQueue = useRef<Promise<void>>(Promise.resolve());
  const keyboardTarget = useRef<HTMLTextAreaElement>(null);

  const current = localStatus ?? status;
  const isBusy = busyAction !== null;
  const canInteract = browserControlAllowed && current.running && (current.state === "login_pending" || current.state === "authenticated");

  useEffect(() => {
    screenshotCallback.current = onScreenshot;
  }, [onScreenshot]);

  useEffect(() => {
    inputCallback.current = onInput;
  }, [onInput]);

  useEffect(() => {
    setLocalStatus(null);
  }, [status.available, status.running, status.state, status.error]);

  useEffect(() => {
    if (!screenshot) {
      setScreenshotURL("");
      return;
    }
    const url = URL.createObjectURL(screenshot);
    setScreenshotURL(url);
    return () => URL.revokeObjectURL(url);
  }, [screenshot]);

  useEffect(() => {
    if (!current.running || !browserControlAllowed) {
      screenshotInFlight.current = false;
      return;
    }

    let stopped = false;
    let timer = 0;
    const poll = async () => {
      if (stopped || screenshotInFlight.current) return;
      screenshotInFlight.current = true;
      try {
        const image = await screenshotCallback.current();
        if (!stopped) {
          setScreenshot(image);
          setScreenshotError("");
        }
      } catch (error) {
        if (!stopped) setScreenshotError(errorMessage(error));
      } finally {
        screenshotInFlight.current = false;
      }
    };

    void poll();
    timer = window.setInterval(() => void poll(), 1500);
    return () => {
      stopped = true;
      window.clearInterval(timer);
    };
  }, [current.running, browserControlAllowed]);

  useEffect(() => {
    if (!current.running) {
      setScreenshot(null);
      setScreenshotError("");
    }
  }, [current.running, current.state]);

  const sendInput = (input: JavDBBrowserInput) => {
    inputQueue.current = inputQueue.current
      .then(() => inputCallback.current(input))
      .catch((error: unknown) => {
        setActionError(errorMessage(error));
      });
  };

  const start = async () => {
    if (isBusy || !current.available || !browserControlAllowed) return;
    setBusyAction("start");
    setActionError("");
    setCompletion(null);
    try {
      setLocalStatus(await onStart());
    } catch (error) {
      setActionError(errorMessage(error));
    } finally {
      setBusyAction(null);
    }
  };

  const complete = async () => {
    if (isBusy || !browserControlAllowed) return;
    setBusyAction("complete");
    setActionError("");
    try {
      setCompletion(await onComplete());
    } catch (error) {
      setActionError(errorMessage(error));
    } finally {
      setBusyAction(null);
    }
  };

  const cancel = async () => {
    if (isBusy) return;
    setBusyAction("cancel");
    setActionError("");
    setCompletion(null);
    try {
      setLocalStatus(await onCancel());
      setScreenshot(null);
    } catch (error) {
      setActionError(errorMessage(error));
    } finally {
      setBusyAction(null);
    }
  };

  const handleScreenClick = (event: MouseEvent<HTMLImageElement>) => {
    const image = event.currentTarget;
    const bounds = image.getBoundingClientRect();
    if (!canInteract || !image.naturalWidth || !image.naturalHeight || !bounds.width || !bounds.height) return;
    const x = Math.max(0, Math.min(image.naturalWidth - 1, Math.round((event.clientX - bounds.left) * image.naturalWidth / bounds.width)));
    const y = Math.max(0, Math.min(image.naturalHeight - 1, Math.round((event.clientY - bounds.top) * image.naturalHeight / bounds.height)));
    sendInput({ type: "click", x, y });
    keyboardTarget.current?.focus({ preventScroll: true });
  };

  const handleScreenWheel = (event: WheelEvent<HTMLDivElement>) => {
    if (!canInteract) return;
    event.preventDefault();
    const delta = Math.max(-2000, Math.min(2000, Math.round(event.deltaY)));
    if (delta) sendInput({ type: "scroll", y: delta });
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (!canInteract || event.nativeEvent.isComposing) return;
    if (event.ctrlKey || event.metaKey || event.altKey) {
      // Let the browser deliver paste to the textarea's paste handler so the
      // operating system clipboard works over the LAN HTTP interface too.
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "v" && !event.altKey) return;
      event.preventDefault();
      return;
    }
    if (isPrintableKey(event.key)) {
      event.preventDefault();
      sendInput({ type: "text", text: event.key });
      return;
    }
    if (specialKeys.has(event.key)) {
      event.preventDefault();
      sendInput({ type: "key", key: event.key });
    }
  };

  const handlePaste = (event: ClipboardEvent<HTMLTextAreaElement>) => {
    if (!canInteract) return;
    event.preventDefault();
    const text = event.clipboardData.getData("text/plain");
    if (text) sendInput({ type: "text", text });
  };

  return (
    <section className="rounded-lg border border-[#e7e4dd] bg-white p-5" aria-labelledby="javdb-browser-title">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h3 id="javdb-browser-title" className="m-0 text-base font-semibold text-[#26332f]">JavDB 专用浏览器登录</h3>
          <p className="mb-0 mt-1 max-w-2xl text-sm text-[#68665f]">
            {current.backend === "docker"
              ? "使用 Docker 里已经运行的 Chromium 登录 JavDB。收起面板只断开画面，不会关闭这个浏览器。AVDA_JAVDB_BROWSER_MODE=system 可改回本机 Chromium。"
              : "使用本机安装的 Chromium 登录 JavDB。收起登录面板只会关闭画面视图；专用浏览器和登录会话会继续保留。AVDA_JAVDB_BROWSER_MODE=docker 可改用 Docker 旁路。"}
          </p>
        </div>
        <span className={`badge ${current.state === "authenticated" ? "status-succeeded" : current.state === "error" || !current.available ? "status-failed" : current.running ? "status-running" : "status-skipped"}`} role="status" aria-live="polite">
          {stateLabels[current.state] || "状态未知"}
        </span>
      </div>

      {!browserControlAllowed && (
        <p className="notice mt-4" role="alert">
          专用浏览器控制需要 HTTPS、服务器 localhost，或管理员明确启用的可信局域网 HTTP 入口。
        </p>
      )}
      {browserControlAllowed && !secureTransport && (
        <p className="notice mt-4" role="status">
          当前通过可信局域网使用 HTTP。管理令牌、浏览器画面和输入内容会在局域网明文传输；请仅在可信网络中使用。{cookieImportAllowed ? "Cookie 导入也已明确允许，并会在局域网内明文传输。" : "Cookie 导入仍需 HTTPS 或服务器 localhost。"}
        </p>
      )}
      {!current.available && (
        <p className="notice mt-4" role="status">{current.backend === "docker" ? "Docker 旁路 Chromium 未配置。" : "没有找到本机 Chromium。设置 AVDA_JAVDB_BROWSER_MODE=docker 可改用 Docker 旁路。"}</p>
      )}
      {current.error && <p className="javdb-error mt-3" role="alert">{current.error}</p>}
      {actionError && <p className="javdb-error mt-3" role="alert">{actionError}</p>}

      <div className="mt-4 flex flex-wrap gap-2">
        {!current.running && (
          <Button type="button" className="primary" disabled={isBusy || !current.available || !browserControlAllowed} onClick={() => void start()}>
            {busyAction === "start"
              ? "正在打开…"
              : current.state === "authenticated"
                ? "打开专用浏览器"
                : current.state === "login_pending"
                  ? "继续登录"
                  : "启动专用浏览器"}
          </Button>
        )}
        {(current.running || current.state === "authenticated") && (
          <Button type="button" className="primary" disabled={isBusy || !browserControlAllowed} onClick={() => void complete()}>
            {busyAction === "complete" ? "正在检查…" : "我已完成登录，检查状态"}
          </Button>
        )}
        {current.running && (
          <Button type="button" disabled={isBusy || !browserControlAllowed} onClick={() => void cancel()}>
            {busyAction === "cancel" ? "正在收起…" : "收起登录面板"}
          </Button>
        )}
        {current.running && canInteract && <span className="self-center text-xs text-[#68665f]">在上方浏览器完成登录后，点击“我已完成登录，检查状态”。</span>}
      </div>

      {current.running && (
        <div className="mt-4">
          <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
            <strong className="text-sm text-[#37352f]">专用 Chromium 登录面板</strong>
            <span className="text-xs text-[#68665f]">画面每 1.5 秒刷新</span>
          </div>
          <div className="relative flex min-h-48 items-center justify-center overflow-hidden rounded-lg border border-[#e7e4dd] bg-[#f7f6f6] p-2" onWheel={handleScreenWheel}>
            {screenshotURL ? (
              <img
                src={screenshotURL}
                alt="远端 Chromium 浏览器当前画面；点击页面可定位鼠标并输入"
                className={`block max-h-[min(82vh,900px)] max-w-full object-contain ${canInteract ? "cursor-crosshair" : "cursor-default"}`}
                draggable={false}
                onClick={handleScreenClick}
              />
            ) : (
              <p className="m-0 px-4 py-8 text-center text-sm text-[#68665f]" role="status">
                {screenshotError ? `获取浏览器画面失败：${screenshotError}` : "正在获取浏览器画面…"}
              </p>
            )}
            <textarea
              ref={keyboardTarget}
              aria-label="远端浏览器键盘输入区"
              className="absolute left-0 top-0 size-px resize-none overflow-hidden opacity-0"
              tabIndex={canInteract ? 0 : -1}
              autoCapitalize="off"
              autoComplete="off"
              spellCheck={false}
              onKeyDown={handleKeyDown}
              onPaste={handlePaste}
              onChange={(event) => {
                const text = event.currentTarget.value;
                if (canInteract && text) sendInput({ type: "text", text });
                event.currentTarget.value = "";
              }}
            />
          </div>
          {screenshotError && screenshotURL && <p className="mb-0 mt-2 text-xs text-[#8b5a27]" role="status">画面刷新失败，仍显示上一次画面：{screenshotError}</p>}
          {canInteract ? (
            <p className="mb-0 mt-2 text-xs text-[#68665f]">
              点击画面后可操作专用浏览器；滚轮可上下滚动页面。支持 Delete、退格键和方向键；使用 Cmd/Ctrl+V 粘贴系统剪贴板内容。
            </p>
          ) : current.state === "starting" ? (
            <p className="mb-0 mt-2 text-xs text-[#68665f]" role="status">浏览器正在启动，请稍候。</p>
          ) : null}
        </div>
      )}

      {completion && (
        <div className={`mt-4 rounded-lg border p-3 ${completion.status === "authenticated" ? "border-[#bfd9c8] bg-[#f0f7f1]" : "border-[#ead5bb] bg-[#fff8ef]"}`} role="status" aria-live="polite">
          <strong>{sessionLabels[completion.status] || "无法确认登录状态"}</strong>
          <p className="mb-0 mt-1 text-sm text-[#68665f]">
            {completion.status === "authenticated"
              ? "专用浏览器会话已通过 JavDB 检查。收起登录面板后，AVDA 仍可继续使用此登录会话。"
              : "请在上方浏览器完成登录后，再次检查登录状态。"}
          </p>
          {completion.session.credential_restore_failed && <p className="mb-0 mt-2 text-sm text-[#8b5a27]">无法恢复上次保存的登录信息，请重新登录并完成检查。</p>}
        </div>
      )}

    </section>
  );
}
