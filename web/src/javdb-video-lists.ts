const exactJavDBDetailURL = /^https:\/\/javdb\.com(?::443)?(\/[^?#]*)$/i;
const exactVideoPath = /^\/v\/[A-Za-z0-9]{1,64}$/;

export function isExactJavDBVideoURL(value: string): boolean {
  const match = exactJavDBDetailURL.exec(value);
  return !!match && exactVideoPath.test(match[1]);
}

export function canonicalJavDBVideoURL(videoID: string, videoURL: string): string | null {
  if (!/^[A-Za-z0-9]{1,64}$/.test(videoID)) return null;
  const expected = `https://javdb.com/v/${videoID}`;
  return videoURL === expected ? expected : null;
}

export function javDBListLookupError(error: unknown): string {
  if (!error || typeof error !== "object" || !("code" in error) || typeof error.code !== "string") {
    return "无法连接 AVDA，清单状态没有读取成功。请检查连接后重试。";
  }

  switch (error.code) {
    case "invalid_javdb_video_url":
      return "链接格式不符合 JavDB 作品详情页要求，请检查网址后重试。";
    case "javdb_unavailable":
      return "JavDB 会话管理器暂不可用；清单状态没有读取成功。";
    default:
      return "清单查询没有完成，当前无法确认作品的收藏状态。请稍后重试。";
  }
}
