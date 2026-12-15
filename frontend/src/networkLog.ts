import type { LogEntry, NetworkEnd, NetworkStats, NetworkTiming } from "./types";

const endLabels = { load: "加载结束", abort: "已中断", error: "传输错误", timeout: "超时" };
const skipLabels = { urlMismatch: "响应地址不匹配", nonTextResponseType: "非文本响应" };

function endSummary(end: NetworkEnd) {
  return [
    end.transport === "fetch" ? "Fetch" : "XHR",
    end.status ? "HTTP " + end.status : "无 HTTP 状态",
    endLabels[end.reason],
    end.bytes + " 字节",
    end.matched + " 段解码文本",
    end.skip && skipLabels[end.skip],
  ].filter(Boolean).join(" · ");
}

// Counts describe different boundaries. A metadata token without a text field
// is common and does not by itself imply a decoding error.
function diagnosticNote(n: NetworkStats, entry: LogEntry) {
  if (entry.details.outcome === "cancelled") {
    if (entry.details.capture_error) return "请求已取消，异常响应保存失败。请查看留存错误。";
    if (entry.details.capture_dir) return "请求已取消。已确认发送并缓存了原始响应，但未解码出正文，样本已保存。";
    return "请求已取消，以下统计仅反映取消前的进度。";
  }
  if (entry.details.reason === "empty_stream_interrupted") {
    return "消息已确认发送，但所有候选流都在返回正文前中断。页面连续空闲 5 秒且没有新流，已停止等待。";
  }
  if (n.emitted_rewrite) return "Gemini 改写了已发送的文本，扩展已停止输出，未自动重发。";
  if (n.requests === undefined) return "尚未收到扩展的网络统计，仅显示网关接收量。";
  if (entry.event === "gateway.chat_dispatched") return "正在采集，以下为最近一次上报的统计。";
  if (entry.details.outcome === "success") return "";
  if (!n.requests) return "未观察到网络请求。请检查提交状态和网络监听。";
  if (!n.accepted) return "没有请求进入候选流。请核对点击顺序、请求偏移与正文 POST 的通道匹配情况。";
  if (!n.bytes) return "未记录响应数据。请检查 HTTP 状态和传输结束原因。";
  if (!n.matched) return "已收到响应数据，尚未解码出正文。请检查传输是否完整及字段匹配情况。";
  if (!n.texts) return "已解码出文本，但未得到有效快照。请检查请求关联和文本过滤。";
  if (!n.deltas) return "已有有效快照，扩展尚未输出回复片段。请检查缓冲与结束状态。";
  if (n.gateway_deltas === 0) return "扩展已输出片段，网关尚未记录接收。请检查扩展连接。";
  return "";
}

interface Row {
  key: string;
  label: string;
  value: string;
  wide?: boolean;
}

const signedMs = new Intl.NumberFormat("zh-CN", { useGrouping: false, maximumFractionDigits: 4, signDisplay: "exceptZero" });

function timingRows(t: NetworkTiming, offsets?: number[]): Row[] {
  const rows: Row[] = [];
  const hasChannel = t.channel_matched !== undefined || t.post_init_seq !== undefined ||
    t.post_prompt_seq !== undefined || t.post_close_seq !== undefined || t.post_unknown_seq !== undefined;
  const events = [
    { key: "before_click_seq", name: "点击前", seq: t.before_click_seq },
    { key: "click_seq", name: "点击事件", seq: t.click_seq },
    { key: "after_click_seq", name: "点击后", seq: t.after_click_seq },
    { key: "request_seq", name: "GET", seq: t.request_seq },
    { key: "post_init_seq", name: "POST 初始化", seq: t.post_init_seq },
    { key: "post_prompt_seq", name: "POST 正文", seq: t.post_prompt_seq },
    { key: "post_close_seq", name: "POST 收尾", seq: t.post_close_seq },
    { key: "post_unknown_seq", name: "POST 未分类", seq: t.post_unknown_seq },
    { key: "ack_seq", name: "ACK", seq: t.ack_seq },
    { key: "done_seq", name: "Done", seq: t.done_seq },
  ].flatMap(({ key, name, seq }) => typeof seq === "number" ? [{ key, name, seq }] : [])
    .sort((a, b) => a.seq - b.seq);
  if (events.length) {
    rows.push({
      key: events.map(e => e.key).join(" "), label: "MAIN 事件顺序", wide: true,
      value: events.map(e => e.name + " #" + e.seq).join(" → "),
    });
  }
  if (t.stream_id !== undefined) rows.push({ key: "stream_id", label: "观测流 ID", value: String(t.stream_id) });
  if (t.channel_matched !== undefined) {
    rows.push({ key: "channel_matched", label: "正文通道匹配", value: t.channel_matched ? "已匹配" : "未观察到匹配" });
    rows.push({
      key: "ack_seq done_seq", label: "观测流响应帧", wide: true,
      value: "ACK " + (t.ack_seq ? "已收到" : "未观察到") + " · Done " + (t.done_seq ? "已收到" : "未观察到"),
    });
  }
  if (hasChannel) {
    const missing = [
      !t.post_init_seq && "初始化",
      !t.post_prompt_seq && "正文",
      !t.post_close_seq && "收尾",
    ].filter(Boolean);
    if (missing.length) rows.push({ key: "missing_post", label: "未观察到的 POST", value: missing.join("、"), wide: true });
  }
  function milliseconds(key: keyof NetworkTiming, label: string) {
    const ms = t[key];
    if (typeof ms !== "number") return;
    rows.push({ key, label, value: signedMs.format(ms) + " 毫秒" });
  }
  milliseconds("main_offset_ms", "MAIN 请求偏移");
  milliseconds("clock_gap_ms", "同步采样差");
  milliseconds("delivery_ms", "消息到达差");
  milliseconds("first_chunk_ms", "请求到首块");
  milliseconds("first_text_ms", "请求到首段正文");
  if (rows.length) {
    const negative = offsets?.some(ms => ms < 0) ||
      [t.main_offset_ms, t.clock_gap_ms, t.delivery_ms].some(ms => ms !== undefined && ms < 0);
    rows.push({
      key: "timing", label: "计时说明", wide: true,
      value: "MAIN 请求偏移以网页点击前标记为基准。同步采样差和到达差含跨环境传递开销。" +
        (negative ? "GET 可能预先建立，负偏移不能单独证明时钟异常。" : "") +
        (t.ack_seq ? "ACK 仅表示确认帧，不代表已生成正文。" : ""),
    });
  }
  if (t.truncated) rows.push({ key: "truncated", label: "时序记录", value: "已截断" });
  return rows;
}

