import type { ConnectionState, DesktopStatus, Stage } from "./types";

export const maskedKey = "••••••••••••";
export const restartBrowserHint = "网关仍在运行，Chromium 会自动重新启动并连接扩展。";

const healthByState: Record<ConnectionState, Stage> = {
  starting: { text: "正在启动", tone: "loading" },
  extension_disconnected: { text: "扩展未连接", tone: "warning" },
  browser_restarting: { text: "正在重启 Chromium", tone: "loading" },
  browser_start_failed: { text: "Chromium 启动失败", tone: "error" },
  extension_update_required: { text: "扩展需要重载", tone: "warning" },
  waiting_for_gemini: { text: "正在检测 Gemini", tone: "loading" },
  login_required: { text: "Gemini 待登录", tone: "warning" },
  restricted: { text: "Gemini 账号受限", tone: "error" },
  ready: { text: "服务就绪", tone: "ready" },
  stopped: { text: "网关已停止", tone: "muted" },
  error: { text: "网关启动失败", tone: "error" },
} as const;

export const installStages = {
  required: { text: "待安装 Chromium", tone: "warning" },
  installing: { text: "正在安装 Chromium", tone: "loading" },
  failed: { text: "Chromium 安装失败", tone: "error" },
} as const;

export function overallHealth(status: DesktopStatus, unavailable: boolean): Stage {
  if (unavailable) return { text: "状态不可用", tone: "error" };
  return status.chromiumInstall ? installStages[status.chromiumInstall] : healthByState[status.state];
}

export function linkStages(status: DesktopStatus, unavailable: boolean): Record<"gateway" | "extension" | "gemini", Stage> {
  const waitingForGateway: Stage = { text: "等待网关", tone: "muted" };
  const waitingForExtension: Stage = { text: "等待扩展连接", tone: "muted" };
  let gateway: Stage;

  if (unavailable) {
    gateway = { text: "状态不可用", tone: "error" };
  } else if (status.state === "error" || status.state === "stopped") {
    gateway = healthByState[status.state];
  } else if (status.address) {
    const label = status.state === "browser_restarting" || status.state === "browser_start_failed" ? "运行中" : "可用";
    gateway = { text: label + "（" + new URL(status.address).host + "）", tone: "ready" };
  } else {
    gateway = healthByState.starting;
  }

  if (status.chromiumInstall && !unavailable && !status.address) {
    gateway = { text: "等待浏览器安装", tone: "muted" };
  }
  if (gateway.tone !== "ready") {
    return { gateway, extension: waitingForGateway, gemini: waitingForGateway };
  }

  switch (status.state) {
    case "starting":
      return { gateway, extension: { text: "等待浏览器启动", tone: "loading" }, gemini: waitingForExtension };
    case "extension_disconnected":
      return { gateway, extension: { text: "未连接", tone: "warning" }, gemini: waitingForExtension };
    case "extension_update_required":
      return { gateway, extension: { text: "需重新加载", tone: "warning" }, gemini: waitingForExtension };
    case "browser_restarting":
      return { gateway, extension: { text: "等待浏览器重启", tone: "loading" }, gemini: waitingForExtension };
    case "browser_start_failed":
      return { gateway, extension: { text: "已断开", tone: "warning" }, gemini: { text: "不可用", tone: "muted" } };
  }

  const extension: Stage = { text: "已连接", tone: "ready" };
  switch (status.state) {
    case "ready":
      return { gateway, extension, gemini: { text: "已登录", tone: "ready" } };
    case "restricted":
      return { gateway, extension, gemini: { text: "账号受限", tone: "error" } };
    case "login_required":
      return { gateway, extension, gemini: { text: "未登录", tone: "warning" } };
    default:
      return { gateway, extension, gemini: { text: "检测中", tone: "loading" } };
  }
}
