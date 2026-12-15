import { networkReport } from "./networkLog";
import type { LogEntry } from "./types";

export const levels = {
  INFO: { text: "信息", tone: "muted" },
  WARN: { text: "警告", tone: "warning" },
  ERROR: { text: "错误", tone: "error" },
} as const;

const stages: Record<string, string> = {
  page_ready: "页面就绪", editor: "查找编辑器", model: "选择模型", effort: "设置思考档位",
  attachments: "处理附件", input: "填写输入框", send_button: "等待发送按钮",
  click: "点击发送", confirm_submit: "确认发送", wait_response: "等待响应", receiving: "接收回复",
};

const labels: Record<string, string> = {
  last_stage: "最近页面阶段", visibility: "页面可见性", focused: "页面有焦点",
  first_progress_ms: "首次进度延迟", retry_after_ms: "重启等待时间",
  ...Object.fromEntries(Object.entries(stages).map(([stage, label]) => ["stage_" + stage + "_ms", label + "耗时"])),
  event: "事件", time: "原始时间", level: "级别", env: "环境", browser: "浏览器",
  port: "监听端口", reset_at: "额度恢复时间（本地）",
  request_id: "请求 ID", connection_id: "连接 ID", outcome: "结果", phase: "处理阶段",
  route: "路由", model: "模型", stream: "流式请求", sse_started: "已开始推流", status: "HTTP 状态",
  capture_dir: "留存子目录", capture_truncated: "样本已截断", capture_error: "留存错误",
  error_code: "错误码", source: "错误来源", reason: "原因", checkpoint: "会话检查点",
  queue_ms: "排队耗时", prepare_ms: "准备耗时", dispatch_ms: "发送耗时", elapsed_ms: "总耗时",
  reply_bytes: "回复大小", history_messages: "历史消息", prompt_chars: "提示词长度",
  attachments: "附件数", queue_depth: "排队数", from: "原状态", to: "新状态",
  reconnect: "重新连接", replaced: "替换旧连接", resume: "支持续聊",
};

const translations: Record<string, string> = {
  prod: "正式环境", dev: "开发环境", chromium: "Chromium", configuration: "读取配置",
  database: "数据库", pairing: "扩展配对", launch: "启动浏览器", close: "关闭浏览器",
  gateway: "网关", client: "客户端", extension: "浏览器扩展", shutdown: "程序退出", browser_exit: "浏览器退出",
  unknown: "未知", ready: "已就绪", restricted: "账号受限", login_required: "需要登录",
  success: "成功", cancelled: "已取消", error: "失败", stop: "正常结束", tool_calls: "调用工具",
  decode: "解析请求", validate: "校验请求", queue: "排队", extension_ready: "等待扩展就绪",
  quota: "检查额度", prepare: "准备标签页", pack: "组装请求", dispatch: "发送请求", reply: "接收回复",
  tool_parse: "解析工具调用", client_write: "发送回复", checkpoint_lookup: "查找会话检查点",
  checkpoint_invalidate: "清除旧检查点", checkpoint_save: "保存检查点",
  not_checked: "尚未检查", no_prefix: "新会话", storage_unavailable: "存储不可用",
  lookup_failed: "查找失败", checkpoint_miss: "未找到历史会话", checkpoint_hit: "已匹配历史会话",
  checkpoint_busy_fork: "原会话忙，另开会话", checkpoint_url_rejected: "会话地址无效",
  resume: "继续原会话", fallback_full: "无法续聊，发送完整历史",
  not_attempted: "未尝试", skipped_no_url: "无会话地址，已跳过", failed: "失败", saved: "已保存",
  unvalidated: "未校验", extension_model: "扩展提供的模型", invalid_api_key: "密钥无效",
  method_not_allowed: "请求方法不支持", bridge_busy: "网关繁忙", queue_full: "队列已满",
  queue_timeout: "排队超时", client_cancelled: "客户端已取消", extension_cancelled: "扩展已取消",
  extension_disconnected: "扩展连接中断", heartbeat_timeout: "心跳超时", peer_closed: "对端关闭连接",
  network_timeout: "网络超时", reply_wait_timeout: "等待回复超时", rate_limit_exceeded: "已达到使用限制",
  quota_reached: "额度已用尽", gemini_quota_reached: "Gemini 额度已用尽", gemini_login_required: "需要登录 Gemini",
  gemini_network_reply_inconsistent: "Gemini 改写了已发送的回复",
  empty_stream_interrupted: "所有候选流已中断，页面连续空闲 5 秒且没有新流或回复正文",
  gemini_submit_unconfirmed: "未确认 Gemini 已接收消息，未自动重发",
  gemini_reply_timeout: "Gemini 回复超时", gemini_tab_unavailable: "Gemini 标签页不可用",
  invalid_tool_call: "工具调用格式无效", upstream_http_failure: "上游请求失败", reply_transport_interrupted: "回复传输中断",
};

const units: Record<string, string> = {
  reply_bytes: "字节", prompt_chars: "字符", history_messages: "条", attachments: "个", queue_depth: "个",
};

function describe(key: string, value: string | boolean | number) {
  if (typeof value === "boolean") return value ? "是" : "否";
  if (key === "reset_at") return new Date(Number(value)).toLocaleString("zh-CN", { hour12: false });
  if (key === "last_stage") return stages[value];
  if (key === "visibility") return value === "visible" ? "可见" : "隐藏";
  if (key.endsWith("_ms")) return value + " 毫秒";
  if (units[key]) return value + " " + units[key];
  if (value === "-") return "无";
  if (key === "level") return levels[value as LogEntry["level"]]?.text;
  return translations[value];
}

export function logFields(entry: LogEntry) {
  const fields = { time: entry.time, event: entry.event, level: entry.level, ...entry.details };
  return Object.entries(fields).flatMap(([key, value]) => typeof value === "object" || value === undefined ? [] : [{
    key, label: labels[key] ?? key, raw: String(value), description: describe(key, value),
  }]);
}

export function matchesLog(entry: LogEntry, query: string) {
  if (!query || entry.message.toLowerCase().includes(query)) return true;
  const report = networkReport(entry);
  if (report && (report.title.toLowerCase().includes(query) || report.note.toLowerCase().includes(query) ||
    report.groups.some(group => group.title.includes(query) || group.rows.some(({ key, label, value }) =>
      [key, label, value].join(" ").toLowerCase().includes(query))))) return true;
  return logFields(entry).some(({ key, label, raw, description }) =>
    [key, label, raw, description].join(" ").toLowerCase().includes(query));
}