export function networkReport(entry: LogEntry) {
  const n = entry.details.network;
  const timing = entry.details.timing;
  if ((!n && !timing) || (entry.event !== "gateway.chat_dispatched" && entry.event !== "gateway.chat_end")) return;

  const groups: { title: string; rows: Row[] }[] = [];
  let rows: Row[] = [];
  function group(title: string) {
    rows = [];
    groups.push({ title, rows });
  }
  function add(key: keyof NetworkStats, label: string, unit = "") {
    const value = n?.[key];
    if (typeof value === "number") rows.push({ key, label, value: unit ? value + " " + unit : String(value) });
  }

  const title = "processSession 网络诊断";
  if (timing) {
    const timingDetails = timingRows(timing, n?.offsets_ms);
    if (timingDetails.length) groups.push({ title: "发送时序", rows: timingDetails });
  }
  if (!n) return { title, note: "", groups };
  if (n.requests !== undefined) {
    group("网络捕获");
    add("requests", "请求总数", "次");
    add("fetch_requests", "Fetch", "次");
    add("xhr_requests", "XHR", "次");
    add("chunks", "响应块", "个");
    add("bytes", "接收数据", "字节");
    rows.push({ key: "saw_stop", label: "检测到生成状态", value: n.saw_stop ? "是" : "否" });
    n.ends?.forEach((end, index) => rows.push({
      key: ["ends", index, end.reason, end.skip].filter(item => item !== undefined).join("."), label: "结束流 #" + end.id,
      value: endSummary(end), wide: true,
    }));

    group("响应解码");
    add("tokens", "候选字符串", "个");
    add("matched", "解码出文本", "段");
    add("too_long", "字符串超长", "个");
    add("bad_base64", "无效 Base64", "个");
    add("no_leaf", "未匹配文本字段", "个");
    add("bad_utf8", "无效 UTF-8", "段");
    add("empty_text", "空文本", "段");
    add("filtered_control", "含控制字符", "段");

    group("请求关联");
    add("early", timing ? "早于容差窗口" : "提前发起", "次");
    add("accepted", "候选请求", "次");
    if (n.offsets_ms?.length) {
      const offsets = n.offsets_ms.map(ms => (ms > 0 ? "+" : "") + ms).join("、");
      rows.push({ key: "offsets_ms", label: timing ? "跨环境请求偏移" : "请求相对点击偏移", value: offsets + " 毫秒", wide: true });
    }
    add("selected_id", "选中流 ID");
    add("first_text_ms", timing ? "点击到首段正文" : "首段文本延迟", "毫秒");
    add("snapshots", "候选流快照", "个");
    add("dropped_snapshots", "未关联快照", "个");
    add("rejected_texts", "文本过滤丢弃", "个");
    add("texts", "有效快照", "个");
  }
  group("回复输出");
  add("rewrites", "快照改写", "次");
  if (n.emitted_rewrite !== undefined) {
    rows.push({ key: "emitted_rewrite", label: "改写已发送部分", value: n.emitted_rewrite ? "是" : "否" });
  }
  add("last_rewrite_start", "最近改写偏移", "UTF-16 单元");
  add("last_rewrite_length", "被替换原文长度", "UTF-16 单元");
  add("deltas", "扩展发送片段", "个");
  add("output_bytes", "扩展发送量", "字节");
  add("gateway_deltas", "网关接收片段", "个");
  add("gateway_bytes", "网关接收量", "字节");

  return { title, note: diagnosticNote(n, entry), groups };
}
