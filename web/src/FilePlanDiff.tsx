import type { FilePlan } from "./api";

const kindNames: Record<string, string> = {
  video: "视频",
  subtitle: "字幕",
  attachment: "配套文件",
  image: "图片",
  generated_nfo: "生成的 NFO",
  metadata_image: "下载的图片",
};

function joinPath(directory: string | undefined, path: string | undefined) {
  if (!path) return "";
  if (path.startsWith("/") || /^[a-z]:[\\/]/i.test(path)) return path;
  const base = (directory || "").replaceAll("\\", "/").replace(/\/$/, "");
  return base ? `${base}/${path.replaceAll("\\", "/").replace(/^\//, "")}` : path;
}

function relativeTo(directory: string | undefined, path: string, generated: boolean) {
  if (!path) return generated ? "新生成" : "未关联";
  const base = (directory || "").replaceAll("\\", "/").replace(/\/$/, "");
  const value = path.replaceAll("\\", "/");
  return base && (value === base || value.startsWith(`${base}/`)) ? value.slice(base.length).replace(/^\//, "") || value : value;
}

export function FilePlanDiff({ plan }: { plan: Pick<FilePlan, "transfer_mode" | "source_directory" | "source_root_path" | "source_directory_path" | "target_root_path" | "target_directory" | "target_directory_path" | "entries" | "images" | "warnings" | "blockers"> }) {
  let sourceDirectory = plan.source_directory_path || plan.source_directory;
  const videoEntries = plan.entries.filter((entry) => entry.kind === "video" && entry.source);
  if (sourceDirectory && videoEntries.length === 1) {
    const videoPath = joinPath(plan.source_root_path, videoEntries[0].source);
    const normalizePath = (value: string) => value.replaceAll("\\", "/").replace(/\/$/, "");
    if (normalizePath(sourceDirectory) === normalizePath(videoPath)) {
      sourceDirectory = sourceDirectory.replaceAll("\\", "/").replace(/\/$/, "").replace(/\/[^/]+$/, "") || "/";
    }
  }
  const targetDirectory = plan.target_directory_path || joinPath(plan.target_root_path, plan.target_directory);
  const legacySummary = (plan.warnings || []).some((warning) => /^确认后(?:移动|复制)已列出的来源文件/.test(warning));
  const warnings = (plan.warnings || []).filter((warning) => !/^确认后(?:移动|复制)已列出的来源文件/.test(warning));
  if (legacySummary) {
    const transferVerb = plan.transfer_mode === "copy" ? "复制" : plan.transfer_mode === "direct_move" ? "直接移动" : "安全移动";
    const processableSources = plan.entries.filter((entry) => entry.source && entry.conflict_action !== "skip");
    const willGenerateNFO = plan.entries.some((entry) => entry.kind === "generated_nfo" && entry.conflict_action !== "skip");
    warnings.push(processableSources.length
      ? `确认后将${transferVerb} ${processableSources.length} 个未跳过的来源文件；跳过项会保留在来源位置。`
      : `所有来源文件都已标记为“跳过”；确认后不会${transferVerb}来源文件。`);
    const generatedNFO = plan.entries.find((entry) => entry.kind === "generated_nfo" && entry.conflict_action !== "skip");
    if (willGenerateNFO && generatedNFO) warnings.push(`确认后会生成 ${generatedNFO.target}。`);
  }
  return (
    <div className="file-plan-diff" aria-label="文件整理源目录与目标目录对照">
      <div className="file-plan-diff-headings" aria-hidden="true">
        <span>来源 · 导入目录</span><span></span><span>目标 · 媒体库</span>
      </div>
      <div className="file-plan-diff-locations">
        <code title={sourceDirectory || "来源目录"}>{sourceDirectory || "来源目录"}</code>
        <span aria-hidden="true">→</span>
        <code title={targetDirectory}>{targetDirectory || plan.target_directory}</code>
      </div>
      {plan.blockers?.length ? <ul className="operation-result-alert">{plan.blockers.map((item) => <li key={item}>{item}</li>)}</ul> : null}
      {videoEntries.some((entry) => /\.strm$/i.test(entry.source || "")) && <p className="footnote">网盘 STRM 索引随整理计划处理，视频本体仍保留在网盘。</p>}
      <div className="file-plan-diff-rows">
        {plan.entries.map((entry, index) => {
          const sourcePath = joinPath(plan.source_root_path, entry.source);
          const targetPath = joinPath(plan.target_root_path, entry.target);
          const source = relativeTo(sourceDirectory, sourcePath, entry.kind === "generated_nfo");
          const target = relativeTo(targetDirectory, targetPath, false);
          const kindLabel = entry.kind === "video" && /\.strm$/i.test(entry.source || "") ? "网盘 STRM 索引" : kindNames[entry.kind] || "文件";
          const conflictLabel = entry.conflict_action === "skip" ? entry.kind === "generated_nfo" ? "目标已存在 · 不生成" : "目标已存在 · 跳过来源文件" : entry.conflict_action === "overwrite" ? "目标已存在 · 覆盖" : "";
          return (
            <div className="file-plan-diff-row" key={`${entry.source}-${entry.target}-${index}`}>
              <div className="file-plan-diff-file">
                <span className="operation-file-kind">{[kindLabel, conflictLabel].filter(Boolean).join(" · ")}</span>
                <code title={sourcePath || "新生成的文件"}>{source}</code>
              </div>
              <span className="file-plan-diff-arrow" aria-hidden="true">→</span>
              <div className="file-plan-diff-file is-target">
                <span className="operation-file-kind">{entry.conflict_action === "skip" ? "保留现有目标" : entry.conflict_action === "overwrite" ? "覆盖现有目标" : entry.kind === "generated_nfo" ? "生成文件" : entry.source ? plan.transfer_mode === "copy" ? "复制后" : plan.transfer_mode === "direct_move" ? "直接移动后" : "移动后" : "新生成"}</span>
                <code title={targetPath || entry.target}>{target}</code>
              </div>
            </div>
          );
        })}
        {plan.images?.map((image, index) => {
          const targetPath = joinPath(targetDirectory, `${image.target_base}.[图片格式自动识别]`);
          return (
            <div className="file-plan-diff-row" key={`remote-image-${image.role}-${index}`}>
              <div className="file-plan-diff-file">
                <span className="operation-file-kind">元数据图片 · {image.role}</span>
                <code title="配置的元数据来源">来源站</code>
              </div>
              <span className="file-plan-diff-arrow" aria-hidden="true">→</span>
              <div className="file-plan-diff-file is-target">
                <span className="operation-file-kind">下载后保存</span>
                <code title={targetPath}>{targetPath}</code>
              </div>
            </div>
          );
        })}
      </div>
      {!!warnings.length && <ul className="operation-result-note">{warnings.map((item) => <li key={item}>{item}</li>)}</ul>}
    </div>
  );
}
