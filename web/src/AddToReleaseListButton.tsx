import { useEffect, useState } from "react";
import { Dialog } from "@base-ui/react/dialog";
import { toast } from "sonner";
import { AppIcon } from "./AppIcon";
import { Button, Input, Select } from "./ui";
import { request, type JavDBUserList, type JavDBUserListsResponse, type ReleaseAddDestination, type ReleaseAddResponse, type ReleaseAddWork, type ReleaseList } from "./api";

const destinations: { id: ReleaseAddDestination; label: string }[] = [
  { id: "avda", label: "AVDA 清单" },
  { id: "javdb", label: "JavDB 清单" },
  { id: "javlibrary", label: "JavLibrary 想看" },
];

export function AddToReleaseListButton({ work, className = "", compact = false }: {
  work: ReleaseAddWork;
  className?: string;
  compact?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [destination, setDestination] = useState<ReleaseAddDestination>("avda");
  const [avdaLists, setAvdaLists] = useState<ReleaseList[]>([]);
  const [javdbLists, setJavdbLists] = useState<JavDBUserList[]>([]);
  const [avdaListID, setAvdaListID] = useState("");
  const [javdbListID, setJavdbListID] = useState("");
  const [listLoading, setListLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [avdaError, setAvdaError] = useState("");
  const [javdbError, setJavdbError] = useState("");

  const loadLists = async () => {
    setListLoading(true);
    setAvdaError("");
    setJavdbError("");
    const [avdaResult, javdbResult] = await Promise.allSettled([
      request<{ lists: ReleaseList[] }>("/release/lists"),
      request<JavDBUserListsResponse>("/integrations/javdb/lists"),
    ]);
    if (avdaResult.status === "fulfilled") {
      const lists = Array.isArray(avdaResult.value.lists) ? avdaResult.value.lists : [];
      setAvdaLists(lists);
      setAvdaListID((current) => current && lists.some((item) => item.id === current) ? current : lists[0]?.id || "");
    } else {
      setAvdaLists([]);
      setAvdaError(avdaResult.reason instanceof Error ? avdaResult.reason.message : "无法读取 AVDA 清单");
    }
    if (javdbResult.status === "fulfilled") {
      const lists = Array.isArray(javdbResult.value.lists) ? javdbResult.value.lists : [];
      setJavdbLists(lists);
      setJavdbListID((current) => current && lists.some((item) => item.id === current) ? current : lists[0]?.id || "");
      if (javdbResult.value.status === "not_configured") setJavdbError("请先登录 JavDB，再读取用户清单。");
      else if (javdbResult.value.status !== "ok" && javdbResult.value.status !== "authenticated" && lists.length === 0) setJavdbError("没有读取到 JavDB 用户清单，请确认登录状态后刷新。");
    } else {
      setJavdbLists([]);
      setJavdbError(javdbResult.reason instanceof Error ? javdbResult.reason.message : "无法读取 JavDB 用户清单");
    }
    setListLoading(false);
  };

  useEffect(() => {
    if (open) void loadLists();
  }, [open]);

  const submit = async () => {
    const listID = destination === "avda" ? avdaListID : javdbListID.trim();
    if (destination !== "javlibrary" && !listID) return;
    if (destination !== "avda" && !work.number?.trim()) return;
    setSaving(true);
    try {
      const result = await request<ReleaseAddResponse>("/release/items/add", {
        method: "POST",
        body: JSON.stringify({
          destination,
          ...(destination === "javlibrary" ? {} : { list_id: listID }),
          work,
        }),
      });
      const destinationName = destinations.find((item) => item.id === destination)?.label || "目标清单";
      toast.success(result.operation ? `已创建${destinationName}添加操作` : `已加入${destinationName}`);
      setOpen(false);
    } catch (error) {
      toast.error(error instanceof Error ? error.message : "加入清单失败");
    } finally {
      setSaving(false);
    }
  };

  const title = work.title?.trim() || work.number?.trim() || "当前作品";

  return <>
    <button className={className} type="button" onClick={() => setOpen(true)}>
      <AppIcon name="collection" size={compact ? 18 : 15} />{compact ? <span><strong>加入清单</strong><small>保存到 AVDA 或外部收藏</small></span> : "加入清单"}
    </button>
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Portal>
        <Dialog.Backdrop className="release-watch-dialog-backdrop" />
        <Dialog.Popup className="release-watch-dialog add-to-release-list-dialog">
          <div className="release-watch-dialog-heading">
            <div>
              <Dialog.Title>加入清单</Dialog.Title>
              <Dialog.Description>{work.number ? `${work.number} · ` : ""}{title}</Dialog.Description>
            </div>
            <Dialog.Close className="release-watch-dialog-close" aria-label="关闭">×</Dialog.Close>
          </div>
          <div className="add-to-release-destinations" role="group" aria-label="选择目标">
            {destinations.map((item) => <button key={item.id} type="button" className={destination === item.id ? "is-active" : ""} aria-pressed={destination === item.id} onClick={() => setDestination(item.id)}>{item.label}</button>)}
          </div>
          {destination === "avda" ? <div className="release-watch-dialog-fields">
            <label className="field">目标 AVDA 清单
              <Select label="目标 AVDA 清单" value={avdaListID} onValueChange={setAvdaListID} disabled={listLoading || avdaLists.length === 0} options={[{ value: "", label: listLoading ? "正在读取清单…" : "选择 AVDA 清单" }, ...avdaLists.map((item) => ({ value: item.id, label: item.name }))]} />
            </label>
            {avdaError && <p className="release-watch-help" role="status">{avdaError}</p>}
            {!listLoading && !avdaError && avdaLists.length === 0 && <p className="release-watch-help">还没有 AVDA 清单，请先到追更中心创建一个清单。</p>}
          </div> : destination === "javdb" ? <div className="release-watch-dialog-fields">
            <div className="release-watch-dialog-list-heading"><span>JavDB 用户清单</span><Button className="text-button" type="button" onClick={() => void loadLists()} disabled={listLoading || saving}>刷新</Button></div>
            <label className="field">选择清单
              <Select label="JavDB 用户清单" value={javdbLists.some((item) => item.id === javdbListID) ? javdbListID : ""} onValueChange={setJavdbListID} disabled={listLoading} options={[{ value: "", label: listLoading ? "正在读取清单…" : "选择 JavDB 用户清单" }, ...javdbLists.map((item) => ({ value: item.id, label: `${item.name || "未命名清单"}（${item.id}）` }))]} />
            </label>
            <label className="field">清单 ID<Input value={javdbListID} maxLength={128} placeholder="也可以直接填写清单 ID" onChange={(event) => setJavdbListID(event.target.value)} /></label>
            {javdbError && <p className="release-watch-help" role="status">{javdbError}</p>}
            {!work.number?.trim() && <p className="release-watch-help" role="status">这个结果没有作品番号，不能加入 JavDB 清单。</p>}
          </div> : <div className="release-watch-dialog-fields">
            <p className="release-watch-help">AVDA 会在服务端使用已配置的 JavLibrary 会话，按作品番号添加到“想看”，并记录操作状态。</p>
            {!work.number?.trim() && <p className="release-watch-help" role="status">这个结果没有作品番号，不能加入 JavLibrary 想看。</p>}
          </div>}
          <div className="release-watch-dialog-actions">
            <Dialog.Close className="release-watch-dialog-cancel" disabled={saving}>取消</Dialog.Close>
            <Button className="primary" type="button" disabled={saving || listLoading || destination === "avda" && !avdaListID || destination === "javdb" && (!javdbListID.trim() || !work.number?.trim()) || destination === "javlibrary" && !work.number?.trim()} onClick={() => void submit()}>{saving ? "正在加入…" : destination === "javlibrary" ? "加入想看" : "确认加入"}</Button>
          </div>
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  </>;
}
